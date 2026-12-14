package claudemd

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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
	require.ErrorIs(t, err, ErrLinkEscapes)
}

// On a case-insensitive filesystem .GIT is git's directory too; the check is by
// inode identity, not by name.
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

// Identity, not spelling: a second name for the git dir is still the git dir.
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
}
