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

// writeRepoPipeline writes a file into the repository's pipelines directory
// and returns its path.
func writeRepoPipeline(t *testing.T, se *cliSubprocessEnv, file, body string) string {
	t.Helper()
	path := filepath.Join(se.repo, ".punt-labs", "ethos", "pipelines", file)
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	return path
}

// listedNames decodes list --json output.
func listedNames(t *testing.T, stdout string) []string {
	t.Helper()
	var entries []struct {
		Name string `json:"name"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &entries), "stdout: %s", stdout)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name)
	}
	return names
}

// list prints what it could load and then fails, naming each file it could
// not.
func TestCLI_PipelineListFailsOnATemplateItCannotRead(t *testing.T) {
	se := pipelineTopEnv(t)
	broken := writeRepoPipeline(t, se, "broken.yaml", "name: [\n")
	empty := writeRepoPipeline(t, se, "empty.yaml", "name: empty\n")

	stdout, stderr, code := runCLI(t, se, "pipeline", "list")
	assert.Equal(t, 1, code, "list: %s", stderr)
	assert.Contains(t, stdout, "silent")
	assert.Contains(t, stdout, "build")
	assert.Contains(t, stderr, broken)
	assert.Contains(t, stderr, empty)

	stdout, stderr, code = runCLI(t, se, "pipeline", "list", "--json")
	assert.Equal(t, 1, code, "list --json: %s", stderr)
	names := listedNames(t, stdout)
	assert.Contains(t, names, "silent")
	assert.Contains(t, names, "build")
	assert.Contains(t, stderr, broken)
	assert.Contains(t, stderr, empty)
}

// A template whose name: differs from its file name is refused the same way
// everywhere: list would print a name show and start cannot find.
func TestCLI_PipelineNameMustMatchTheFileName(t *testing.T) {
	se := pipelineTopEnv(t)
	path := writeRepoPipeline(t, se, "My_Flow.yaml",
		"name: my-flow\nwhen: Never\nstages:\n  - name: only\n    archetype: implement\n")
	want := path + `: name "my-flow" differs from the file name; make them match (rename the file to my-flow.yaml)`

	stdout, stderr, code := runCLI(t, se, "pipeline", "list")
	assert.Equal(t, 1, code, "list: %s", stderr)
	assert.NotContains(t, stdout, "my-flow")
	assert.Contains(t, stdout, "silent")
	assert.Contains(t, stderr, want)

	stdout, stderr, code = runCLI(t, se, "pipeline", "list", "--json")
	assert.Equal(t, 1, code, "list --json: %s", stderr)
	assert.NotContains(t, listedNames(t, stdout), "my-flow")
	assert.Contains(t, stderr, want)

	for _, args := range [][]string{
		{"pipeline", "show", "My_Flow"},
		{"pipeline", "start", "My_Flow", "--leader", "claude", "--dry-run"},
		{"pipeline", "pick"},
	} {
		stdout, stderr, code = runCLI(t, se, args...)
		assert.Equal(t, 1, code, "%v: %s", args, stdout)
		assert.Contains(t, stderr, want, "%v", args)
	}
}

// A .yml template is refused by name, not left out without a word.
func TestCLI_PipelineRefusesAYmlTemplate(t *testing.T) {
	se := pipelineTopEnv(t)
	path := writeRepoPipeline(t, se, "local.yml",
		"name: local\nwhen: Never\nstages:\n  - name: only\n    archetype: implement\n")
	want := path + ": rename it to local.yaml"

	for _, args := range [][]string{
		{"pipeline", "list"},
		{"pipeline", "list", "--json"},
		{"pipeline", "pick"},
		{"pipeline", "show", "local"},
		{"pipeline", "start", "local", "--leader", "claude", "--dry-run"},
	} {
		stdout, stderr, code := runCLI(t, se, args...)
		assert.Equal(t, 1, code, "%v: %s", args, stdout)
		assert.Contains(t, stderr, want, "%v", args)
	}
	stdout, _, _ := runCLI(t, se, "pipeline", "list", "--json")
	assert.Contains(t, listedNames(t, stdout), "silent")
}
