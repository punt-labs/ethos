package enable

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/testhelpers"
)

func status(t *testing.T, root string) string {
	t.Helper()
	out, err := testhelpers.GitCommand("-C", root, "status", "--porcelain", "--untracked-files=all").Output()
	require.NoError(t, err)
	return string(out)
}

// A failed run rolls back what it wrote. The sibling locks it created are
// among those files: left behind they show in git status.
func TestFailedProjectEnableRemovesTheLocksItCreated(t *testing.T) {
	root := gitRepo(t)
	failure := errors.New("refresh failed")
	_, err := EnableTo(root, root, Options{
		BeforeMarker: func(*Report, func(string) error) error { return failure },
	})
	require.ErrorIs(t, err, failure)
	assert.NoFileExists(t, filepath.Join(root, ".CLAUDE.md.punt-import.lock"))
	assert.NoFileExists(t, filepath.Join(root, ".claude", ".settings.json.punt-import.lock"))
	assert.Empty(t, status(t, root), "a failed enable leaves nothing for git status to show")
}

func TestFailedPersonalEnableRemovesTheLocksItCreated(t *testing.T) {
	root := gitRepo(t)
	require.NoError(t, os.WriteFile(filepath.Join(root, ".gitignore"), []byte(".punt-labs/local/\nCLAUDE.local.md\n.claude/settings.local.json\n"), 0o644))
	// A directory where the marker belongs fails the run after the host files.
	require.NoError(t, os.MkdirAll(filepath.Join(root, ".punt-labs", "local", "ethos", "enabled"), 0o755))
	_, err := EnableLocal(root, false)
	require.Error(t, err)
	assert.NoFileExists(t, filepath.Join(root, ".CLAUDE.local.md.punt-import.lock"))
	assert.NoFileExists(t, filepath.Join(root, ".claude", ".settings.local.json.punt-import.lock"))
	assert.NoFileExists(t, filepath.Join(root, "CLAUDE.local.md"))
}

// A refused CLAUDE.md link must stop disable before it writes anything:
// settings.json and info/exclude stay byte-identical, with and without opt-out.
func TestDisableRefusedLinkChangesNothing(t *testing.T) {
	for _, optOut := range []bool{false, true} {
		root := gitRepo(t)
		_, err := Enable(root)
		require.NoError(t, err)
		outside := filepath.Join(t.TempDir(), "outside.md")
		require.NoError(t, os.WriteFile(outside, []byte("x\n"), 0o644))
		host := filepath.Join(root, "CLAUDE.md")
		require.NoError(t, os.Remove(host))
		if err := os.Symlink(outside, host); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		files := []string{
			filepath.Join(root, ".claude", "settings.json"),
			filepath.Join(root, ".git", "info", "exclude"),
			filepath.Join(root, markerRel),
		}
		before := map[string]string{}
		for _, f := range files {
			before[f] = readFile(t, f)
		}
		_, err = DisableTo(root, root, false, optOut)
		require.Error(t, err)
		for _, f := range files {
			assert.Equal(t, before[f], readFile(t, f), "optOut=%v: %s changed", optOut, f)
		}
		assert.False(t, exists(filepath.Join(root, ".punt-labs/ethos/opt-out")), "optOut=%v", optOut)
	}
}

func TestFailedOptOutDisableRemovesTheLocksItCreated(t *testing.T) {
	root := gitRepo(t)
	_, err := Enable(root)
	require.NoError(t, err)
	for _, lock := range []string{".CLAUDE.md.punt-import.lock", filepath.Join(".claude", ".settings.json.punt-import.lock")} {
		require.NoError(t, os.Remove(filepath.Join(root, lock)))
	}
	require.NoError(t, os.Mkdir(filepath.Join(root, ".punt-labs", "ethos", "opt-out"), 0o755))
	_, err = DisableTo(root, root, false, true)
	require.Error(t, err)
	assert.NoFileExists(t, filepath.Join(root, ".CLAUDE.md.punt-import.lock"))
	assert.NoFileExists(t, filepath.Join(root, ".claude", ".settings.json.punt-import.lock"))
}
