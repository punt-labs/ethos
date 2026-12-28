package enable

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/punt-labs/ethos/v4/internal/claudemd"
	"github.com/punt-labs/ethos/v4/internal/layout"
	"github.com/punt-labs/ethos/v4/internal/resolve"
	"github.com/punt-labs/ethos/v4/internal/testhelpers"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TED-9: a repeat enable reports the marker as already there and does not
// rewrite it.
func TestRepeatPersonalEnableReportsTheMarkerAlready(t *testing.T) {
	root := gitRepo(t)
	require.NoError(t, os.WriteFile(filepath.Join(root, ".gitignore"), []byte(".punt-labs/local/\nCLAUDE.local.md\n.claude/settings.local.json\n"), 0o644))
	rep, err := EnableLocal(root, false)
	require.NoError(t, err)
	assert.Equal(t, "done", markerStatus(t, rep))
	marker := filepath.Join(root, resolve.LocalEnabledFile)
	before, err := os.Stat(marker)
	require.NoError(t, err)
	rep, err = EnableLocal(root, false)
	require.NoError(t, err)
	assert.Equal(t, "already", markerStatus(t, rep))
	after, err := os.Stat(marker)
	require.NoError(t, err)
	assert.True(t, os.SameFile(before, after), "the marker was replaced")
	assert.Equal(t, before.ModTime(), after.ModTime())
}

func markerStatus(t *testing.T, rep *Report) string {
	t.Helper()
	for _, s := range rep.Steps {
		if s.Step == "marker" {
			return s.Status
		}
	}
	t.Fatal("no marker step in the report")
	return ""
}

// ExcludeLocalZone writes the rule to the exclude file of the git directory
// worktrees share, so a linked worktree's local zone is ignored too, and no
// tracked file is written.
func TestExcludeLocalZoneUsesTheSharedGitDirectory(t *testing.T) {
	dir := gitRepo(t)
	gitRun(t, dir, "commit", "-q", "--allow-empty", "-m", "init")
	wt := filepath.Join(physicalTempDir(t), "wt")
	gitRun(t, dir, "worktree", "add", "-q", wt)
	p, err := layout.NewRepository(dir, wt, layout.RecordBlame)
	require.NoError(t, err)
	_, err = ExcludeLocalZone(context.Background(), wt, p)
	require.NoError(t, err)
	exclude := readFile(t, filepath.Join(dir, ".git", "info", "exclude"))
	assert.Contains(t, exclude, "/.punt-labs/local/")
	require.NoError(t, testhelpers.GitCommand("-C", wt, "check-ignore", "-q", ".punt-labs/local/quarry/x").Run())
	require.NoError(t, testhelpers.GitCommand("-C", dir, "check-ignore", "-q", ".punt-labs/local/quarry/x").Run())
	assert.NoFileExists(t, filepath.Join(wt, ".gitignore"))
	assert.NoFileExists(t, filepath.Join(dir, ".gitignore"))
}

// A rule that ignores only dot files under the zone does not ignore the zone:
// the directory rule is still written, and an ordinary file name is ignored.
func TestExcludeLocalZoneChecksTheDirectoryNotADotFile(t *testing.T) {
	root := gitRepo(t)
	require.NoError(t, os.WriteFile(filepath.Join(root, ".gitignore"), []byte(".punt-labs/local/.*\n"), 0o644))
	p, err := layout.NewRepository(root, root, layout.RecordBlame)
	require.NoError(t, err)
	changed, err := ExcludeLocalZone(context.Background(), root, p)
	require.NoError(t, err)
	assert.True(t, changed)
	require.NoError(t, testhelpers.GitCommand("-C", root, "check-ignore", "-q", ".punt-labs/local/quarry/capture.txt").Run())
	changed, err = ExcludeLocalZone(context.Background(), root, p)
	require.NoError(t, err)
	assert.False(t, changed, "a second run writes nothing")
}

func TestPersonalEnablementPreservesSharedIntegration(t *testing.T) {
	// The personal guide lists this machine's templates; give it none.
	t.Setenv("HOME", t.TempDir())
	root := gitRepo(t)
	path := func(rel string) string { return filepath.Join(root, rel) }
	require.NoError(t, os.WriteFile(path(".gitignore"), []byte(".punt-labs/local/\nCLAUDE.local.md\n.claude/settings.local.json\n"), 0o644))
	_, err := EnableLocal(root, false)
	require.NoError(t, err)
	require.FileExists(t, path(resolve.LocalEnabledFile))
	require.NoFileExists(t, path(resolve.ProjectEnabledFile))
	require.FileExists(t, path(localSettings))
	require.FileExists(t, path(localHost))

	custom := []byte("custom personal guide\n")
	require.NoError(t, os.WriteFile(path(localGuide), custom, 0o644))
	_, err = EnableLocal(root, false)
	require.NoError(t, err)
	got, err := os.ReadFile(path(localGuide))
	require.NoError(t, err)
	assert.Equal(t, custom, got)
	_, err = EnableLocal(root, true)
	require.NoError(t, err)
	got, err = os.ReadFile(path(localGuide))
	require.NoError(t, err)
	assert.Equal(t, builtinGuide(t), got)

	_, err = DisableLocal(root)
	require.NoError(t, err)
	require.NoFileExists(t, path(resolve.LocalEnabledFile))
	require.FileExists(t, path(localGuide))
	_, err = Enable(root)
	require.NoError(t, err)
	_, err = DisableLocal(root)
	require.NoError(t, err)
	require.FileExists(t, path(resolve.LocalDisabledFile))
	require.FileExists(t, path(resolve.ProjectEnabledFile))
	_, err = EnableLocal(root, false)
	require.NoError(t, err)
	require.NoFileExists(t, path(resolve.LocalDisabledFile))
	require.NoFileExists(t, path(resolve.LocalEnabledFile))

	_, err = DisableTo(root, root, false, true)
	require.NoError(t, err)
	require.FileExists(t, path(resolve.ProjectOptOutFile))
	_, err = EnableLocal(root, false)
	require.ErrorContains(t, err, resolve.ProjectOptOutFile)
	_, err = EnableTo(root, root, Options{ClearOptOut: true})
	require.NoError(t, err)
	require.NoFileExists(t, path(resolve.ProjectOptOutFile))
	require.FileExists(t, path(resolve.ProjectEnabledFile))
}

func TestPersonalEnableHonorsCloneLocalIgnoreRules(t *testing.T) {
	for _, source := range []string{".git/info/exclude", "core.excludesFile"} {
		t.Run(source, func(t *testing.T) {
			root := gitRepo(t)
			path := filepath.Join(root, ".git", "info", "exclude")
			if source == "core.excludesFile" {
				path = filepath.Join(t.TempDir(), "exclude")
				cmd := exec.Command("git", "-C", root, "config", source, path)
				require.NoError(t, cmd.Run())
			}
			require.NoError(t, os.WriteFile(path, []byte(".punt-labs/local/\nCLAUDE.local.md\n.claude/settings.local.json\n"), 0o644))
			_, err := EnableLocal(root, false)
			require.NoError(t, err)
			require.FileExists(t, filepath.Join(root, resolve.LocalEnabledFile))
			require.NoFileExists(t, filepath.Join(root, ".gitignore"))
		})
	}
}

func TestPersonalEnableKeepsLocksIgnoredWithFileSpecificRules(t *testing.T) {
	root := gitRepo(t)
	ignore := "/.punt-labs/local/ethos/CLAUDE.md\n/.punt-labs/local/ethos/enabled\n/.punt-labs/local/ethos/disabled\n/CLAUDE.local.md\n/.claude/settings.local.json\n"
	require.NoError(t, os.WriteFile(filepath.Join(root, ".gitignore"), []byte(ignore), 0o644))
	gitRun(t, root, "add", ".gitignore")
	_, err := EnableLocal(root, false)
	require.NoError(t, err)
	cmd := exec.Command("git", "-C", root, "ls-files", "--others", "--exclude-standard")
	out, err := cmd.Output()
	require.NoError(t, err)
	assert.Empty(t, string(out))
	assert.Equal(t, ignore, readFile(t, filepath.Join(root, ".gitignore")))
}

func TestPersonalEnablementRejectsTrackedTargets(t *testing.T) {
	root := gitRepo(t)
	require.NoError(t, os.WriteFile(filepath.Join(root, ".gitignore"), []byte(".punt-labs/local/\nCLAUDE.local.md\n.claude/settings.local.json\n"), 0o644))
	file := filepath.Join(root, localHost)
	original := []byte("tracked user instructions")
	require.NoError(t, os.WriteFile(file, original, 0o644))
	gitRun(t, root, "add", "-f", localHost)
	_, err := EnableLocal(root, false)
	require.ErrorContains(t, err, "tracked by git")
	_, err = DisableLocal(root)
	require.ErrorContains(t, err, "tracked by git")
	got, err := os.ReadFile(file)
	require.NoError(t, err)
	assert.Equal(t, original, got)
}

func TestFreshPersonalEnableUsesCloneExcludesWithoutTrackedChurn(t *testing.T) {
	root := gitRepo(t)
	exclude := filepath.Join(root, ".git", "info", "exclude")
	require.NoError(t, os.WriteFile(exclude, []byte("/personal-backup"), 0o644))
	_, err := EnableLocal(root, false)
	require.NoError(t, err)
	require.FileExists(t, filepath.Join(root, resolve.LocalEnabledFile))
	require.NoFileExists(t, filepath.Join(root, ".gitignore"))
	before := readFile(t, exclude)
	assert.True(t, strings.HasPrefix(before, "/personal-backup\n"))
	_, err = EnableLocal(root, false)
	require.NoError(t, err)
	assert.Equal(t, before, readFile(t, exclude))
	cmd := exec.Command("git", "-C", root, "status", "--porcelain")
	out, err := cmd.Output()
	require.NoError(t, err)
	assert.Empty(t, string(out))
}

func TestPersonalEnableRollsBackWhenMarkerIsInvalid(t *testing.T) {
	root := gitRepo(t)
	path := func(rel string) string { return filepath.Join(root, rel) }
	require.NoError(t, os.WriteFile(path(".gitignore"), []byte(".punt-labs/local/\nCLAUDE.local.md\n.claude/settings.local.json\n"), 0o644))
	require.NoError(t, os.MkdirAll(path(resolve.LocalEnabledFile), 0o755))
	require.NoError(t, os.MkdirAll(path(".claude"), 0o755))
	originals := map[string]string{
		localHost:     "Personal instructions.\n",
		localGuide:    "Custom guide.\n",
		localSettings: "{\"permissions\":{\"allow\":[\"Bash(example:*)\"]}}\n",
	}
	for name, data := range originals {
		require.NoError(t, os.WriteFile(path(name), []byte(data), 0o640))
	}
	_, err := EnableLocal(root, true)
	require.ErrorContains(t, err, resolve.LocalEnabledFile)
	require.DirExists(t, path(resolve.LocalEnabledFile))
	for name, want := range originals {
		assert.Equal(t, want, readFile(t, path(name)), name)
		info, err := os.Stat(path(name))
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o640), info.Mode().Perm(), name)
	}
}

func TestPersonalEnableRollsBackWhenMarkerSyncFails(t *testing.T) {
	root := gitRepo(t)
	path := func(rel string) string { return filepath.Join(root, rel) }
	require.NoError(t, os.WriteFile(path(".gitignore"), []byte(".punt-labs/local/\nCLAUDE.local.md\n.claude/settings.local.json\n"), 0o644))
	original := syncVendoredDestination
	t.Cleanup(func() { syncVendoredDestination = original })
	syncVendoredDestination = func(p layout.Policy, dest string) error {
		if dest == path(resolve.LocalEnabledFile) {
			return os.ErrPermission
		}
		return original(p, dest)
	}
	_, err := EnableLocal(root, false)
	require.ErrorIs(t, err, os.ErrPermission)
	for _, name := range []string{resolve.LocalEnabledFile, localGuide, localHost, localSettings} {
		require.NoFileExists(t, path(name))
	}
}

func TestPersonalEnablementLeavesInvalidInputsUntouched(t *testing.T) {
	for _, tc := range []struct {
		name    string
		path    string
		content string
		dir     bool
		link    bool
	}{
		{name: "malformed opt-out", path: resolve.ProjectOptOutFile, dir: true},
		{name: "malformed project marker", path: resolve.ProjectEnabledFile, dir: true},
		{name: "unclosed instructions", path: localHost, content: "```\n"},
		{name: "invalid settings", path: localSettings, content: "not JSON"},
		{name: "guide directory", path: localGuide, dir: true},
		{name: "symlink", path: localHost, link: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := gitRepo(t)
			path := filepath.Join(root, tc.path)
			require.NoError(t, os.WriteFile(filepath.Join(root, ".gitignore"), []byte(".punt-labs/local/\nCLAUDE.local.md\n.claude/settings.local.json\n"), 0o644))
			require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
			switch {
			case tc.dir:
				require.NoError(t, os.Mkdir(path, 0o755))
			case tc.link:
				target := filepath.Join(root, "CLAUDE.md")
				require.NoError(t, os.WriteFile(target, []byte("shared instructions"), 0o644))
				require.NoError(t, os.Symlink(target, path))
			default:
				require.NoError(t, os.WriteFile(path, []byte(tc.content), 0o640))
			}
			_, err := EnableLocal(root, false)
			require.Error(t, err)
			require.NoFileExists(t, filepath.Join(root, resolve.LocalEnabledFile))
			require.NoFileExists(t, filepath.Join(root, resolve.LocalDisabledFile))
			switch {
			case tc.dir:
				require.DirExists(t, path)
			case tc.link:
				target, err := os.Readlink(path)
				require.NoError(t, err)
				assert.Equal(t, "shared instructions", readFile(t, target))
			default:
				assert.Equal(t, tc.content, readFile(t, path))
			}
		})
	}
}

// The exclude file is replaced through a temp file beside it, so a .git on a
// separate mount never meets EXDEV. With the local zone unusable for staging
// the write must still succeed.
func TestExcludeLocalZoneStagesBesideTheExcludeFile(t *testing.T) {
	root := gitRepo(t)
	p, err := layout.NewRepository(root, root, layout.RecordBlame)
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Join(root, ".punt-labs"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(root, ".punt-labs", "local"), 0o555))
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(root, ".punt-labs", "local"), 0o755) })
	if os.WriteFile(filepath.Join(root, ".punt-labs", "local", "probe"), nil, 0o644) == nil {
		t.Skip("directory permissions are not enforced")
	}

	changed, err := ExcludeLocalZone(context.Background(), root, p)
	require.NoError(t, err)
	assert.True(t, changed)
	data, err := os.ReadFile(filepath.Join(root, ".git", "info", "exclude"))
	require.NoError(t, err)
	assert.Contains(t, string(data), "/.punt-labs/local/")
	entries, err := os.ReadDir(filepath.Join(root, ".git", "info"))
	require.NoError(t, err)
	for _, e := range entries {
		assert.NotContains(t, e.Name(), "enable-", "no staging file is left behind")
	}
}

// A .gitignore negation outranks .git/info/exclude. Repeated runs must not
// append the same rule again, and must say what defeats it.
func TestExcludeLocalZoneAppendsADefeatedRuleOnce(t *testing.T) {
	root := gitRepo(t)
	require.NoError(t, os.WriteFile(filepath.Join(root, ".gitignore"), []byte("!.punt-labs/local/\n"), 0o644))
	p, err := layout.NewRepository(root, root, layout.RecordBlame)
	require.NoError(t, err)
	for i := range 3 {
		changed, err := ExcludeLocalZone(context.Background(), root, p)
		var d *DefeatedError
		require.ErrorAs(t, err, &d)
		assert.Contains(t, d.By, "!.punt-labs/local/")
		assert.Contains(t, d.By, ".gitignore")
		assert.Equal(t, i == 0, changed, "changed means bytes were written: run %d", i+1)
	}
	data, err := os.ReadFile(filepath.Join(root, ".git", "info", "exclude"))
	require.NoError(t, err)
	assert.Equal(t, 1, strings.Count(string(data), "/.punt-labs/local/\n"), string(data))
}

// A busy lock or an I/O error is the answer even where a negation also defeats
// the rule: it is passed through unchanged and nothing is reported written.
func TestExcludeLocalZoneErrorsAreNotDefeats(t *testing.T) {
	setup := func(t *testing.T) (string, layout.Policy) {
		root := gitRepo(t)
		require.NoError(t, os.WriteFile(filepath.Join(root, ".gitignore"), []byte("!.punt-labs/local/\n"), 0o644))
		p, err := layout.NewRepository(root, root, layout.RecordBlame)
		require.NoError(t, err)
		return root, p
	}
	t.Run("held lock", func(t *testing.T) {
		root, p := setup(t)
		exclude := filepath.Join(root, ".git", "info", "exclude")
		held, release := make(chan struct{}), make(chan struct{})
		go func() {
			_ = claudemd.WithLock(exclude, func() error { close(held); <-release; return nil })
		}()
		<-held
		defer close(release)
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		changed, err := ExcludeLocalZone(ctx, root, p)
		assert.ErrorIs(t, err, claudemd.ErrLockBusy)
		var d *DefeatedError
		assert.False(t, errors.As(err, &d))
		assert.False(t, changed)
	})
	t.Run("permission denied", func(t *testing.T) {
		root, p := setup(t)
		info := filepath.Join(root, ".git", "info")
		require.NoError(t, os.Chmod(info, 0o555))
		t.Cleanup(func() { _ = os.Chmod(info, 0o755) })
		if os.WriteFile(filepath.Join(info, "probe"), nil, 0o644) == nil {
			t.Skip("directory permissions are not enforced")
		}
		changed, err := ExcludeLocalZone(context.Background(), root, p)
		assert.ErrorIs(t, err, fs.ErrPermission)
		var d *DefeatedError
		assert.False(t, errors.As(err, &d))
		assert.False(t, changed)
	})
}

func TestZoneRuleMatches(t *testing.T) {
	for _, tc := range []struct {
		base, line       string
		negated, applies bool
	}{
		{".", "!.punt-labs/local/", true, true},
		{".", "!/.punt-labs/local", true, true},
		{".", "!**/local/", true, true},
		{".", "!.punt-labs/l*", true, true},
		{".", ".punt-labs/local/", false, true},
		{".", "!local/", true, true},
		{".punt-labs", "!local/", true, true},
		{".punt-labs", "!/local", true, true},
		{".", "# !.punt-labs/local/", false, false},
		{".", "!.punt-labs/localx/", false, false},
		{".", "!.punt-labs/local-other/", false, false},
		{".", "!notlocal/", false, false},
		{".", "", false, false},
		{".punt-labs", "!.punt-labs/local/", false, false},
	} {
		n, a := zoneRuleMatches(tc.base, tc.line)
		assert.Equal(t, tc.applies, a, "%q in %s applies", tc.line, tc.base)
		if a {
			assert.Equal(t, tc.negated, n, "%q in %s negated", tc.line, tc.base)
		}
	}
}

func TestHasLegacyGitignoreBlockSurfacesAReadError(t *testing.T) {
	root := gitRepo(t)
	has, err := HasLegacyGitignoreBlock(root)
	require.NoError(t, err)
	assert.False(t, has, "no .gitignore is an answer, not an error")
	require.NoError(t, os.Mkdir(filepath.Join(root, ".gitignore"), 0o755))
	_, err = HasLegacyGitignoreBlock(root)
	assert.Error(t, err, "an unreadable .gitignore is not 'no legacy block'")
}

// One rule re-includes the zone and another ignores only its dotfiles: the
// dotfile probe passes while ordinary files stay stageable. That is a defeat,
// not protection.
func TestExcludeLocalZoneChecksAnOrdinaryNameToo(t *testing.T) {
	root := gitRepo(t)
	require.NoError(t, os.WriteFile(filepath.Join(root, ".gitignore"),
		[]byte("!.punt-labs/local/\n.punt-labs/local/.*\n"), 0o644))
	p, err := layout.NewRepository(root, root, layout.RecordBlame)
	require.NoError(t, err)
	_, err = ExcludeLocalZone(context.Background(), root, p)
	var d *DefeatedError
	require.ErrorAs(t, err, &d, "ordinary files under the zone are still stageable")
	assert.Contains(t, d.By, "!.punt-labs/local/")
}

// A spent budget stops the exclude edit: the git probes and the edit under the
// lock both honour the context, so no write lands after the deadline.
func TestExcludeLocalZoneHonoursAnEndedContext(t *testing.T) {
	root := gitRepo(t)
	p, err := layout.NewRepository(root, root, layout.RecordBlame)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	changed, err := ExcludeLocalZone(ctx, root, p)
	require.Error(t, err)
	assert.False(t, changed)
	excluded, err := LocalZoneExcluded(root)
	require.NoError(t, err)
	assert.False(t, excluded, "nothing was written after the context ended")
}

// A .gitignore git cannot read is the cause defeatedBy reports; it does not
// hide it behind "no negation found".
func TestDefeatedByCarriesAReadError(t *testing.T) {
	dir := gitRepo(t)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".punt-labs"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".git", "info", "exclude"), nil, 0o644))
	require.NoError(t, os.Mkdir(filepath.Join(dir, ".punt-labs", ".gitignore"), 0o755))
	d, err := defeatedBy(t.Context(), dir)
	assert.Nil(t, d)
	require.Error(t, err)
	assert.Contains(t, err.Error(), ".punt-labs/.gitignore")
}

// A created-host record that git tracks is not deleted: disable keeps it and the
// host file, says why, and still succeeds.
func TestDisableLocalKeepsATrackedCreatedHostRecord(t *testing.T) {
	root := gitRepo(t)
	_, err := EnableLocal(root, false)
	require.NoError(t, err)
	record := filepath.Join(root, createdHost)
	require.FileExists(t, record)
	gitRun(t, root, "add", "-f", "--", createdHost)

	rep, err := DisableLocal(root)
	require.NoError(t, err)
	assert.FileExists(t, record, "a tracked record was deleted")
	assert.FileExists(t, filepath.Join(root, localHost), "the host is kept with its record")
	require.NotEmpty(t, rep.Warnings)
	assert.Contains(t, strings.Join(rep.Warnings, "\n"), createdHost)
}

// Ownership of CLAUDE.local.md is decided from what the locked edit read, not
// from a look before the lock: a peer that creates an empty host while ethos
// waits for the lock owns it, and disable keeps it.
func TestEnableLocalDoesNotClaimAHostAPeerCreatedWhileWaitingForTheLock(t *testing.T) {
	root := gitRepo(t)
	host := filepath.Join(root, localHost)
	locked, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		_ = claudemd.WithLock(host, func() error {
			close(locked)
			<-release
			return os.WriteFile(host, nil, 0o644)
		})
	}()
	<-locked
	enabled := make(chan error, 1)
	go func() { _, err := EnableLocal(root, false); enabled <- err }()
	time.Sleep(300 * time.Millisecond) // ethos is now waiting for the host lock
	close(release)
	<-done
	require.NoError(t, <-enabled)
	assert.NoFileExists(t, filepath.Join(root, createdHost), "ethos recorded a host it did not create")

	_, err := DisableLocal(root)
	require.NoError(t, err)
	assert.FileExists(t, host, "disable deleted a host the peer created")
}
