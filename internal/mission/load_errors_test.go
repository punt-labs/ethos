package mission

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A repository or bundle file that is a link to nothing is not an absent
// file: the built-in one must not answer for it.
func TestADanglingSymlinkIsNotReadAsAbsent(t *testing.T) {
	for _, layer := range []string{"repo", "bundle"} {
		t.Run(layer, func(t *testing.T) {
			root := t.TempDir()
			link := func(sub, name string) string {
				path := filepath.Join(root, sub, name+".yaml")
				require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
				require.NoError(t, os.Symlink(path+".gone", path))
				return path
			}
			typePath := link("archetypes", "implement")
			templatePath := link("pipelines", "build")
			repo, bundle := root, ""
			if layer == "bundle" {
				repo, bundle = "", root
			}
			as := NewArchetypeStoreWithBundle(repo, bundle, "")
			ps := NewPipelineStoreWithBundle(repo, bundle, "")

			_, err := as.Load("implement")
			assert.ErrorContains(t, err, typePath)
			_, err = as.Exists("implement")
			assert.ErrorContains(t, err, typePath)
			_, err = ps.Load("build")
			assert.ErrorContains(t, err, templatePath)
			_, err = ps.Exists("build")
			assert.ErrorContains(t, err, templatePath)
		})
	}
}

// A file that does not parse or validate is named by its path.
func TestLoadErrorsNameTheFile(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "archetypes", "broken.yaml"), "name: [\n")
	writeFile(t, filepath.Join(root, "pipelines", "broken.yaml"), "name: [\n")
	writeFile(t, filepath.Join(root, "pipelines", "empty.yaml"), "name: empty\n")
	as := NewArchetypeStore(root, "")
	ps := NewPipelineStore(root, "")

	_, err := as.Load("broken")
	assert.ErrorContains(t, err, filepath.Join(root, "archetypes", "broken.yaml"))
	for _, name := range []string{"broken", "empty"} {
		_, err = ps.Load(name)
		assert.ErrorContains(t, err, filepath.Join(root, "pipelines", name+".yaml"))
	}
}

// A stage type that cannot be read stops the run: its budget would otherwise
// be left out without a word.
func TestInstantiateReportsAnUnreadableStageType(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "archetypes", "implement.yaml"), "name: [\n")
	p := &Pipeline{Name: "p", Stages: []Stage{{Name: "one", Archetype: "implement"}}}

	_, err := Instantiate(p, InstantiateOptions{Leader: "claude", Archetypes: NewArchetypeStore(root, "")})
	assert.ErrorContains(t, err, filepath.Join(root, "archetypes", "implement.yaml"))
}
