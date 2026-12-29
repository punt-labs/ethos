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
