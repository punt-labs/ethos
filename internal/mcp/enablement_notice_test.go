package mcp

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/client"
	mcplib "github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/resolve"
)

// noticeClient connects an MCP client to a server registered for a fresh git
// checkout, so the enablement tools run as an agent calls them.
func noticeClient(t *testing.T) *client.Client {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, exec.Command("git", "-C", dir, "init", "-q").Run())
	return noticeClientIn(t, dir)
}

// noticeClientIn is noticeClient for a checkout the caller has prepared.
func noticeClientIn(t *testing.T, dir string) *client.Client {
	t.Helper()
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

// The notice follows the resolver's verdict, not the action's name: under an
// opt-out or a personal disable, an enable that leaves the checkout off says
// nothing, and a project-scope call that flips it says so.
func TestEnablementNoticeFollowsEffectiveState(t *testing.T) {
	tests := []struct {
		name    string
		markers []string
		tool    string
		args    map[string]any
	}{
		{"enable local under the committed opt-out", []string{resolve.ProjectOptOutFile}, "enablement", map[string]any{"action": "enable", "scope": "local"}},
		{"enable project under a personal disable", []string{resolve.LocalDisabledFile}, "enablement", map[string]any{"action": "enable", "scope": "project"}},
		{"enable project on a markerless checkout", nil, "enable", map[string]any{"scope": "project"}},
		{"disable local over a project enable", []string{resolve.ProjectEnabledFile}, "disable", map[string]any{"scope": "local"}},
		{"disable project over a project enable", []string{resolve.ProjectEnabledFile}, "enablement", map[string]any{"action": "disable", "scope": "project"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			require.NoError(t, exec.Command("git", "-C", dir, "init", "-q").Run())
			for _, m := range tt.markers {
				path := filepath.Join(dir, m)
				require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
				require.NoError(t, os.WriteFile(path, nil, 0o644))
			}
			c := noticeClientIn(t, dir)
			before, err := resolve.EffectiveEnablement(dir)
			require.NoError(t, err)

			req := mcplib.CallToolRequest{}
			req.Params.Name = tt.tool
			req.Params.Arguments = tt.args
			res, err := c.CallTool(context.Background(), req)
			require.NoError(t, err)
			var out string
			for _, block := range res.Content {
				if tc, ok := block.(mcplib.TextContent); ok {
					out += tc.Text + "\n"
				}
			}

			after, err := resolve.EffectiveEnablement(dir)
			require.NoError(t, err)
			changed := before.Enabled != after.Enabled
			assert.Equal(t, changed, strings.Contains(out, noticeStaleIn),
				"notice iff the effective state changed (before %v, after %v): %s", before, after, out)
			if changed && after.Enabled {
				assert.Contains(t, out, noticeLive)
			}
			if changed && !after.Enabled {
				assert.Contains(t, out, noticeSkip)
			}
			if !changed {
				assert.NotContains(t, out, noticeLive)
				assert.NotContains(t, out, noticeSkip)
			}
		})
	}
}

// callResult returns every text block of a tool result and whether it is an error.
func callResult(t *testing.T, c *client.Client, tool string, args map[string]any) (string, bool) {
	t.Helper()
	req := mcplib.CallToolRequest{}
	req.Params.Name = tool
	req.Params.Arguments = args
	res, err := c.CallTool(context.Background(), req)
	require.NoError(t, err)
	var out string
	for _, block := range res.Content {
		if tc, ok := block.(mcplib.TextContent); ok {
			out += tc.Text + "\n"
		}
	}
	return out, res.IsError
}

func markedCheckout(t *testing.T, markers ...string) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, exec.Command("git", "-C", dir, "init", "-q").Run())
	for _, m := range markers {
		path := filepath.Join(dir, m)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, nil, 0o644))
	}
	return dir
}

const noticeUnconfirmed = "could not confirm this checkout's state; call status"

// A call that moves the checkout between two off states changes which startup
// text applies (personal disable, then the committed opt-out) without turning
// the tools on or off: the notice says the instructions are stale and does not
// say the tools went live or skip.
func TestEnablementNoticeOnDecidingFileChange(t *testing.T) {
	dir := markedCheckout(t, resolve.LocalDisabledFile)
	c := noticeClientIn(t, dir)
	before, err := resolve.EffectiveEnablement(dir)
	require.NoError(t, err)
	require.Equal(t, resolve.EnablementState{DecidingFile: resolve.LocalDisabledFile}, before)

	out := callAll(t, c, "enablement", map[string]any{"action": "disable", "scope": "project", "opt_out": true})
	after, err := resolve.EffectiveEnablement(dir)
	require.NoError(t, err)
	require.Equal(t, resolve.EnablementState{DecidingFile: resolve.ProjectOptOutFile}, after)
	assert.Contains(t, out, noticeStaleIn)
	assert.NotContains(t, out, noticeLive)
	assert.NotContains(t, out, "now skip")
}

// When the checkout's state cannot be read, a call says it cannot confirm the
// state, including on the error result the failed change returns.
func TestEnablementNoticeWhenStateUnreadable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a mode 000 directory")
	}
	dir := markedCheckout(t, resolve.ProjectEnabledFile)
	local := filepath.Join(dir, ".punt-labs", "local")
	require.NoError(t, os.MkdirAll(local, 0o755))
	require.NoError(t, os.Chmod(local, 0o000))
	t.Cleanup(func() { _ = os.Chmod(local, 0o755) })
	c := noticeClientIn(t, dir)

	out, isErr := callResult(t, c, "enablement", map[string]any{"action": "disable", "scope": "local"})
	assert.True(t, isErr, out)
	assert.Contains(t, out, noticeUnconfirmed)
}

// A step that fails after the checkout's state changed (a rollback that did
// not restore, or a status read that fails) still returns the notice on the
// error result.
func TestEnablementNoticeOnChangeThenError(t *testing.T) {
	dir := markedCheckout(t, resolve.LocalDisabledFile)
	before, err := resolve.EffectiveEnablement(dir)
	require.NoError(t, err)
	require.NoError(t, os.Remove(filepath.Join(dir, resolve.LocalDisabledFile)))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, filepath.Dir(resolve.ProjectEnabledFile)), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, resolve.ProjectEnabledFile), nil, 0o644))

	res := withStateNotice(mcplib.NewToolResultError("step failed"), before, nil, dir)
	require.True(t, res.IsError)
	var out string
	for _, block := range res.Content {
		out += block.(mcplib.TextContent).Text + "\n"
	}
	assert.Contains(t, out, "step failed")
	assert.Contains(t, out, noticeLive)
	assert.Contains(t, out, noticeStaleIn)
}
