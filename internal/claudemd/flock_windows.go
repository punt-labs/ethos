//go:build windows

package claudemd

import (
	"fmt"
	"os"
)

func flock(_ *os.File) error {
	return fmt.Errorf("file locking not supported on Windows")
}

func funlock(_ *os.File) error {
	return nil
}

func openLock(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
}
