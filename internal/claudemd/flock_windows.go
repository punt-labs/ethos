//go:build windows

package claudemd

import (
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

// wholeFile is the byte range LockFileEx locks: the whole file regardless of
// its size, the idiom internal/session and internal/mission use.
const wholeFile = 0xFFFFFFFF

// flock takes an exclusive whole-file lock, waiting for it.
func flock(f *os.File) error {
	var overlapped windows.Overlapped
	if err := windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK, 0, wholeFile, wholeFile, &overlapped); err != nil {
		return fmt.Errorf("LockFileEx: %w", err)
	}
	return nil
}

func funlock(f *os.File) error {
	var overlapped windows.Overlapped
	if err := windows.UnlockFileEx(windows.Handle(f.Fd()), 0, wholeFile, wholeFile, &overlapped); err != nil {
		return fmt.Errorf("UnlockFileEx: %w", err)
	}
	return nil
}

// openLock refuses a lock that is a link or other reparse point, since
// os.OpenFile on Windows follows it. The check and the open are two steps, so
// it narrows the window and does not close it.
func openLock(path string) (*os.File, error) {
	if fi, err := os.Lstat(path); err == nil && !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("lock %s is not a regular file", path)
	}
	return os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
}

// tryflock takes the exclusive lock without waiting; it reports false when
// another process holds it.
func tryflock(f *os.File) (bool, error) {
	var overlapped windows.Overlapped
	err := windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, wholeFile, wholeFile, &overlapped)
	if err == windows.ERROR_LOCK_VIOLATION {
		return false, nil
	}
	return err == nil, err
}
