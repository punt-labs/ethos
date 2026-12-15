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

// TestIncludeCommitAdviceUnstagesAnEntryTheRealIndexHolds: `git commit -i
// a.go` builds its index (index.lock) from the real index plus the named paths.
// A dirty chunk added earlier and not named on the command line is refused, and
// it comes from the real index, so moving the work-tree file and restoring HEAD's
// copy cannot clear it: the advice must unstage it. Followed verbatim, the same
// commit then goes through, no address reaches HEAD, and the work-tree bytes stay.
func TestIncludeCommitAdviceUnstagesAnEntryTheRealIndexHolds(t *testing.T) {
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
	writeFile(t, chunk, dirty)
	gitIn(t, root, "add", "--", rel)
	writeFile(t, chunk, clean) // the work tree no longer holds what is staged
	writeFile(t, filepath.Join(root, "a.go"), "package fixture // edited\n")
	args := []string{"-i", "-m", "edit", "--", "a.go"}

	out, failed := commitForm(t, root, args...)
	require.True(t, failed, "the commit is blocked: %s", out)

	run := exec.Command("sh", "-c", adviceCommand(t, out))
	run.Dir = root
	got, err := run.CombinedOutput()
	require.NoError(t, err, "the advice must work verbatim: %s\n%s", out, got)
	out, failed = commitForm(t, root, args...)

	assert.False(t, failed, "the same commit goes through: %s", out)
	requireNoAddressInGit(t, root)
	saved, err := filepath.Glob(filepath.Join(p.LocalRoot(), "staged-copies", "*"))
	require.NoError(t, err)
	require.Len(t, saved, 1, "the staged bytes are kept")
	kept, err := os.ReadFile(saved[0])
	require.NoError(t, err)
	assert.Equal(t, dirty, string(kept))
}

// TestCommitAllAdviceKeepsTheEarlierStagedCopy: a chunk is staged (version 1),
// then edited in the work tree (version 2), and `git commit -a` is refused for
// version 2, which git took from the work tree. The advice moves that file and
// restores HEAD's, and the next commit -a overwrites the real index entry, so
// version 1 must be saved by the advice too.
func TestCommitAllAdviceKeepsTheEarlierStagedCopy(t *testing.T) {
	p, root := stateRepo(t)
	missions := filepath.Join(p.CheckoutRecordRoot(), "missions", stateMission)
	archive := filepath.Join(audit.ArchiveRoot(p), "missions", stateMission)
	clean := missionRow(1000, "S1", "clean") + "\n"
	v1 := missionRow(1000, "S1", "mail "+withheldAddr) + "\n"
	v2 := missionRow(1000, "S1", "mail again "+withheldAddr) + "\n"
	chunk := filepath.Join(missions, audit.MissionChunkFile("S1", 1000, 1000))
	require.NoError(t, audit.WriteLocalAtomic(p, filepath.Join(archive, audit.MissionChunkFile("S1", 1000, 1500)), []byte(clean+missionRow(1500, "S1", "more")+"\n")))
	writeFile(t, chunk, clean)
	writeFile(t, filepath.Join(root, "a.go"), "package fixture\n")
	rel := filepath.ToSlash(relTo(t, root, chunk))
	commitPlain(t, root, rel, "a.go")
	writeFile(t, chunk, v1)
	gitIn(t, root, "add", "--", rel)
	writeFile(t, chunk, v2)
	writeFile(t, filepath.Join(root, "a.go"), "package fixture // edited\n")
	args := []string{"-a", "-m", "edit"}

	out, failed := commitForm(t, root, args...)
	require.True(t, failed, "the commit is blocked: %s", out)
	run := exec.Command("sh", "-c", adviceCommand(t, out))
	run.Dir = root
	got, err := run.CombinedOutput()
	require.NoError(t, err, "the advice must work verbatim: %s\n%s", out, got)
	out, failed = commitForm(t, root, args...)

	assert.False(t, failed, "the same commit goes through: %s", out)
	requireNoAddressInGit(t, root)
	var kept []string
	saved, err := filepath.Glob(filepath.Join(p.LocalRoot(), "staged-copies", "*"))
	require.NoError(t, err)
	for _, f := range saved {
		b, err := os.ReadFile(f)
		require.NoError(t, err)
		kept = append(kept, string(b))
	}
	assert.ElementsMatch(t, []string{v1, v2}, kept, "both versions are kept")
}

// TestAdviceSaysWhenACheckSkipsAPath: each advice line is guarded by a test that
// the file or index entry still holds what was scanned. When it does not, the line
// must say it skipped the path, not stop without a word.
func TestAdviceSaysWhenACheckSkipsAPath(t *testing.T) {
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
	writeFile(t, chunk, dirty)
	writeFile(t, filepath.Join(root, "a.go"), "package fixture // edited\n")

	out, failed := commitForm(t, root, "-a", "-m", "edit")
	require.True(t, failed, "the commit is blocked: %s", out)
	changed := dirty + missionRow(2000, "S1", "added after the check") + "\n"
	writeFile(t, chunk, changed)
	run := exec.Command("sh", "-c", adviceCommand(t, out))
	run.Dir = root
	got, err := run.CombinedOutput()
	require.Error(t, err, "a skipped path still fails the script")

	assert.Contains(t, string(got), "skipped "+rel, "the user is told the path was skipped")
	body, err := os.ReadFile(chunk)
	require.NoError(t, err)
	assert.Equal(t, changed, string(body), "a file that changed is not moved")
}
