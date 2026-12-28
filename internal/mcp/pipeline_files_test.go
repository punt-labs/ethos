package mcp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// listWithFile runs the list method with one extra file in the machine
// store's pipelines directory and returns the listed names, the warnings and
// the file's path.
func listWithFile(t *testing.T, file, body string) (c func(map[string]any) (string, bool), names, warnings []string, path string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".punt-labs", "ethos", "pipelines")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	path = filepath.Join(dir, file)
	require.NoError(t, os.WriteFile(path, []byte(body), 0o644))
	client := pipelineClient(t, testHandlerWithMissions(t))
	c = func(args map[string]any) (string, bool) { return callVia(t, client, "pipeline", args) }

	text, isErr := c(map[string]any{"method": "list"})
	require.False(t, isErr, text)
	var got struct {
		Pipelines []struct{ Name string } `json:"pipelines"`
		Warnings  []string                `json:"warnings"`
	}
	require.NoError(t, json.Unmarshal([]byte(text), &got))
	for _, p := range got.Pipelines {
		names = append(names, p.Name)
	}
	return c, names, got.Warnings, path
}

func TestPipelineTool_NameMustMatchTheFileName(t *testing.T) {
	call, names, warnings, path := listWithFile(t, "My_Flow.yaml",
		"name: my-flow\nstages:\n  - name: only\n    archetype: implement\n")
	want := path + `: name "my-flow" differs from the file name; make them match (rename the file to my-flow.yaml)`

	assert.NotContains(t, names, "my-flow")
	assert.Contains(t, names, "build")
	require.Len(t, warnings, 1)
	assert.Contains(t, warnings[0], want)

	for _, method := range []string{"show", "start"} {
		text, isErr := call(map[string]any{"method": method, "name": "My_Flow", "leader": "claude"})
		assert.True(t, isErr, "%s: %s", method, text)
		assert.Contains(t, text, want, method)
	}
}

func TestPipelineTool_RefusesAYmlTemplate(t *testing.T) {
	call, names, warnings, path := listWithFile(t, "local.yml",
		"stages:\n  - name: only\n    archetype: implement\n")
	want := path + ": rename it to local.yaml"

	assert.Contains(t, names, "build")
	require.Len(t, warnings, 1)
	assert.Contains(t, warnings[0], want)

	text, isErr := call(map[string]any{"method": "show", "name": "local"})
	assert.True(t, isErr, text)
	assert.Contains(t, text, want)
}

// The refusal of an unknown method names the ones the schema declares.
func TestPipelineTool_UnknownMethodNamesTheValidOnes(t *testing.T) {
	h, c := pipelineFixture(t)
	text, isErr := callVia(t, c, "pipeline", map[string]any{"method": "bogus"})
	assert.True(t, isErr, text)

	schema, ok := h.pipelineTool().InputSchema.Properties["method"].(map[string]any)
	require.True(t, ok)
	enum, ok := schema["enum"].([]string)
	require.True(t, ok, "enum: %T", schema["enum"])
	assert.Equal(t, `unknown method "bogus"; methods are `+strings.Join(enum, ", "), text)
}
