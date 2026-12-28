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
