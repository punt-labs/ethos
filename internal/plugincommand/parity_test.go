package plugincommand

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestPipelineDevCommandMatches keeps the two copies of the pipeline command
// from drifting: they may differ only in the development plugin's tool prefix
// and command name. A release renames the plugin to ethos and removes the -dev
// copy, so on a release commit the copy must be absent.
func TestPipelineDevCommandMatches(t *testing.T) {
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join("..", "..", "plugin", "commands", name))
		require.NoError(t, err)
		return string(b)
	}
	manifest, err := os.ReadFile(filepath.Join("..", "..", "plugin", ".claude-plugin", "plugin.json"))
	require.NoError(t, err)
	var plugin struct{ Name string }
	require.NoError(t, json.Unmarshal(manifest, &plugin))
	if plugin.Name == "ethos" {
		assert.NoFileExists(t, filepath.Join("..", "..", "plugin", "commands", "pipeline-dev.md"))
		return
	}
	require.Equal(t, "ethos-dev", plugin.Name)
	want := strings.NewReplacer(
		"mcp__plugin_ethos_self__", "mcp__plugin_ethos-dev_self__",
		"/ethos:pipeline", "/ethos-dev:pipeline-dev",
	).Replace(read("pipeline.md"))
	assert.Equal(t, want, read("pipeline-dev.md"))
}
