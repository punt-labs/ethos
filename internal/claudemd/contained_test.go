package claudemd

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/layout"
)

// TED-15 link-contained: a host symlink may resolve only to a file in the
// host's own directory or below it. Anything else is refused before a byte is
// written, so a checkout cannot make the tool rewrite ~/.bashrc.
func TestHostLinkMustStayInsideItsDirectory(t *testing.T) {
	outside := physicalTempDir(t)
	victim := filepath.Join(outside, "bashrc")
	require.NoError(t, os.WriteFile(victim, []byte("victim\n"), 0o644))
	repo := physicalTempDir(t)
	link := filepath.Join(repo, "CLAUDE.md")
	if err := os.Symlink(victim, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	for name, call := range map[string]func() error{
		"Preflight":  func() error { return Preflight(link, canonical) },
		"Register":   func() error { _, err := Register(link, canonical); return err },
		"Deregister": func() error { _, err := Deregister(link, canonical); return err },
	} {
		t.Run(name, func(t *testing.T) {
			err := call()
			require.Error(t, err)
			assert.ErrorIs(t, err, ErrLinkEscapes)
			assert.Contains(t, err.Error(), victim, "the refusal names the resolved target")
			assert.Equal(t, "victim\n", read(t, victim), "the file outside the repository is untouched")
		})
	}
	entries, err := os.ReadDir(repo)
	require.NoError(t, err)
	assert.Len(t, entries, 1, "a refused host leaves no lock or staging file beside it")
}

func TestHostLinkRefusalEscapesControlCharacters(t *testing.T) {
	outside := physicalTempDir(t)
	if runtime.GOOS == "windows" {
		t.Skip("a file name cannot contain a newline on Windows")
	}
	victim := filepath.Join(outside, "evil\nname\x1b[31m")
	require.NoError(t, os.WriteFile(victim, []byte("victim\n"), 0o644))
	repo := physicalTempDir(t)
	link := filepath.Join(repo, "CLAUDE.md")
	if err := os.Symlink(victim, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	_, err := Register(link, canonical)
	require.ErrorIs(t, err, ErrLinkEscapes)
	assert.NotContains(t, err.Error(), "\n")
	assert.NotContains(t, err.Error(), "\x1b")
	assert.Contains(t, err.Error(), `\n`)
}

func TestHostLinkThroughInsideLinkToOutsideIsRefused(t *testing.T) {
	outside := physicalTempDir(t)
	victim := filepath.Join(outside, "bashrc")
	require.NoError(t, os.WriteFile(victim, []byte("victim\n"), 0o644))
	repo := physicalTempDir(t)
	if err := os.Symlink(victim, filepath.Join(repo, "hop")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	link := filepath.Join(repo, "CLAUDE.md")
	require.NoError(t, os.Symlink("hop", link))
	_, err := Register(link, canonical)
	require.ErrorIs(t, err, ErrLinkEscapes)
	assert.Equal(t, "victim\n", read(t, victim))
}

func TestHostLinkBelowItsDirectoryIsFollowed(t *testing.T) {
	repo := physicalTempDir(t)
	require.NoError(t, os.Mkdir(filepath.Join(repo, "docs"), 0o755))
	target := filepath.Join(repo, "docs", "AGENTS.md")
	require.NoError(t, os.WriteFile(target, []byte("# agents\n"), 0o644))
	link := filepath.Join(repo, "CLAUDE.md")
	if err := os.Symlink("docs/AGENTS.md", link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	wrote, err := Register(link, canonical)
	require.NoError(t, err)
	assert.True(t, wrote)
	assert.Equal(t, "# agents\n"+canonical+"\n", read(t, target))
}

// A link into git's own data would make an import edit rewrite repository
// policy or a hook that git then runs.
func TestHostLinkIntoGitDirIsRefused(t *testing.T) {
	for _, rel := range []string{".git/config", ".git/hooks/pre-commit"} {
		t.Run(rel, func(t *testing.T) {
			repo := physicalTempDir(t)
			if out, err := exec.Command("git", "-C", repo, "init", "-q").CombinedOutput(); err != nil {
				t.Skipf("git unavailable: %v: %s", err, out)
			}
			target := filepath.Join(repo, filepath.FromSlash(rel))
			require.NoError(t, os.MkdirAll(filepath.Dir(target), 0o755))
			require.NoError(t, os.WriteFile(target, []byte("[core]\n"), 0o755))
			link := filepath.Join(repo, "CLAUDE.md")
			if err := os.Symlink(rel, link); err != nil {
				t.Skipf("symlinks unavailable: %v", err)
			}
			for name, call := range map[string]func() error{
				"Preflight": func() error { return Preflight(link, canonical) },
				"Register":  func() error { _, err := Register(link, canonical); return err },
			} {
				err := call()
				require.ErrorIs(t, err, ErrLinkEscapes, name)
			}
			assert.Equal(t, "[core]\n", read(t, target))
		})
	}
}

func TestHostLinkToNonRegularFileIsRefused(t *testing.T) {
	repo := physicalTempDir(t)
	require.NoError(t, os.Mkdir(filepath.Join(repo, "docs"), 0o755))
	link := filepath.Join(repo, "CLAUDE.md")
	if err := os.Symlink("docs", link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	_, err := Register(link, canonical)
	require.ErrorIs(t, err, ErrNotRegular)
	assert.ErrorIs(t, err, ErrLinkEscapes, "every refusal matches the general sentinel")
	assert.Contains(t, err.Error(), "resolves to a non-regular file")
	assert.NotContains(t, err.Error(), "outside its own directory")
	assert.Contains(t, err.Error(), "non-regular file")
}

// The link is resolved and checked before the lock, so it is checked again
// once the lock is held: a link repointed in between must not be followed.
func TestHostLinkSwappedAfterTheCheckIsNotFollowed(t *testing.T) {
	outside := physicalTempDir(t)
	victim := filepath.Join(outside, "victim.md")
	require.NoError(t, os.WriteFile(victim, []byte("victim\n"), 0o644))
	repo := physicalTempDir(t)
	require.NoError(t, os.WriteFile(filepath.Join(repo, "AGENTS.md"), []byte("# a\n"), 0o644))
	link := filepath.Join(repo, "CLAUDE.md")
	if err := os.Symlink("AGENTS.md", link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	for name, call := range map[string]func() error{
		"Register":   func() error { _, err := Register(link, canonical); return err },
		"Deregister": func() error { _, err := Deregister(link, canonical); return err },
	} {
		afterLock = func() {
			require.NoError(t, os.Remove(link))
			require.NoError(t, os.Symlink(victim, link))
		}
		err := call()
		afterLock = nil
		require.ErrorIs(t, err, ErrLinkEscapes, name)
		assert.Equal(t, "victim\n", read(t, victim), name)
		require.NoError(t, os.Remove(link))
		require.NoError(t, os.Symlink("AGENTS.md", link))
	}
}

// A host linked to its own sibling lock would be renamed over the locked
// inode, so the next writer would serialize against nothing.
func TestHostLinkToItsOwnLockIsRefused(t *testing.T) {
	repo := physicalTempDir(t)
	lock := filepath.Join(repo, ".CLAUDE.md.punt-import.lock")
	require.NoError(t, os.WriteFile(lock, nil, 0o600))
	link := filepath.Join(repo, "CLAUDE.md")
	if err := os.Symlink(filepath.Base(lock), link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	for name, call := range map[string]func() error{
		"Register":   func() error { _, err := Register(link, canonical); return err },
		"Deregister": func() error { _, err := Deregister(link, canonical); return err },
	} {
		err := call()
		require.ErrorIs(t, err, ErrLinkEscapes, name)
		assert.Contains(t, err.Error(), "its own lock", name)
	}
	assert.Equal(t, "", read(t, lock))
}

// A failure to ask git is refused (fail closed) but is not reported as an
// escape: the cause is named so the user can fix git, not the link.
func TestHostLinkRefusalNamesAGitFailure(t *testing.T) {
	repo := physicalTempDir(t)
	require.NoError(t, os.WriteFile(filepath.Join(repo, "AGENTS.md"), []byte("# a\n"), 0o644))
	link := filepath.Join(repo, "CLAUDE.md")
	if err := os.Symlink("AGENTS.md", link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	t.Setenv("PATH", t.TempDir()) // no git: the lookup fails, not "not a repository"
	_, err := Register(link, canonical)
	require.ErrorIs(t, err, ErrUnverifiable)
	assert.ErrorIs(t, err, ErrLinkEscapes)
	assert.NotContains(t, err.Error(), "resolves outside its own directory")
	assert.Contains(t, err.Error(), "cannot verify "+link+" stays out of git data")
	assert.Equal(t, "# a\n", read(t, filepath.Join(repo, "AGENTS.md")))
}

// On a case-insensitive filesystem .GIT is git's directory too; the name check
// folds case, so it is refused there (skipped on a case-sensitive one).
func TestHostLinkIntoGitDirByOtherCaseIsRefused(t *testing.T) {
	repo := physicalTempDir(t)
	if out, err := exec.Command("git", "-C", repo, "init", "-q").CombinedOutput(); err != nil {
		t.Skipf("git unavailable: %v: %s", err, out)
	}
	if _, err := os.Stat(filepath.Join(repo, ".GIT")); err != nil {
		t.Skipf("case-sensitive filesystem: .GIT does not name .git (%v)", err)
	}
	link := filepath.Join(repo, "CLAUDE.md")
	if err := os.Symlink(".GIT/config", link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	before := read(t, filepath.Join(repo, ".git", "config"))
	_, err := Register(link, canonical)
	require.ErrorIs(t, err, ErrLinkEscapes)
	assert.Equal(t, before, read(t, filepath.Join(repo, ".git", "config")))
}

// A second name for the git dir is still the git dir: the link resolves
// through the alias to .git/config, which the name check refuses.
func TestHostLinkThroughAliasOfGitDirIsRefused(t *testing.T) {
	repo := physicalTempDir(t)
	if out, err := exec.Command("git", "-C", repo, "init", "-q").CombinedOutput(); err != nil {
		t.Skipf("git unavailable: %v: %s", err, out)
	}
	if err := os.Symlink(".git", filepath.Join(repo, "innocent")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	link := filepath.Join(repo, "CLAUDE.md")
	require.NoError(t, os.Symlink("innocent/config", link))
	_, err := Register(link, canonical)
	require.ErrorIs(t, err, ErrLinkEscapes)
	require.ErrorIs(t, err, ErrGitData)
	assert.Contains(t, err.Error(), "resolves into git data")
}

// git prints the path followed by one newline; a path with a newline or a space is
// still the path. A link to an ordinary file in such a checkout is allowed.
func TestHostLinkInCheckoutWithTrailingSpaceIsAllowed(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a file name cannot contain a newline on Windows")
	}
	repo := filepath.Join(physicalTempDir(t), "re\npo ")
	require.NoError(t, os.Mkdir(repo, 0o755))
	if out, err := exec.Command("git", "-C", repo, "init", "-q").CombinedOutput(); err != nil {
		t.Skipf("git unavailable: %v: %s", err, out)
	}
	require.NoError(t, os.WriteFile(filepath.Join(repo, "AGENTS.md"), []byte("# a\n"), 0o644))
	link := filepath.Join(repo, "CLAUDE.md")
	if err := os.Symlink("AGENTS.md", link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	added, err := Register(link, canonical)
	require.NoError(t, err)
	assert.True(t, added)
}

// A nested repository's git data (a submodule, a vendored clone) is not the
// top-level git dir, so only its shape or name gives it away.
func TestHostLinkIntoNestedOrBareGitDataIsRefused(t *testing.T) {
	for name, setup := range map[string]func(t *testing.T, repo string) string{
		"nested repository .git": func(t *testing.T, repo string) string {
			sub := filepath.Join(repo, "sub")
			require.NoError(t, os.Mkdir(sub, 0o755))
			if out, err := exec.Command("git", "-C", sub, "init", "-q").CombinedOutput(); err != nil {
				t.Skipf("git unavailable: %v: %s", err, out)
			}
			return "sub/.git/config"
		},
		"bare-shaped directory": func(t *testing.T, repo string) string {
			bare := filepath.Join(repo, "data")
			for _, d := range []string{"objects", "refs"} {
				require.NoError(t, os.MkdirAll(filepath.Join(bare, d), 0o755))
			}
			require.NoError(t, os.WriteFile(filepath.Join(bare, "HEAD"), []byte("ref: refs/heads/main\n"), 0o644))
			require.NoError(t, os.WriteFile(filepath.Join(bare, "config"), []byte("[core]\n"), 0o644))
			return "data/config"
		},
	} {
		t.Run(name, func(t *testing.T) {
			repo := physicalTempDir(t)
			if out, err := exec.Command("git", "-C", repo, "init", "-q").CombinedOutput(); err != nil {
				t.Skipf("git unavailable: %v: %s", err, out)
			}
			rel := setup(t, repo)
			link := filepath.Join(repo, "CLAUDE.md")
			if err := os.Symlink(rel, link); err != nil {
				t.Skipf("symlinks unavailable: %v", err)
			}
			before := read(t, filepath.Join(repo, filepath.FromSlash(rel)))
			_, err := Register(link, canonical)
			require.ErrorIs(t, err, ErrLinkEscapes)
			assert.Equal(t, before, read(t, filepath.Join(repo, filepath.FromSlash(rel))))
		})
	}
}

// A dangling link whose target name holds a newline must not forge a line in
// the refusal: the target is named escaped.
func TestDanglingHostLinkRefusalEscapesTheTargetName(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a file name cannot contain a newline on Windows")
	}
	outside := physicalTempDir(t)
	repo := physicalTempDir(t)
	link := filepath.Join(repo, "CLAUDE.md")
	if err := os.Symlink(filepath.Join(outside, "gone\nforged: line"), link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	_, err := Register(link, canonical)
	require.ErrorIs(t, err, ErrLinkEscapes)
	assert.NotContains(t, err.Error(), "\n")
	assert.Contains(t, err.Error(), `gone\nforged: line`)
}

// TED-15: a link to a file that does not exist yet, in the host's own
// directory, is written through: the target is created and the link stays.
func TestDanglingHostLinkInsideTheDirectoryIsWrittenThrough(t *testing.T) {
	repo := physicalTempDir(t)
	link := filepath.Join(repo, "CLAUDE.md")
	if err := os.Symlink("AGENTS.md", link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	require.NoError(t, Preflight(link, canonical))
	changed, err := Register(link, canonical)
	require.NoError(t, err)
	assert.True(t, changed)
	assert.Contains(t, read(t, filepath.Join(repo, "AGENTS.md")), canonical)
	got, err := os.Readlink(link)
	require.NoError(t, err)
	assert.Equal(t, "AGENTS.md", got, "the link itself is untouched")
}

func TestHostLinkLoopIsRefusedWithEscapedNames(t *testing.T) {
	repo := physicalTempDir(t)
	link := filepath.Join(repo, "CLAUDE.md")
	other := filepath.Join(repo, "loop\nb")
	if runtime.GOOS == "windows" {
		t.Skip("a file name cannot contain a newline on Windows")
	}
	if err := os.Symlink("loop\nb", link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	require.NoError(t, os.Symlink("CLAUDE.md", other))
	_, err := Register(link, canonical)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "loop")
	assert.NotContains(t, err.Error(), "\n")
}

// `..` after a link to a directory means the parent of the directory the link
// names, as the kernel resolves it, not the parent of the link.
func TestHostLinkDotDotFollowsTheKernelNotTheLexicalPath(t *testing.T) {
	repo := physicalTempDir(t)
	require.NoError(t, os.MkdirAll(filepath.Join(repo, "real", "inner"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(repo, "x"), []byte("decoy\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(repo, "real", "x"), []byte("real\n"), 0o644))
	if err := os.Symlink(filepath.Join("real", "inner"), filepath.Join(repo, "dirlink")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	link := filepath.Join(repo, "CLAUDE.md")
	require.NoError(t, os.Symlink("dirlink/../x", link)) // not Join: it would clean the ..

	_, err := Register(link, canonical)
	require.NoError(t, err)
	assert.Equal(t, "decoy\n", read(t, filepath.Join(repo, "x")), "the lexical target is untouched")
	assert.Contains(t, read(t, filepath.Join(repo, "real", "x")), canonical, "the file the kernel opens got the import")
}

// The kernel refuses a path that goes through a regular file with ENOTDIR, and
// refuses a trailing slash on a file. followHostLink does the same, so a link
// like README.md/../AGENTS.md is not read as AGENTS.md.
func TestHostLinkThroughAFileIsNotADirectory(t *testing.T) {
	for name, target := range map[string]string{
		"file then dotdot": "README.md/../AGENTS.md",
		"trailing slash":   "AGENTS.md/",
		"trailing dot":     "AGENTS.md/.",
	} {
		t.Run(name, func(t *testing.T) {
			repo := physicalTempDir(t)
			require.NoError(t, os.WriteFile(filepath.Join(repo, "README.md"), []byte("r\n"), 0o644))
			require.NoError(t, os.WriteFile(filepath.Join(repo, "AGENTS.md"), []byte("a\n"), 0o644))
			link := filepath.Join(repo, "CLAUDE.md")
			if err := os.Symlink(target, link); err != nil {
				t.Skipf("symlinks unavailable: %v", err)
			}
			_, err := Register(link, canonical)
			require.ErrorIs(t, err, syscall.ENOTDIR)
			assert.Equal(t, "a\n", read(t, filepath.Join(repo, "AGENTS.md")), "nothing was written")
		})
	}
}

// A link to another volume must not be re-walked on the host's volume. The
// comparison is a pure function so it runs here with Windows rules.
func TestVolumeEscapesWithWindowsRules(t *testing.T) {
	win := func(p string) string {
		switch {
		case len(p) >= 2 && p[1] == ':':
			return p[:2]
		case strings.HasPrefix(p, `\\`) && strings.Count(p, `\`) >= 3:
			parts := strings.SplitN(p[2:], `\`, 3)
			return `\\` + parts[0] + `\` + parts[1]
		}
		return ""
	}
	for _, c := range []struct {
		host, target string
		want         bool
	}{
		{`C:`, `D:\notes\AGENTS.md`, true},
		{`C:`, `c:\notes\AGENTS.md`, false},
		{`C:`, `\notes\AGENTS.md`, false},
		{`C:`, `AGENTS.md`, false},
		{`C:`, `\\srv\share\AGENTS.md`, true},
		{`\\srv\share`, `\\SRV\Share\x`, false},
		{`C:`, `E:AGENTS.md`, true},
	} {
		assert.Equal(t, c.want, volumeEscapes(c.host, c.target, win), "%s -> %s", c.host, c.target)
	}
}

// A checkout directory is attacker-chosen text: no refusal prints its name raw.
func TestRefusalsEscapeTheHostPath(t *testing.T) {
	outside := physicalTempDir(t)
	victim := filepath.Join(outside, "bashrc")
	require.NoError(t, os.WriteFile(victim, []byte("victim\n"), 0o644))
	repo := filepath.Join(physicalTempDir(t), "repo\n\x1b[31mX")
	require.NoError(t, os.MkdirAll(repo, 0o755))
	link := filepath.Join(repo, "CLAUDE.md")
	if err := os.Symlink(victim, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	for name, run := range map[string]func() error{
		"register":   func() error { _, err := Register(link, canonical); return err },
		"deregister": func() error { _, err := Deregister(link, canonical); return err },
		"preflight":  func() error { return Preflight(link, canonical) },
		"checklink":  func() error { return CheckLink(link) },
	} {
		err := run()
		require.Error(t, err, name)
		assert.NotContains(t, err.Error(), "\n", name)
		assert.NotContains(t, err.Error(), "\x1b", name)
	}
}

// Another host's sibling lock is as unsafe a destination as the host's own:
// replacing it leaves its holder on the old inode.
func TestHostLinkToAnotherHostsLockIsRefused(t *testing.T) {
	repo := physicalTempDir(t)
	lock := filepath.Join(repo, ".AGENTS.md.punt-import.lock")
	require.NoError(t, os.WriteFile(lock, nil, 0o600))
	link := filepath.Join(repo, "CLAUDE.md")
	if err := os.Symlink(filepath.Base(lock), link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	for name, call := range map[string]func() error{
		"Register":   func() error { _, err := Register(link, canonical); return err },
		"Deregister": func() error { _, err := Deregister(link, canonical); return err },
	} {
		err := call()
		require.ErrorIs(t, err, ErrOwnLock, name)
		require.ErrorIs(t, err, ErrLinkEscapes, name)
	}
	assert.Equal(t, "", read(t, lock))
}

// Two registrations that reach one file by different names, the link and the
// file itself, take each other's lock: the link's edit waits while the
// target's own lock is held.
func TestLinkedHostEditWaitsForTheTargetsLock(t *testing.T) {
	repo := physicalTempDir(t)
	target := filepath.Join(repo, "AGENTS.md")
	require.NoError(t, os.WriteFile(target, []byte("# a\n"), 0o644))
	link := filepath.Join(repo, "CLAUDE.md")
	if err := os.Symlink("AGENTS.md", link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	held, release := make(chan struct{}), make(chan struct{})
	holderDone := make(chan error, 1)
	go func() {
		holderDone <- WithLock(target, func() error {
			close(held)
			<-release
			return nil
		})
	}()
	<-held
	done := make(chan error, 1)
	go func() { _, err := Register(link, canonical); done <- err }()
	select {
	case err := <-done:
		t.Fatalf("Register finished while the target's lock was held: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	close(release)
	require.NoError(t, <-holderDone)
	require.NoError(t, <-done)
	assert.Contains(t, read(t, target), canonical)
}

// The target's directory is checked under the lock, but the replacement lands
// by name later. A directory swapped for a link in between must not carry the
// edit out of the checkout: the install fails and the outside file is intact.
func TestInstallRefusesAParentSwappedForALink(t *testing.T) {
	repo := physicalTempDir(t)
	outside := physicalTempDir(t)
	require.NoError(t, os.MkdirAll(filepath.Join(repo, "docs"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(repo, "docs", "AGENTS.md"), []byte("# a\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(outside, "AGENTS.md"), []byte("outside\n"), 0o644))
	link := filepath.Join(repo, "CLAUDE.md")
	if err := os.Symlink(filepath.Join("docs", "AGENTS.md"), link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	beforeInstall = func() {
		require.NoError(t, os.Rename(filepath.Join(repo, "docs"), filepath.Join(repo, "docs.moved")))
		require.NoError(t, os.Symlink(outside, filepath.Join(repo, "docs")))
	}
	t.Cleanup(func() { beforeInstall = nil })

	p, perr := layout.NewRepository(repo, repo, layout.RecordBlame)
	require.NoError(t, perr)
	_, err := Register(link, canonical, WithRepository(p))
	require.Error(t, err)
	assert.Equal(t, "outside\n", read(t, filepath.Join(outside, "AGENTS.md")), "nothing landed outside")
	assert.Equal(t, "# a\n", read(t, filepath.Join(repo, "docs.moved", "AGENTS.md")))
}

// A rename that landed but whose directory check then failed is an applied,
// unverified edit: the error says so and the edit is marked, so a rollback
// reports the file instead of forgetting it.
func TestRegisterReportsAnInstallWhoseLocationCouldNotBeVerified(t *testing.T) {
	repo := physicalTempDir(t)
	outside := physicalTempDir(t)
	require.NoError(t, os.MkdirAll(filepath.Join(repo, "docs"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(repo, "docs", "AGENTS.md"), []byte("# a\n"), 0o644))
	link := filepath.Join(repo, "CLAUDE.md")
	if err := os.Symlink(filepath.Join("docs", "AGENTS.md"), link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	afterRename = func() {
		require.NoError(t, os.Rename(filepath.Join(repo, "docs"), filepath.Join(repo, "docs.moved")))
		require.NoError(t, os.Symlink(outside, filepath.Join(repo, "docs")))
	}
	t.Cleanup(func() { afterRename = nil })

	p, perr := layout.NewRepository(repo, repo, layout.RecordBlame)
	require.NoError(t, perr)
	edit, err := RegisterEdit(link, canonical, WithRepository(p))
	var unverified *UnverifiedInstallError
	require.ErrorAs(t, err, &unverified)
	assert.True(t, edit.Changed, "the rename applied")
	assert.True(t, edit.Unverified)
}
