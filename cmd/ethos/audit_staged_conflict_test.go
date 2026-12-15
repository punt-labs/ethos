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

// TestStagedCopyContradictingTheArchiveBlocksThenRecovers: a clean staged copy
// holds a row at an archived timestamp with a different payload. The commit is
// blocked, the printed advice is followed, the next commits succeed, and a seal
// run afterwards reads archive, work tree and history as one: it exits 0 and
// reports nothing.
func TestStagedCopyContradictingTheArchiveBlocksThenRecovers(t *testing.T) {
	p, root := stateRepo(t)
	writeFile(t, filepath.Join(root, "base.txt"), "base\n")
	commitPlain(t, root, "base.txt")
	stream := audit.Stream{Namespace: audit.MissionNS, Session: "S1", Mission: stateMission}
	dir, err := audit.ArchiveDir(p, stream, "2026-12-14")
	require.NoError(t, err)
	require.NoError(t, audit.WriteLocalAtomic(p, filepath.Join(dir, audit.MissionChunkFile("S1", 1000, 1000)), []byte(missionRow(1000, "S1", "original")+"\n")))

	copyPath := filepath.Join(p.CheckoutRecordRoot(), "missions", stateMission, audit.MissionChunkFile("S1", 1000, 1001))
	writeFile(t, copyPath, missionRow(1000, "S1", "another payload")+"\n"+missionRow(1001, "S1", "later")+"\n")
	rel := filepath.ToSlash(relTo(t, root, copyPath))
	gitIn(t, root, "add", "-f", "--", rel)
	require.NoError(t, os.Remove(copyPath)) // only the index holds it

	out := requireBlocked(t, root, "a.go", "git restore --staged -- ':(top,literal)"+rel+"'")
	assert.Contains(t, out, "disagree with the archive")
	run := exec.Command("sh", "-c", adviceCommand(t, out))
	run.Dir = root
	got, err := run.CombinedOutput()
	require.NoError(t, err, "the printed advice must work: %s", got)
	require.Empty(t, gitIn(t, root, "ls-files", "-s", "--", rel), "the copy is unstaged")

	cout, err := hookCommit(t, root)
	require.NoError(t, err, "the commit after the advice succeeds: %s", cout)
	cout, err = hookCommit(t, root)
	require.NoError(t, err, "and so does the next: %s", cout)

	seal := exec.Command(ethosBinary, "audit", "seal")
	seal.Dir = root
	sout, err := seal.CombinedOutput()
	require.NoError(t, err, "a seal after the recovery reads the stream cleanly: %s", sout)
	assert.NotContains(t, string(sout), "conflict")
}
