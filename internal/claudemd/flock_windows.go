//go:build windows

package claudemd

import (
	"fmt"
	"os"
)

// flock fails on Windows, so Register and Deregister refuse there rather than
// edit without exclusion; see layout.HostLockPath.
func flock(_ *os.File) error {
	return fmt.Errorf("file locking not supported on Windows")
}

func funlock(_ *os.File) error {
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
