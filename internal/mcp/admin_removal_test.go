//go:build linux || darwin

package mcp_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	mcplib "github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Administration is done through the CLI and the MCP tools, not through slash
// commands: the plugin ships only the commands a person types to switch ethos
// on or off and to see the team.
func TestPluginShipsOnlyEnableDisableAndTeamCommands(t *testing.T) {
	entries, err := os.ReadDir(filepath.Join("..", "..", "plugin", "commands"))
	require.NoError(t, err)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	assert.ElementsMatch(t, []string{
		"disable.md", "disable-dev.md",
		"enable.md", "enable-dev.md",
		"team.md", "team-dev.md",
	}, names)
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
}
