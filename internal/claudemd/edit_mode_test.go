package claudemd

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An edit reports the mode it installed, read under the lock with the bytes: the
// file's own permission bits when it existed, 0644 for a new file.
func TestEditsReportTheModeTheyInstalled(t *testing.T) {
	dir := physicalTempDir(t)
	host := filepath.Join(dir, "CLAUDE.local.md")
	require.NoError(t, os.WriteFile(host, []byte("mine\n"), 0o600))

	edit, err := RegisterEdit(host, canonical)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), edit.Installed)
	assert.Equal(t, os.FileMode(0o600), edit.Mode.Perm())
	info, serr := os.Stat(host)
	require.NoError(t, serr)
	assert.Equal(t, edit.Installed, info.Mode().Perm())

	gone, err := DeregisterEdit(host, canonical)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), gone.Installed)

	fresh := filepath.Join(dir, "NEW.md")
	created, err := RegisterEdit(fresh, canonical)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o644), created.Installed)
}
