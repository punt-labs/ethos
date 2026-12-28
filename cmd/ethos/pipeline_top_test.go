//go:build linux || darwin

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// pipelineTopEnv is a repository with the djb evaluator and one template of
// its own that states no when line.
func pipelineTopEnv(t *testing.T) *cliSubprocessEnv {
	t.Helper()
	se := setupCLISubprocessEnv(t)
	seedEvaluator(t, filepath.Join(se.home, ".punt-labs", "ethos"))
	path := filepath.Join(se.repo, ".punt-labs", "ethos", "pipelines", "silent.yaml")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte("name: silent\nstages:\n  - name: only\n    archetype: implement\n"), 0o600))
	return se
}

func TestCLI_PipelineCommandsAreTopLevel(t *testing.T) {
	se := pipelineTopEnv(t)

	stdout, stderr, code := runCLI(t, se, "pipeline", "list")
	require.Equal(t, 0, code, "list: %s", stderr)
	assert.Contains(t, stdout, "build")
	assert.Contains(t, stdout, "silent")

	stdout, stderr, code = runCLI(t, se, "pipeline", "show", "build")
	require.Equal(t, 0, code, "show: %s", stderr)
	assert.Contains(t, stdout, "land")

	stdout, stderr, code = runCLI(t, se, "pipeline", "start", "build",
		"--leader", "claude", "--worker", "bwk", "--evaluator", "djb",
		"--ticket", "PL-1", "--var", "feature=f", "--var", "target=a.go", "--dry-run")
	require.Equal(t, 0, code, "start: %s", stderr)
	assert.Contains(t, stdout, "Dry run pipeline build-")

	_, stderr, code = runCLI(t, se, "pipeline", "start", "nosuch", "--leader", "claude")
	assert.NotEqual(t, 0, code)
	assert.Contains(t, stderr, "pipeline start:")

	for _, args := range [][]string{
		{"mission", "pipeline", "list"},
		{"mission", "pipeline", "show", "build"},
		{"pipeline", "instantiate", "build"},
	} {
		stdout, stderr, code = runCLI(t, se, args...)
		assert.Equal(t, 2, code, "%v: %s", args, stdout)
		assert.Contains(t, stderr, "unknown command", "%v", args)
	}
}

// pick prints one row per template that states a when line.
func TestCLI_PipelinePick(t *testing.T) {
	se := pipelineTopEnv(t)

	stdout, stderr, code := runCLI(t, se, "pipeline", "pick")
	require.Equal(t, 0, code, "pick: %s", stderr)
	assert.Regexp(t, `(?m)^SITUATION +PIPELINE$`, stdout)
	assert.Regexp(t, `(?m)^A bug whose cause is unknown +diagnose$`, stdout)
	assert.NotContains(t, stdout, "silent")

	stdout, stderr, code = runCLI(t, se, "pipeline", "pick", "--json")
	require.Equal(t, 0, code, "pick --json: %s", stderr)
	var rows []struct {
		When     string `json:"when"`
		Pipeline string `json:"pipeline"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &rows))
	got := map[string]string{}
	for _, r := range rows {
		got[r.Pipeline] = r.When
	}
	assert.Equal(t, "A bug whose cause is unknown", got["diagnose"])
	assert.NotContains(t, got, "silent")
}

// A template that cannot be read is an error, not a shorter table.
func TestCLI_PipelinePickRefusesABrokenTemplate(t *testing.T) {
	se := pipelineTopEnv(t)
	require.NoError(t, os.WriteFile(
		filepath.Join(se.repo, ".punt-labs", "ethos", "pipelines", "broken.yaml"),
		[]byte("name: [\n"), 0o600))

	stdout, stderr, code := runCLI(t, se, "pipeline", "pick")
	assert.Equal(t, 1, code, "pick: %s", stdout)
	assert.Contains(t, stderr, "pipeline pick:")
	assert.Contains(t, stderr, "broken")
}
