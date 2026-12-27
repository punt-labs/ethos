package plugincommand

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestPipelineDevCommandMatches keeps the two copies of the pipeline command
// from drifting: they may differ only in the development plugin's tool prefix
// and command name.
func TestPipelineDevCommandMatches(t *testing.T) {
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join("..", "..", "plugin", "commands", name))
		require.NoError(t, err)
		return string(b)
	}
	want := strings.NewReplacer(
		"mcp__plugin_ethos_self__", "mcp__plugin_ethos-dev_self__",
		"/ethos:pipeline", "/ethos-dev:pipeline-dev",
	).Replace(read("pipeline.md"))
	assert.Equal(t, want, read("pipeline-dev.md"))
}
