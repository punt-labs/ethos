package seed

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// shippedPipelines is each template's stages as name:type, in order.
var shippedPipelines = map[string]string{
	"conceive":  "research:investigate prfaq:write critique:review decide:decide tracker:tracker",
	"groom":     "enumerate:investigate assess:review decide:decide tracker:tracker",
	"shape":     "story:write decide:decide tracker:tracker",
	"prototype": "prototype:prototype critique:review decide:decide tracker:tracker",
	"design":    "design:write critique:review decide:decide tracker:tracker",
	"spike":     "question:write investigate:investigate tracker:tracker",
	"iterate":   "close:investigate propose:write decide:decide split:write tracker:tracker",
	"build":     "open:git implement:implement review:review demo:demo pr:git land:git",
	"diagnose":  "open:git investigate:investigate implement:implement review:review demo:demo pr:git land:git",
	"document":  "open:git write:write review:review pr:git land:git",
	"accept":    "evidence:demo decide:decide tracker:tracker",
	"release":   "scope:investigate notes:write release:git tracker:tracker",
}

// Each template ships its stages in order, each taking its input from the
// one before, and says when to use it and what a run ends in.
func TestShippedPipelines(t *testing.T) {
	entries, err := fs.ReadDir(Pipelines, "sidecar/pipelines")
	require.NoError(t, err)
	var names []string
	for _, e := range entries {
		names = append(names, strings.TrimSuffix(e.Name(), ".yaml"))
	}
	require.Len(t, names, len(shippedPipelines), "shipped: %v", names)

	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			data, err := Pipelines.ReadFile("sidecar/pipelines/" + name + ".yaml")
			require.NoError(t, err)
			var p struct {
				Name        string `yaml:"name"`
				Description string `yaml:"description"`
				When        string `yaml:"when"`
				EndsWith    string `yaml:"ends_with"`
				Stages      []struct {
					Name       string `yaml:"name"`
					Archetype  string `yaml:"archetype"`
					InputsFrom string `yaml:"inputs_from"`
				} `yaml:"stages"`
			}
			require.NoError(t, yaml.Unmarshal(data, &p))
			assert.Equal(t, name, p.Name)
			assert.NotEmpty(t, p.Description)
			assert.NotEmpty(t, p.When)
			assert.NotEmpty(t, p.EndsWith)
			var got []string
			for i, s := range p.Stages {
				got = append(got, s.Name+":"+s.Archetype)
				if i > 0 {
					assert.Equal(t, p.Stages[i-1].Name, s.InputsFrom, "stage %s inputs_from", s.Name)
				}
			}
			assert.Equal(t, shippedPipelines[name], strings.Join(got, " "))
		})
	}
}

// An upgrade removes the retired templates and types an earlier seed wrote,
// and nothing the user wrote or edited.
func TestSeedRetiresTemplatesAndTypes(t *testing.T) {
	dest, skills := t.TempDir(), t.TempDir()
	mf, err := loadManifest(dest)
	require.NoError(t, err)
	s := &seeder{destRoot: dest, skillsRoot: skills, mf: mf, r: &Result{}}
	old := func(rel string, tracked, edited bool) string {
		path := filepath.Join(dest, rel)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, []byte("name: old\n"), 0o600))
		if tracked {
			s.record(scopeEthos, path, hashBytes([]byte("name: old\n")))
		}
		if edited {
			require.NoError(t, os.WriteFile(path, []byte("name: mine\n"), 0o600))
		}
		return path
	}
	removed := []string{
		old("pipelines/quick.yaml", true, false),
		old("archetypes/report.yaml", true, false),
	}
	kept := []string{
		old("pipelines/standard.yaml", true, true),
		old("pipelines/full.yaml", false, false),
		old("archetypes/test.yaml", true, true),
	}
	require.NoError(t, s.mf.save(dest))

	r, err := Seed(dest, skills, false)
	require.NoError(t, err)

	for _, path := range removed {
		assert.NoFileExists(t, path)
		assert.Contains(t, r.Retired, path)
	}
	for _, path := range kept {
		assert.FileExists(t, path)
		assert.NotContains(t, r.Retired, path)
	}
}
