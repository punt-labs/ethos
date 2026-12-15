package hook

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/audit"
	"github.com/punt-labs/ethos/v4/internal/layout"
)

// gitTry runs git in root with a fixed identity and no hooks, returning its
// output and error without failing the test.
func gitTry(root string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null"}, args...)...)
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func gitOK(t *testing.T, root string, args ...string) string {
	t.Helper()
	out, err := gitTry(root, args...)
	require.NoError(t, err, "git %v: %s", args, out)
	return out
}

func toolRow(ts int64, tool string) string {
	return `{"ts":"` + audit.FormatLineTS(ts) + `","session":"s","tool":"` + tool + `","record":"full"}` + "\n"
}

// addressRow is a row the guard would change: it holds a mail address.
func addressRow(ts int64) string {
	return `{"ts":"` + audit.FormatLineTS(ts) + `","session":"s","tool":"Grep","tool_input":{"pattern":"mail alice@example.com"},"record":"full"}` + "\n"
}

// TestSealRefusesAConflictedPublicationPath: during a merge the index holds
// stages 1, 2 and 3 at a path. The seal must not resolve that conflict by
// staging its own copy, even when the work tree already holds exactly that copy.
func TestSealRefusesAConflictedPublicationPath(t *testing.T) {
	root := t.TempDir()
	gitOK(t, root, "init", "-q", "-b", "main")
	p := hookPolicy(t, root, root, layout.RecordFull)
	s := audit.Stream{Namespace: audit.SessionNS, Session: "s"}
	now := time.Date(2026, 11, 4, 0, 0, 0, 0, time.UTC)
	archiveDir, err := audit.ArchiveDir(p, s, "2026-11-04")
	require.NoError(t, err)
	require.NoError(t, audit.WriteLocalAtomic(p, filepath.Join(archiveDir, audit.SessionChunkFile(100, 100)), []byte(toolRow(100, "Read"))))
	require.NoError(t, audit.ReplaceLocalFile(p, s.LivePath(p), []byte(toolRow(200, "Read"))))

	file := filepath.Join(p.CheckoutRecordRoot(), "sessions", "2026-11-04-s", audit.SessionChunkFile(100, 100))
	rel, err := filepath.Rel(root, file)
	require.NoError(t, err)
	rel = filepath.ToSlash(rel)
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o700))
	commitBody := func(body, msg string) {
		require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o700))
		require.NoError(t, os.WriteFile(file, []byte(body), 0o600))
		gitOK(t, root, "add", "-f", "--", rel)
		gitOK(t, root, "commit", "-q", "-m", msg)
	}
	// An add/add conflict has no stage 1, so the first record listed is stage 2,
	// our side, which is HEAD's own blob.
	require.NoError(t, os.WriteFile(filepath.Join(root, "src.txt"), []byte("x\n"), 0o600))
	gitOK(t, root, "add", "--", "src.txt")
	gitOK(t, root, "commit", "-q", "-m", "base")
	gitOK(t, root, "checkout", "-q", "-b", "other")
	commitBody(toolRow(100, "Theirs"), "theirs")
	gitOK(t, root, "checkout", "-q", "main")
	commitBody(toolRow(100, "Ours"), "ours")
	_, err = gitTry(root, "merge", "other")
	require.Error(t, err, "the merge must conflict")
	require.NoError(t, os.WriteFile(file, []byte(toolRow(100, "Read")), 0o600)) // the seal's own bytes
	before := gitOK(t, root, "ls-files", "-s", "--", rel)
	require.Equal(t, 2, strings.Count(before, "\n"), "stages 2 and 3: %q", before)

	_, err = SealRepoWithPolicy(p, now, SealOptions{BlockStaged: true, StartDate: func(string) string { return "2026-11-04" }})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "resolve the merge conflict")
	assert.Contains(t, err.Error(), rel)
	assert.Equal(t, before, gitOK(t, root, "ls-files", "-s", "--", rel), "the conflict stages are intact")
}

// TestStandaloneSealTakesTheLockOfAnAlternateLockNamedIndex: a seal whose
// GIT_INDEX_FILE ends in ".lock" takes that file's own lock like any other
// index, so a process holding it makes the seal defer. Git's pre-commit hook
// gets no exception: for `git commit -a` it locks "index.lock.lock".
func TestStandaloneSealTakesTheLockOfAnAlternateLockNamedIndex(t *testing.T) {
	root := t.TempDir()
	gitOK(t, root, "init", "-q", "-b", "main")
	require.NoError(t, os.WriteFile(filepath.Join(root, "source.txt"), []byte("x\n"), 0o600))
	gitOK(t, root, "add", "source.txt")
	alt := filepath.Join(root, ".git", "alt-index.lock")
	index, err := os.ReadFile(filepath.Join(root, ".git", "index"))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(alt, index, 0o600))
	holder := alt + ".lock" // another process holds the alternate index
	require.NoError(t, os.WriteFile(holder, nil, 0o600))
	t.Setenv("GIT_INDEX_FILE", alt)

	p := hookPolicy(t, root, root, layout.RecordFull)
	s := audit.Stream{Namespace: audit.SessionNS, Session: "s"}
	now := time.Date(2026, 11, 4, 0, 0, 0, 0, time.UTC)
	archiveDir, err := audit.ArchiveDir(p, s, "2026-11-04")
	require.NoError(t, err)
	require.NoError(t, audit.WriteLocalAtomic(p, filepath.Join(archiveDir, audit.SessionChunkFile(100, 100)), []byte(toolRow(100, "Read"))))
	require.NoError(t, audit.ReplaceLocalFile(p, s.LivePath(p), []byte(toolRow(200, "Read"))))
	before := gitOK(t, root, "ls-files", "-s")

	_, err = SealRepoWithPolicy(p, now, SealOptions{StartDate: func(string) string { return "2026-11-04" }})

	require.ErrorContains(t, err, "index.lock", "the seal must defer to the holder of the lock")
	assert.Equal(t, before, gitOK(t, root, "ls-files", "-s"), "the alternate index is unchanged")
}

// TestSealDoesNotReplaceACommittedCopyThatHoldsACleanRowItLacks: a committed
// copy holding a row the guard would change is history; the seal neither
// replaces it nor takes its name. The committed copy also holds a clean row
// (150) that the archive-derived copy lacks, and stays as it is.
func TestSealDoesNotReplaceACommittedCopyThatHoldsACleanRowItLacks(t *testing.T) {
	root := t.TempDir()
	gitOK(t, root, "init", "-q", "-b", "main")
	p := hookPolicy(t, root, root, layout.RecordFull)
	s := audit.Stream{Namespace: audit.SessionNS, Session: "s"}
	now := time.Date(2026, 11, 4, 0, 0, 0, 0, time.UTC)
	dirty := addressRow(200)
	archiveDir, err := audit.ArchiveDir(p, s, "2026-11-04")
	require.NoError(t, err)
	chunk := audit.SessionChunkFile(100, 300)
	require.NoError(t, audit.WriteLocalAtomic(p, filepath.Join(archiveDir, chunk), []byte(toolRow(100, "Read")+dirty+toolRow(300, "Read"))))
	require.NoError(t, audit.ReplaceLocalFile(p, s.LivePath(p), []byte(toolRow(400, "Read"))))

	dir := filepath.Join(p.CheckoutRecordRoot(), "sessions", "2026-11-04-s")
	file := filepath.Join(dir, chunk)
	rel, err := filepath.Rel(root, file)
	require.NoError(t, err)
	rel = filepath.ToSlash(rel)
	require.NoError(t, os.MkdirAll(dir, 0o700))
	committed := toolRow(100, "Read") + toolRow(150, "Read") + dirty + toolRow(300, "Read")
	require.NoError(t, os.WriteFile(file, []byte(committed), 0o600))
	gitOK(t, root, "add", "-f", "--", rel)
	gitOK(t, root, "commit", "-q", "-m", "earlier release")
	head := gitOK(t, root, "ls-tree", "HEAD", "--", rel)

	_, err = SealRepoWithPolicy(p, now, SealOptions{StartDate: func(string) string { return "2026-11-04" }})

	require.NoError(t, err)
	assert.Equal(t, head, gitOK(t, root, "ls-tree", "HEAD", "--", rel))
	got, err := os.ReadFile(file)
	require.NoError(t, err)
	assert.Equal(t, committed, string(got), "the committed copy is untouched, so row 150 is not lost")
	assert.Empty(t, strings.TrimSpace(gitOK(t, root, "diff", "--cached", "--name-only", "--", rel)), "nothing is staged over it")
}

// blockFixture is a repository in full mode with one archived chunk (ts 100) and
// one live row, ready to seal.
type blockFixture struct {
	root       string
	p          layout.Policy
	s          audit.Stream
	archiveDir string
	now        time.Time
}

func newBlockFixture(t *testing.T) blockFixture {
	t.Helper()
	root := t.TempDir()
	gitOK(t, root, "init", "-q", "-b", "main")
	f := blockFixture{root: root, p: hookPolicy(t, root, root, layout.RecordFull), s: audit.Stream{Namespace: audit.SessionNS, Session: "s"}, now: time.Date(2026, 11, 4, 0, 0, 0, 0, time.UTC)}
	var err error
	f.archiveDir, err = audit.ArchiveDir(f.p, f.s, "2026-11-04")
	require.NoError(t, err)
	require.NoError(t, audit.WriteLocalAtomic(f.p, filepath.Join(f.archiveDir, audit.SessionChunkFile(100, 100)), []byte(toolRow(100, "Read"))))
	require.NoError(t, audit.ReplaceLocalFile(f.p, f.s.LivePath(f.p), []byte(toolRow(200, "Read"))))
	return f
}

// publication returns the absolute and checkout-relative path of a chunk copy of
// the stream in the dated directory date.
func (f blockFixture) publication(t *testing.T, date, chunk string) (string, string) {
	t.Helper()
	file := filepath.Join(f.p.CheckoutRecordRoot(), "sessions", date+"-s", chunk)
	rel, err := filepath.Rel(f.root, file)
	require.NoError(t, err)
	return file, filepath.ToSlash(rel)
}

func (f blockFixture) seal() (SealResult, error) {
	return SealRepoWithPolicy(f.p, f.now, SealOptions{BlockStaged: true, StartDate: func(string) string { return "2026-11-04" }})
}

// archiveListing is every file of the stream's local archive directory and its
// bytes, for a before and after comparison.
func archiveListing(t *testing.T, dir string) map[string]string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	m := map[string]string{}
	for _, e := range entries {
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		require.NoError(t, err)
		m[e.Name()] = string(b)
	}
	return m
}

// requireArchiveKept asserts every file listed in before is still in dir with the
// same bytes. A seal may add files to the archive (it archives the live rows); it
// may not change or remove one.
func requireArchiveKept(t *testing.T, before map[string]string, dir string) {
	t.Helper()
	after := archiveListing(t, dir)
	for name, body := range before {
		assert.Equal(t, body, after[name], "archive file %s keeps its bytes", name)
	}
}

// TestSealBlocksAStagedAddressCopyAndChangesNothing: a copy that holds an
// address is staged at an audit path of the stream, in HEAD or not, under the
// archive's date or an older one that has no archive and no work-tree directory.
// The seal does not unstage, replace or import it. It blocks the commit, names
// the command that unstages it, and leaves the index, the work tree and the
// archive as they were.
func TestSealBlocksAStagedAddressCopyAndChangesNothing(t *testing.T) {
	for _, tc := range []struct {
		name        string
		date        string
		workTree    bool
		inHead      bool
		wantCommand string
	}{
		{"same date, work tree file gone", "2026-11-04", false, false, "git rm --cached -f -- "},
		{"older date with no directory", "2026-11-01", false, false, "git rm --cached -f -- "},
		{"older date, work tree file present", "2026-11-01", true, false, "git rm --cached -f -- "},
		{"in HEAD and restaged with an address", "2026-11-04", true, true, "git restore --staged -- "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newBlockFixture(t)
			file, rel := f.publication(t, tc.date, audit.SessionChunkFile(50, 60))
			require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o700))
			if tc.inHead {
				require.NoError(t, os.WriteFile(file, []byte(toolRow(50, "Read")+toolRow(60, "Read")), 0o600))
				gitOK(t, f.root, "add", "-f", "--", rel)
				gitOK(t, f.root, "commit", "-q", "-m", "earlier release")
			}
			staged := addressRow(50) + toolRow(60, "Read")
			require.NoError(t, os.WriteFile(file, []byte(staged), 0o600))
			gitOK(t, f.root, "add", "-f", "--", rel)
			if !tc.workTree {
				require.NoError(t, os.Remove(file))
				if dir := filepath.Dir(file); !tc.inHead {
					require.NoError(t, os.Remove(dir))
				}
			}
			index := gitOK(t, f.root, "ls-files", "-s")
			head, _ := gitTry(f.root, "rev-parse", "--verify", "--quiet", "HEAD^{tree}") // exit 1 before the first commit
			archive := archiveListing(t, f.archiveDir)
			workTree, workErr := os.ReadFile(file)

			_, err := f.seal()

			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantCommand+"':(top,literal)"+rel+"'")
			assert.Equal(t, index, gitOK(t, f.root, "ls-files", "-s"), "the index is unchanged")
			headAfter, _ := gitTry(f.root, "rev-parse", "--verify", "--quiet", "HEAD^{tree}")
			assert.Equal(t, head, headAfter, "HEAD is unchanged")
			requireArchiveKept(t, archive, f.archiveDir)
			got, gotErr := os.ReadFile(file)
			assert.Equal(t, workErr == nil, gotErr == nil, "the work-tree file is neither created nor removed")
			assert.Equal(t, string(workTree), string(got), "the work-tree file keeps its bytes")
		})
	}
}

// TestSealBlocksWhenArchiveWorkTreeIndexAndHeadEachHoldDifferentBytes is the
// fixture of a path where the four places disagree: the archive derives one
// copy, HEAD holds another, the index a third (it holds an address), and the work
// tree a fourth. The commit is blocked and every place keeps its bytes.
func TestSealBlocksWhenArchiveWorkTreeIndexAndHeadEachHoldDifferentBytes(t *testing.T) {
	f := newBlockFixture(t)
	chunk := audit.SessionChunkFile(100, 300)
	archived := toolRow(100, "Read") + toolRow(200, "Read") + toolRow(300, "Read")
	require.NoError(t, audit.WriteLocalAtomic(f.p, filepath.Join(f.archiveDir, chunk), []byte(archived)))
	file, rel := f.publication(t, "2026-11-04", chunk)
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o700))
	inHead := toolRow(100, "Read") + toolRow(150, "Read") + toolRow(300, "Read")
	require.NoError(t, os.WriteFile(file, []byte(inHead), 0o600))
	gitOK(t, f.root, "add", "-f", "--", rel)
	gitOK(t, f.root, "commit", "-q", "-m", "earlier release")
	inIndex := toolRow(100, "Read") + addressRow(200) + toolRow(300, "Read")
	require.NoError(t, os.WriteFile(file, []byte(inIndex), 0o600))
	gitOK(t, f.root, "add", "-f", "--", rel)
	inWorkTree := toolRow(100, "Read") + toolRow(250, "Read") + toolRow(300, "Read")
	require.NoError(t, os.WriteFile(file, []byte(inWorkTree), 0o600))
	index := gitOK(t, f.root, "ls-files", "-s")
	headBlob := gitOK(t, f.root, "rev-parse", "HEAD:"+rel)
	archive := archiveListing(t, f.archiveDir)

	_, err := f.seal()

	require.Error(t, err, "the commit is blocked")
	assert.Contains(t, err.Error(), "git restore --staged -- ':(top,literal)"+rel+"'")
	assert.Equal(t, index, gitOK(t, f.root, "ls-files", "-s"), "the index keeps its entry")
	assert.Equal(t, headBlob, gitOK(t, f.root, "rev-parse", "HEAD:"+rel), "HEAD keeps its blob")
	requireArchiveKept(t, archive, f.archiveDir)
	got, err := os.ReadFile(file)
	require.NoError(t, err)
	assert.Equal(t, inWorkTree, string(got), "the work tree keeps its bytes")
	assert.Equal(t, inIndex, gitOK(t, f.root, "cat-file", "blob", ":0:"+rel), "the staged bytes are the user's")
}
