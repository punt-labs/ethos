//go:build linux || darwin

package test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestSnapshotCleanupFailureIsReported checks that test-snapshot.sh does not
// report success when it cannot remove its snapshot: a locked worktree makes
// `git worktree remove --force` fail even though the tested command passed.
func TestSnapshotCleanupFailureIsReported(t *testing.T) {
	script, err := filepath.Abs("../scripts/test-snapshot.sh")
	require.NoError(t, err)
	repo := t.TempDir()
	scratch := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", out)
	}
	git("init", "--quiet")
	require.NoError(t, os.WriteFile(filepath.Join(repo, "file"), []byte("x\n"), 0o600))
	git("add", "file")
	git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgSign=false", "commit", "--quiet", "-m", "init")

	cmd := exec.Command("bash", script, "commit", "HEAD", "git", "worktree", "lock", ".")
	cmd.Dir = repo
	cmd.Env = append(os.Environ(), "TMPDIR="+scratch)
	out, err := cmd.CombinedOutput()
	t.Cleanup(func() {
		// Unlock and remove the snapshot so TempDir cleanup succeeds. The
		// first porcelain entry is the main worktree.
		list, err := exec.Command("git", "-C", repo, "worktree", "list", "--porcelain").Output()
		if err != nil {
			t.Logf("listing worktrees: %v", err)
			return
		}
		main := true
		for line := range strings.SplitSeq(string(list), "\n") {
			path, ok := strings.CutPrefix(line, "worktree ")
			if !ok {
				continue
			}
			if main {
				main = false
				continue
			}
			for _, args := range [][]string{{"unlock", path}, {"remove", "--force", path}} {
				if out, err := exec.Command("git", append([]string{"-C", repo, "worktree"}, args...)...).CombinedOutput(); err != nil {
					t.Logf("git worktree %v: %v: %s", args, err, out)
				}
			}
		}
	})
	require.Error(t, err, "a run whose cleanup failed must not exit 0: %s", out)
	require.Contains(t, string(out), "test-snapshot: cleanup incomplete")
	// The reported leftover must still exist, so the operator can inspect it.
	entries, err := os.ReadDir(scratch)
	require.NoError(t, err)
	require.Len(t, entries, 1, "the snapshot directory that could not be removed must be kept")
	left := filepath.Join(scratch, entries[0].Name())
	require.Contains(t, string(out), left)
	require.DirExists(t, filepath.Join(left, "checkout"))
}
