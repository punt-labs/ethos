package mission

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/punt-labs/ethos/v4/internal/seed/sidecar"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Load answers for the types compiled into the binary, so Exists and List
// must too: a host that never ran seed still creates missions of them.
func TestArchetypeStoreExistsAndListIncludeBuiltins(t *testing.T) {
	shipped, err := shippedArchetypes()
	require.NoError(t, err)
	current := slices.DeleteFunc(slices.Clone(shipped), retired)
	require.NotEmpty(t, current)
	for _, n := range sidecar.RetiredArchetypes {
		require.Contains(t, shipped, n, "a retired type has no built-in file for stored missions")
	}

	global := t.TempDir()
	writeArchetypeFile(t, global, "implement", "name: implement\n")
	writeArchetypeFile(t, global, "mine", "name: mine\n")

	tests := []struct {
		name  string
		store *ArchetypeStore
		want  []string
	}{
		{name: "no layers", store: NewArchetypeStore("", ""), want: current},
		{name: "empty layers", store: NewArchetypeStore(t.TempDir(), t.TempDir()), want: current},
		{name: "machine layer", store: NewArchetypeStore("", global), want: append(slices.Clone(current), "mine")},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			names, err := tc.store.List()
			require.NoError(t, err)
			seen := map[string]int{}
			for _, n := range names {
				seen[n]++
				assert.True(t, exists(t, tc.store, n), "listed type %q does not exist", n)
			}
			for _, n := range tc.want {
				assert.True(t, exists(t, tc.store, n), "Exists(%q)", n)
				assert.Equal(t, 1, seen[n], "List holds %q that many times: %v", n, names)
			}
			assert.False(t, exists(t, tc.store, "no-such-type"))
			// A retired type stays compiled in so stored missions load; it
			// is not offered to new ones.
			for _, n := range sidecar.RetiredArchetypes {
				assert.False(t, exists(t, tc.store, n), "Exists(%q)", n)
				assert.Zero(t, seen[n], "List holds retired %q", n)
				_, err := tc.store.Load(n)
				assert.NoError(t, err, "Load(%q)", n)
			}
		})
	}
}

// exists is Exists for a store whose layers must all be readable.
func exists(t *testing.T, s interface{ Exists(string) (bool, error) }, name string) bool {
	t.Helper()
	ok, err := s.Exists(name)
	require.NoError(t, err, "Exists(%q)", name)
	return ok
}

// A file in the repository or its bundle changes a shipped type or
// template; a machine file of the same name does not.
func TestLayerOrderForShippedAndOwnNames(t *testing.T) {
	repo, bundle, global := t.TempDir(), t.TempDir(), t.TempDir()
	for dir, from := range map[string]string{repo: "repo", bundle: "bundle", global: "machine"} {
		names := map[string][]string{
			"repo":    {"git"},
			"bundle":  {"git", "implement"},
			"machine": {"git", "implement", "review", "report", "mine"},
		}[from]
		for _, n := range names {
			writeArchetypeFile(t, dir, n, "name: "+n+"\ndescription: "+from+"\n")
		}
	}
	s := NewArchetypeStoreWithBundle(repo, bundle, global)

	for name, layer := range map[string]string{
		"git": "repo-local", "implement": "bundle", "review": "embedded", "report": "embedded", "mine": "global",
	} {
		_, got, err := s.LoadLayer(name)
		require.NoError(t, err, name)
		assert.Equal(t, layer, got, name)
	}
	assert.False(t, exists(t, s, "report"), "a machine file offers a retired type")
	names, err := s.List()
	require.NoError(t, err)
	assert.NotContains(t, names, "report")
	assert.Contains(t, names, "mine")
}

// A configuration that does not say whether the machine store may be read is
// an error from any lookup that would have to read it, not a shorter list.
func TestStoresReportAConfigTheyCannotFollow(t *testing.T) {
	tests := []struct {
		name  string
		write func(t *testing.T, path string)
		want  string
	}{
		{name: "unknown resolution", want: "unknown resolution", write: func(t *testing.T, path string) {
			require.NoError(t, os.WriteFile(path, []byte("resolution: repo_only\n"), 0o600))
		}},
		{name: "dangling symlink", want: "dangling symlink", write: func(t *testing.T, path string) {
			require.NoError(t, os.Symlink(path+".gone", path))
		}},
		{name: "unparseable", want: "parsing repo config", write: func(t *testing.T, path string) {
			require.NoError(t, os.WriteFile(path, []byte("resolution: [\n"), 0o600))
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			repo, global := t.TempDir(), t.TempDir()
			ethos := filepath.Join(repo, ".punt-labs", "ethos")
			require.NoError(t, os.MkdirAll(ethos, 0o700))
			tc.write(t, filepath.Join(repo, ".punt-labs", "ethos.yaml"))
			writeArchetypeFile(t, global, "machine-type", "name: machine-type\n")

			ps := NewPipelineStore(ethos, global)
			_, err := ps.List()
			assert.ErrorContains(t, err, tc.want)
			_, err = ps.Exists("machine-only")
			assert.ErrorContains(t, err, tc.want)
			_, err = ps.Load("machine-only")
			assert.ErrorContains(t, err, tc.want)

			as := NewArchetypeStore(ethos, global)
			_, err = as.List()
			assert.ErrorContains(t, err, tc.want)
			_, err = as.Exists("machine-type")
			assert.ErrorContains(t, err, tc.want)
			_, err = as.Load("machine-type")
			assert.ErrorContains(t, err, tc.want)
		})
	}
}

// A type file that cannot be examined is reported, not treated as absent.
func TestExistsReportsAStatFailure(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "archetypes"), nil, 0o600))
	_, err := NewArchetypeStore("", root).Exists("mine")
	assert.ErrorContains(t, err, "looking for mine.yaml")
}

// Every stage of every shipped template is of a type a new mission may use.
func TestShippedTemplatesUseCurrentBuiltInTypes(t *testing.T) {
	templates, err := shippedPipelines()
	require.NoError(t, err)
	require.NotEmpty(t, templates)
	types, err := shippedArchetypes()
	require.NoError(t, err)

	s := NewPipelineStore("", "")
	for _, name := range templates {
		p, err := s.Load(name)
		require.NoError(t, err, name)
		for _, stage := range p.Stages {
			if stage.Pipeline != "" {
				continue // its child runs have the missions
			}
			assert.Contains(t, types, stage.Archetype, "%s stage %s", name, stage.Name)
			assert.False(t, retired(stage.Archetype), "%s stage %s uses retired %s", name, stage.Name, stage.Archetype)
		}
	}
}
