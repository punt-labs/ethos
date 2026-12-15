//go:build linux || darwin

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/audit"
	hooks "github.com/punt-labs/ethos/v4/plugin/hooks"
)

// hookCommit commits an empty change through the real pre-commit hook and the
// built binary and returns the combined output and the commit's error.
func hookCommit(t *testing.T, root string) (string, error) {
	t.Helper()
	bin, hookDir := t.TempDir(), t.TempDir()
	require.NoError(t, os.Symlink(ethosBinary, filepath.Join(bin, "ethos")))
	require.NoError(t, os.WriteFile(filepath.Join(hookDir, "pre-commit"), hooks.PreCommit, 0o700))
	cmd := exec.Command("git", "-c", "core.hooksPath="+hookDir, "-c", "commit.gpgsign=false", "-c", "user.name=fixture", "commit", "--allow-empty", "-m", "after advice")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"))
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// adviceCommand returns the commands the blocked-commit output prints, one per
// line, as a script to paste.
func adviceCommand(t *testing.T, out string) string {
	t.Helper()
	var script []string
	for _, l := range strings.Split(out, "\n") {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, "mkdir -p ") || strings.HasPrefix(l, "git ") || strings.HasPrefix(l, "test ") {
			script = append(script, l)
		}
	}
	require.NotEmpty(t, script, "the output prints no commands: %s", out)
	return strings.Join(script, "\n")
}

// requireAdviceThenCommit follows the printed advice verbatim, then commits
// again: the copy leaves the index, the commit succeeds, and no address reaches
// HEAD.
func requireAdviceThenCommit(t *testing.T, root, rel string) {
	t.Helper()
	out := requireBlocked(t, root, "a.go", "git restore --staged -- ':(top,literal)"+rel+"'")
	run := exec.Command("sh", "-c", adviceCommand(t, out))
	run.Dir = root
	got, err := run.CombinedOutput()
	require.NoError(t, err, "the printed command must work: %s", got)
	require.Empty(t, strings.TrimSpace(gitIn(t, root, "ls-files", "-s", "--", rel)), "the copy is unstaged")

	cout, err := hookCommit(t, root)
	require.NoError(t, err, "the commit after the advice succeeds: %s", cout)
	cout, err = hookCommit(t, root)
	require.NoError(t, err, "and so does every later one: %s", cout)
	requireNoAddressInGit(t, root)
}

// TestCommitSucceedsAfterUnstagingAnUntrackedSessionCopy: an audit copy the guard
// flags is staged, the commit is blocked, and the advice unstages it. The file
// then stays in the work tree, untracked. Untracked is not published, so it must
// not stop the next commit.
func TestCommitSucceedsAfterUnstagingAnUntrackedSessionCopy(t *testing.T) {
	p, root := stateRepo(t)
	writeFile(t, filepath.Join(root, "base.txt"), "base\n")
	commitPlain(t, root, "base.txt")
	path := filepath.Join(p.CheckoutRecordRoot(), "sessions", "2026-12-14-sessy", audit.SessionChunkFile(1000, 1000))
	row := `{"ts":"` + audit.FormatLineTS(1000) + `","session":"sessy","tool":"Grep","tool_input":{"pattern":"mail ` + withheldAddr + `"},"record":"full"}`
	writeFile(t, path, row+"\n")
	rel := filepath.ToSlash(relTo(t, root, path))
	gitIn(t, root, "add", "-f", "--", rel)

	requireAdviceThenCommit(t, root, rel)
}

// TestCommitSucceedsAfterUnstagingACopyAnEarlierReleasePublished: the realistic
// origin. An earlier release published the copy and sealed the same row into the
// local archive; a stricter guard now flags it. The advice unstages the copy,
// and the next commit must go through with the archive and the work-tree copy
// both holding the row.
func TestCommitSucceedsAfterUnstagingACopyAnEarlierReleasePublished(t *testing.T) {
	p, root := stateRepo(t)
	writeFile(t, filepath.Join(root, "base.txt"), "base\n")
	commitPlain(t, root, "base.txt")
	row := `{"ts":"` + audit.FormatLineTS(1000) + `","session":"sessy","tool":"Grep","tool_input":{"pattern":"mail ` + withheldAddr + `"},"record":"full"}`
	s := audit.Stream{Namespace: audit.SessionNS, Session: "sessy"}
	dir, err := audit.ArchiveDir(p, s, "2026-12-14")
	require.NoError(t, err)
	require.NoError(t, audit.WriteLocalAtomic(p, filepath.Join(dir, audit.SessionChunkFile(1000, 1000)), []byte(row+"\n")))
	path := filepath.Join(p.CheckoutRecordRoot(), "sessions", "2026-12-14-sessy", audit.SessionChunkFile(1000, 1000))
	writeFile(t, path, row+"\n")
	rel := filepath.ToSlash(relTo(t, root, path))
	gitIn(t, root, "add", "-f", "--", rel)

	requireAdviceThenCommit(t, root, rel)
	assert.FileExists(t, path, "the advice leaves the file in the work tree")
}
