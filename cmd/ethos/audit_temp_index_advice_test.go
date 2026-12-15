//go:build linux || darwin

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/audit"
)

// TestBlockedCommitWithATemporaryIndexHasAdviceThatWorks: for `git commit -a`
// the refused entry comes from git's temporary index, which git discards when
// the hook fails. Unstaging changes nothing, and a retry stages the same
// work-tree edit again. The advice for that commit moves the file out of the
// audit tree and restores the tracked version; followed verbatim, the same
// commit -a goes through.
func TestBlockedCommitWithATemporaryIndexHasAdviceThatWorks(t *testing.T) {
	for _, form := range []string{"-a", "paths"} {
		t.Run(form, func(t *testing.T) { temporaryIndexAdvice(t, form) })
	}
}

func temporaryIndexAdvice(t *testing.T, form string) {
	t.Helper()
	p, root := stateRepo(t)
	missions := filepath.Join(p.CheckoutRecordRoot(), "missions", stateMission)
	archive := filepath.Join(audit.ArchiveRoot(p), "missions", stateMission)
	clean := missionRow(1000, "S1", "clean") + "\n"
	dirty := missionRow(1000, "S1", "mail "+withheldAddr) + "\n"
	chunk := filepath.Join(missions, audit.MissionChunkFile("S1", 1000, 1000))
	require.NoError(t, audit.WriteLocalAtomic(p, filepath.Join(archive, audit.MissionChunkFile("S1", 1000, 1500)), []byte(clean+missionRow(1500, "S1", "more")+"\n")))
	writeFile(t, chunk, clean)
	writeFile(t, filepath.Join(root, "a.go"), "package fixture\n")
	rel := filepath.ToSlash(relTo(t, root, chunk))
	commitPlain(t, root, rel, "a.go")
	writeFile(t, filepath.Join(root, "a.go"), "package fixture // edited\n")
	writeFile(t, chunk, dirty)

	args := []string{"-a", "-m", "edit"}
	if form == "paths" {
		args = []string{"-m", "edit", "--", rel, "a.go"}
	}
	out, failed := commitForm(t, root, args...)
	require.True(t, failed, "the commit is blocked: %s", out)
	assert.Contains(t, out, "temporary index", "the advice says why unstaging is not it")

	run := exec.Command("sh", "-c", adviceCommand(t, out))
	run.Dir = root
	got, err := run.CombinedOutput()
	require.NoError(t, err, "the advice must work verbatim: %s\n%s", out, got)
	body, err := os.ReadFile(chunk)
	require.NoError(t, err)
	assert.Equal(t, clean, string(body), "the tracked version is back")

	out, failed = commitForm(t, root, args...)

	assert.False(t, failed, "the same commit goes through: %s", out)
	requireNoAddressInGit(t, root)
	saved, err := filepath.Glob(filepath.Join(p.LocalRoot(), "staged-copies", "*"))
	require.NoError(t, err)
	require.Len(t, saved, 1, "the work-tree bytes are kept")
	kept, err := os.ReadFile(saved[0])
	require.NoError(t, err)
	assert.Equal(t, dirty, string(kept))
}
