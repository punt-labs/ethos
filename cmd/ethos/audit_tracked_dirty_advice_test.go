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

// TestAdviceForADirtyTrackedChunkAlsoClearsTheWorkTree: HEAD tracks chunk C. A
// dirty C is staged and another dirty version sits in the work tree. Unstaging
// alone leaves the work-tree copy in the record tree, where the next seal finds
// it contradicting the archive and refuses again. The advice must keep both
// versions' bytes and restore the work tree from HEAD, so the same commit then
// goes through.
func TestAdviceForADirtyTrackedChunkAlsoClearsTheWorkTree(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"plain", []string{"-m", "edit"}},
		{"-i", []string{"-i", "-m", "edit", "--", "a.go"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, root := stateRepo(t)
			missions := filepath.Join(p.CheckoutRecordRoot(), "missions", stateMission)
			archive := filepath.Join(audit.ArchiveRoot(p), "missions", stateMission)
			clean := missionRow(1000, "S1", "clean") + "\n"
			staged := missionRow(1000, "S1", "mail "+withheldAddr) + "\n"
			work := missionRow(1000, "S1", "mail again "+withheldAddr) + "\n"
			chunk := filepath.Join(missions, audit.MissionChunkFile("S1", 1000, 1000))
			require.NoError(t, audit.WriteLocalAtomic(p, filepath.Join(archive, audit.MissionChunkFile("S1", 1000, 1500)), []byte(clean+missionRow(1500, "S1", "more")+"\n")))
			writeFile(t, chunk, clean)
			writeFile(t, filepath.Join(root, "a.go"), "package fixture\n")
			rel := filepath.ToSlash(relTo(t, root, chunk))
			commitPlain(t, root, rel, "a.go")
			writeFile(t, chunk, staged)
			gitIn(t, root, "add", "--", rel)
			writeFile(t, chunk, work)
			writeFile(t, filepath.Join(root, "a.go"), "package fixture // edited\n")
			if tc.name == "plain" {
				gitIn(t, root, "add", "--", "a.go")
			}

			out, failed := commitForm(t, root, tc.args...)
			require.True(t, failed, "the commit is blocked: %s", out)
			assert.NotContains(t, out, "the files stay in your work tree", "the work-tree copy does not stay")
			run := exec.Command("sh", "-c", adviceCommand(t, out))
			run.Dir = root
			got, err := run.CombinedOutput()
			require.NoError(t, err, "the advice must work verbatim: %s\n%s", out, got)
			out, failed = commitForm(t, root, tc.args...)

			assert.False(t, failed, "the same commit goes through: %s", out)
			requireNoAddressInGit(t, root)
			saved, err := filepath.Glob(filepath.Join(p.LocalRoot(), "staged-copies", "*"))
			require.NoError(t, err)
			var kept []string
			for _, f := range saved {
				b, err := os.ReadFile(f)
				require.NoError(t, err)
				kept = append(kept, string(b))
			}
			assert.ElementsMatch(t, []string{staged, work}, kept, "both versions' bytes are kept")
			body, err := os.ReadFile(chunk)
			require.NoError(t, err)
			assert.Equal(t, clean, string(body), "the work tree holds HEAD's version again")
		})
	}
}

// TestMalformedStagedChunkInTheWorkTreeGetsTheNameAdvice: stream discovery
// rejects a malformed chunk name wherever the file sits, so with the file still
// in the work tree the commit used to fail with the discovery error and never
// reach the advice that moves it out. The staged-name check runs first.
func TestMalformedStagedChunkInTheWorkTreeGetsTheNameAdvice(t *testing.T) {
	p, root := stateRepo(t)
	bad := filepath.Join(p.CheckoutRecordRoot(), "missions", stateMission, "log-garbage.jsonl")
	writeFile(t, bad, missionRow(1000, "S1", "clean")+"\n")
	rel := filepath.ToSlash(relTo(t, root, bad))
	gitIn(t, root, "add", "-f", "--", rel)
	writeFile(t, filepath.Join(root, "a.go"), "package fixture\n")
	gitIn(t, root, "add", "--", "a.go")

	out, failed := commitForm(t, root, "-m", "x")

	require.True(t, failed, "the commit is blocked: %s", out)
	assert.Contains(t, out, "named like an audit chunk", "the name advice is printed: %s", out)
	assert.Contains(t, out, "git rm --cached -f -- ':(top,literal)"+rel, "with the command that unstages it (there is no commit yet)")
}

// TestPathListAdviceTellsToDropANewChunkFromThePathList: a refused chunk that is
// new (HEAD lacks it) and named in a path-list commit has one index entry; the
// advice unstages it, and git then rejects the same path list because the path
// is no longer known to it. The advice must say to drop the path, and following
// it, the commit without that path goes through with the bytes kept.
func TestPathListAdviceTellsToDropANewChunkFromThePathList(t *testing.T) {
	p, root := stateRepo(t)
	chunk := filepath.Join(p.CheckoutRecordRoot(), "missions", stateMission, audit.MissionChunkFile("S1", 2000, 2000))
	dirty := missionRow(2000, "S1", "mail "+withheldAddr) + "\n"
	writeFile(t, chunk, dirty)
	rel := filepath.ToSlash(relTo(t, root, chunk))
	writeFile(t, filepath.Join(root, "a.go"), "package fixture\n")
	commitPlain(t, root, "a.go")
	gitIn(t, root, "add", "-f", "--", rel)
	writeFile(t, filepath.Join(root, "a.go"), "package fixture // edited\n")

	out, failed := commitForm(t, root, "-m", "edit", "--", rel, "a.go")
	require.True(t, failed, "the commit is blocked: %s", out)
	assert.Contains(t, out, "path list", "the advice speaks of the path list")
	assert.Contains(t, out, "drop "+rel, "and names the path to drop")
	run := exec.Command("sh", "-c", adviceCommand(t, out))
	run.Dir = root
	got, err := run.CombinedOutput()
	require.NoError(t, err, "the advice must work verbatim: %s\n%s", out, got)

	out, failed = commitForm(t, root, "-m", "edit", "--", "a.go")

	assert.False(t, failed, "the commit without the dropped path goes through: %s", out)
	requireNoAddressInGit(t, root)
	_, statErr := os.Stat(chunk)
	saved, globErr := filepath.Glob(filepath.Join(p.LocalRoot(), "staged-copies", "*"))
	require.NoError(t, globErr)
	assert.True(t, statErr == nil || len(saved) > 0, "the bytes are kept")
}
