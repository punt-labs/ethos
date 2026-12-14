package enable

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The guides this repository deposits for itself are the embedded sources
// (PL-1960: a deposited guide that lags the binary describes behavior that no
// longer exists). Revert the deposited copy or the embed and this fails.
func TestRepositoryDepositedGuidesMatchEmbeddedSources(t *testing.T) {
	for rel, want := range map[string][]byte{
		filepath.Join("..", "..", ".punt-labs", "ethos", "CLAUDE.md"):      Guide,
		filepath.Join("..", "..", ".punt-labs", "ethos", "ETHOS-SETUP.md"): Setup,
	} {
		got, err := os.ReadFile(rel)
		require.NoError(t, err)
		assert.Equal(t, string(want), string(got), "%s is stale against the embedded source", rel)
	}
}

// A second enable writes nothing (PL-2027: the guide was rewritten on every
// run). Every file the first run produced keeps its bytes and its mtime.
func TestRepeatEnableRewritesNothing(t *testing.T) {
	root := gitRepo(t)
	_, err := Enable(root)
	require.NoError(t, err)

	type state struct {
		data  string
		mtime time.Time
	}
	snapshot := func() map[string]state {
		out := map[string]state{}
		require.NoError(t, filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == ".git" && path != root {
					return filepath.SkipDir
				}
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
			out[path] = state{string(data), info.ModTime()}
			return nil
		}))
		return out
	}
	before := snapshot()
	time.Sleep(20 * time.Millisecond) // a rewrite must be visible in the mtime
	_, err = Enable(root)
	require.NoError(t, err)
	after := snapshot()

	require.NotEmpty(t, before)
	for path, was := range before {
		now, ok := after[path]
		require.True(t, ok, "%s disappeared", path)
		assert.Equal(t, was.data, now.data, "%s changed", path)
		assert.True(t, was.mtime.Equal(now.mtime), "%s was rewritten (mtime %v -> %v)", path, was.mtime, now.mtime)
	}
	assert.Equal(t, len(before), len(after), "a repeat run created files")
}
