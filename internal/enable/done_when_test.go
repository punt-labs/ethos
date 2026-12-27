package enable

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The guides this repository deposits for itself are the embedded sources
// (PL-1960: a deposited guide that lags the binary describes behavior that no
// longer exists). Revert the deposited copy or the embed and this fails.
func TestRepositoryDepositedGuidesMatchEmbeddedSources(t *testing.T) {
	guide, err := ProjectGuide(filepath.Join("..", ".."))
	require.NoError(t, err)
	for rel, want := range map[string][]byte{
		filepath.Join("..", "..", ".punt-labs", "ethos", "CLAUDE.md"):      guide,
		filepath.Join("..", "..", ".punt-labs", "ethos", "ETHOS-SETUP.md"): Setup,
	} {
		got, err := os.ReadFile(rel)
		require.NoError(t, err)
		assert.Equal(t, string(want), string(got), "%s is stale against the embedded source", rel)
	}
}

// PL-1960: the guide's statements about enablement match what enable does.
// The scope that deposits the setup guide, the scope that chains the audit
// hooks, the refresh flag and the one thing storage repair stages are each
// asserted against the behavior elsewhere (cmd/ethos subprocess tests); here
// the sentences that name them must stay, and the false ones must not return.
func TestGuideStatesWhatEnableDoes(t *testing.T) {
	guide := string(Guide)
	assert.Contains(t, guide, "`.punt-labs/ethos/ETHOS-SETUP.md` on\n`ethos enable --scope project`")
	assert.Contains(t, guide, "run `ethos enable --agents-only` to regenerate")
	assert.Contains(t, guide, "enabled with\n  `--scope project`, which chains the git hooks")
	assert.NotContains(t, guide, "performs no Git staging")
	assert.NotContains(t, guide, "none exists")
}

// A second enable writes nothing (PL-2027: the guide was rewritten on every
// run). Every file the first run produced keeps its bytes and its inode: every write is an atomic rename onto a new inode.
func TestRepeatEnableRewritesNothing(t *testing.T) {
	root := gitRepo(t)
	_, err := Enable(root)
	require.NoError(t, err)

	type state struct {
		data string
		info os.FileInfo
	}
	snapshot := func() map[string]state {
		out := map[string]state{}
		require.NoError(t, filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				// Inside .git only the two directories enable writes: the hooks
				// and info/exclude. The rest is git's own bookkeeping.
				if rel, _ := filepath.Rel(root, path); strings.HasPrefix(rel, ".git"+string(filepath.Separator)) &&
					rel != filepath.Join(".git", "hooks") && rel != filepath.Join(".git", "info") {
					return filepath.SkipDir
				}
				return nil
			}
			if rel, _ := filepath.Rel(root, path); strings.HasPrefix(rel, ".git"+string(filepath.Separator)) &&
				!strings.HasPrefix(rel, filepath.Join(".git", "hooks")+string(filepath.Separator)) &&
				!strings.HasPrefix(rel, filepath.Join(".git", "info")+string(filepath.Separator)) {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			out[path] = state{string(data), info}
			return nil
		}))
		return out
	}
	before := snapshot()
	_, err = Enable(root)
	require.NoError(t, err)
	after := snapshot()

	require.NotEmpty(t, before)
	for path, was := range before {
		now, ok := after[path]
		require.True(t, ok, "%s disappeared", path)
		assert.Equal(t, was.data, now.data, "%s changed", path)
		assert.True(t, os.SameFile(was.info, now.info), "%s was rewritten (new inode)", path)
	}
	assert.Equal(t, len(before), len(after), "a repeat run created files")
}
