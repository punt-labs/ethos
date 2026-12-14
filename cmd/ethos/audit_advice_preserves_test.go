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
)

// TestBlockedCommitAdviceKeepsStagedBytesNoWorkTreeFileHolds: when the work-tree
// file was edited or deleted after staging, the staged blob is the only copy of
// those bytes. Running the printed commands verbatim must leave them in a local
// file, not only drop the index entry.
func TestBlockedCommitAdviceKeepsStagedBytesNoWorkTreeFileHolds(t *testing.T) {
	for _, tc := range []string{"edited", "deleted"} {
		t.Run(tc, func(t *testing.T) {
			p, root := stateRepo(t)
			writeFile(t, filepath.Join(root, "base.txt"), "base\n")
			commitPlain(t, root, "base.txt")
			path := filepath.Join(p.CheckoutRecordRoot(), "missions", stateMission, audit.MissionChunkFile("S1", 1000, 1000))
			writeFile(t, path, missionRow(1000, "S1", "mail "+withheldAddr)+"\n")
			rel := filepath.ToSlash(relTo(t, root, path))
			gitIn(t, root, "add", "-f", "--", rel)
			if tc == "edited" {
				writeFile(t, path, missionRow(1000, "S1", "edited after staging")+"\n")
			} else {
				require.NoError(t, os.Remove(path))
			}

			out := requireBlocked(t, root, "a.go", "git restore --staged -- ':(literal)"+rel+"'")

			for _, l := range strings.Split(out, "\n") {
				l = strings.TrimSpace(l)
				if strings.HasPrefix(l, "mkdir -p ") || strings.HasPrefix(l, "git ") {
					run := exec.Command("sh", "-c", l)
					run.Dir = root
					got, err := run.CombinedOutput()
					require.NoError(t, err, "%q must work verbatim: %s", l, got)
				}
			}
			assert.NotContains(t, out, "the files stay in your work tree", "false here: the work-tree file is missing or differs")
			assert.Contains(t, out, "first commands keep the staged bytes", "the header says what the commands do")
			assert.Empty(t, strings.TrimSpace(gitIn(t, root, "ls-files", "-s", "--", rel)), "the copy is unstaged")
			saved, err := filepath.Glob(filepath.Join(p.LocalRoot(), "staged-copies", "*"))
			require.NoError(t, err)
			require.Len(t, saved, 1, "the staged bytes are kept: %s", out)
			body, err := os.ReadFile(saved[0])
			require.NoError(t, err)
			assert.Contains(t, string(body), withheldAddr)
		})
	}
}

// TestBlockedCommitAdviceDoesNotSaveWhatTheWorkTreeHolds: the usual case, where
// the work-tree file is the staged copy, prints only the restore command.
func TestBlockedCommitAdviceDoesNotSaveWhatTheWorkTreeHolds(t *testing.T) {
	p, root := stateRepo(t)
	writeFile(t, filepath.Join(root, "base.txt"), "base\n")
	commitPlain(t, root, "base.txt")
	path := filepath.Join(p.CheckoutRecordRoot(), "missions", stateMission, audit.MissionChunkFile("S1", 1000, 1000))
	writeFile(t, path, missionRow(1000, "S1", "mail "+withheldAddr)+"\n")
	rel := filepath.ToSlash(relTo(t, root, path))
	gitIn(t, root, "add", "-f", "--", rel)

	out := requireBlocked(t, root, "a.go", "git restore --staged -- ':(literal)"+rel+"'")

	assert.NotContains(t, out, "cat-file")
	assert.Contains(t, out, "the files stay in your work tree")
	assert.NotContains(t, out, "first commands keep")
}
