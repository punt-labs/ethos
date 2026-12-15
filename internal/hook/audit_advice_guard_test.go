package hook

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/audit"
	"github.com/punt-labs/ethos/v4/internal/gitenv"
)

// adviceLines are the command lines a refusal prints: the indented ones.
func adviceLines(err error) []string {
	var lines []string
	for _, l := range strings.Split(err.Error(), "\n") {
		if strings.HasPrefix(l, "  ") {
			lines = append(lines, strings.TrimPrefix(l, "  "))
		}
	}
	return lines
}

// unstageCommands are the advice lines that do more than make a directory.
func unstageCommands(err error) []string {
	var cmds []string
	for _, l := range adviceLines(err) {
		if !strings.HasPrefix(l, "mkdir -p ") {
			cmds = append(cmds, l)
		}
	}
	return cmds
}

// runAdvice pastes each advice line into a shell at root, one after another,
// and returns the first failure.
func runAdvice(t *testing.T, root string, lines []string) error {
	t.Helper()
	for _, l := range lines {
		sh := exec.Command("sh", "-c", l)
		sh.Dir = root
		if out, err := sh.CombinedOutput(); err != nil {
			t.Logf("advice line failed: %s\n%s", l, out)
			return err
		}
	}
	return nil
}

// TestStagedAdviceKeepsANewerVersionStaged: the advice names the blob it
// scanned. If another version of the path is staged between the diagnostic and
// the paste, the unstage must not drop it: its bytes were never saved.
func TestStagedAdviceKeepsANewerVersionStaged(t *testing.T) {
	f := newBlockFixture(t)
	rel := f.stageIndexOnly(t, "elsewhere", addressRow(10))
	err := refuseDirtyStaged(context.Background(), f.p, gitenv.ActualIndexEnv)
	require.Error(t, err)
	f.stageIndexOnly(t, "elsewhere", toolRow(10, "Read")) // the newer version
	newer := gitOK(t, f.root, "ls-files", "-s", "--", ":(top,literal)"+rel)

	adviceErr := runAdvice(t, f.root, adviceLines(err))

	assert.Error(t, adviceErr, "the guard stops the chain on a blob it did not scan")
	assert.Equal(t, newer, gitOK(t, f.root, "ls-files", "-s", "--", ":(top,literal)"+rel), "the newer entry stays staged")
}

// TestMalformedNameAdviceLeavesNothingForDiscoveryToReject: a staged path named
// like a chunk but not one blocks the commit for its name. Unstaging it is not
// enough while the work-tree file stays in the chunk namespace: discovery
// rejects the name on the next commit. The advice moves the file out as well,
// and following it verbatim lets the next commit through.
func TestMalformedNameAdviceLeavesNothingForDiscoveryToReject(t *testing.T) {
	for _, tc := range []struct{ name, rel string }{
		{"session", "sessions/2026-11-02-s/audit-garbage.jsonl"},
		{"mission", "missions/m-2026-11-02-001/log-garbage.jsonl"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newBlockFixture(t)
			file := filepath.Join(f.p.CheckoutRecordRoot(), filepath.FromSlash(tc.rel))
			require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o700))
			require.NoError(t, os.WriteFile(file, []byte(toolRow(10, "Read")), 0o600))
			rel, err := filepath.Rel(f.root, file)
			require.NoError(t, err)
			rel = filepath.ToSlash(rel)
			gitOK(t, f.root, "add", "-f", "--", rel)
			_, discovery := SealRepoWithPolicy(f.p, f.now, SealOptions{StartDate: func(string) string { return "2026-11-04" }})
			require.Error(t, discovery, "premise: the name in the work tree is rejected")
			refusal := refuseDirtyStaged(context.Background(), f.p, gitenv.ActualIndexEnv)
			require.Error(t, refusal)
			require.Contains(t, refusal.Error(), "named like an audit chunk")

			require.NoError(t, runAdvice(t, f.root, adviceLines(refusal)))

			assert.Empty(t, gitOK(t, f.root, "ls-files", "-s", "--", ":(top,literal)"+rel), "unstaged")
			_, statErr := os.Stat(file)
			assert.True(t, errors.Is(statErr, os.ErrNotExist), "the file left the chunk namespace")
			moved, err := filepath.Glob(filepath.Join(f.p.LocalRoot(), "staged-copies", "*"))
			require.NoError(t, err)
			require.Len(t, moved, 1, "the bytes are kept")
			kept, err := os.ReadFile(moved[0])
			require.NoError(t, err)
			assert.Equal(t, toolRow(10, "Read"), string(kept))
			_, err = f.seal()
			require.NoError(t, err, "the next commit goes through")
		})
	}
}

// TestStagedAdviceStillUnstagesTheScannedBlob: with nothing staged in between,
// the guarded advice unstages the path.
func TestStagedAdviceStillUnstagesTheScannedBlob(t *testing.T) {
	f := newBlockFixture(t)
	rel := f.stageIndexOnly(t, "elsewhere", addressRow(10))
	err := refuseDirtyStaged(context.Background(), f.p, gitenv.ActualIndexEnv)
	require.Error(t, err)

	require.NoError(t, runAdvice(t, f.root, adviceLines(err)))

	assert.Empty(t, gitOK(t, f.root, "ls-files", "-s", "--", ":(top,literal)"+rel))
}

// TestAdviceNamesAWorkTreeFileItCouldNotHash: when git cannot hash the work-tree
// copy of a refused path, the advice cannot know that unstaging keeps every byte.
// It saves the staged blob first and says, for that path, why.
func TestAdviceNamesAWorkTreeFileItCouldNotHash(t *testing.T) {
	f := newBlockFixture(t)
	file := filepath.Join(f.p.CheckoutRecordRoot(), "sessions", "2026-11-02-s", audit.SessionChunkFile(10, 10))
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o700))
	require.NoError(t, os.WriteFile(file, []byte(addressRow(10)), 0o600))
	rel, err := filepath.Rel(f.root, file)
	require.NoError(t, err)
	rel = filepath.ToSlash(rel)
	gitOK(t, f.root, "add", "-f", "--", rel)
	orig := gitRun
	gitRun = func(s gitenv.Spec) ([]byte, error) {
		if slices.Contains(s.Args, "hash-object") {
			return nil, errors.New("hash-object exploded")
		}
		return orig(s)
	}
	defer func() { gitRun = orig }()

	err = refuseDirtyStaged(context.Background(), f.p, gitenv.ActualIndexEnv)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "could not read the work-tree file "+rel+" (hash-object exploded)")
	assert.Contains(t, err.Error(), "git cat-file blob", "the staged blob is saved before the unstage")
}

// TestStagedCopyContradictingHeadIsRefusedWhenTheArchiveLacksTheRow: a fresh
// clone has HEAD's chunks but no local archive of them. A staged copy that holds
// a row at a timestamp HEAD already has, with another payload, is a conflict every
// reader rejects, so the scan reads HEAD's rows (never the work tree's) as well.
func TestStagedCopyContradictingHeadIsRefusedWhenTheArchiveLacksTheRow(t *testing.T) {
	f := newBlockFixture(t)
	dir := filepath.Join(f.p.CheckoutRecordRoot(), "sessions", "2026-11-03-s")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	committed := filepath.Join(dir, audit.SessionChunkFile(50, 50))
	require.NoError(t, os.WriteFile(committed, []byte(toolRow(50, "Read")), 0o600))
	gitOK(t, f.root, "add", "-f", "--", committed)
	gitOK(t, f.root, "commit", "-q", "-m", "history")
	staged := filepath.Join(dir, audit.SessionChunkFile(50, 51))
	require.NoError(t, os.WriteFile(staged, []byte(toolRow(50, "Grep")+toolRow(51, "Read")), 0o600))
	gitOK(t, f.root, "add", "-f", "--", staged)
	// The work tree no longer holds the committed chunk: it is not evidence.
	require.NoError(t, os.Remove(committed))

	err := refuseDirtyStaged(context.Background(), f.p, gitenv.ActualIndexEnv)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "disagree with the archive about a row")
}

// TestStagedAdviceGuardHoldsWithAndWithoutACommit: the unstage line is
// `git restore --staged` once HEAD exists and `git rm --cached -f` before the
// first commit, and both are guarded by the blob that was scanned. A newer
// version staged since the diagnostic must survive either line.
func TestStagedAdviceGuardHoldsWithAndWithoutACommit(t *testing.T) {
	for _, born := range []bool{false, true} {
		t.Run(fmt.Sprintf("HEAD exists %v", born), func(t *testing.T) {
			f := newBlockFixture(t)
			if born {
				gitOK(t, f.root, "commit", "-q", "--allow-empty", "-m", "first")
			}
			_, headErr := gitTry(f.root, "rev-parse", "--verify", "-q", "HEAD")
			require.Equal(t, born, headErr == nil, "premise: the repository has a commit only when asked")
			rel := f.stageIndexOnly(t, "elsewhere", addressRow(10))
			refusal := refuseDirtyStaged(context.Background(), f.p, gitenv.ActualIndexEnv)
			require.Error(t, refusal)
			unstage := "git rm --cached -f"
			if born {
				unstage = "git restore --staged"
			}
			require.Contains(t, refusal.Error(), unstage)
			f.stageIndexOnly(t, "elsewhere", toolRow(10, "Read")) // the newer version
			newer := gitOK(t, f.root, "ls-files", "-s", "--", ":(top,literal)"+rel)

			adviceErr := runAdvice(t, f.root, adviceLines(refusal))

			assert.Error(t, adviceErr, "the guard stops the chain on a blob it did not scan")
			assert.Equal(t, newer, gitOK(t, f.root, "ls-files", "-s", "--", ":(top,literal)"+rel), "the newer entry stays staged")
		})
	}
}

// TestAdviceMovesNothingWhenTheIndexChangedAfterTheCheck: every advice line
// checks the index entry it was written for before it touches anything. If
// another version is staged between the diagnostic and the paste, the work-tree
// file must stay where it is, not be moved out with the unstage skipped.
func TestAdviceMovesNothingWhenTheIndexChangedAfterTheCheck(t *testing.T) {
	for _, form := range []string{"tracked chunk, ordinary index", "temporary index"} {
		t.Run(form, func(t *testing.T) {
			f := newBlockFixture(t)
			file := filepath.Join(f.p.CheckoutRecordRoot(), "sessions", "2026-11-02-s", audit.SessionChunkFile(10, 10))
			require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o700))
			require.NoError(t, os.WriteFile(file, []byte(toolRow(10, "Read")), 0o600))
			rel, err := filepath.Rel(f.root, file)
			require.NoError(t, err)
			rel = filepath.ToSlash(rel)
			gitOK(t, f.root, "add", "-f", "--", rel)
			gitOK(t, f.root, "commit", "-q", "-m", "history")
			dirty := addressRow(10)
			require.NoError(t, os.WriteFile(file, []byte(dirty), 0o600))
			if form == "temporary index" {
				// a path-list commit: git stages the work-tree edit into a next-index file, which it
				// discards. The real index still holds HEAD's blob.
				lock := filepath.Join(f.root, ".git", "next-index-1.lock")
				cmd := exec.Command("git", "add", "--", rel)
				cmd.Dir = f.root
				cmd.Env = append(os.Environ(), "GIT_INDEX_FILE="+lock)
				require.NoError(t, exec.Command("cp", filepath.Join(f.root, ".git", "index"), lock).Run())
				out, addErr := cmd.CombinedOutput()
				require.NoError(t, addErr, "%s", out)
				t.Setenv("GIT_INDEX_FILE", lock)
			} else {
				gitOK(t, f.root, "add", "--", rel)
			}
			refusal := refuseDirtyStaged(context.Background(), f.p, gitenv.ActualIndexEnv)
			require.Error(t, refusal)
			// Another version of the path reaches the real index before the paste,
			// without touching the work-tree file.
			blob := strings.TrimSpace(gitStdin(t, f.root, toolRow(10, "Write"), "hash-object", "-w", "--stdin"))
			real := exec.Command("git", "update-index", "--add", "--cacheinfo", "100644,"+blob+","+rel)
			real.Dir = f.root
			real.Env = gitenv.Parsed()
			out, updErr := real.CombinedOutput()
			require.NoError(t, updErr, "%s", out)

			adviceErr := runAdviceWithEnv(t, f.root, adviceLines(refusal), gitenv.Parsed()) // a user pastes into a shell with no GIT_INDEX_FILE

			assert.Error(t, adviceErr, "the check stops the chain")
			body, err := os.ReadFile(file)
			require.NoError(t, err, "the work-tree file was not moved")
			assert.Equal(t, dirty, string(body))
			moved, globErr := filepath.Glob(filepath.Join(f.p.LocalRoot(), "staged-copies", "*.worktree.jsonl"))
			require.NoError(t, globErr)
			assert.Empty(t, moved, "nothing was moved into staged-copies")
		})
	}
}

// gitStdin runs git with input on stdin and returns its output.
func gitStdin(t *testing.T, root, input string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = root
	cmd.Env = gitenv.Parsed()
	cmd.Stdin = strings.NewReader(input)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)
	return string(out)
}

// runAdviceWithEnv is runAdvice with the shell's environment given.
func runAdviceWithEnv(t *testing.T, root string, lines, env []string) error {
	t.Helper()
	for _, l := range lines {
		sh := exec.Command("sh", "-c", l)
		sh.Dir = root
		sh.Env = env
		if out, err := sh.CombinedOutput(); err != nil {
			t.Logf("advice line failed: %s\n%s", l, out)
			return err
		}
	}
	return nil
}

// commitHistorical commits a chunk of session at date into HEAD and removes it
// and its directory from the work tree, as a clone of a repository whose old
// sessions were never archived here would not have it either. It returns the
// checkout-relative directory.
func commitHistorical(t *testing.T, f blockFixture, date, session string, first, last int64, body string) string {
	t.Helper()
	dir := filepath.Join(f.p.CheckoutRecordRoot(), "sessions", date+"-"+session)
	require.NoError(t, os.MkdirAll(dir, 0o700))
	file := filepath.Join(dir, audit.SessionChunkFile(first, last))
	require.NoError(t, os.WriteFile(file, []byte(body), 0o600))
	gitOK(t, f.root, "add", "-f", "--", file)
	gitOK(t, f.root, "commit", "-q", "-m", "history")
	require.NoError(t, os.Remove(file))
	require.NoError(t, os.Remove(dir))
	rel, err := filepath.Rel(f.root, dir)
	require.NoError(t, err)
	return filepath.ToSlash(rel)
}

// stageAtIndexOnly stages body at rel in the index only.
func stageAtIndexOnly(t *testing.T, f blockFixture, rel, body string) {
	t.Helper()
	blob := strings.TrimSpace(gitStdin(t, f.root, body, "hash-object", "-w", "--stdin"))
	cmd := exec.Command("git", "update-index", "--add", "--cacheinfo", "100644,"+blob+","+rel)
	cmd.Dir = f.root
	cmd.Env = gitenv.Parsed()
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)
}

// TestStagedCopyIsJudgedAgainstHeadForAStreamNoDiscoveryFinds: the owner of a
// staged chunk comes from its own path. A historical session with no work-tree
// directory and no local archive is found by no listing, and its staged copy
// must still be checked against the rows HEAD holds for it.
func TestStagedCopyIsJudgedAgainstHeadForAStreamNoDiscoveryFinds(t *testing.T) {
	f := newBlockFixture(t)
	dir := commitHistorical(t, f, "2026-10-01", "old", 50, 50, toolRow(50, "Read"))
	stageAtIndexOnly(t, f, dir+"/"+audit.SessionChunkFile(50, 51), toolRow(50, "Grep")+toolRow(51, "Read"))

	err := refuseDirtyStaged(context.Background(), f.p, gitenv.ActualIndexEnv)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "disagree with the archive about a row")
}

// TestStagedRowMatchingTheLocalArchiveStillConflictsWithHead: HEAD's rows and the
// local archive's are separate evidence. A staged row equal to the archive's but
// different from HEAD's, whose chunk is still in the index, is a conflict with
// HEAD; one source must not cancel the other.
func TestStagedRowMatchingTheLocalArchiveStillConflictsWithHead(t *testing.T) {
	f := newBlockFixture(t)
	require.NoError(t, audit.WriteLocalAtomic(f.p, filepath.Join(f.archiveDir, audit.SessionChunkFile(50, 51)), []byte(toolRow(50, "Grep")+toolRow(51, "Read"))))
	dir := commitHistorical(t, f, "2026-11-04", "s", 50, 50, toolRow(50, "Read"))
	stageAtIndexOnly(t, f, dir+"/"+audit.SessionChunkFile(50, 51), toolRow(50, "Grep")+toolRow(51, "Read"))

	err := refuseDirtyStaged(context.Background(), f.p, gitenv.ActualIndexEnv)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "disagree with the archive about a row")
}
