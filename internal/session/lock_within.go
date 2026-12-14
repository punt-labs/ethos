package session

import (
	"errors"
	"fmt"
	"os"
	"time"
)

// ErrLockBusy is returned by WithSessionLockWithin when another holder kept the
// session lock for the whole budget.
var ErrLockBusy = errors.New("session lock is held by another process")

// WithSessionLockWithin is WithSessionLock that gives up after budget instead
// of waiting. It takes the same per-session lock file, so it excludes the
// audit append path. Not re-entrant. It returns ErrLockBusy, and does not run
// fn, when the lock is not obtained in time.
func (s *Store) WithSessionLockWithin(sessionID string, budget time.Duration, fn func() error) error {
	if err := os.MkdirAll(s.sessionsDir(), 0o700); err != nil {
		return fmt.Errorf("creating sessions directory: %w", err)
	}
	f, err := os.OpenFile(s.lockPath(sessionID), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return fmt.Errorf("opening lock file: %w", err)
	}
	defer f.Close()
	deadline := time.Now().Add(budget)
	for {
		busy, err := tryLockFile(f)
		if err != nil {
			return fmt.Errorf("acquiring lock: %w", err)
		}
		if !busy {
			break
		}
		if !time.Now().Before(deadline) {
			return ErrLockBusy
		}
		time.Sleep(10 * time.Millisecond)
	}
	defer unlockFile(f)
	return fn()
}
