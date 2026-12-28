package mission

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// layerDir writes files into sub under a fresh ethos root and returns both.
func layerDir(t *testing.T, sub string, files ...string) (root, dir string) {
	t.Helper()
	root = t.TempDir()
	dir = filepath.Join(root, sub)
	require.NoError(t, os.MkdirAll(dir, 0o700))
	for _, f := range files {
		require.NoError(t, os.WriteFile(filepath.Join(dir, f),
			[]byte("stages:\n  - name: only\n    archetype: implement\n"), 0o600))
	}
	return root, dir
}

// A YAML file the store will not read is named, never skipped without a
// word. Directories and other files are not templates.
func TestListNamesTheYAMLFilesItWillNotRead(t *testing.T) {
	stores := []struct {
		sub, builtin string
		list         func(root string) ([]string, error)
	}{
		{"pipelines", "build", func(root string) ([]string, error) { return NewPipelineStore(root, "").List() }},
		{"archetypes", "implement", func(root string) ([]string, error) { return NewArchetypeStore(root, "").List() }},
	}
	for _, store := range stores {
		sub, list := store.sub, store.list
		t.Run(sub, func(t *testing.T) {
			root, dir := layerDir(t, sub, "good.yaml", "local.yml", ".hidden.yaml", "notes.md")
			require.NoError(t, os.Mkdir(filepath.Join(dir, "old.yml"), 0o700))

			names, err := list(root)
			require.Error(t, err)
			assert.Contains(t, names, "good", "the readable files are still listed")
			assert.Contains(t, names, store.builtin)
			assert.Contains(t, err.Error(), filepath.Join(dir, "local.yml")+": rename it to local.yaml")
			assert.Contains(t, err.Error(), filepath.Join(dir, ".hidden.yaml"))
			assert.Contains(t, err.Error(), "name starts with a dot")
			assert.NotContains(t, err.Error(), "notes.md")
			assert.NotContains(t, err.Error(), "old.yml")
		})
	}
}

// A .yml file must not let a lower layer answer for its name: build.yml in
// the repository would otherwise start the built-in build.
func TestPipelineLoadRefusesAYmlFile(t *testing.T) {
	for _, name := range []string{"local", "build"} {
		t.Run(name, func(t *testing.T) {
			root, dir := layerDir(t, "pipelines", name+".yml")

			_, err := NewPipelineStore(root, "").Load(name)
			require.Error(t, err)
			assert.Contains(t, err.Error(), filepath.Join(dir, name+".yml")+": rename it to "+name+".yaml")
		})
	}
}

// What the binary ships trips none of the file checks.
func TestBuiltInSetListsWithoutError(t *testing.T) {
	ps := NewPipelineStore("", "")
	names, err := ps.List()
	require.NoError(t, err)
	require.NotEmpty(t, names)
	for _, name := range names {
		_, err := ps.Load(name)
		assert.NoError(t, err, name)
	}
	types, err := NewArchetypeStore("", "").List()
	require.NoError(t, err)
	assert.NotEmpty(t, types)
}
