package enable

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/testhelpers"
)

// TED-15: every shared host-file mutation takes the sibling lock
// .<host-file-name>.punt-import.lock in the host file's own directory, the
// same file for every tool. A lock under the shared local zone serializes
// ethos against itself only.
func TestProjectEnableTakesTheMandatedSiblingLocks(t *testing.T) {
	root := gitRepo(t)
	_, err := Enable(root)
	require.NoError(t, err)

	assert.FileExists(t, filepath.Join(root, ".CLAUDE.md.punt-import.lock"))
	assert.FileExists(t, filepath.Join(root, ".claude", ".settings.json.punt-import.lock"))
	for _, domain := range []string{"claudemd", "claudesettings"} {
		matches, err := filepath.Glob(filepath.Join(root, ".punt-labs", "local", "ethos", "locks", domain, "*"))
		require.NoError(t, err)
		assert.Empty(t, matches, "ethos-private %s lock", domain)
	}

	status := testhelpers.GitCommand("-C", root, "status", "--porcelain", "--untracked-files=all")
	out, err := status.Output()
	require.NoError(t, err)
	assert.NotContains(t, string(out), "punt-import.lock", "the sibling locks are ignored")

	_, err = Disable(root, false)
	require.NoError(t, err)
	out, err = testhelpers.GitCommand("-C", root, "status", "--porcelain", "--untracked-files=all").Output()
	require.NoError(t, err)
	assert.NotContains(t, string(out), "punt-import.lock", "disable leaves the locks ignored")
}

func TestPersonalEnableTakesTheMandatedSiblingLocks(t *testing.T) {
	root := gitRepo(t)
	require.NoError(t, os.WriteFile(filepath.Join(root, ".gitignore"), []byte(".punt-labs/local/\nCLAUDE.local.md\n.claude/settings.local.json\n"), 0o644))
	_, err := EnableLocal(root, false)
	require.NoError(t, err)

	assert.FileExists(t, filepath.Join(root, ".CLAUDE.local.md.punt-import.lock"))
	assert.FileExists(t, filepath.Join(root, ".claude", ".settings.local.json.punt-import.lock"))
	matches, err := filepath.Glob(filepath.Join(root, ".punt-labs", "local", "ethos", "locks", "*", "*"))
	require.NoError(t, err)
	assert.Empty(t, matches)
	out, err := testhelpers.GitCommand("-C", root, "status", "--porcelain", "--untracked-files=all").Output()
	require.NoError(t, err)
	assert.NotContains(t, string(out), "punt-import.lock")
}
