package vendor

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A gap that a copied file names fails the set; the same gap elsewhere is a
// sentence about it.
func TestGaps(t *testing.T) {
	root := t.TempDir()
	write := func(rel, body string) {
		path := filepath.Join(root, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(body), 0o644))
	}
	write("identities/zed.yaml", "name: Zed\nhandle: zed\nkind: agent\npersonality: gone\n")

	warn, err := gaps(root, map[string]bool{})
	require.NoError(t, err)
	assert.Equal(t, []string{"identities/zed.yaml names personalities/gone, which the repository lacks"}, warn)

	_, err = gaps(root, map[string]bool{"identities/zed.yaml": true})
	require.ErrorContains(t, err, "identities/zed.yaml names personalities/gone")
}

// A plan reports the gaps of the set it would leave and writes nothing.
func TestKeepManifest_PlanReportsGapsAndWritesNothing(t *testing.T) {
	f := newFixture(t)
	f.seedOrg(t)
	dest := filepath.Join(f.repo, "identities")
	require.NoError(t, os.MkdirAll(filepath.Join(dest, "zed.ext"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dest, "zed.yaml"),
		[]byte("name: Zed\nhandle: zed\nkind: agent\npersonality: gone\n"), 0o644))

	p, err := f.run(t, Options{Handles: []string{"bwk"}, KeepManifest: true, SkipExt: true})
	require.NoError(t, err)

	assert.Equal(t, []string{"identities/zed.yaml names personalities/gone, which the repository lacks"}, p.Gaps)
	entries, err := os.ReadDir(dest)
	require.NoError(t, err)
	assert.Len(t, entries, 2)
	assert.NoFileExists(t, ManifestPath(f.repo))
}

// The planned set holds what Dest holds and what the run adds to it: links,
// extension files and an identity the caller writes afterwards.
func TestKeepManifest_PlansOverLinksExtensionsAndAdditions(t *testing.T) {
	f := newFixture(t)
	f.seedOrg(t)
	f.writeGlobal(t, "identities/bwk.ext/vox.yaml", "voice: fin\n")
	ids := filepath.Join(f.repo, "identities")
	require.NoError(t, os.MkdirAll(filepath.Join(ids, "zed.ext"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(ids, "zed.ext", "a.yaml"), []byte("k: v\n"), 0o644))
	elsewhere := filepath.Join(t.TempDir(), "zed.yaml")
	require.NoError(t, os.WriteFile(elsewhere, []byte("name: Zed\nhandle: zed\nkind: agent\npersonality: gone\n"), 0o644))
	require.NoError(t, os.Symlink(elsewhere, filepath.Join(ids, "zed.yaml")))
	require.NoError(t, os.Symlink(filepath.Join(ids, "nowhere"), filepath.Join(ids, "dangling.yaml")))
	require.NoError(t, os.WriteFile(ManifestPath(f.repo),
		[]byte("version: 1\nidentities:\n  - handle: zed\n    ext: [a.yaml, b.yaml]\n"), 0o644))

	p, err := f.run(t, Options{Handles: []string{"bwk"}, KeepManifest: true, Adding: []string{"bwk"}})
	require.NoError(t, err)

	assert.Equal(t, []string{
		".vendor.yaml names extension file identities/zed.ext/b.yaml, which the repository lacks",
		"identities/zed.yaml names personalities/gone, which the repository lacks",
	}, p.Gaps)
	assert.NoFileExists(t, filepath.Join(ids, "bwk.yaml"))
}

// A set that cannot be judged stops the run before Dest is written.
func TestKeepManifest_PlanThatCannotBeJudgedStopsTheRun(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		arrange    func(t *testing.T, f *fixture)
	}{
		{"source missing", "talents/engineering.md", func(t *testing.T, f *fixture) {
			require.NoError(t, os.Remove(filepath.Join(f.global, "talents", "engineering.md")))
		}},
		{"no staging directory", "staging the planned set", func(t *testing.T, f *fixture) {
			t.Setenv("TMPDIR", filepath.Join(f.global, "absent"))
		}},
		{"link loop", "staging the planned set", func(t *testing.T, f *fixture) {
			dir := filepath.Join(f.repo, "checks")
			require.NoError(t, os.MkdirAll(dir, 0o755))
			require.NoError(t, os.Symlink("loop.yaml", filepath.Join(dir, "loop.yaml")))
		}},
		{"unreadable identity", "zed", func(t *testing.T, f *fixture) {
			dir := filepath.Join(f.repo, "identities")
			require.NoError(t, os.MkdirAll(dir, 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(dir, "zed.yaml"), []byte("name: [\n"), 0o644))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.seedOrg(t)
			tc.arrange(t, f)

			_, err := f.run(t, Options{Handles: []string{"bwk"}, KeepManifest: true, Apply: true})

			require.ErrorContains(t, err, tc.want)
			assert.NoFileExists(t, ManifestPath(f.repo))
			assert.NoFileExists(t, filepath.Join(f.repo, "identities", "bwk.yaml"))
		})
	}
}
