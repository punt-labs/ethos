//go:build windows

package claudesettings

import (
	"fmt"
	"os"
)

// openLock opens the sibling lock after refusing one that is a link or other
// reparse point, since os.OpenFile on Windows follows it. The check and the
// open are two steps, so it narrows the window and does not close it.
func openLock(path string) (*os.File, error) {
	if fi, err := os.Lstat(path); err == nil && !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("lock %s is not a regular file", path)
	}
	return os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
}

// flock does nothing on Windows: edits to .claude/settings*.json are not
// serialized against other processes there. claudemd's Windows lock refuses
// instead; see layout.HostLockPath.
func flock(_ *os.File) error { return nil }

func funlock(_ *os.File) error { return nil }
