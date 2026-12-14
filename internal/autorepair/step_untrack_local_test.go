package autorepair

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/audit"
	"github.com/punt-labs/ethos/v4/internal/gitenv"
	"github.com/punt-labs/ethos/v4/internal/layout"
	"github.com/punt-labs/ethos/v4/internal/resolve"
)

// untrackLog collects what a step logs.
type untrackLog struct{ actions []string }

func (l *untrackLog) Logf(step, action string, paths []string, err error) {
	l.actions = append(l.actions, step+" "+action+" "+strings.Join(paths, ","))
}

// gitIn runs git in dir with an isolated environment.
func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	env := append(gitenv.Parsed(),
		"HOME="+t.TempDir(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@x", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@x",
		"GIT_CEILING_DIRECTORIES="+filepath.Dir(dir))
	out, err := gitenv.OutputEnv(dir, "git", env, args...)
	require.NoError(t, err, "git %v", args)
	return strings.TrimSpace(string(out))
}

func untrackEnv(dir string, l Logger) Env {
	p, err := layout.NewRepository(dir, dir, layout.RecordBlame)
	if err != nil {
		panic(err)
	}
	return Env{Roots: resolve.Located{Store: dir, Checkout: dir}, Policy: p, Log: l}
}

func runUntrack(t *testing.T, env Env) Outcome {
	t.Helper()
	out, err := untrackLocal(context.Background(), env)
	require.NoError(t, err)
	return out
}

func stagedDeletions(t *testing.T, dir string) []string {
	t.Helper()
	out := gitIn(t, dir, "diff", "--cached", "--name-only", "--diff-filter=D")
	if out == "" {
		return nil
	}
	got := strings.Split(out, "\n")
	sort.Strings(got)
	return got
}

// corpusRepo restores the version's repository into a temp dir.
func corpusRepo(t *testing.T, version string) string {
	t.Helper()
	bundle, err := filepath.Abs(filepath.Join("testdata", "corpus", version, "git", "repo.bundle"))
	require.NoError(t, err)
	parent := t.TempDir()
	gitIn(t, parent, "clone", "-q", bundle, "repo")
	return filepath.Join(parent, "repo")
}

// damageRepo builds a repository from damage/<name>: the fixture tree committed
// with every path in tracked-files.txt force-added.
func damageRepo(t *testing.T, name string) string {
	t.Helper()
	src := filepath.Join("testdata", "damage", name)
	dir := t.TempDir()
	require.NoError(t, os.CopyFS(dir, os.DirFS(filepath.Join(src, "repo"))))
	list, err := os.ReadFile(filepath.Join(src, "tracked-files.txt"))
	require.NoError(t, err)
	gitIn(t, dir, "init", "-q", "-b", "main")
	for _, rel := range strings.Fields(string(list)) {
		p := filepath.Join(dir, rel)
		if _, err := os.Stat(p); err != nil {
			require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
			require.NoError(t, os.WriteFile(p, []byte("x\n"), 0o644))
		}
		gitIn(t, dir, "add", "-f", rel)
	}
	gitIn(t, dir, "-c", "commit.gpgsign=false", "commit", "-q", "-m", "fixture")
	return dir
}

func TestUntrackLocalRepositories(t *testing.T) {
	const sessions = ".punt-labs/ethos/sessions/"
	for _, tc := range []struct {
		name  string
		build func(*testing.T) string
		want  []string // paths staged as deletions
	}{
		{"v4.17.0", func(t *testing.T) string { return corpusRepo(t, "v4.17.0") }, []string{
			".punt-labs/ethos/missions/m-2026-11-09-001/log-sess-corpus-0001-1794265363950522000-1794265364118479000.jsonl",
			".punt-labs/ethos/missions/m-2026-11-09-001/reflections.yaml",
			".punt-labs/ethos/missions/m-2026-11-09-002/log-sess-corpus-0001-1794265363992598000-1794265363992598000.jsonl",
			sessions + "2026-11-09-sess-corpus-0001/audit-1794265364258830000-1794265364296484000.jsonl",
		}},
		{"v4.20.4", func(t *testing.T) string { return corpusRepo(t, "v4.20.4") }, []string{
			".punt-labs/ethos/missions.jsonl.lock",
			".punt-labs/ethos/missions/m-2026-11-09-001/log-sess-corpus-0001-1794265376489859000-1794265377197495000.jsonl",
			".punt-labs/ethos/missions/m-2026-11-09-001/reflections.yaml",
			".punt-labs/ethos/missions/m-2026-11-09-002/delegations/d-2026-11-09-001/prompt.md",
			".punt-labs/ethos/missions/m-2026-11-09-002/log-sess-corpus-0001-1794265376596142000-1794265376596142000.jsonl",
			sessions + "2026-11-09-sess-corpus-0001/audit-1794265378032965000-1794265378297700000.jsonl",
		}},
		{"v4.21.0", func(t *testing.T) string { return corpusRepo(t, "v4.21.0") }, nil},
		{"v4.22.1", func(t *testing.T) string { return corpusRepo(t, "v4.22.1") }, nil},
		{"tracked-trace-under-sessions", func(t *testing.T) string { return damageRepo(t, "tracked-trace-under-sessions") }, []string{
			sessions + "sess-damage-0001.audit.jsonl",
			sessions + "sess-damage-0001/audit.jsonl",
		}},
		{"force-added-local-file", func(t *testing.T) string { return damageRepo(t, "force-added-local-file") }, []string{
			".punt-labs/local/ethos/sessions/sess-damage-0001.audit.jsonl",
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := tc.build(t)
			l := &untrackLog{}
			env := untrackEnv(dir, l)

			out := runUntrack(t, env)
			assert.Equal(t, len(tc.want), out.Items)
			assert.False(t, out.Deferred)
			assert.Equal(t, tc.want, stagedDeletions(t, dir))
			assert.Empty(t, gitIn(t, dir, "ls-files", ".punt-labs/local"))
			for _, rel := range tc.want {
				assert.FileExists(t, filepath.Join(dir, rel), "files stay on disk")
			}
			if len(tc.want) > 0 {
				assert.NotEmpty(t, l.actions, "every change is logged")
			}

			before := gitIn(t, dir, "ls-files", "-s")
			out = runUntrack(t, env)
			assert.Zero(t, out.Items, "second run changes nothing")
			assert.Equal(t, before, gitIn(t, dir, "ls-files", "-s"))
		})
	}
}

func TestUntrackLocalKeepsExportsPublicationsAndArtifacts(t *testing.T) {
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q", "-b", "main")
	ts := func(a, b int64) string { return audit.TSToField(a) + "-" + audit.TSToField(b) }
	m4 := ".punt-labs/ethos/missions/m-4/"
	sess := ".punt-labs/ethos/sessions/2026-11-09-s/"
	files := map[string]string{
		".punt-labs/ethos/missions/m-1.contract.yaml":                "id: m-1\n",
		".punt-labs/ethos/missions/m-1.result.yaml":                  "x: 1\n",
		".punt-labs/ethos/missions/m-2/artifacts/out.jsonl":          "{}\n",
		".punt-labs/ethos/missions/m-2/artifacts/audit.jsonl":        "{}\n",
		".punt-labs/ethos/missions/m-3/contract.yaml":                "id: m-3\nround_decisions: []\n",
		".punt-labs/ethos/missions/m-3/reflections.yaml":             "r: 1\n",
		".punt-labs/ethos/missions/m-3/log-s-" + ts(1, 2) + ".jsonl": "{\"record\":\"blame\"}\n",
		m4 + "contract.yaml":                                         "id: m-4\n",
		m4 + "log-s-" + ts(1, 2) + ".jsonl":                          "{\"record\":\"full\"}\n",
		m4 + "log-s-" + ts(3, 4) + ".jsonl":                          "{\"record\":\"blame\"}\n",
		sess + "audit-" + ts(1, 2) + ".jsonl":                        "{\"record\":\"full\"}\n",
		sess + "audit-" + ts(3, 4) + ".jsonl":                        "{\"record\":\"blame\"}\n",
	}
	for rel, body := range files {
		p := filepath.Join(dir, rel)
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(body), 0o644))
		gitIn(t, dir, "add", "-f", rel)
	}
	gitIn(t, dir, "-c", "commit.gpgsign=false", "commit", "-q", "-m", "x")

	out := runUntrack(t, untrackEnv(dir, &untrackLog{}))
	assert.Equal(t, []string{
		m4 + "log-s-" + ts(3, 4) + ".jsonl",
		sess + "audit-" + ts(3, 4) + ".jsonl",
	}, stagedDeletions(t, dir))
	assert.Equal(t, 2, out.Items)
}

func TestUntrackLocalDefersOnBusyIndex(t *testing.T) {
	dir := damageRepo(t, "force-added-local-file")
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".git", "index.lock"), nil, 0o644))
	out := runUntrack(t, untrackEnv(dir, &untrackLog{}))
	assert.True(t, out.Deferred)
	assert.Zero(t, out.Items)
}

func TestUntrackLocalOutsideRepository(t *testing.T) {
	out, err := untrackLocal(context.Background(), Env{})
	require.NoError(t, err)
	assert.Equal(t, Outcome{}, out)
}

// writeTracked force-adds each path with the given body and commits them.
func writeTracked(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for rel, body := range files {
		p := filepath.Join(dir, rel)
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(body), 0o644))
		gitIn(t, dir, "add", "-f", "--", rel)
	}
	gitIn(t, dir, "-c", "commit.gpgsign=false", "commit", "-q", "-m", "x")
}

func trackedPaths(t *testing.T, dir string) []string {
	t.Helper()
	return strings.Split(gitIn(t, dir, "ls-files"), "\n")
}

func TestUntrackLocalKeepsPublishedQuarantineDiagnostics(t *testing.T) {
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q", "-b", "main")
	marker, err := json.Marshal(audit.Marker{Chunk: "audit-1-2", VerifiedLast: 2, Reason: "gap"})
	require.NoError(t, err)
	const sid = "sess-q-0001"
	session := ".punt-labs/ethos/sessions/2026-11-09-" + sid + "/"
	mission := ".punt-labs/ethos/missions/m-2026-11-09-001/"
	files := map[string]string{
		mission + "contract.yaml": "id: m-2026-11-09-001\nround_decisions: []\n",
		mission + "log-" + sid + "-" + audit.TSToField(1) + "-" + audit.TSToField(2) + ".quarantine":    string(marker),
		mission + "log-" + sid + "-" + audit.TSToField(1) + "-" + audit.TSToField(2) + ".jsonl.corrupt": "x\n",
		session + "audit-" + audit.TSToField(1) + "-" + audit.TSToField(2) + ".quarantine":              string(marker),
		session + "audit-" + audit.TSToField(1) + "-" + audit.TSToField(2) + ".jsonl.corrupt":           "x\n",
	}
	writeTracked(t, dir, files)
	before := trackedPaths(t, dir)

	out := runUntrack(t, untrackEnv(dir, &untrackLog{}))
	assert.Zero(t, out.Items)
	assert.Empty(t, stagedDeletions(t, dir))
	assert.Equal(t, before, trackedPaths(t, dir))
}

func TestUntrackLocalKeepsLiteralNamedPathApartFromSibling(t *testing.T) {
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q", "-b", "main")
	// A lock named with a star is untracked; its glob would also match the
	// agent-owned artifact below, which must stay tracked.
	const m = ".punt-labs/ethos/missions/m-1/"
	star := m + "*.lock"
	real := m + "artifacts/out.lock"
	writeTracked(t, dir, map[string]string{star: "x\n", real: "y\n"})

	runUntrack(t, untrackEnv(dir, &untrackLog{}))
	assert.Equal(t, []string{star}, stagedDeletions(t, dir))
}

// A commit in progress names its index in GIT_INDEX_FILE; anything staged
// then rides along in the user's commit. The step defers and touches nothing.
func TestUntrackLocalDefersWhileACommitIsInProgress(t *testing.T) {
	dir := damageRepo(t, "force-added-local-file")
	t.Setenv("GIT_INDEX_FILE", filepath.Join(dir, ".git", "index"))
	out := runUntrack(t, untrackEnv(dir, &untrackLog{}))
	assert.True(t, out.Deferred)
	assert.Zero(t, out.Items)
	assert.Empty(t, stagedDeletions(t, dir), "nothing was staged into the committing index")
}

// A tracked local file whose staged blob differs from both the committed blob
// and the working file holds the only copy of the staged edit: the step leaves
// the entry in the index and reports it.
func TestUntrackLocalKeepsAPartiallyStagedEntry(t *testing.T) {
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q", "-b", "main")
	staged := ".punt-labs/local/ethos/staged.txt"
	plain := ".punt-labs/local/ethos/plain.txt"
	write := func(rel, data string) {
		p := filepath.Join(dir, rel)
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(data), 0o644))
	}
	write(staged, "committed\n")
	write(plain, "committed\n")
	gitIn(t, dir, "add", "-f", "--", staged, plain)
	gitIn(t, dir, "-c", "commit.gpgsign=false", "commit", "-q", "-m", "fixture")
	write(staged, "staged\n")
	gitIn(t, dir, "add", "--", staged)
	write(staged, "working\n")

	out := runUntrack(t, untrackEnv(dir, &untrackLog{}))
	assert.Equal(t, 1, out.Items, "only the plain file is untracked")
	assert.Equal(t, []string{plain}, stagedDeletions(t, dir))
	assert.Equal(t, "staged", gitIn(t, dir, "show", ":"+staged), "the staged edit is still in the index")
	assert.NotEmpty(t, out.Residuals, "the kept entry is reported")
}

// Staging that lands after the step compared blobs but before it removed the
// entry must survive: git removes the entry only if it still matches HEAD or
// the working file, checked under its own index lock.
func TestUntrackLocalKeepsAStagingThatLandsInTheGap(t *testing.T) {
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q", "-b", "main")
	rel := ".punt-labs/local/ethos/racy.txt"
	p := filepath.Join(dir, rel)
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(t, os.WriteFile(p, []byte("committed\n"), 0o644))
	gitIn(t, dir, "add", "-f", "--", rel)
	gitIn(t, dir, "-c", "commit.gpgsign=false", "commit", "-q", "-m", "fixture")

	beforeUntrack = func() {
		require.NoError(t, os.WriteFile(p, []byte("late staging\n"), 0o644))
		gitIn(t, dir, "add", "--", rel)
		require.NoError(t, os.WriteFile(p, []byte("working\n"), 0o644))
	}
	t.Cleanup(func() { beforeUntrack = func() {} })

	out := runUntrack(t, untrackEnv(dir, &untrackLog{}))
	assert.Equal(t, 0, out.Items)
	assert.Equal(t, "late staging", gitIn(t, dir, "show", ":"+rel), "the late staging is still in the index")
	assert.Empty(t, stagedDeletions(t, dir))
	require.Len(t, out.Residuals, 1)
	assert.Equal(t, rel, out.Residuals[0].ID)
}

// A tracked local symlink is compared by its link text, as git stores it, not
// by the content of the file it points at: it is untracked, not a residual.
func TestUntrackLocalUntracksAStagedSymlink(t *testing.T) {
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q", "-b", "main")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "base.txt"), []byte("base\n"), 0o644))
	gitIn(t, dir, "add", "base.txt")
	gitIn(t, dir, "-c", "commit.gpgsign=false", "commit", "-q", "-m", "fixture")
	rel := ".punt-labs/local/ethos/link"
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".punt-labs/local/ethos"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".punt-labs/local/ethos/target.txt"), []byte("target\n"), 0o644))
	if err := os.Symlink("target.txt", filepath.Join(dir, rel)); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	gitIn(t, dir, "add", "-f", "--", rel)

	out := runUntrack(t, untrackEnv(dir, &untrackLog{}))
	assert.Equal(t, 1, out.Items)
	assert.Empty(t, out.Residuals, "a symlink is not a staged edit")
	assert.Empty(t, gitIn(t, dir, "ls-files", "--", rel), "removed from the index")
}

func TestIsExitOneTellsNoSuchObjectFromAFailure(t *testing.T) {
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q", "-b", "main")
	_, _, err := gitenv.Read(gitenv.Spec{Git: "git", Dir: dir, Env: gitenv.Parsed(),
		Args: []string{"rev-parse", "--verify", "-q", "HEAD:nope"}}, 0)
	require.Error(t, err)
	assert.True(t, isExitOne(err), "exit 1 is 'no such object': %v", err)
	_, _, err = gitenv.Read(gitenv.Spec{Git: "git", Dir: dir, Env: gitenv.Parsed(),
		Args: []string{"rev-parse", "--verify", "not-a-ref-or-object^{tree}"}}, 0)
	require.Error(t, err)
	assert.False(t, isExitOne(err), "a failure that is not exit 1 is logged: %v", err)
}

// A personal checkout writes no shared record: the step removes from the index
// only what is under the local zone, never obsolete trace elsewhere in
// .punt-labs.
func TestUntrackLocalInPersonalModeOnlyReportsTheLocalZone(t *testing.T) {
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q", "-b", "main")
	local := ".punt-labs/local/ethos/runtime.txt"
	obsolete := ".punt-labs/ethos/missions.jsonl.lock"
	for _, rel := range []string{local, obsolete} {
		path := filepath.Join(dir, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte("x\n"), 0o600))
		gitIn(t, dir, "add", "-f", "--", rel)
	}
	gitIn(t, dir, "-c", "commit.gpgsign=false", "commit", "-q", "-m", "fixture")
	env := untrackEnv(dir, &untrackLog{})
	env.Personal = true

	out := runUntrack(t, env)
	assert.Zero(t, out.Items, "a personal checkout stages nothing")
	assert.Empty(t, stagedDeletions(t, dir))
	require.Len(t, out.Residuals, 1)
	assert.Contains(t, out.Residuals[0].Action, "leave it tracked")
	assert.NotEmpty(t, gitIn(t, dir, "ls-files", "--", obsolete), "the record tree is not touched")
}

// A file another tool owns under the local zone stays tracked in every mode:
// only .punt-labs/local/ethos/ is ethos's to take out of the index.
func TestUntrackLocalKeepsAnotherToolsLocalFile(t *testing.T) {
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q", "-b", "main")
	vox, mine := ".punt-labs/local/vox/creds.json", ".punt-labs/local/ethos/state.txt"
	for _, rel := range []string{vox, mine} {
		path := filepath.Join(dir, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte("x\n"), 0o600))
		gitIn(t, dir, "add", "-f", "--", rel)
	}
	gitIn(t, dir, "-c", "commit.gpgsign=false", "commit", "-q", "-m", "fixture")
	runUntrack(t, untrackEnv(dir, &untrackLog{}))
	assert.Equal(t, []string{mine}, stagedDeletions(t, dir))
	assert.NotEmpty(t, gitIn(t, dir, "ls-files", "--", vox))
}

// An entry whose working directory is a link out of the checkout is kept, and
// the residual names that cause, not a staged edit.
func TestUntrackLocalNamesALinkedParentNotAStagedEdit(t *testing.T) {
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q", "-b", "main")
	rel := ".punt-labs/local/ethos/sub/state.txt"
	path := filepath.Join(dir, filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte("one\n"), 0o600))
	gitIn(t, dir, "add", "-f", "--", rel)
	gitIn(t, dir, "-c", "commit.gpgsign=false", "commit", "-q", "-m", "fixture")
	require.NoError(t, os.WriteFile(path, []byte("two\n"), 0o600))
	gitIn(t, dir, "add", "-f", "--", rel)
	outside := t.TempDir()
	require.NoError(t, os.RemoveAll(filepath.Dir(path)))
	if err := os.Symlink(outside, filepath.Dir(path)); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	out := runUntrack(t, untrackEnv(dir, &untrackLog{}))
	require.Len(t, out.Residuals, 1)
	assert.Contains(t, out.Residuals[0].Reason, "leaves the checkout")
	assert.NotContains(t, out.Residuals[0].Reason, "staged edits")
	assert.NotEmpty(t, gitIn(t, dir, "ls-files", "--", rel), "the entry is kept")
}
