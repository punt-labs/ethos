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

// TestBlockedCommitAdviceWorksForACopyEditedAfterStaging: `git rm --cached`
// refuses a new path whose work-tree file differs from its staged content. The
// printed command must succeed there, so it is `git restore --staged`, run here
// through a real git, and the next commit then goes through.
func TestBlockedCommitAdviceWorksForACopyEditedAfterStaging(t *testing.T) {
	p, root := stateRepo(t)
	writeFile(t, filepath.Join(root, "base.txt"), "base\n")
	commitPlain(t, root, "base.txt") // `git restore --staged` needs a HEAD
	path := filepath.Join(p.CheckoutRecordRoot(), "missions", stateMission, audit.MissionChunkFile("S1", 1000, 1000))
	writeFile(t, path, missionRow(1000, "S1", "mail "+withheldAddr)+"\n")
	rel := filepath.ToSlash(relTo(t, root, path))
	gitIn(t, root, "add", "-f", "--", rel)
	writeFile(t, path, missionRow(1000, "S1", "edited after staging")+"\n")

	out := requireBlocked(t, root, "a.go", "git restore --staged -- ':(top,literal)"+rel+"'")

	var command string
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), "git restore --staged -- ") {
			command = strings.TrimSpace(l)
		}
	}
	require.NotEmpty(t, command, "the output prints the command: %s", out)
	assert.NotContains(t, out, "git rm --cached")
	run := exec.Command("sh", "-c", command)
	run.Dir = root
	got, err := run.CombinedOutput()
	require.NoError(t, err, "the printed command must work: %s", got)
	assert.Empty(t, strings.TrimSpace(gitIn(t, root, "ls-files", "-s", "--", rel)), "the copy is unstaged")

	bin, hookDir := t.TempDir(), t.TempDir()
	require.NoError(t, os.Symlink(ethosBinary, filepath.Join(bin, "ethos")))
	require.NoError(t, os.WriteFile(filepath.Join(hookDir, "pre-commit"), hooks.PreCommit, 0o700))
	commit := exec.Command("git", "-c", "core.hooksPath="+hookDir, "-c", "commit.gpgsign=false", "-c", "user.name=fixture", "commit", "-m", "after advice")
	commit.Dir = root
	commit.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"))
	cout, err := commit.CombinedOutput()
	require.NoError(t, err, "the next commit succeeds: %s", cout)
}
