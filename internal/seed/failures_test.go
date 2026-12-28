//go:build !windows

package seed

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/punt-labs/ethos/v4/internal/pluginskill"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// chmod sets mode on path for the test and restores it afterwards.
func chmod(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("running as root; permissions do not deny")
	}
	require.NoError(t, os.Chmod(path, mode))
	t.Cleanup(func() { _ = os.Chmod(path, 0o700) })
}

// writeSeeded writes body to path and tracks it as a file seed wrote.
func writeSeeded(t *testing.T, s *seeder, scope, path, body string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	s.record(scope, path, hashBytes([]byte(body)))
}

// A retired file that cannot be removed is reported by name and stays
// tracked, so the next run removes it.
func TestSeedRetriesARetiredFileItCouldNotRemove(t *testing.T) {
	dest, skills := t.TempDir(), t.TempDir()
	s := testSeeder(dest, skills, false)
	path := filepath.Join(dest, "pipelines", "quick.yaml")
	writeSeeded(t, s, scopeEthos, path, "name: quick\n")
	require.NoError(t, s.mf.save(dest))
	chmod(t, filepath.Dir(path), 0o500)

	r, err := Seed(dest, skills, false)
	require.Error(t, err)
	assert.Contains(t, strings.Join(r.Errors, "\n"), "removing retired pipeline "+path)
	assert.FileExists(t, path)
	assert.NotContains(t, r.Retired, path)

	require.NoError(t, os.Chmod(filepath.Dir(path), 0o700))
	r, err = Seed(dest, skills, false)
	require.NoError(t, err)
	assert.Contains(t, r.Retired, path)
	assert.NoFileExists(t, path)
}

// A link a user put where seed once wrote a file is the user's, even when
// its target holds the bytes seed wrote: seed removes neither.
func TestSeedKeepsALinkWhereItOnceWroteARetiredFile(t *testing.T) {
	dest, skills := t.TempDir(), t.TempDir()
	s := testSeeder(dest, skills, false)
	path := filepath.Join(dest, "pipelines", "quick.yaml")
	writeSeeded(t, s, scopeEthos, path, "name: quick\n")
	require.NoError(t, s.mf.save(dest))
	managed := filepath.Join(t.TempDir(), "quick.yaml")
	require.NoError(t, os.WriteFile(managed, []byte("name: quick\n"), 0o600))
	require.NoError(t, os.Remove(path))
	require.NoError(t, os.Symlink(managed, path))

	r, err := Seed(dest, skills, false)
	require.NoError(t, err)
	assert.NotContains(t, r.Retired, path)
	info, err := os.Lstat(path)
	require.NoError(t, err, "the link is still there")
	assert.NotZero(t, info.Mode()&fs.ModeSymlink)
	assert.FileExists(t, managed)
}

// The retired SKILL.md goes even when its directory cannot be tidied, and the
// directory left behind is named.
func TestSeedReportsARetiredSkillDirectoryItCannotTidy(t *testing.T) {
	tests := []struct {
		name string
		deny func(t *testing.T, skills, dir string)
		want string
	}{
		{"unlistable", func(t *testing.T, _, dir string) { chmod(t, dir, 0o300) }, "reading retired skill directory "},
		{"unremovable", func(t *testing.T, skills, _ string) { chmod(t, skills, 0o500) }, "removing retired skill directory "},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			skills := t.TempDir()
			s := testSeeder(t.TempDir(), skills, false)
			dir := filepath.Join(skills, pluginskill.Slugs()[0])
			path := filepath.Join(dir, "SKILL.md")
			writeSeeded(t, s, scopeSkills, path, "# old\n")
			tt.deny(t, skills, dir)

			s.seedRetiredSkills(skills)

			assert.Equal(t, []string{path}, s.r.Retired)
			assert.NoFileExists(t, path)
			assert.DirExists(t, dir)
			require.Len(t, s.r.Errors, 1)
			assert.Contains(t, s.r.Errors[0], tt.want+dir)
		})
	}
}

// A skill the bundle on disk cannot supply is named, and the others still
// deploy.
func TestSeedReportsABundleSkillItCannotRead(t *testing.T) {
	bundle, skills := t.TempDir(), t.TempDir()
	broken := filepath.Join(bundle, "skills", "broken")
	good := filepath.Join(bundle, "skills", "good")
	require.NoError(t, os.MkdirAll(broken, 0o700))
	require.NoError(t, os.MkdirAll(good, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(good, "SKILL.md"), []byte("# good\n"), 0o600))

	r, err := SeedVersionWithBundleDir(t.TempDir(), skills, "", "mine", bundle, "", false)
	require.Error(t, err)
	require.Len(t, r.Errors, 1)
	assert.Contains(t, r.Errors[0], filepath.Join(broken, "SKILL.md"))
	assert.FileExists(t, filepath.Join(skills, "good", "SKILL.md"))
}

// A skills entry that is not a directory is a broken bundle, not a bundle
// without skills.
func TestSeedReportsABundleSkillsPathThatIsAFile(t *testing.T) {
	bundle := t.TempDir()
	path := filepath.Join(bundle, "skills")
	require.NoError(t, os.WriteFile(path, []byte("x"), 0o600))

	r, err := SeedVersionWithBundleDir(t.TempDir(), t.TempDir(), "", "mine", bundle, "", false)
	require.Error(t, err)
	require.Len(t, r.Errors, 1)
	assert.Contains(t, r.Errors[0], path)
}

// An old copy of a bundle that still carries a withdrawn skill does not put it
// back.
func TestSeedDoesNotDeployAWithdrawnBundleSkill(t *testing.T) {
	require.NotEmpty(t, pluginskill.WithdrawnSlugs())
	slug := pluginskill.WithdrawnSlugs()[0]
	bundle, skills := t.TempDir(), t.TempDir()
	dir := filepath.Join(bundle, "skills", slug)
	require.NoError(t, os.MkdirAll(dir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("# old\n"), 0o600))

	r, err := SeedVersionWithBundleDir(t.TempDir(), skills, "", "mine", bundle, "", false)
	require.NoError(t, err)
	path := filepath.Join(skills, slug, "SKILL.md")
	assert.NoFileExists(t, path)
	assert.NotContains(t, r.Deployed, path)
}

// Seed skips bundle skills when the bundle is not on disk yet. That is right
// only while no embedded bundle carries any.
func TestNoEmbeddedBundleShipsSkills(t *testing.T) {
	require.NoError(t, fs.WalkDir(Bundles, "sidecar/bundles", func(path string, d fs.DirEntry, err error) error {
		if err == nil {
			assert.NotEqual(t, "skills", d.Name(), "%s would not deploy on a new machine", path)
		}
		return err
	}))
}

// A directory where a bundle file belongs is reported by name, and the rest of
// the bundle still deploys.
func TestSeedReportsADirectoryWhereABundleFileBelongs(t *testing.T) {
	dest := t.TempDir()
	path := filepath.Join(dest, "bundles", "foundation", "teams", "foundation.yaml")
	require.NoError(t, os.MkdirAll(path, 0o700))

	r, err := Seed(dest, t.TempDir(), false)
	require.Error(t, err)
	assert.Equal(t, []string{path + " is a directory, expected a file"}, r.Errors)
	assert.FileExists(t, filepath.Join(dest, "bundles", "foundation", "bundle.yaml"))
}

// A manifest that cannot be saved fails the run: without it the next upgrade
// cannot tell shipped files from edited ones.
func TestSeedReportsAManifestItCannotSave(t *testing.T) {
	dest, skills := t.TempDir(), t.TempDir()
	_, err := Seed(dest, skills, false)
	require.NoError(t, err)
	chmod(t, dest, 0o500)

	r, err := Seed(dest, skills, false)
	require.Error(t, err)
	require.Len(t, r.Errors, 1)
	assert.Contains(t, r.Errors[0], "saving seed manifest")
	assert.Contains(t, r.Errors[0], dest)
	assert.NotEmpty(t, r.Unchanged)
}

// A replacement that cannot be renamed into place leaves the destination as it
// was and no staging file beside it.
func TestAtomicWriteLeavesNothingBehindWhenRenameFails(t *testing.T) {
	dir := t.TempDir()
	dest := filepath.Join(dir, "occupied")
	require.NoError(t, os.MkdirAll(filepath.Join(dest, "kept"), 0o700))

	require.ErrorContains(t, atomicWrite(dest, []byte("x")), dest)

	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.DirExists(t, filepath.Join(dest, "kept"))
}
