package session

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// holdLock holds session id's lock in a goroutine until release is called.
func holdLock(t *testing.T, s *Store, id string) (release func()) {
	t.Helper()
	locked, stop, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		_ = s.WithSessionLock(id, func() error {
			close(locked)
			<-stop
			return nil
		})
	}()
	<-locked
	return func() { close(stop); <-done }
}

func TestWithSessionLockRunsFnAndReturnsItsError(t *testing.T) {
	s := NewStore(t.TempDir())
	ran := false
	require.NoError(t, s.WithSessionLock("s1", func() error { ran = true; return nil }))
	assert.True(t, ran)
	want := errors.New("fn failed")
	assert.ErrorIs(t, s.WithSessionLock("s1", func() error { return want }), want)
}

func TestWithSessionLockWithinRunsFnAndReturnsItsError(t *testing.T) {
	s := NewStore(t.TempDir())
	ran := false
	require.NoError(t, s.WithSessionLockWithin("s1", time.Second, func() error { ran = true; return nil }))
	assert.True(t, ran)
	want := errors.New("fn failed")
	assert.ErrorIs(t, s.WithSessionLockWithin("s1", time.Second, func() error { return want }), want)
}

// The lock is released when fn returns, so the next caller gets it at once.
func TestWithSessionLockWithinReleasesTheLockAfterFn(t *testing.T) {
	s := NewStore(t.TempDir())
	for i := 0; i < 2; i++ {
		require.NoError(t, s.WithSessionLockWithin("s1", 50*time.Millisecond, func() error { return nil }))
	}
}

func TestWithSessionLockWithinGivesUpBusyAtTheBudget(t *testing.T) {
	s := NewStore(t.TempDir())
	release := holdLock(t, s, "s1")
	defer release()
	ran := false
	start := time.Now()
	err := s.WithSessionLockWithin("s1", 50*time.Millisecond, func() error { ran = true; return nil })
	assert.ErrorIs(t, err, ErrLockBusy)
	assert.False(t, ran, "fn ran without the lock")
	assert.GreaterOrEqual(t, time.Since(start), 50*time.Millisecond, "gave up before the budget")
}

func TestWithSessionLockWithinAcquiresALockReleasedWhileWaiting(t *testing.T) {
	s := NewStore(t.TempDir())
	release := holdLock(t, s, "s1")
	go func() { time.Sleep(50 * time.Millisecond); release() }()
	ran := false
	require.NoError(t, s.WithSessionLockWithin("s1", 5*time.Second, func() error { ran = true; return nil }))
	assert.True(t, ran)
}

// A lock on one session does not block another.
func TestWithSessionLockWithinLocksPerSession(t *testing.T) {
	s := NewStore(t.TempDir())
	release := holdLock(t, s, "s1")
	defer release()
	require.NoError(t, s.WithSessionLockWithin("s2", 50*time.Millisecond, func() error { return nil }))
}

func TestWithSessionLockWithinReportsAnUnusableSessionsDirectory(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "sessions"), []byte("x"), 0o644))
	err := NewStore(root).WithSessionLockWithin("s1", time.Second, func() error { t.Fatal("fn ran"); return nil })
	require.Error(t, err)
	assert.Contains(t, err.Error(), "creating sessions directory")
}

func TestWithSessionLockWithinReportsALockFileItCannotOpen(t *testing.T) {
	root := t.TempDir()
	s := NewStore(root)
	require.NoError(t, os.MkdirAll(s.lockPath("s1"), 0o755)) // a directory where the lock file belongs
	err := s.WithSessionLockWithin("s1", time.Second, func() error { t.Fatal("fn ran"); return nil })
	require.Error(t, err)
	assert.Contains(t, err.Error(), "opening lock file")
}
