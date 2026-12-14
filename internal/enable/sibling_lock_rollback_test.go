package enable

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/claudemd"
	"github.com/punt-labs/ethos/v4/internal/layout"
	"github.com/punt-labs/ethos/v4/internal/testhelpers"
)

func status(t *testing.T, root string) string {
	t.Helper()
	out, err := testhelpers.GitCommand("-C", root, "status", "--porcelain", "--untracked-files=all").Output()
	require.NoError(t, err)
	return string(out)
}

// lockLitter reports whether a walked file is work-tree litter: any lock or
// staging file, except a sibling .punt-import.lock that git ignores. The
// exemption is earned by `git check-ignore`, not by the file's name.
func lockLitter(t *testing.T, root, path, name string) bool {
	t.Helper()
	if !strings.HasSuffix(name, ".lock") {
		return false
	}
	if !strings.HasSuffix(name, ".punt-import.lock") {
		return true
	}
	err := testhelpers.GitCommand("-C", root, "check-ignore", "-q", "--no-index", path).Run()
	return err != nil
}

// Another tool (vox, quarry) appends to the same info/exclude. Ethos must wait
// for the sibling lock of that file and read the file under it, or one of the
// two loses its rules.
func TestExcludeWriteWaitsForTheSiblingLock(t *testing.T) {
	root := gitRepo(t)
	exclude := filepath.Join(root, ".git", "info", "exclude")
	require.NoError(t, os.MkdirAll(filepath.Dir(exclude), 0o755))
	p, err := layout.NewRepository(root, root, layout.RecordBlame)
	require.NoError(t, err)

	held, release := make(chan struct{}), make(chan struct{})
	holdErr := make(chan error, 1)
	go func() {
		holdErr <- claudemd.WithLock(exclude, func() error {
			close(held)
			<-release
			return nil
		})
	}()
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	select {
	case <-held:
	case err := <-holdErr:
		t.Fatalf("the stand-in tool could not take the lock: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("timed out taking the lock")
	}

	done := make(chan error, 1)
	go func() {
		done <- ensureLocalExcludes(root, &fileTransaction{p: p}, "CLAUDE.local.md")
	}()
	select {
	case err := <-done:
		t.Fatalf("exclude was written while another tool held its lock (err=%v)", err)
	case <-time.After(400 * time.Millisecond):
	}
	// The other tool's rule lands while ethos waits; ethos must keep it.
	f, err := os.OpenFile(exclude, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0o644)
	require.NoError(t, err)
	_, err = f.WriteString("/other-tool-rule\n")
	require.NoError(t, errors.Join(err, f.Close()))
	close(release)
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("ethos did not finish after the lock was released")
	}
	require.NoError(t, <-holdErr)
	got := readFile(t, exclude)
	assert.Contains(t, got, "/other-tool-rule\n")
	assert.Contains(t, got, "/CLAUDE.local.md\n")
}

// Rollback must not wipe another tool's edit: a shared file that changed after
// ethos wrote it is left as the other tool made it, and the error says so.
func TestRollbackLeavesAFileAnotherToolEdited(t *testing.T) {
	root := gitRepo(t)
	settings := filepath.Join(root, ".claude", "settings.json")
	failure := errors.New("refresh failed")
	_, err := EnableTo(root, root, Options{
		BeforeMarker: func(*Report, func(string) error) error {
			require.NoError(t, os.WriteFile(settings, []byte(`{"othertool":true}`+"\n"), 0o644))
			return failure
		},
	})
	require.ErrorIs(t, err, failure)
	assert.Contains(t, err.Error(), "changed after ethos wrote it")
	assert.Contains(t, err.Error(), settings)
	assert.Equal(t, `{"othertool":true}`+"\n", readFile(t, settings))
}

// A file ethos wrote and nobody touched is still rolled back.
func TestRollbackStillRestoresAFileNobodyElseTouched(t *testing.T) {
	root := gitRepo(t)
	settings := filepath.Join(root, ".claude", "settings.json")
	failure := errors.New("refresh failed")
	_, err := EnableTo(root, root, Options{
		BeforeMarker: func(*Report, func(string) error) error { return failure },
	})
	require.ErrorIs(t, err, failure)
	assert.NoFileExists(t, settings)
	assert.NoFileExists(t, filepath.Join(root, "CLAUDE.md"))
}

// A failed run rolls back what it wrote. The sibling locks it created are
// among those files: left behind they show in git status.
func TestFailedProjectEnableRemovesTheLocksItCreated(t *testing.T) {
	root := gitRepo(t)
	failure := errors.New("refresh failed")
	_, err := EnableTo(root, root, Options{
		BeforeMarker: func(*Report, func(string) error) error { return failure },
	})
	require.ErrorIs(t, err, failure)
	assert.NoFileExists(t, filepath.Join(root, ".CLAUDE.md.punt-import.lock"))
	assert.NoFileExists(t, filepath.Join(root, ".claude", ".settings.json.punt-import.lock"))
	assert.Empty(t, status(t, root), "a failed enable leaves nothing for git status to show")
}

func TestFailedPersonalEnableRemovesTheLocksItCreated(t *testing.T) {
	root := gitRepo(t)
	require.NoError(t, os.WriteFile(filepath.Join(root, ".gitignore"), []byte(".punt-labs/local/\nCLAUDE.local.md\n.claude/settings.local.json\n"), 0o644))
	// A directory where the marker belongs fails the run after the host files.
	require.NoError(t, os.MkdirAll(filepath.Join(root, ".punt-labs", "local", "ethos", "enabled"), 0o755))
	_, err := EnableLocal(root, false)
	require.Error(t, err)
	assert.NoFileExists(t, filepath.Join(root, ".CLAUDE.local.md.punt-import.lock"))
	assert.NoFileExists(t, filepath.Join(root, ".claude", ".settings.local.json.punt-import.lock"))
	assert.NoFileExists(t, filepath.Join(root, "CLAUDE.local.md"))
}

// A refused CLAUDE.md link must stop disable before it writes anything:
// settings.json and info/exclude stay byte-identical, with and without opt-out.
func TestDisableRefusedLinkChangesNothing(t *testing.T) {
	for _, optOut := range []bool{false, true} {
		root := gitRepo(t)
		_, err := Enable(root)
		require.NoError(t, err)
		outside := filepath.Join(t.TempDir(), "outside.md")
		require.NoError(t, os.WriteFile(outside, []byte("x\n"), 0o644))
		host := filepath.Join(root, "CLAUDE.md")
		require.NoError(t, os.Remove(host))
		if err := os.Symlink(outside, host); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		files := []string{
			filepath.Join(root, ".claude", "settings.json"),
			filepath.Join(root, ".git", "info", "exclude"),
			filepath.Join(root, markerRel),
		}
		before := map[string]string{}
		for _, f := range files {
			before[f] = readFile(t, f)
		}
		_, err = DisableTo(root, root, false, optOut)
		require.Error(t, err)
		for _, f := range files {
			assert.Equal(t, before[f], readFile(t, f), "optOut=%v: %s changed", optOut, f)
		}
		assert.False(t, exists(filepath.Join(root, ".punt-labs/ethos/opt-out")), "optOut=%v", optOut)
	}
}

// info/exclude that cannot be written is a failure of the lock step. Enable
// names that step; disable only warns, because the user must be able to leave.
func breakExclude(t *testing.T, root string) {
	t.Helper()
	exclude := filepath.Join(root, ".git", "info", "exclude")
	require.NoError(t, os.RemoveAll(exclude))
	require.NoError(t, os.MkdirAll(exclude, 0o755))
}

func TestEnableNamesTheLockStepWhenExcludeFails(t *testing.T) {
	root := gitRepo(t)
	breakExclude(t, root)
	_, err := Enable(root)
	require.Error(t, err)
	assert.NoFileExists(t, filepath.Join(root, ".CLAUDE.md.punt-import.lock"))

	// The shared step itself, with an exclude that fails only there.
	root = gitRepo(t)
	require.NoError(t, os.WriteFile(filepath.Join(root, ".gitignore"), []byte("/x\n"), 0o644))
	breakExclude(t, root)
	err = ensureSharedLockExcludes(root, &fileTransaction{}, false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "sibling lock")
	assert.Contains(t, err.Error(), ".CLAUDE.md.punt-import.lock")
	err = ensureSharedLockExcludes(root, &fileTransaction{}, false)
	assert.NotContains(t, err.Error(), "personal scope requires")
}

func TestDisableWarnsWhenLockExcludeFails(t *testing.T) {
	root := gitRepo(t)
	_, err := Enable(root)
	require.NoError(t, err)
	breakExclude(t, root)
	rep, err := Disable(root, false)
	require.NoError(t, err, "a lock that cannot be excluded must not trap the user in an enabled repo")
	assert.False(t, exists(filepath.Join(root, markerRel)))
	assert.Contains(t, strings.Join(rep.Warnings, "\n"), ".CLAUDE.md.punt-import.lock")
	assert.Contains(t, strings.Join(rep.Warnings, "\n"), "sibling lock")
}

func TestForcedDisableWithoutHooksDirStillTriesTheLockExclude(t *testing.T) {
	root := gitRepo(t)
	_, err := Enable(root)
	require.NoError(t, err)
	t.Setenv("PATH", t.TempDir()) // no git: the hooks directory is unverified
	rep, err := Disable(root, true)
	require.NoError(t, err)
	joined := strings.Join(rep.Warnings, "\n")
	assert.Contains(t, joined, ".CLAUDE.md.punt-import.lock", "the warning names the locks that are not ignored")
}

func TestFailedOptOutDisableRemovesTheLocksItCreated(t *testing.T) {
	root := gitRepo(t)
	_, err := Enable(root)
	require.NoError(t, err)
	for _, lock := range []string{".CLAUDE.md.punt-import.lock", filepath.Join(".claude", ".settings.json.punt-import.lock")} {
		require.NoError(t, os.Remove(filepath.Join(root, lock)))
	}
	require.NoError(t, os.Mkdir(filepath.Join(root, ".punt-labs", "ethos", "opt-out"), 0o755))
	_, err = DisableTo(root, root, false, true)
	require.Error(t, err)
	assert.NoFileExists(t, filepath.Join(root, ".CLAUDE.md.punt-import.lock"))
	assert.NoFileExists(t, filepath.Join(root, ".claude", ".settings.json.punt-import.lock"))
}
