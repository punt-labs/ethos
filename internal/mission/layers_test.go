package mission

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
}

// A store built once, as the MCP server's is, follows a config that changes
// after it was built.
func TestStoresFollowAChangedConfig(t *testing.T) {
	repo, global := t.TempDir(), t.TempDir()
	ethosRoot := filepath.Join(repo, ".punt-labs", "ethos")
	writeFile(t, filepath.Join(global, "archetypes", "mine.yaml"), "name: mine\n")
	writeFile(t, filepath.Join(global, "pipelines", "mine.yaml"), "name: mine\nstages:\n  - name: only\n    archetype: mine\n")
	as := NewArchetypeStore(ethosRoot, global)
	ps := NewPipelineStore(ethosRoot, global)

	check := func(want bool) {
		t.Helper()
		ok, err := as.Exists("mine")
		require.NoError(t, err)
		assert.Equal(t, want, ok, "type exists")
		ok, err = ps.Exists("mine")
		require.NoError(t, err)
		assert.Equal(t, want, ok, "pipeline exists")
	}
	check(true)
	writeFile(t, filepath.Join(repo, ".punt-labs", "ethos.yaml"), "resolution: repo-only\n")
	check(false)
	writeFile(t, filepath.Join(repo, ".punt-labs", "ethos.yaml"), "resolution: layered\n")
	check(true)
}

// A filesystem that ignores case opens a machine file under any spelling of a
// shipped name, so no spelling of one reaches the machine store.
func TestAShippedNameInAnotherCaseIsNotReadFromTheMachineStore(t *testing.T) {
	global := t.TempDir()
	writeFile(t, filepath.Join(global, "archetypes", "Review.yaml"), "name: Review\n")
	writeFile(t, filepath.Join(global, "pipelines", "Build.yaml"), "name: build\nstages:\n  - name: only\n    archetype: implement\n")
	as := NewArchetypeStore("", global)
	ps := NewPipelineStore("", global)

	_, err := as.Load("Review")
	assert.ErrorIs(t, err, ErrArchetypeNotFound)
	ok, err := as.Exists("Review")
	require.NoError(t, err)
	assert.False(t, ok)
	names, err := as.List()
	require.NoError(t, err)
	assert.NotContains(t, names, "Review")

	_, err = ps.Load("Build")
	assert.ErrorIs(t, err, ErrPipelineNotFound)
	ok, err = ps.Exists("Build")
	require.NoError(t, err)
	assert.False(t, ok)
	names, err = ps.List()
	require.NoError(t, err)
	assert.NotContains(t, names, "Build")
}

func TestFromMachineRefusesAShippedNameInAnyCase(t *testing.T) {
	// A machine layer that ignores case: it has a file for every name.
	asked := ""
	load := func(name string) (string, error) {
		asked = name
		return "machine copy", nil
	}
	for _, name := range []string{"build", "Build", "BUILD"} {
		_, err := fromMachine("pipeline", name, []string{"build"}, ErrPipelineNotFound, load)
		assert.ErrorIs(t, err, ErrPipelineNotFound, name)
	}
	assert.Empty(t, asked, "the machine layer was asked for a shipped name")

	got, err := fromMachine("pipeline", "mine", []string{"build"}, ErrPipelineNotFound, load)
	require.NoError(t, err)
	assert.Equal(t, "machine copy", got)
}
