//go:build linux || darwin

package mcp_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	mcplib "github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Administration is done through the CLI and the MCP tools, not through slash
// commands: the plugin ships only the commands a person types to switch ethos
// on or off, to see the team, and to start work from a pipeline. The
// development plugin adds a -dev copy of each; a release removes the copies.
func TestPluginShipsOnlyEnableDisablePipelineAndTeamCommands(t *testing.T) {
	entries, err := os.ReadDir(filepath.Join("..", "..", "plugin", "commands"))
	require.NoError(t, err)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	manifest, err := os.ReadFile(filepath.Join("..", "..", "plugin", ".claude-plugin", "plugin.json"))
	require.NoError(t, err)
	var plugin struct{ Name string }
	require.NoError(t, json.Unmarshal(manifest, &plugin))
	want := []string{"disable.md", "enable.md", "pipeline.md", "team.md"}
	if plugin.Name != "ethos" {
		require.Equal(t, "ethos-dev", plugin.Name)
		want = append(want, "disable-dev.md", "enable-dev.md", "pipeline-dev.md", "team-dev.md")
	}
	assert.ElementsMatch(t, want, names)
}

// enablement is the only tool that switches ethos on or off.
func TestMCP_ToolsListHasNoEnableOrDisableTool(t *testing.T) {
	require.NotEmpty(t, ethosBinary, "ethos binary not built")
	c := startMCPClient(t, setupMCPTestEnv(t))

	ctx, cancel := context.WithTimeout(context.Background(), mcpRPCTimeout)
	defer cancel()
	result, err := c.ListTools(ctx, mcplib.ListToolsRequest{})
	require.NoError(t, err)
	var names []string
	for _, tool := range result.Tools {
		names = append(names, tool.Name)
	}
	t.Logf("tools: %v", names)

	assert.Contains(t, names, "enablement")
	assert.NotContains(t, names, "enable")
	assert.NotContains(t, names, "disable")

	// A call to a removed name is refused, not routed to enablement.
	for _, removed := range []string{"enable", "disable"} {
		req := mcplib.CallToolRequest{}
		req.Params.Name = removed
		req.Params.Arguments = map[string]any{"scope": "local"}
		res, err := c.CallTool(ctx, req)
		if err == nil {
			require.NotNil(t, res)
			assert.True(t, res.IsError, "call to removed tool %q succeeded", removed)
		}
	}

	// Each shipped slash command may call only a tool the server registers,
	// under the plugin name its file is installed with.
	entries, err := os.ReadDir(filepath.Join("..", "..", "plugin", "commands"))
	require.NoError(t, err)
	toolRef := regexp.MustCompile(`mcp__plugin_(ethos(?:-dev)?)_self__([a-z_]+)`)
	for _, e := range entries {
		data, err := os.ReadFile(filepath.Join("..", "..", "plugin", "commands", e.Name()))
		require.NoError(t, err)
		refs := toolRef.FindAllStringSubmatch(string(data), -1)
		require.NotEmpty(t, refs, "%s names no ethos MCP tool", e.Name())
		wantPlugin := "ethos"
		if strings.HasSuffix(e.Name(), "-dev.md") {
			wantPlugin = "ethos-dev"
		}
		for _, ref := range refs {
			assert.Equal(t, wantPlugin, ref[1], "%s names a tool under the wrong plugin: %s", e.Name(), ref[0])
			assert.Contains(t, names, ref[2], "%s names %s, which the server does not register", e.Name(), ref[0])
		}
	}
}
