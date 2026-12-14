//go:build !windows

package claudemd

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// heldElsewhere holds host's sibling lock until the returned release is called.
func heldElsewhere(t *testing.T, host string) (release func()) {
	t.Helper()
	locked, stop := make(chan struct{}), make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = WithLock(host, func() error {
			close(locked)
			<-stop
			return nil
		})
	}()
	<-locked
	return func() { close(stop); <-done }
}

func TestWithLockContextRunsFnUnderTheLock(t *testing.T) {
	host := fixture(t, "CLAUDE.local.md", "x\n")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ran := false
	require.NoError(t, WithLockContext(ctx, host, func() error { ran = true; return nil }))
	assert.True(t, ran)
}

// A context that never ends waits as WithLock does.
func TestWithLockContextWithoutADeadlineWaitsForTheLock(t *testing.T) {
	host := fixture(t, "CLAUDE.local.md", "x\n")
	release := heldElsewhere(t, host)
	go func() { time.Sleep(50 * time.Millisecond); release() }()
	ran := false
	require.NoError(t, WithLockContext(context.Background(), host, func() error { ran = true; return nil }))
	assert.True(t, ran)
}

// A lock held past the deadline is reported busy and fn does not run.
func TestWithLockContextGivesUpAtTheDeadline(t *testing.T) {
	host := fixture(t, "CLAUDE.local.md", "x\n")
	release := heldElsewhere(t, host)
	defer release()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	ran := false
	err := WithLockContext(ctx, host, func() error { ran = true; return nil })
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrLockBusy)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.False(t, ran, "fn ran without the lock")
}

func TestWithLockContextReportsALockItCannotOpen(t *testing.T) {
	host := filepath.Join(t.TempDir(), "no-such-dir", "CLAUDE.local.md")
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	err := WithLockContext(ctx, host, func() error { t.Fatal("fn ran"); return nil })
	require.Error(t, err)
	assert.ErrorIs(t, err, fs.ErrNotExist)
}

// Both locks of a linked host are taken, in either path order, and fn runs once.
func TestWithTargetLocksTakesTheHostAndTargetLocks(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.md"), []byte("x\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "z.md"), []byte("x\n"), 0o644))
	for _, tc := range []struct{ name, host, real string }{
		{"same file", "a.md", "a.md"},
		{"host sorts before target", "a.md", "z.md"},
		{"target sorts before host", "z.md", "a.md"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runs := 0
			err := WithTargetLocks(filepath.Join(dir, tc.host), filepath.Join(dir, tc.real), func() error { runs++; return nil })
			require.NoError(t, err)
			assert.Equal(t, 1, runs)
		})
	}
}

func TestWithTargetLocksExcludesAWriterOfTheTarget(t *testing.T) {
	dir := t.TempDir()
	host, target := filepath.Join(dir, "a.md"), filepath.Join(dir, "z.md")
	require.NoError(t, os.WriteFile(target, []byte("x\n"), 0o644))
	release := heldElsewhere(t, target)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	blocked := make(chan struct{})
	var released atomic.Bool
	go func() {
		defer close(blocked)
		_ = WithTargetLocks(host, target, func() error {
			if !released.Load() {
				t.Error("ran while the target lock was held")
			}
			return nil
		})
	}()
	select {
	case <-blocked:
		t.Fatal("WithTargetLocks returned while the target lock was held")
	case <-ctx.Done():
	}
	released.Store(true)
	release()
	<-blocked
}

func TestResolveHostFollowsALinkAndRefusesAnEscape(t *testing.T) {
	repo := physicalTempDir(t)
	require.NoError(t, os.WriteFile(filepath.Join(repo, "AGENTS.md"), []byte("# a\n"), 0o644))
	link := filepath.Join(repo, "CLAUDE.md")
	if err := os.Symlink("AGENTS.md", link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	got, err := ResolveHost(link)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(repo, "AGENTS.md"), got)

	escape := filepath.Join(repo, "ESCAPE.md")
	require.NoError(t, os.Symlink(filepath.Join(physicalTempDir(t), "x.md"), escape))
	_, err = ResolveHost(escape)
	assert.ErrorIs(t, err, ErrLinkEscapes)
}

// A refusal built from a cause unwraps to it, and an unverified install says
// where the file may have gone.
func TestRefusalAndUnverifiedInstallUnwrapTheirCause(t *testing.T) {
	cause := errors.New("boom")
	assert.Same(t, cause, errors.Unwrap(&refusal{msg: "m", kind: ErrUnverifiable, cause: cause}))
	u := &UnverifiedInstallError{Path: "/p/CLAUDE.md", Err: cause}
	assert.ErrorIs(t, u, cause)
	assert.Contains(t, u.Error(), "/p/CLAUDE.md")
	assert.Contains(t, u.Error(), "may have landed elsewhere")
}

// plainErr drops the path a PathError carries and leaves other errors alone.
func TestPlainErrDropsThePath(t *testing.T) {
	_, err := os.Stat(filepath.Join(t.TempDir(), "missing", "x"))
	require.Error(t, err)
	assert.NotContains(t, plainErr(err).Error(), "missing")
	other := errors.New("plain")
	assert.Same(t, other, plainErr(other))
}
