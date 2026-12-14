package mcp

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/mark3labs/mcp-go/server"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/resolve"
)

// serverAt registers the tools for a handler located at checkout.
func serverAt(t *testing.T, checkout string, ensure func(context.Context, StoreLocation) string) *server.MCPServer {
	t.Helper()
	h := testHandler(t)
	loc := StoreLocation{Root: checkout, Checkout: checkout}
	if ensure != nil {
		WithEnsure(ensure)(h)
	}
	h.RelocateStore(loc, func() StoreLocation { return loc }, func(StoreLocation) *Handler { return h })
	srv := server.NewMCPServer("test", "0.0.0", server.WithToolCapabilities(true))
	h.RegisterTools(srv)
	return srv
}

func callWith(t *testing.T, srv *server.MCPServer, tool string, args map[string]any) (text string, isError bool) {
	t.Helper()
	st := srv.GetTool(tool)
	require.NotNil(t, st, tool)
	res, err := st.Handler(context.Background(), callTool(args))
	require.NoError(t, err)
	return resultText(t, res), res.IsError
}

// A flag that belongs to the other action is refused, by the tool and by
// the deprecated aliases that forward to it.
func TestEnablementRefusesAFlagOfTheOtherAction(t *testing.T) {
	srv := serverAt(t, t.TempDir(), nil)
	for _, tc := range []struct {
		name string
		tool string
		args map[string]any
		want string
	}{
		{"opt_out with enable", "enablement", map[string]any{"action": "enable", "scope": "project", "opt_out": true}, "opt_out belongs to action disable"},
		{"clear_opt_out with disable", "enablement", map[string]any{"action": "disable", "scope": "project", "clear_opt_out": true}, "clear_opt_out belongs to action enable"},
		{"alias enable keeps its arguments", "enable", map[string]any{"scope": "project", "opt_out": true}, "opt_out belongs to action disable"},
		{"alias disable keeps its arguments", "disable", map[string]any{"scope": "project", "clear_opt_out": true}, "clear_opt_out belongs to action enable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			text, isErr := callWith(t, srv, tc.tool, tc.args)
			assert.True(t, isErr, text)
			assert.Contains(t, text, tc.want)
		})
	}
}

// A marker that cannot be read stops the call before any repair, with the
// reason, rather than reading as "no marker".
func TestAddLocatedToolRefusesWhenTheMarkerIsUnreadable(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, filepath.FromSlash(resolve.LocalEnabledFile)), 0o755))
	_, err := resolve.EffectiveEnablement(dir)
	require.Error(t, err)
	repairs := 0
	srv := serverAt(t, dir, func(context.Context, StoreLocation) string { repairs++; return "" })
	text, isErr := callWith(t, srv, "identity", map[string]any{"method": "list"})
	assert.True(t, isErr)
	assert.Contains(t, text, "enablement marker cannot be read")
	assert.Zero(t, repairs, "the repair ran on an unreadable state")
}

// A marker that becomes unreadable while the repair runs refuses the call with
// the reason; the call is not answered on a state nobody could read.
func TestAddLocatedToolRefusesWhenTheMarkerBreaksDuringRepair(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, filepath.FromSlash(resolve.LocalEnabledFile))
	require.NoError(t, os.MkdirAll(filepath.Dir(marker), 0o755))
	require.NoError(t, os.WriteFile(marker, nil, 0o644))
	srv := serverAt(t, dir, func(context.Context, StoreLocation) string {
		require.NoError(t, os.Remove(marker))
		require.NoError(t, os.Mkdir(marker, 0o755))
		return ""
	})
	text, isErr := callWith(t, srv, "identity", map[string]any{"method": "list"})
	assert.True(t, isErr, text)
	assert.NotContains(t, text, "ethos is on")
}
