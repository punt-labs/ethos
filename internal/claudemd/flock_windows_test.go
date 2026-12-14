//go:build windows

package claudemd

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// The Windows lock excludes: a second handle on the same sibling lock waits
// until the first releases it. It runs only on Windows.
func TestWindowsLockExcludesASecondHandle(t *testing.T) {
	lock := filepath.Join(t.TempDir(), ".CLAUDE.md.punt-import.lock")
	first, err := openLock(lock)
	require.NoError(t, err)
	defer first.Close()
	require.NoError(t, flock(first))

	second, err := openLock(lock)
	require.NoError(t, err)
	defer second.Close()
	got := make(chan error, 1)
	go func() { got <- flock(second) }()
	select {
	case err := <-got:
		t.Fatalf("second handle took the lock while the first held it: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	require.NoError(t, funlock(first))
	select {
	case err := <-got:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("second handle never got the lock after release")
	}
}

// A sibling lock that is a link is refused, not followed: the handle that is
// locked is the one that was checked. Skipped where the account cannot create
// symbolic links.
func TestWindowsOpenLockRefusesALink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "elsewhere")
	require.NoError(t, os.WriteFile(target, nil, 0o600))
	lock := filepath.Join(dir, ".CLAUDE.md.punt-import.lock")
	if err := os.Symlink(target, lock); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	f, err := openLock(lock)
	if err == nil {
		_ = f.Close()
	}
	require.Error(t, err)
}
