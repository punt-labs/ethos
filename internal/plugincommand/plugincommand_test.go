package plugincommand

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCommandsMatchPluginDir keeps the literal set equal to the commands under
// plugin/commands/: a command added or removed there without updating the set
// would go uncounted, or be counted under a name ethos no longer ships.
func TestCommandsMatchPluginDir(t *testing.T) {
	entries, err := os.ReadDir(filepath.Join("..", "..", "plugin", "commands"))
	require.NoError(t, err, "plugin/commands must be readable from the repo")
	var onDisk []string
	for _, e := range entries {
		name, ok := strings.CutSuffix(e.Name(), ".md")
		if e.IsDir() || !ok || strings.HasSuffix(name, "-dev") {
			continue
		}
		onDisk = append(onDisk, name)
	}
	sort.Strings(onDisk)
	want := Names()
	sort.Strings(want)
	assert.Equal(t, onDisk, want, "plugincommand.commands must match plugin/commands/ exactly")
}

func TestIs(t *testing.T) {
	assert.True(t, Is("team"))
	assert.True(t, Is("enable"))
	assert.True(t, Is("pipeline"), "starting work from a template is a slash command")
	assert.False(t, Is("identity"), "administration is not a slash command")
	assert.False(t, Is("team-dev"), "the development copy is not a separate command")
	assert.False(t, Is("optimize-team"), "a skill is not a slash command")
	assert.False(t, Is(""))
}
