//go:build unix

package githook

import (
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/punt-labs/ethos/v4/internal/gitenv"
	"github.com/punt-labs/ethos/v4/internal/testhelpers"
)

// hooksDirWithin runs HooksDir(dir) and fails the test if it does not return
// within the timeout: a FIFO opened for reading blocks forever.
func hooksDirWithin(t *testing.T, dir string) Lookup {
	t.Helper()
	done := make(chan Lookup, 1)
	go func() { done <- HooksDir(dir) }()
	select {
	case l := <-done:
		return l
	case <-time.After(5 * time.Second):
		t.Fatalf("HooksDir(%s) blocked: it opened a FIFO", dir)
		return Lookup{}
	}
}

// A .git that is a FIFO is never opened, with git or without: the manual
// fallback reads only regular files, by resolve's .git rules.
func TestHooksDirNeverOpensAFIFO(t *testing.T) {
	for _, withGit := range []bool{true, false} {
		t.Run(map[bool]string{true: "git", false: "no git"}[withGit], func(t *testing.T) {
			dir := t.TempDir()
			if err := syscall.Mkfifo(filepath.Join(dir, ".git"), 0o644); err != nil {
				t.Fatal(err)
			}
			if !withGit {
				t.Setenv("PATH", t.TempDir())
			}
			l := hooksDirWithin(t, dir)
			if !l.Degraded {
				t.Errorf("lookup for a FIFO .git is not degraded: %+v", l)
			}
			// The guessed directory is shown with why the hand rules found no
			// git directory, so a reader is not told only the default.
			if !strings.Contains(strings.Join(l.Warnings, "; "), "not a directory or a gitfile") {
				t.Errorf("warnings = %v, want the hand rules' reason", l.Warnings)
			}
		})
	}
}

// Without git, a commondir that is a FIFO is not opened either. (git itself
// blocks reading one, so there is no answer to compare against with git.)
func TestManualHooksDirFIFOCommondir(t *testing.T) {
	dir := t.TempDir()
	admin := filepath.Join(t.TempDir(), "admin")
	makeGitDir(t, admin)
	if err := syscall.Mkfifo(filepath.Join(admin, "commondir"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, ".git"), "gitdir: "+admin+"\n")
	t.Setenv("PATH", t.TempDir())
	l := hooksDirWithin(t, dir)
	if !l.Degraded {
		t.Errorf("lookup without git is not degraded: %+v", l)
	}
}

// With git on PATH, git itself blocks reading a FIFO commondir. The lookup
// stops it at the gitenv deadline (shortened here) and reports a degraded lookup whose reason
// names git and the directory: Verified refuses it, nothing hangs.
func TestHooksDirGitTimeoutIsARefusal(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	testhelpers.GitTimeout(t, 200*time.Millisecond)
	dir := t.TempDir()
	admin := filepath.Join(t.TempDir(), "admin")
	makeGitDir(t, admin)
	if err := syscall.Mkfifo(filepath.Join(admin, "commondir"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, ".git"), "gitdir: "+admin+"\n")
	done := make(chan Lookup, 1)
	go func() { done <- HooksDir(dir) }()
	var l Lookup
	select {
	case l = <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("HooksDir did not return: git was not stopped")
	}
	if _, err := l.Verified(); err == nil {
		t.Fatalf("a timed-out lookup was verified: %+v", l)
	}
	if !errors.Is(l.cause, gitenv.ErrTimeout) {
		t.Errorf("cause = %v, want gitenv.ErrTimeout", l.cause)
	}
	for _, want := range []string{"git", dir, "did not answer"} {
		if !strings.Contains(l.Explain(), want) {
			t.Errorf("Explain() = %q, want it to name %q", l.Explain(), want)
		}
	}
}

// Unchain on a hook that is a named pipe returns without opening it: reading
// a FIFO with no writer blocks forever, and ethos disable must not hang.
func TestUnchainNeverReadsAFIFOHook(t *testing.T) {
	hook := filepath.Join(t.TempDir(), "pre-commit")
	if err := syscall.Mkfifo(hook, 0o755); err != nil {
		t.Fatal(err)
	}
	type out struct {
		res Result
		err error
	}
	done := make(chan out, 1)
	go func() {
		res, err := Unchain(hook, "ethos", "ethos")
		done <- out{res, err}
	}()
	select {
	case o := <-done:
		if o.err != nil {
			t.Fatalf("Unchain(FIFO) = %v, want it left alone without error", o.err)
		}
		if o.res.Action != "noop" {
			t.Errorf("Action = %q, want noop", o.res.Action)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Unchain blocked: it read a FIFO")
	}
}
