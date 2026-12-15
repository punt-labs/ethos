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

// gitWithIndex runs git in root with GIT_INDEX_FILE set to index.
func gitWithIndex(t *testing.T, root, index string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "core.hooksPath=/dev/null", "-c", "user.name=fixture", "-c", "user.email=f@example.invalid"}, args...)...)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GIT_INDEX_FILE="+index)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %v: %s", args, out)
}

// userIndexRepo returns a record: full repository where HEAD tracks a clean
// chunk, a copy of the index is at index, and a dirty version of the chunk is
// staged in that copy (staged) or only in the work tree (not staged).
func userIndexRepo(t *testing.T, indexName string, stage bool) (root, rel, index, clean, dirty, chunk string, saved func() []string) {
	t.Helper()
	p, root := stateRepo(t)
	missions := filepath.Join(p.CheckoutRecordRoot(), "missions", stateMission)
	archive := filepath.Join(audit.ArchiveRoot(p), "missions", stateMission)
	clean = missionRow(1000, "S1", "clean") + "\n"
	dirty = missionRow(1000, "S1", "mail "+withheldAddr) + "\n"
	chunk = filepath.Join(missions, audit.MissionChunkFile("S1", 1000, 1000))
	require.NoError(t, audit.WriteLocalAtomic(p, filepath.Join(archive, audit.MissionChunkFile("S1", 1000, 1500)), []byte(clean+missionRow(1500, "S1", "more")+"\n")))
	writeFile(t, chunk, clean)
	writeFile(t, filepath.Join(root, "a.go"), "package fixture\n")
	rel = filepath.ToSlash(relTo(t, root, chunk))
	commitPlain(t, root, rel, "a.go")
	index = filepath.Join(t.TempDir(), indexName)
	gitIn(t, root, "read-tree", "--index-output="+index, "HEAD")
	writeFile(t, chunk, dirty)
	if stage {
		gitWithIndex(t, root, index, "add", "--", rel)
	}
	writeFile(t, filepath.Join(root, "a.go"), "package fixture // edited\n")
	saved = func() []string {
		var got []string
		files, err := filepath.Glob(filepath.Join(p.LocalRoot(), "staged-copies", "*"))
		require.NoError(t, err)
		for _, f := range files {
			b, err := os.ReadFile(f)
			require.NoError(t, err)
			got = append(got, string(b))
		}
		return got
	}
	return root, rel, index, clean, dirty, chunk, saved
}

// pasteAdvice runs the printed advice in a shell that has no GIT_INDEX_FILE, as a
// user's would.
func pasteAdvice(t *testing.T, root, out string) {
	t.Helper()
	run := exec.Command("sh", "-c", adviceCommand(t, out))
	run.Dir = root
	run.Env = os.Environ()
	got, err := run.CombinedOutput()
	require.NoError(t, err, "the advice must work verbatim: %s\n%s", out, got)
}

// TestAdviceTargetsTheIndexGitSurvives: with GIT_INDEX_FILE naming a persistent
// index of the user's, `commit -a` stages into <index>.lock, a name git alone
// makes and installs only on success. The surviving index is the user's, not the
// repository's, so the advice looks it up and acts on it.
func TestAdviceTargetsTheIndexGitSurvives(t *testing.T) {
	root, _, index, clean, dirty, chunk, saved := userIndexRepo(t, "alt-index", false)
	env := []string{"GIT_INDEX_FILE=" + index}
	args := []string{"-a", "-m", "edit"}

	out, failed := commitFormEnv(t, root, env, args...)
	require.True(t, failed, "the commit is blocked: %s", out)
	pasteAdvice(t, root, out)
	out, failed = commitFormEnv(t, root, env, args...)

	assert.False(t, failed, "the same commit goes through: %s", out)
	requireNoAddressInGit(t, root)
	assert.Contains(t, saved(), dirty, "the work-tree bytes are kept")
	body, err := os.ReadFile(chunk)
	require.NoError(t, err)
	assert.Equal(t, clean, string(body), "the tracked version is back")
}

// TestAdviceTargetsAPersistentIndexWithALockLikeName: an index the user keeps
// under a name that ends .lock is theirs; git does not discard it. The advice
// unstages in it, wherever the user pastes it.
func TestAdviceTargetsAPersistentIndexWithALockLikeName(t *testing.T) {
	root, rel, index, _, dirty, _, saved := userIndexRepo(t, "mine.lock", true)
	env := []string{"GIT_INDEX_FILE=" + index}
	args := []string{"-m", "edit"}
	gitWithIndex(t, root, index, "add", "--", "a.go")

	out, failed := commitFormEnv(t, root, env, args...)
	require.True(t, failed, "the commit is blocked: %s", out)
	pasteAdvice(t, root, out)
	out, failed = commitFormEnv(t, root, env, args...)

	assert.False(t, failed, "the same commit goes through: %s", out)
	requireNoAddressInGit(t, root)
	assert.False(t, headHas(t, root, rel) && gitIn(t, root, "show", "HEAD:"+rel) == dirty, "the dirty copy is not committed")
	assert.NotEmpty(t, saved(), "the bytes are kept")
}
