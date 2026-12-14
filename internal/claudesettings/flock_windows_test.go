//go:build windows

package claudesettings

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// A sibling lock that is a link is refused, not followed. Skipped where the
// account cannot create symbolic links.
func TestWindowsOpenLockRefusesALink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "elsewhere")
	require.NoError(t, os.WriteFile(target, nil, 0o600))
	lock := filepath.Join(dir, ".settings.json.punt-import.lock")
	if err := os.Symlink(target, lock); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	f, err := openLock(lock)
	if err == nil {
		_ = f.Close()
	}
	require.Error(t, err)
}
