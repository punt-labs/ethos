package hook

import (
	"context"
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

	_, err = SealRepoWithPolicy(p, now, SealOptions{StartDate: func(string) string { return "2026-11-04" }})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "resolve the merge conflict")
	assert.Contains(t, err.Error(), rel)
	assert.Equal(t, before, gitOK(t, root, "ls-files", "-s", "--", rel), "the conflict stages are intact")
}

// TestStandaloneSealDoesNotTrustAnAlternateLockNamedIndex: only git's own
// pre-commit hook may work on an index.lock that git holds. A standalone seal
// whose GIT_INDEX_FILE merely ends in ".lock" takes that file's own lock like
// any other index, so a process holding it makes the seal defer.
func TestStandaloneSealDoesNotTrustAnAlternateLockNamedIndex(t *testing.T) {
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
// copy holding a row the guard would change is the seal's to replace only when
// nothing clean is lost. Here the committed copy also holds a clean row (150)
// that the archive-derived replacement lacks, so the seal leaves that copy as it
// is: it neither loses row 150 nor takes its name.
func TestSealDoesNotReplaceACommittedCopyThatHoldsACleanRowItLacks(t *testing.T) {
	root := t.TempDir()
	gitOK(t, root, "init", "-q", "-b", "main")
	p := hookPolicy(t, root, root, layout.RecordFull)
	s := audit.Stream{Namespace: audit.SessionNS, Session: "s"}
	now := time.Date(2026, 11, 4, 0, 0, 0, 0, time.UTC)
	dirty := `{"ts":"` + audit.FormatLineTS(200) + `","session":"s","tool":"Grep","tool_input":{"pattern":"mail alice@example.com"},"record":"full"}` + "\n"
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

// TestSealKeepsTheRowsOfAStagedOnlyChunkItDrops: a chunk staged by an earlier
// release whose work-tree file is gone and whose rows the local archive never
// held is dropped from the index because it holds an address. Its rows must
// reach the local archive first, so nothing is lost; the address is not staged.
func TestSealKeepsTheRowsOfAStagedOnlyChunkItDrops(t *testing.T) {
	root := t.TempDir()
	gitOK(t, root, "init", "-q", "-b", "main")
	p := hookPolicy(t, root, root, layout.RecordFull)
	s := audit.Stream{Namespace: audit.SessionNS, Session: "s"}
	now := time.Date(2026, 11, 4, 0, 0, 0, 0, time.UTC)
	archiveDir, err := audit.ArchiveDir(p, s, "2026-11-04")
	require.NoError(t, err)
	require.NoError(t, audit.WriteLocalAtomic(p, filepath.Join(archiveDir, audit.SessionChunkFile(100, 100)), []byte(toolRow(100, "Read"))))
	require.NoError(t, audit.ReplaceLocalFile(p, s.LivePath(p), []byte(toolRow(200, "Read"))))

	dirty := `{"ts":"` + audit.FormatLineTS(50) + `","session":"s","tool":"Grep","tool_input":{"pattern":"mail alice@example.com"},"record":"full"}` + "\n"
	staged := dirty + toolRow(60, "Read")
	file := filepath.Join(p.CheckoutRecordRoot(), "sessions", "2026-11-04-s", audit.SessionChunkFile(50, 60))
	rel, err := filepath.Rel(root, file)
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o700))
	require.NoError(t, os.WriteFile(file, []byte(staged), 0o600))
	gitOK(t, root, "add", "-f", "--", filepath.ToSlash(rel))
	require.NoError(t, os.Remove(file)) // the work-tree copy is gone

	_, err = SealRepoWithPolicy(p, now, SealOptions{StartDate: func(string) string { return "2026-11-04" }})

	require.NoError(t, err)
	assert.NotContains(t, gitOK(t, root, "ls-files", "-s"), filepath.ToSlash(rel), "the copy is out of the index")
	chunks, err := audit.ReadStreamForPublication(context.Background(), p, s, archiveDir)
	require.NoError(t, err)
	archived := map[int64]string{}
	for _, c := range chunks {
		for _, l := range c {
			archived[l.TS] = string(l.Raw)
		}
	}
	assert.Contains(t, archived, int64(50), "the row with the address is kept in the local archive")
	assert.Contains(t, archived[50], "alice@example.com")
	assert.Contains(t, archived, int64(60), "the clean row is kept too")
}
