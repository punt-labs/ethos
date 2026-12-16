//go:build linux || darwin

package main

import (
	"context"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/diagnostic"
)

// The server's usage capture accepts exactly the tools and actions it
// registered, including ones the old hand-kept schema never listed.
func TestStartUsageForServerCountsRegisteredTools(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ETHOS_TELEMETRY", "on")
	t.Setenv("PUNT_TELEMETRY", "on")
	saved, savedCommands := processUsage, usageCommands
	t.Cleanup(func() { processUsage, usageCommands = saved, savedCommands })
	// startLogging fills the command tree before the server starts.
	usageCommands = []diagnostic.Command{"serve"}

	s := server.NewMCPServer("usage-test", "1")
	s.AddTool(mcp.NewTool("enablement", mcp.WithString("action", mcp.Enum("enable", "disable"))),
		func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) { return nil, nil })
	s.AddTool(mcp.NewTool("status"),
		func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) { return nil, nil })
	startUsageForServer(s)
	require.NotNil(t, processUsage)
	processUsage.ToolCall(diagnostic.ToolCall{Tool: "enablement", Action: "disable"})
	processUsage.ToolCall(diagnostic.ToolCall{Tool: "status"})
	processUsage.ToolCall(diagnostic.ToolCall{Tool: "not-registered"})
	processUsage.Close()

	rows := usageRows(t, home)["ethos.mcp.call"]
	require.Len(t, rows, 2, "only registered tools are counted: %v", rows)
	require.Equal(t, "enablement", rows[0]["tool"])
	require.Equal(t, "disable", rows[0]["action"])
	require.Equal(t, "status", rows[1]["tool"])
}

// The feature-use handler reads the payload into the invocation and writes
// nothing to stdout, so Claude Code sees no hook output.
func TestHookFeatureUseNamesTheFeatureAndPrintsNothing(t *testing.T) {
	ctx, h := diagnostic.WithHookInvocation(context.Background())
	var out strings.Builder
	hookFeatureUseCmd.SetContext(ctx)
	hookFeatureUseCmd.SetIn(strings.NewReader(typedCommand))
	hookFeatureUseCmd.SetOut(&out)
	t.Cleanup(func() {
		hookFeatureUseCmd.SetIn(nil)
		hookFeatureUseCmd.SetOut(nil)
		hookFeatureUseCmd.SetContext(context.Background())
	})
	require.NoError(t, hookFeatureUseCmd.RunE(hookFeatureUseCmd, nil))
	require.Equal(t, "command:identity", h.Feature())
	require.Empty(t, out.String())
}
