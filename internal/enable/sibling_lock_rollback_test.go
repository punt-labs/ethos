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
	"github.com/punt-labs/ethos/v4/internal/claudesettings"
	"github.com/punt-labs/ethos/v4/internal/layout"
	"github.com/punt-labs/ethos/v4/internal/resolve"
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
		BeforeMarker: func(*Report, *AgentFiles) error {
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
		BeforeMarker: func(*Report, *AgentFiles) error { return failure },
	})
	require.ErrorIs(t, err, failure)
	assert.NoFileExists(t, settings)
	assert.NoFileExists(t, filepath.Join(root, "CLAUDE.md"))
}

// A lock file is shared with other tools, which may hold it: rollback never
// deletes or replaces one, and never rolls back the exclude lines that cover
// them, so a failed run leaves git status clean.
func TestFailedProjectEnableLeavesTheLocksIgnored(t *testing.T) {
	root := gitRepo(t)
	failure := errors.New("refresh failed")
	_, err := EnableTo(root, root, Options{
		BeforeMarker: func(*Report, *AgentFiles) error { return failure },
	})
	require.ErrorIs(t, err, failure)
	assert.FileExists(t, filepath.Join(root, ".CLAUDE.md.punt-import.lock"), "rollback must not delete a shared lock")
	assert.FileExists(t, filepath.Join(root, ".claude", ".settings.json.punt-import.lock"))
	assert.NotContains(t, status(t, root), "punt-import.lock", "the locks stay ignored")
	assert.NoFileExists(t, filepath.Join(root, "CLAUDE.md"))
}

func TestFailedPersonalEnableLeavesTheLocksIgnored(t *testing.T) {
	root := gitRepo(t)
	require.NoError(t, os.WriteFile(filepath.Join(root, ".gitignore"), []byte(".punt-labs/local/\nCLAUDE.local.md\n.claude/settings.local.json\n"), 0o644))
	// A directory where the marker belongs fails the run after the host files.
	require.NoError(t, os.MkdirAll(filepath.Join(root, ".punt-labs", "local", "ethos", "enabled"), 0o755))
	_, err := EnableLocal(root, false)
	require.Error(t, err)
	assert.FileExists(t, filepath.Join(root, ".CLAUDE.local.md.punt-import.lock"))
	assert.FileExists(t, filepath.Join(root, ".claude", ".settings.local.json.punt-import.lock"))
	assert.NoFileExists(t, filepath.Join(root, "CLAUDE.local.md"))
	assert.NotContains(t, status(t, root), "punt-import.lock")
}

// The exclude file is rolled back like any shared file: under its lock, and
// only while it still holds what ethos wrote.
func TestRollbackLeavesAnExcludeAnotherToolEdited(t *testing.T) {
	root := gitRepo(t)
	exclude := filepath.Join(root, ".git", "info", "exclude")
	failure := errors.New("refresh failed")
	_, err := EnableTo(root, root, Options{
		BeforeMarker: func(*Report, *AgentFiles) error {
			f, err := os.OpenFile(exclude, os.O_APPEND|os.O_WRONLY, 0o644)
			require.NoError(t, err)
			_, err = f.WriteString("/vox-rule\n")
			require.NoError(t, errors.Join(err, f.Close()))
			return failure
		},
	})
	require.ErrorIs(t, err, failure)
	assert.Contains(t, err.Error(), "changed after ethos wrote it")
	got := readFile(t, exclude)
	assert.Contains(t, got, "/vox-rule\n", "the other tool's rule survives the rollback")
	assert.Contains(t, got, ".punt-import.lock", "the lock rules stay")
}

// An untouched exclude is rolled back to what it was, except for the lines
// that cover the locks.
func TestRollbackKeepsOnlyTheLockExcludeLines(t *testing.T) {
	root := gitRepo(t)
	exclude := filepath.Join(root, ".git", "info", "exclude")
	before := readFile(t, exclude)
	failure := errors.New("refresh failed")
	_, err := EnableTo(root, root, Options{
		BeforeMarker: func(*Report, *AgentFiles) error { return failure },
	})
	require.ErrorIs(t, err, failure)
	got := readFile(t, exclude)
	assert.True(t, strings.HasPrefix(got, before), "the original lines are intact: %q", got)
	assert.Contains(t, got, "/.CLAUDE.md.punt-import.lock")
	assert.NotContains(t, got, ".punt-labs/local/ethos/\n", "non-lock rules were rolled back")
}

// The rollback target is what the writer read under its lock, not a snapshot
// taken before the lock was held.
func TestRecordUsesTheBytesReadUnderTheLock(t *testing.T) {
	root := gitRepo(t)
	p, err := layout.NewRepository(root, root, layout.RecordBlame)
	require.NoError(t, err)
	path := filepath.Join(root, "host.txt")
	require.NoError(t, os.WriteFile(path, []byte("stale\n"), 0o644))
	tx := fileTransaction{p: p}
	require.NoError(t, tx.snapshot(path))
	// Another tool changed the file after the snapshot, before the lock.
	require.NoError(t, os.WriteFile(path, []byte("read under lock\n"), 0o644))
	require.NoError(t, os.WriteFile(path, []byte("ethos wrote\n"), 0o644))
	require.NoError(t, tx.record(path, layout.FileEdit{
		Path: path, Changed: true, Existed: true,
		Before: []byte("read under lock\n"), After: []byte("ethos wrote\n"),
	}))
	err = errors.New("later failure")
	tx.finish(&err)
	assert.Equal(t, "read under lock\n", readFile(t, path), "rolled back to the locked read, not the stale snapshot")
}

// If the lock cannot be taken, rollback does not restore the file unlocked: it
// leaves the file and says so.
func TestRollbackLeavesAFileWhenItsLockCannotBeTaken(t *testing.T) {
	root := gitRepo(t)
	settings := filepath.Join(root, ".claude", "settings.json")
	lock := filepath.Join(root, ".claude", ".settings.json.punt-import.lock")
	failure := errors.New("refresh failed")
	_, err := EnableTo(root, root, Options{
		BeforeMarker: func(*Report, *AgentFiles) error {
			require.NoError(t, os.Remove(lock))
			require.NoError(t, os.Mkdir(lock, 0o755)) // cannot be opened as a lock
			return failure
		},
	})
	require.ErrorIs(t, err, failure)
	assert.Contains(t, err.Error(), "could not take its lock")
	assert.FileExists(t, settings, "the file is left, not restored without its lock")
}

// Two edits of one file must chain: the second read what the first wrote. If
// not, a peer wrote in between and the file is no longer ours to restore.
func TestRecordMarksAFileNotRestorableWhenTheChainBreaks(t *testing.T) {
	root := gitRepo(t)
	p, err := layout.NewRepository(root, root, layout.RecordBlame)
	require.NoError(t, err)
	path := filepath.Join(root, "host.txt")
	require.NoError(t, os.WriteFile(path, []byte("original\n"), 0o644))
	tx := fileTransaction{p: p}
	require.NoError(t, tx.snapshot(path))
	require.NoError(t, os.WriteFile(path, []byte("one\n"), 0o644))
	require.NoError(t, tx.record(path, layout.FileEdit{Path: path, Changed: true, Existed: true, Before: []byte("original\n"), After: []byte("one\n")}))
	// A peer wrote "peer", then our second edit read that and wrote "two".
	require.NoError(t, os.WriteFile(path, []byte("two\n"), 0o644))
	require.NoError(t, tx.record(path, layout.FileEdit{Path: path, Changed: true, Existed: true, Before: []byte("peer\n"), After: []byte("two\n")}))
	err = errors.New("later failure")
	tx.finish(&err)
	assert.Equal(t, "two\n", readFile(t, path), "the file a peer touched is left")
	assert.Contains(t, err.Error(), "another process wrote")
}

// A writer that changed nothing records nothing, so rollback cannot undo
// another process's write to that file.
func TestRecordIgnoresANoOpEdit(t *testing.T) {
	root := gitRepo(t)
	p, err := layout.NewRepository(root, root, layout.RecordBlame)
	require.NoError(t, err)
	path := filepath.Join(root, "host.txt")
	require.NoError(t, os.WriteFile(path, []byte("original\n"), 0o644))
	tx := fileTransaction{p: p}
	require.NoError(t, tx.snapshot(path))
	require.NoError(t, os.WriteFile(path, []byte("another tool\n"), 0o644))
	require.NoError(t, tx.record(path, layout.FileEdit{Path: path, Changed: false}))
	err = errors.New("later failure")
	tx.finish(&err)
	assert.Equal(t, "another tool\n", readFile(t, path))
	assert.NotContains(t, err.Error(), "restoring")
}

// A rule whose text is already in the exclude file does not make the path
// ignored when a later negation wins: the rule is appended again.
func TestExcludeRuleIsReappendedWhenANegationWins(t *testing.T) {
	root := gitRepo(t)
	exclude := filepath.Join(root, ".git", "info", "exclude")
	require.NoError(t, os.WriteFile(exclude, []byte("/CLAUDE.local.md\n!/CLAUDE.local.md\n"), 0o644))
	p, err := layout.NewRepository(root, root, layout.RecordBlame)
	require.NoError(t, err)
	require.NoError(t, ensureLocalExcludes(root, &fileTransaction{p: p}, "CLAUDE.local.md"))
	require.NoError(t, testhelpers.GitCommand("-C", root, "check-ignore", "-q", "--no-index", "CLAUDE.local.md").Run(),
		"CLAUDE.local.md must be ignored after the step: %q", readFile(t, exclude))
}

// The rename installed the exclude lines even though the sync failed, so the
// transaction must hold the edit for rollback.
func TestExcludeAppendIsRecordedWhenItsSyncFails(t *testing.T) {
	root := gitRepo(t)
	exclude := filepath.Join(root, ".git", "info", "exclude")
	require.NoError(t, os.WriteFile(exclude, []byte("# mine\n"), 0o644))
	p, err := layout.NewRepository(root, root, layout.RecordBlame)
	require.NoError(t, err)
	syncExclude = func(layout.Policy, string) error { return errors.New("injected sync failure") }
	t.Cleanup(func() { syncExclude = layout.SyncRepositoryDestination })
	tx := fileTransaction{p: p}
	err = ensureLocalExcludes(root, &tx, "CLAUDE.local.md")
	require.ErrorContains(t, err, "injected sync failure")
	assert.Contains(t, readFile(t, exclude), "/CLAUDE.local.md", "the rename happened")
	tx.finish(&err)
	assert.Equal(t, "# mine\n", readFile(t, exclude), "rollback restores what was read")
}

// A failure partway through a plain disable rolls the whole disable back, not
// only an opt-out one.
func TestFailedPlainDisableRollsBackEverything(t *testing.T) {
	root := gitRepo(t)
	_, err := Enable(root)
	require.NoError(t, err)
	hooks := filepath.Join(root, ".git", "hooks")
	require.NoError(t, os.WriteFile(filepath.Join(hooks, "commit-msg"), []byte("#!/bin/sh\ncat <<'END'\n"), 0o755))
	host := readFile(t, filepath.Join(root, "CLAUDE.md"))
	settings := readFile(t, filepath.Join(root, ".claude", "settings.json"))
	_, err = Disable(root, false)
	require.Error(t, err)
	assert.True(t, exists(filepath.Join(root, markerRel)), "marker was not restored")
	assert.Equal(t, host, readFile(t, filepath.Join(root, "CLAUDE.md")), "the import line was not restored")
	assert.Equal(t, settings, readFile(t, filepath.Join(root, ".claude", "settings.json")))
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

// A hook that is a link to something Unchain leaves alone (a device) is not
// ours to snapshot or restore, and must not stop the user from leaving.
func TestDisableIgnoresAHookLinkedToADevice(t *testing.T) {
	root := gitRepo(t)
	_, err := Enable(root)
	require.NoError(t, err)
	hook := filepath.Join(root, ".git", "hooks", "pre-commit")
	require.NoError(t, os.RemoveAll(hook))
	require.NoError(t, os.Symlink(os.DevNull, hook))
	_, err = Disable(root, false)
	require.NoError(t, err)
	target, err := os.Readlink(hook)
	require.NoError(t, err)
	assert.Equal(t, os.DevNull, target, "the link is left as it was")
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

func TestPersonalDisableWarnsWhenLockExcludeFails(t *testing.T) {
	root := gitRepo(t)
	require.NoError(t, os.WriteFile(filepath.Join(root, ".gitignore"), []byte(".punt-labs/local/\nCLAUDE.local.md\n.claude/settings.local.json\n"), 0o644))
	_, err := EnableLocal(root, false)
	require.NoError(t, err)
	// Readable but not writable: git still works, the lock rules cannot be added.
	info := filepath.Join(root, ".git", "info")
	require.NoError(t, os.WriteFile(filepath.Join(info, "exclude"), nil, 0o644)) // rules pending again
	require.NoError(t, os.Chmod(info, 0o555))
	t.Cleanup(func() { _ = os.Chmod(info, 0o755) })
	if f, err := os.OpenFile(filepath.Join(info, "probe"), os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
		_ = f.Close()
		t.Skip("directory permissions are not enforced for this user")
	}
	rep, err := DisableLocal(root)
	require.NoError(t, err, "a lock that cannot be excluded must not trap the user in an enabled repo")
	assert.False(t, exists(filepath.Join(root, resolve.LocalEnabledFile)), "the marker is withdrawn")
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

func TestFailedOptOutDisableLeavesTheLocksIgnored(t *testing.T) {
	root := gitRepo(t)
	_, err := Enable(root)
	require.NoError(t, err)
	require.NoError(t, os.Mkdir(filepath.Join(root, ".punt-labs", "ethos", "opt-out"), 0o755))
	_, err = DisableTo(root, root, false, true)
	require.Error(t, err)
	assert.FileExists(t, filepath.Join(root, ".CLAUDE.md.punt-import.lock"))
	assert.FileExists(t, filepath.Join(root, ".claude", ".settings.json.punt-import.lock"))
	assert.NotContains(t, status(t, root), "punt-import.lock", "the locks are not in git status")
}

// settings.json absent when disable starts: a peer creates it before a later
// step fails. Rollback must not delete the peer's file.
func TestRollbackKeepsAPeersNewSettingsFile(t *testing.T) {
	root := t.TempDir()
	p, err := layout.NewRepository(root, root, layout.RecordBlame)
	require.NoError(t, err)
	settings := filepath.Join(root, ".claude", "settings.json")
	tx := fileTransaction{p: p}
	require.NoError(t, tx.snapshot(settings))

	_, _, edit, err := claudesettings.DeregisterEdit(root, nil, nil, p)
	require.NoError(t, err)
	require.NoError(t, tx.recordApplied(settings, edit, nil))
	// a peer creates settings.json after disable looked, before a later step fails
	require.NoError(t, os.MkdirAll(filepath.Dir(settings), 0o755))
	require.NoError(t, os.WriteFile(settings, []byte("{\"peer\":true}\n"), 0o644))

	cause := errors.New("a later step failed")
	tx.finish(&cause)
	data, rerr := os.ReadFile(settings)
	require.NoError(t, rerr, "the peer's file was deleted by rollback")
	assert.Equal(t, "{\"peer\":true}\n", string(data))
}

func TestWriteMarkerDoesNotClaimAPeersMarker(t *testing.T) {
	root := t.TempDir()
	marker := filepath.Join(root, markerRel)
	beforeMarkerCreate = func() { require.NoError(t, os.WriteFile(marker, nil, 0o644)) }
	t.Cleanup(func() { beforeMarkerCreate = func() {} })
	created, err := writeMarker(root)
	require.NoError(t, err)
	assert.False(t, created, "another process wrote the marker")
}

func TestWriteMarkerReturnsTheRealCauseOfAnUnusableMarker(t *testing.T) {
	root := t.TempDir()
	marker := filepath.Join(root, markerRel)
	beforeMarkerCreate = func() { require.NoError(t, os.Mkdir(marker, 0o755)) }
	t.Cleanup(func() { beforeMarkerCreate = func() {} })
	_, err := writeMarker(root)
	require.Error(t, err)
	_, cause := resolve.EnabledMarker(root)
	require.Error(t, cause)
	assert.Contains(t, err.Error(), cause.Error(), "the real cause is in the error")
}

// A CLAUDE.md that links to a file in its own directory that does not exist
// yet is valid (TED-15 writes it): enable creates the target and disable, which
// snapshots the host first, completes and removes the import.
func TestEnableAndDisableThroughADanglingHostLink(t *testing.T) {
	dir := gitRepo(t)
	require.NoError(t, os.Symlink("AGENTS.md", filepath.Join(dir, "CLAUDE.md")))

	_, err := Enable(dir)
	require.NoError(t, err, "enable through a link to a missing in-checkout file")
	data, err := os.ReadFile(filepath.Join(dir, "AGENTS.md"))
	require.NoError(t, err)
	assert.Contains(t, string(data), CanonicalImport)

	_, err = Disable(dir, false)
	require.NoError(t, err, "disable must complete")
	data, err = os.ReadFile(filepath.Join(dir, "AGENTS.md"))
	require.NoError(t, err)
	assert.NotContains(t, string(data), CanonicalImport)
	got, err := os.Readlink(filepath.Join(dir, "CLAUDE.md"))
	require.NoError(t, err)
	assert.Equal(t, "AGENTS.md", got, "the link is untouched")
}

func TestDisableWithAnAbsentLinkTargetCompletes(t *testing.T) {
	dir := gitRepo(t)
	_, err := Enable(dir)
	require.NoError(t, err)
	require.NoError(t, os.Symlink("AGENTS.md", filepath.Join(dir, "CLAUDE.md.new")))
	require.NoError(t, os.Remove(filepath.Join(dir, "CLAUDE.md")))
	require.NoError(t, os.Rename(filepath.Join(dir, "CLAUDE.md.new"), filepath.Join(dir, "CLAUDE.md")))
	_, err = Disable(dir, false)
	require.NoError(t, err, "disable with a host link to a missing file")
}

// No marker when disable looks: a peer enables the repository before a later
// step fails. Rollback must not delete the peer's marker.
func TestDisableRollbackKeepsAPeersMarker(t *testing.T) {
	dir := gitRepo(t)
	hooksDir := filepath.Join(dir, ".git", "hooks")
	_, err := Enable(dir)
	require.NoError(t, err)
	marker := filepath.Join(dir, markerRel)
	require.NoError(t, os.Remove(marker))
	// A commit-msg hook ethos cannot unchain makes the hook step fail.
	require.NoError(t, os.WriteFile(filepath.Join(hooksDir, "commit-msg"), []byte("#!/bin/sh\ncat <<'END'\n"), 0o755))
	afterMarkerRemoved = func() { require.NoError(t, os.WriteFile(marker, nil, 0o644)) }
	t.Cleanup(func() { afterMarkerRemoved = func() {} })

	_, err = DisableTo(dir, dir, false, true)
	require.Error(t, err, "the hook step fails")
	assert.FileExists(t, marker, "the peer's marker survives the rollback")
}

// The target's own sibling lock is taken now too; it must stay out of git
// status like the host's.
func TestEnableThroughAHostLinkIgnoresTheTargetsLock(t *testing.T) {
	dir := gitRepo(t)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte("# a\n"), 0o644))
	require.NoError(t, os.Symlink("AGENTS.md", filepath.Join(dir, "CLAUDE.md")))
	_, err := Enable(dir)
	require.NoError(t, err)
	assert.FileExists(t, filepath.Join(dir, ".AGENTS.md.punt-import.lock"))
	out := gitOutput(t, dir, "status", "--porcelain", "--untracked-files=all")
	assert.NotContains(t, out, "punt-import.lock", "the target's lock is not offered to git")
}

// A peer tool (vox enable --scope project) adds its import to CLAUDE.md under
// the sibling lock after disable snapshots it. Disable then fails before it
// touches CLAUDE.md. Rollback must not put the old bytes back over the peer.
func TestDisableRollbackKeepsAPeersHostEdit(t *testing.T) {
	dir := gitRepo(t)
	_, err := Enable(dir)
	require.NoError(t, err)
	settings := filepath.Join(dir, ".claude", "settings.json")
	require.NoError(t, os.WriteFile(settings, []byte("not json"), 0o644))
	const peer = "@.punt-labs/vox/CLAUDE.md"
	afterDisableSnapshot = func() {
		_, perr := claudemd.Register(filepath.Join(dir, "CLAUDE.md"), peer)
		require.NoError(t, perr)
	}
	t.Cleanup(func() { afterDisableSnapshot = func() {} })

	_, err = DisableTo(dir, dir, false, true)
	require.Error(t, err, "the settings edit fails")
	assert.Contains(t, readFile(t, filepath.Join(dir, "CLAUDE.md")), peer, "the peer's import survives the rollback")
	assert.Contains(t, readFile(t, filepath.Join(dir, "CLAUDE.md")), CanonicalImport, "ethos's own line was never touched")
}

// Rollback restores only what this run wrote. A peer's edit to a file disable
// snapshotted but never reached survives a failed disable: a hook, the marker.
func TestDisableRollbackKeepsAPeersHookAndMarkerEdits(t *testing.T) {
	dir := gitRepo(t)
	_, err := Enable(dir)
	require.NoError(t, err)
	settings := filepath.Join(dir, ".claude", "settings.json")
	require.NoError(t, os.WriteFile(settings, []byte("not json"), 0o644))
	hook := filepath.Join(dir, ".git", "hooks", "pre-commit")
	marker := filepath.Join(dir, markerRel)
	hookBytes, err := os.ReadFile(hook)
	require.NoError(t, err)
	peerHook := append(append([]byte{}, hookBytes...), []byte("echo peer\n")...)
	afterDisableSnapshot = func() {
		require.NoError(t, os.WriteFile(hook, peerHook, 0o755))
		require.NoError(t, os.WriteFile(marker, []byte("peer\n"), 0o644))
	}
	t.Cleanup(func() { afterDisableSnapshot = func() {} })

	_, err = DisableTo(dir, dir, false, true)
	require.Error(t, err, "the settings edit fails")
	assert.Equal(t, string(peerHook), readFile(t, hook), "the peer's hook edit survives")
	assert.Equal(t, "peer\n", readFile(t, marker), "the peer's marker edit survives")
}

// The .gitignore rollback of a failed rule check restores only the bytes this
// run wrote: another tool's rule added in between stays.
func TestRepairGitignoreRollbackKeepsAPeersRule(t *testing.T) {
	root := gitRepo(t)
	ignore := filepath.Join(root, ".gitignore")
	require.NoError(t, os.WriteFile(ignore, []byte(legacyGitignoreMarker+"\n.punt-labs/ethos/missions/*/log.jsonl\n"), 0o644))
	require.NoError(t, os.MkdirAll(filepath.Join(root, ".punt-labs"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, ".punt-labs", ".gitignore"), []byte("!local/\n"), 0o644))
	p, err := layout.NewRepository(root, root, layout.RecordBlame)
	require.NoError(t, err)
	io := defaultGitignoreIO()
	rename := io.rename
	renames := 0
	io.rename = func(from, to string) error {
		renames++
		if err := rename(from, to); err != nil || renames > 1 {
			return err
		}
		f, err := os.OpenFile(ignore, os.O_APPEND|os.O_WRONLY, 0)
		require.NoError(t, err)
		_, err = f.WriteString("# vox\n.punt-labs/vox/local/\n")
		require.NoError(t, err)
		return f.Close()
	}
	_, _, err = repairGitignoreWithIO(root, p, io)
	require.Error(t, err)
	assert.Contains(t, readFile(t, ignore), ".punt-labs/vox/local/", "the peer's rule survives the rollback")
}

// Rollback of a link's target takes the target's sibling lock as well: it does
// not finish while a peer holds that lock.
func TestRollbackWaitsForTheLinkTargetsLock(t *testing.T) {
	dir := gitRepo(t)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte("# a\n"), 0o644))
	require.NoError(t, os.Symlink("AGENTS.md", filepath.Join(dir, "CLAUDE.md")))
	_, err := Enable(dir)
	require.NoError(t, err)
	target := filepath.Join(dir, "AGENTS.md")
	hooksDir := filepath.Join(dir, ".git", "hooks")
	require.NoError(t, os.WriteFile(filepath.Join(hooksDir, "commit-msg"), []byte("#!/bin/sh\ncat <<'END'\n"), 0o755))

	held := make(chan struct{})
	released := make(chan time.Time, 1)
	afterMarkerRemoved = func() {
		// The host edit is done; a peer now takes the target's lock for 300ms.
		go func() {
			_ = claudemd.WithLock(target, func() error {
				close(held)
				time.Sleep(300 * time.Millisecond)
				released <- time.Now()
				return nil
			})
		}()
		<-held
	}
	t.Cleanup(func() { afterMarkerRemoved = func() {} })
	_, err = DisableTo(dir, dir, false, true)
	returned := time.Now()
	require.Error(t, err, "the hook step fails and rolls back")
	assert.False(t, returned.Before(<-released), "rollback waited for the target's lock")
}

// A peer creates the settings file after the snapshot found it absent. The
// rollback target is the peer's file, mode included: restoring its bytes with
// the default mode would widen a 0600 file.
func TestRecordTakesTheModeItSawUnderTheLock(t *testing.T) {
	root := gitRepo(t)
	p, err := layout.NewRepository(root, root, layout.RecordBlame)
	require.NoError(t, err)
	path := filepath.Join(root, "settings.json")
	tx := fileTransaction{p: p}
	require.NoError(t, tx.snapshot(path)) // absent
	require.NoError(t, os.WriteFile(path, []byte("peer\n"), 0o600))
	require.NoError(t, os.WriteFile(path, []byte("ethos\n"), 0o600))
	require.NoError(t, os.Chmod(path, 0o644)) // the rewrite widened it
	require.NoError(t, tx.record(path, layout.FileEdit{
		Path: path, Changed: true, Existed: true, Mode: 0o600,
		Before: []byte("peer\n"), After: []byte("ethos\n"),
	}))
	err = errors.New("later failure")
	tx.finish(&err)
	assert.Equal(t, "peer\n", readFile(t, path))
	info, serr := os.Stat(path)
	require.NoError(t, serr)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
}

// Personal disable finds no enabled marker to remove; a peer then enables this
// checkout and a later write fails. The marker is the peer's, not a file this
// run removed, so the rollback leaves it.
func TestDisableLocalRollbackKeepsAPeersEnabledMarker(t *testing.T) {
	dir := gitRepo(t)
	_, err := Enable(dir) // shared marker: personal disable writes the disabled marker
	require.NoError(t, err)
	on := filepath.Join(dir, resolve.LocalEnabledFile)
	off := filepath.Join(dir, resolve.LocalDisabledFile)
	afterLocalMarkerRemoved = func() {
		require.NoError(t, os.MkdirAll(filepath.Dir(on), 0o755))
		require.NoError(t, os.WriteFile(on, nil, 0o644))
		require.NoError(t, os.MkdirAll(off, 0o755)) // the disabled marker cannot be written
	}
	t.Cleanup(func() { afterLocalMarkerRemoved = func() {} })

	_, err = DisableLocal(dir)
	require.Error(t, err, "writing the disabled marker fails")
	assert.FileExists(t, on, "the peer's marker survives the rollback")
}

// A peer adds its own import to CLAUDE.md after ethos added its line; enable
// then fails. The rollback removes only ethos's line, with the same code
// disable uses, and keeps the peer's.
func TestEnableRollbackRemovesOnlyItsOwnImportLine(t *testing.T) {
	dir := gitRepo(t)
	const peer = "@.punt-labs/vox/CLAUDE.md"
	host := filepath.Join(dir, "CLAUDE.md")
	_, err := EnableTo(dir, dir, Options{BeforeMarker: func(_ *Report, _ *AgentFiles) error {
		_, perr := claudemd.Register(host, peer)
		require.NoError(t, perr)
		return errors.New("later step fails")
	}})
	require.Error(t, err)
	got := readFile(t, host)
	assert.Contains(t, got, peer, "the peer's import stays")
	assert.NotContains(t, got, CanonicalImport, "ethos's own import is gone")
}

// A peer edits a hook after ethos wrote it and before the run records what it
// wrote. The record holds the bytes ethos wrote, not a re-read of the file, so
// a later failure leaves the peer's hook alone.
func TestRollbackKeepsAPeersHookEditMadeRightAfterTheWrite(t *testing.T) {
	dir := gitRepo(t)
	hook := filepath.Join(dir, ".git", "hooks", "pre-commit")
	afterHooksWritten = func() {
		f, err := os.OpenFile(hook, os.O_APPEND|os.O_WRONLY, 0)
		require.NoError(t, err)
		_, err = f.WriteString("# peer line\n")
		require.NoError(t, err)
		require.NoError(t, f.Close())
	}
	t.Cleanup(func() { afterHooksWritten = func() {} })

	_, err := EnableTo(dir, dir, Options{BeforeMarker: func(*Report, *AgentFiles) error {
		return errors.New("later step fails")
	}})
	require.Error(t, err)
	assert.Contains(t, readFile(t, hook), "# peer line", "the peer's edit survives the rollback")
}

// The agent-definition files a BeforeMarker callback writes are recorded from
// the bytes it reports, never read back. A peer edits one after the write; a
// later failure rolls back, and the peer's bytes survive.
func TestRollbackKeepsAPeersEditToAnAgentFileTheCallbackWrote(t *testing.T) {
	dir := gitRepo(t)
	agent := filepath.Join(dir, ".claude", "agents", "worker.md")
	_, err := EnableTo(dir, dir, Options{BeforeMarker: func(_ *Report, files *AgentFiles) error {
		require.NoError(t, files.Snapshot(agent))
		require.NoError(t, os.MkdirAll(filepath.Dir(agent), 0o755))
		require.NoError(t, os.WriteFile(agent, []byte("generated\n"), 0o644))
		files.Wrote(agent, []byte("generated\n"), 0o644)
		// A peer edits the file after it was written and before the run ends.
		require.NoError(t, os.WriteFile(agent, []byte("generated\npeer edit\n"), 0o644))
		return errors.New("later step fails")
	}})
	require.Error(t, err)
	assert.Equal(t, "generated\npeer edit\n", readFile(t, agent), "the peer's bytes survive")
}

// A host edit whose install location could not be verified is reported by the
// rollback, not forgotten: the error names the file and the reason.
func TestRollbackReportsAnUnverifiedInstall(t *testing.T) {
	dir := gitRepo(t)
	host := filepath.Join(dir, "CLAUDE.md")
	require.NoError(t, os.WriteFile(host, []byte("# host\n"), 0o644))
	p, perr := layout.NewRepository(dir, dir, layout.RecordBlame)
	require.NoError(t, perr)
	tx := &fileTransaction{p: p}
	require.NoError(t, tx.snapshot(host))
	require.NoError(t, tx.record(host, layout.FileEdit{Path: host, Changed: true, Unverified: true, Existed: true,
		Before: []byte("# host\n"), After: []byte("# host\n@x\n")}))
	cause := errors.New("later step fails")
	tx.finish(&cause)
	assert.Contains(t, cause.Error(), "left "+host+" as is: install location unverified")
}

// The mode the transaction expects to find is the mode the writer installed,
// returned from inside its locked edit. A peer's chmod after the writer
// released the lock is not ethos's mode, so rollback leaves the file.
func TestRecordTakesTheInstalledModeFromTheWriterNotFromAReadBack(t *testing.T) {
	root := physicalTempDir(t)
	gitRun(t, root, "init", "-q")
	p, err := layout.NewRepository(root, root, layout.RecordBlame)
	require.NoError(t, err)
	host := filepath.Join(root, "CLAUDE.local.md")
	require.NoError(t, os.WriteFile(host, []byte("mine\n"), 0o644))
	tx := fileTransaction{p: p}
	require.NoError(t, tx.snapshotShared(host))
	edit, err := claudemd.RegisterEdit(host, "@a.md", claudemd.WithRepository(p))
	require.NoError(t, err)
	require.NoError(t, os.Chmod(host, 0o600)) // a peer, after the lock was released
	require.NoError(t, tx.recordApplied(host, edit, nil))

	failure := errors.New("later failure")
	tx.finish(&failure)
	assert.Contains(t, readFile(t, host), "@a.md", "rollback overwrote a file whose mode a peer changed")
	assert.Contains(t, failure.Error(), "changed after ethos wrote it")
	info, serr := os.Stat(host)
	require.NoError(t, serr)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm(), "the peer's mode is kept")
}

// Consecutive edits of one file must agree on its mode as well as its bytes: a
// peer chmod between them is an intervening change.
func TestRecordTreatsAModeChangeBetweenEditsAsAPeerWrite(t *testing.T) {
	root := physicalTempDir(t)
	gitRun(t, root, "init", "-q")
	p, err := layout.NewRepository(root, root, layout.RecordBlame)
	require.NoError(t, err)
	host := filepath.Join(root, "CLAUDE.local.md")
	require.NoError(t, os.WriteFile(host, []byte("mine\n"), 0o644))
	tx := fileTransaction{p: p}
	require.NoError(t, tx.snapshotShared(host))
	e1, err := claudemd.RegisterEdit(host, "@a.md", claudemd.WithRepository(p))
	require.NoError(t, err)
	require.NoError(t, tx.recordApplied(host, e1, nil))
	require.NoError(t, os.Chmod(host, 0o600))
	e2, err := claudemd.RegisterEdit(host, "@b.md", claudemd.WithRepository(p))
	require.NoError(t, err)
	require.NoError(t, tx.recordApplied(host, e2, nil))

	failure := errors.New("later failure")
	tx.finish(&failure)
	assert.Contains(t, failure.Error(), "another process wrote it between two edits")
	assert.Contains(t, readFile(t, host), "@b.md", "rollback overwrote a file a peer changed between edits")
}

// Import-only rollback removes the line from the file ethos wrote. A host link
// repointed since resolves to a second file this run never wrote; its import is
// left alone and the error says why.
func TestImportRollbackLeavesASecondTargetOfARepointedLink(t *testing.T) {
	root := physicalTempDir(t)
	gitRun(t, root, "init", "-q")
	p, err := layout.NewRepository(root, root, layout.RecordBlame)
	require.NoError(t, err)
	a, b := filepath.Join(root, "a.md"), filepath.Join(root, "b.md")
	host := filepath.Join(root, "CLAUDE.local.md")
	require.NoError(t, os.WriteFile(a, []byte("a\n"), 0o644))
	require.NoError(t, os.WriteFile(b, []byte("b\n@a.md\n"), 0o644)) // a pre-existing import of the same line
	if err := os.Symlink("a.md", host); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	tx := fileTransaction{p: p}
	require.NoError(t, tx.snapshotShared(host))
	edit, err := claudemd.RegisterEdit(host, "@a.md", claudemd.WithRepository(p))
	require.NoError(t, err)
	require.Equal(t, a, edit.Path)
	require.NoError(t, tx.recordImport(host, "@a.md", edit, nil))

	// A peer edits a.md, so the rollback takes the import-only path, and the
	// link is repointed to b.md.
	require.NoError(t, os.WriteFile(a, []byte(readFile(t, a)+"peer\n"), 0o644))
	require.NoError(t, os.Remove(host))
	require.NoError(t, os.Symlink("b.md", host))

	failure := errors.New("later failure")
	tx.finish(&failure)
	assert.Equal(t, "b\n@a.md\n", readFile(t, b), "the import in a file ethos never wrote was removed")
	assert.Contains(t, failure.Error(), a)
}

// Another tool's personal files that ethos's exclude rules protect keep their
// rules when ethos rolls back: vox enable may have written CLAUDE.local.md and
// settings.local.json relying on the rules ethos added, without touching the
// exclude file itself.
func TestRollbackKeepsExcludeRulesThatProtectAPeersPersonalFiles(t *testing.T) {
	root := gitRepo(t)
	p, err := layout.NewRepository(root, root, layout.RecordBlame)
	require.NoError(t, err)
	exclude := filepath.Join(root, ".git", "info", "exclude")
	before := readFile(t, exclude)
	tx := fileTransaction{p: p}
	require.NoError(t, ensureLocalExcludes(root, &tx, "CLAUDE.local.md", ".claude/settings.local.json"))
	require.Contains(t, readFile(t, exclude), "/CLAUDE.local.md\n")

	// The peer writes its personal files after ethos added the rules.
	require.NoError(t, os.WriteFile(filepath.Join(root, "CLAUDE.local.md"), []byte("@.punt-labs/vox/CLAUDE.md\n"), 0o644))
	require.NoError(t, os.MkdirAll(filepath.Join(root, ".claude"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, ".claude", "settings.local.json"), []byte("{}\n"), 0o644))

	failure := errors.New("later failure")
	tx.finish(&failure)
	got := readFile(t, exclude)
	assert.Contains(t, got, "/CLAUDE.local.md\n", "the peer's file lost its rule")
	assert.Contains(t, got, "/.claude/settings.local.json\n", "the peer's file lost its rule")
	assert.True(t, strings.HasPrefix(got, before), "the original lines are intact: %q", got)
}

// With no personal file present afterwards, the rules are rolled back as before.
func TestRollbackDropsExcludeRulesWhoseFilesAreGone(t *testing.T) {
	root := gitRepo(t)
	p, err := layout.NewRepository(root, root, layout.RecordBlame)
	require.NoError(t, err)
	exclude := filepath.Join(root, ".git", "info", "exclude")
	tx := fileTransaction{p: p}
	require.NoError(t, ensureLocalExcludes(root, &tx, "CLAUDE.local.md"))
	failure := errors.New("later failure")
	tx.finish(&failure)
	assert.NotContains(t, readFile(t, exclude), "/CLAUDE.local.md\n")
}
