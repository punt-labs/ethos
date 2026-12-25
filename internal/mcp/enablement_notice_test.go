package mcp

import (
	"context"
	"os/exec"
	"testing"

	"github.com/mark3labs/mcp-go/client"
	mcplib "github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// noticeClient connects an MCP client to a server registered for a fresh git
// checkout, so the enablement tools run as an agent calls them.
func noticeClient(t *testing.T) *client.Client {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, exec.Command("git", "-C", dir, "init", "-q").Run())
	h := testHandler(t)
	loc := StoreLocation{Root: dir, Checkout: dir}
	h.RelocateStore(loc, func() StoreLocation { return loc }, func(StoreLocation) *Handler { return h })
	srv := mcpserver.NewMCPServer("test", "0.0.0", mcpserver.WithToolCapabilities(true))
	h.RegisterTools(srv)
	c, err := client.NewInProcessClient(srv)
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() })
	ctx := context.Background()
	require.NoError(t, c.Start(ctx))
	init := mcplib.InitializeRequest{}
	init.Params.ProtocolVersion = mcplib.LATEST_PROTOCOL_VERSION
	init.Params.ClientInfo = mcplib.Implementation{Name: "test", Version: "0.0.0"}
	_, err = c.Initialize(ctx, init)
	require.NoError(t, err)
	return c
}

// callAll returns every text block of a tool result, joined.
func callAll(t *testing.T, c *client.Client, tool string, args map[string]any) string {
	t.Helper()
	req := mcplib.CallToolRequest{}
	req.Params.Name = tool
	req.Params.Arguments = args
	res, err := c.CallTool(context.Background(), req)
	require.NoError(t, err)
	var out string
	for _, c := range res.Content {
		tc, ok := c.(mcplib.TextContent)
		require.True(t, ok, "expected TextContent, got %T", c)
		out += tc.Text + "\n"
	}
	require.False(t, res.IsError, out)
	return out
}

const (
	noticeLive    = "repository tools are now live"
	noticeSkip    = "repository tools now skip their work"
	noticeStaleIn = "server instructions sent at startup no longer describe this checkout"
)

// A call that flips the checkout's effective state says so, and says the
// startup instructions are stale; a call that changes nothing stays quiet.
func TestEnablementCallsNoticeAStateChange(t *testing.T) {
	c := noticeClient(t)
	local := map[string]any{"scope": "local"}
	enable := map[string]any{"action": "enable", "scope": "local"}
	disable := map[string]any{"action": "disable", "scope": "local"}

	out := callAll(t, c, "enablement", enable)
	assert.Contains(t, out, noticeLive)
	assert.Contains(t, out, noticeStaleIn)

	out = callAll(t, c, "enablement", enable)
	assert.NotContains(t, out, noticeLive, "enable on an enabled checkout changed nothing")
	assert.NotContains(t, out, noticeStaleIn)

	out = callAll(t, c, "enablement", disable)
	assert.Contains(t, out, noticeSkip)
	assert.Contains(t, out, noticeStaleIn)

	out = callAll(t, c, "enablement", disable)
	assert.NotContains(t, out, noticeSkip, "disable on a disabled checkout changed nothing")
	assert.NotContains(t, out, noticeStaleIn)

	out = callAll(t, c, "enable", local)
	assert.Contains(t, out, noticeLive, "the enable alias says so too")
	assert.Contains(t, out, noticeStaleIn)

	out = callAll(t, c, "disable", local)
	assert.Contains(t, out, noticeSkip, "the disable alias says so too")
	assert.Contains(t, out, noticeStaleIn)

	out = callAll(t, c, "status", nil)
	assert.NotContains(t, out, noticeStaleIn, "status changes nothing")
}
