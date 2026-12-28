package seed

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/punt-labs/ethos/v4/internal/seed/sidecar"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The built-in mission types and templates are read from the binary, so seed
// writes none of them, removes the ones an earlier seed wrote, and keeps what
// the user edited or wrote.
func TestSeedNoLongerWritesTypesOrTemplates(t *testing.T) {
	var shipped []string
	for dir, fsys := range map[string]fs.ReadDirFS{"archetypes": sidecar.Archetypes, "pipelines": sidecar.Pipelines} {
		entries, err := fsys.ReadDir(dir)
		require.NoError(t, err)
		for _, e := range entries {
			shipped = append(shipped, filepath.Join(dir, e.Name()))
		}
	}
	require.NotEmpty(t, shipped)

	t.Run("a new machine", func(t *testing.T) {
		dest := t.TempDir()
		_, err := Seed(dest, t.TempDir(), false)
		require.NoError(t, err)
		for _, rel := range shipped {
			assert.NoFileExists(t, filepath.Join(dest, rel))
		}
	})

	t.Run("an upgrade", func(t *testing.T) {
		dest, skills := t.TempDir(), t.TempDir()
		mf, err := loadManifest(dest)
		require.NoError(t, err)
		s := &seeder{destRoot: dest, skillsRoot: skills, mf: mf, r: &Result{}}
		write := func(rel, body string) string {
			path := filepath.Join(dest, rel)
			require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
			require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
			return path
		}
		var seeded []string
		for _, rel := range shipped {
			path := write(rel, "name: old\n")
			s.record(scopeEthos, path, hashBytes([]byte("name: old\n")))
			seeded = append(seeded, path)
		}
		edited, unedited := seeded[0], seeded[1:]
		write(shipped[0], "name: mine\n")
		own := write("archetypes/mine.yaml", "name: mine\n")
		require.NoError(t, mf.save(dest))

		r, err := Seed(dest, skills, false)
		require.NoError(t, err)
		for _, path := range unedited {
			assert.NoFileExists(t, path)
			assert.Contains(t, r.Retired, path)
		}
		assert.FileExists(t, edited)
		assert.FileExists(t, own)
	})
}
