package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/punt-labs/ethos/v4/internal/adr"
	"github.com/punt-labs/ethos/v4/internal/attribute"
	"github.com/punt-labs/ethos/v4/internal/identity"
	"github.com/punt-labs/ethos/v4/internal/mission"
	"github.com/punt-labs/ethos/v4/internal/resolve"
	"github.com/punt-labs/ethos/v4/internal/role"
	"github.com/punt-labs/ethos/v4/internal/team"
	"github.com/punt-labs/ethos/v4/internal/testhelpers"
	"github.com/punt-labs/ethos/v4/internal/vendor"

	mcplib "github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var errNoStore = errors.New("examining /x/.git: permission denied")

// fullServer registers every tool, every optional store configured, on a
// handler given opts.
func fullServer(t *testing.T, opts ...Option) (*server.MCPServer, *identity.Store) {
	t.Helper()
	s := identity.NewStore(t.TempDir())
	root := s.Root()
	all := append([]Option{
		WithRoleStore(role.NewLayeredStore(t.TempDir(), t.TempDir())),
		WithTeamStore(team.NewLayeredStore(t.TempDir(), t.TempDir())),
		WithMissionStore(mission.NewStore(t.TempDir())),
		WithADRStore(adr.NewStore(t.TempDir())),
		WithVendorRunner(func(vendor.Options) (*vendor.Plan, error) {
			t.Fatal("vendor must not run when the store cannot be located")
			return nil, nil
		}),
	}, opts...)
	h := NewHandlerWithOptions(s,
		attribute.NewStore(root, attribute.Talents),
		attribute.NewStore(root, attribute.Personalities),
		attribute.NewStore(root, attribute.WritingStyles),
		all...,
	)
	srv := server.NewMCPServer("test", "0.0.0", server.WithToolCapabilities(true))
	h.RegisterTools(srv)
	return srv, s
}

// guardedServer registers every tool on a handler that was told the repository
// store could not be located.
func guardedServer(t *testing.T) *server.MCPServer {
	t.Helper()
	srv, _ := fullServer(t, WithStoreError(errNoStore))
	return srv
}

func TestRegisteredToolsUseCheckoutEnablementBeforeRepair(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	parent, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	root, checkout := filepath.Join(parent, "main"), filepath.Join(parent, "linked")
	git := func(args ...string) {
		t.Helper()
		cmd := testhelpers.GitCommand(append([]string{"-c", "user.email=test@example.com", "-c", "user.name=test", "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Env = append(cmd.Env, "GIT_CONFIG_COUNT=0")
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s: %s", args, out)
	}
	git("init", "-q", root)
	ignores := []byte(".punt-labs/local/\nCLAUDE.local.md\n.claude/settings.local.json\n")
	require.NoError(t, os.WriteFile(filepath.Join(root, ".gitignore"), ignores, 0o644))
	git("-C", root, "add", ".gitignore")
	git("-C", root, "commit", "-qm", "initial")
	git("-C", root, "worktree", "add", "-q", checkout)
	h := testHandler(t)
	loc := StoreLocation{}
	repairs := 0
	WithEnsure(func(_ context.Context, got StoreLocation) string {
		assert.Equal(t, loc.Checkout, got.Checkout)
		repairs++
		return ""
	})(h)
	h.RelocateStore(loc, func() StoreLocation { return loc }, func(StoreLocation) *Handler { return h })
	srv := server.NewMCPServer("test", "0.0.0", server.WithToolCapabilities(true))
	h.RegisterTools(srv)
	call := func(name, expected string, isError bool, args map[string]any) {
		t.Helper()
		req := callTool(args)
		req.Params.Name = name
		result, err := srv.GetTool(name).Handler(t.Context(), req)
		require.NoError(t, err)
		require.Equal(t, isError, result.IsError, resultText(t, result))
		assert.Contains(t, resultText(t, result), expected)
	}
	call("enablement", "not in a git checkout", true, map[string]any{"action": "enable"})
	loc = StoreLocation{Checkout: checkout, Err: resolve.ErrOverrideNoStore}
	call("enablement", resolve.ProjectEnabledFile, false, map[string]any{"action": "enable", "scope": "project"})
	loc = StoreLocation{Root: checkout, Checkout: checkout}
	call("enablement", "no enablement marker", false, map[string]any{"action": "disable", "scope": "project"})
	loc = StoreLocation{Root: root, Checkout: checkout}
	list := map[string]any{"method": "list"}
	call("identity", "no enablement marker", true, list)
	call("status", "no enablement marker", false, nil)
	call("enablement", "scope", true, map[string]any{"action": "enable", "scope": true})
	call("enablement", "scope must be project or local", true, map[string]any{"action": "enable", "scope": "bogus"})
	call("enablement", "require project scope", true, map[string]any{"action": "disable", "opt_out": true})
	call("enablement", resolve.LocalEnabledFile, false, map[string]any{"action": "enable"})
	call("enablement", resolve.LocalDisabledFile, false, map[string]any{"action": "disable"}) // an explicit disable is recorded
	call("enablement", resolve.LocalEnabledFile, false, map[string]any{"action": "enable"})   // and a later enable clears it
	call("enablement", resolve.ProjectEnabledFile, false, map[string]any{"action": "enable", "scope": "project"})
	call("enablement", resolve.ProjectOptOutFile, false, map[string]any{"action": "disable", "scope": "project", "opt_out": true})
	call("identity", resolve.ProjectOptOutFile, true, list)
	call("enablement", resolve.ProjectOptOutFile, true, map[string]any{"action": "enable"})
	call("enablement", resolve.ProjectEnabledFile, false, map[string]any{"action": "enable", "scope": "project", "clear_opt_out": true})
	assert.Zero(t, repairs)
	call("identity", "[", false, list)
	assert.Equal(t, 1, repairs)
	require.NoFileExists(t, filepath.Join(root, resolve.ProjectEnabledFile))
	require.NoError(t, os.Mkdir(filepath.Join(checkout, resolve.ProjectOptOutFile), 0o755))
	call("status", resolve.ProjectOptOutFile, true, nil)
	call("identity", resolve.ProjectOptOutFile, true, list)
	assert.Equal(t, 1, repairs)
}

func callRegistered(t *testing.T, srv *server.MCPServer, tool, method string) *mcplib.CallToolResult {
	t.Helper()
	st := srv.GetTool(tool)
	require.NotNil(t, st, tool)
	args := map[string]interface{}{}
	if method != "" {
		args["method"] = method
	}
	result, err := st.Handler(context.Background(), callTool(args))
	require.NoError(t, err)
	return result
}

// methodEnum returns the values of a tool's "method" enum, or [""] for a tool
// with no method parameter (all its calls are one operation).
func methodEnum(t *testing.T, tool mcplib.Tool) []string {
	t.Helper()
	prop, ok := tool.InputSchema.Properties["method"].(map[string]any)
	if !ok {
		return []string{""}
	}
	switch e := prop["enum"].(type) {
	case []string:
		return e
	case []any:
		out := make([]string, 0, len(e))
		for _, v := range e {
			s, ok := v.(string)
			require.True(t, ok, "%s method enum value %v", tool.Name, v)
			out = append(out, s)
		}
		return out
	}
	t.Fatalf("%s has a method parameter with no enum", tool.Name)
	return nil
}

// Every method of every registered tool is classified: a read or a write of a
// guarded tool, or a tool that never touches the repository store. The
// classification has no stale entries.
func TestEveryToolMethodIsClassified(t *testing.T) {
	srv := guardedServer(t)
	seen := map[string]bool{}
	for name, st := range srv.ListTools() {
		seen[name] = true
		if unguardedTools[name] {
			assert.NotContains(t, storeReads, name, "%s is unguarded and guarded", name)
			assert.NotContains(t, storeWrites, name, "%s is unguarded and guarded", name)
			continue
		}
		enum := methodEnum(t, st.Tool)
		for _, m := range enum {
			r, w := slices.Contains(storeReads[name], m), slices.Contains(storeWrites[name], m)
			assert.True(t, r != w, "%s %q must be exactly one of read or write (read=%v write=%v)", name, m, r, w)
		}
		for _, m := range append(append([]string{}, storeReads[name]...), storeWrites[name]...) {
			assert.Contains(t, enum, m, "%s %q is classified but not a method", name, m)
		}
	}
	for name := range storeReads {
		assert.True(t, seen[name], "storeReads names unregistered tool %s", name)
	}
	for name := range storeWrites {
		assert.True(t, seen[name], "storeWrites names unregistered tool %s", name)
	}
	for name := range unguardedTools {
		assert.True(t, seen[name], "unguardedTools names unregistered tool %s", name)
	}
}

// With the store unlocated, every method that is not a declared read refuses
// with the reason — derived from each tool's own method enum, so a method
// added later is refused until it is classified a read.
func TestOnlyReadsRunWhenStoreUnlocatable(t *testing.T) {
	srv := guardedServer(t)
	for name, st := range srv.ListTools() {
		if unguardedTools[name] {
			continue
		}
		for _, method := range methodEnum(t, st.Tool) {
			if slices.Contains(storeReads[name], method) {
				continue
			}
			t.Run(name+" "+method, func(t *testing.T) {
				result := callRegistered(t, srv, name, method)
				assert.True(t, result.IsError)
				assert.Contains(t, resultText(t, result), errNoStore.Error())
				assert.Contains(t, resultText(t, result), "refusing")
			})
		}
	}

	t.Run("unknown method", func(t *testing.T) {
		result := callRegistered(t, srv, "identity", "frobnicate")
		assert.True(t, result.IsError)
		assert.Contains(t, resultText(t, result), "refusing")
	})
}

// A read still runs. Its own content is untouched — element 0 still parses as
// the tool's JSON — and the note rides as a separate text block.
func TestReadsNoteWhenStoreUnlocatable(t *testing.T) {
	srv := guardedServer(t)
	for name, methods := range storeReads {
		for _, method := range methods {
			if strictTools[name] {
				continue // refuses instead: TestIdentityMethodsRefuseWhenStoreUnlocatable
			}
			if method == "whoami" || method == "get" || method == "show" || method == "results" ||
				method == "reflections" || method == "log" || method == "for_repo" {
				continue // needs arguments; list covers the shape
			}
			t.Run(name+" "+method, func(t *testing.T) {
				result := callRegistered(t, srv, name, method)
				require.Len(t, result.Content, 2, "the note is a second content block")
				first := resultText(t, result)
				assert.NotContains(t, first, "could not be located")
				if !result.IsError {
					var v any
					assert.NoError(t, json.Unmarshal([]byte(first), &v), "element 0 stays the tool's JSON: %s", first)
				}
				note, ok := result.Content[1].(mcplib.TextContent)
				require.True(t, ok)
				assert.Contains(t, note.Text, "repository store could not be located")
				assert.Contains(t, note.Text, errNoStore.Error())
			})
		}
	}
}

// Every identity method refuses while the store cannot be used, reads
// included: an identity answered from the global store alone is the wrong
// answer, as the CLI's identity commands refuse it.
func TestIdentityMethodsRefuseWhenStoreUnlocatable(t *testing.T) {
	srv, s := fullServer(t, WithStoreError(errNoStore))
	require.NoError(t, s.Save(&identity.Identity{Name: "Mal Reynolds", Handle: "mal", Kind: "human"}))
	for _, method := range []string{"list", "get", "whoami"} {
		result := callRegistered(t, srv, "identity", method)
		assert.True(t, result.IsError, method)
		assert.Contains(t, resultText(t, result), errNoStore.Error(), method)
		assert.NotContains(t, resultText(t, result), "mal", "no identity is returned")
	}
}

// With a located store nothing changes.
func TestGuardIsInertWithoutAStoreError(t *testing.T) {
	srv, _ := fullServer(t)
	result := callRegistered(t, srv, "identity", "list")
	assert.Len(t, result.Content, 1)
	assert.NotContains(t, resultText(t, result), "could not be located")
}

// Every tool is registered through addTool, which guards it unless it is
// declared unguarded: no other file calls AddTool on the server.
func TestEveryToolRegisteredThroughAddTool(t *testing.T) {
	files, err := filepath.Glob("*.go")
	require.NoError(t, err)
	bare := regexp.MustCompile(`\.AddTools?\(`)
	var offenders []string
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		data, err := os.ReadFile(f)
		require.NoError(t, err)
		for i, line := range strings.Split(string(data), "\n") {
			if !bare.MatchString(line) {
				continue
			}
			if f == "store_guard.go" && strings.Contains(line, "s.AddTool(tool, ") {
				continue // addTool itself
			}
			offenders = append(offenders, fmt.Sprintf("%s:%d: %s", f, i+1, strings.TrimSpace(line)))
		}
	}
	sort.Strings(offenders)
	assert.Empty(t, offenders, "register tools with h.addTool, never AddTool directly")
}

// The refusal for a config or bundle issue says what failed, and that identity
// is refused, not that the store could not be located.
func TestRefusalWordingFollowsTheKindOfFailure(t *testing.T) {
	cfg := &resolve.ConfigError{Err: errors.New("parsing repo config /r/ethos.yaml: boom"), What: "the repository configuration could not be read", Effect: "x", Answer: "y"}
	srv, _ := fullServer(t, WithStoreError(cfg))
	result := callRegistered(t, srv, "identity", "whoami")
	require.True(t, result.IsError)
	text := resultText(t, result)
	assert.Contains(t, text, "the repository configuration could not be read")
	assert.Contains(t, text, "boom")
	assert.Contains(t, text, "refusing identity")
	assert.NotContains(t, text, "could not be located")

	write := callRegistered(t, srv, "talent", "create")
	assert.Contains(t, resultText(t, write), "the repository configuration could not be read")
}

// Every ADR method needs a complete repo-first view; a broken repository must
// not masquerade as an empty repository with only the global fallback visible.
func TestADRCreateRefusesWhenStoreUnlocatable(t *testing.T) {
	for name, storeErr := range map[string]error{
		"store":  errNoStore,
		"policy": &resolve.ConfigError{Err: errors.New("unknown resolution"), What: "the repository's bundle or policy configuration is unusable", Policy: true},
	} {
		t.Run(name, func(t *testing.T) {
			srv, _ := fullServer(t, WithStoreError(storeErr))
			st := srv.GetTool("adr")
			require.NotNil(t, st)
			call := func(method string, args map[string]any) *mcplib.CallToolResult {
				args["method"] = method
				res, err := st.Handler(context.Background(), callTool(args))
				require.NoError(t, err)
				return res
			}
			create := call("create", map[string]any{"title": "t", "decision": "d", "context": "c"})
			require.True(t, create.IsError)
			assert.Contains(t, resultText(t, create), "refusing")
			assert.Contains(t, resultText(t, create), storeErr.Error())

			list := call("list", map[string]any{})
			assert.True(t, list.IsError)
			assert.Contains(t, resultText(t, list), storeErr.Error())
		})
	}
}

// TED-35: one MCP tool takes an action, and an unknown or missing action is
// refused rather than guessed.
func TestEnablementToolRequiresAnAction(t *testing.T) {
	h := testHandler(t)
	srv := server.NewMCPServer("test", "0.0.0", server.WithToolCapabilities(true))
	h.RegisterTools(srv)
	tool := srv.GetTool("enablement")
	require.NotNil(t, tool)
	for _, args := range []map[string]any{nil, {"action": "toggle"}, {"action": true}} {
		req := callTool(args)
		req.Params.Name = "enablement"
		res, err := tool.Handler(t.Context(), req)
		require.NoError(t, err)
		require.True(t, res.IsError, "%v", args)
		assert.Contains(t, resultText(t, res), "action")
	}
}

// The wrapper asks the question the CLI asks (RepairModeFor): a checkout with
// no marker whose .gitignore holds the legacy managed block is repaired by the
// CLI, so an MCP tool call runs the repair there. No marker enables ethos, so
// the call itself is refused, as `ethos status` says off.
func TestAddLocatedToolRunsWhereTheCLIRepairs(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".gitignore"),
		[]byte("# ethos runtime (never track) — DES-058 live zone + mission locks\n.punt-labs/**/*.ethos-tmp*\n"), 0o644))
	h := testHandler(t)
	loc := StoreLocation{Root: dir, Checkout: dir}
	repairs := 0
	WithEnsure(func(context.Context, StoreLocation) string { repairs++; return "" })(h)
	h.RelocateStore(loc, func() StoreLocation { return loc }, func(StoreLocation) *Handler { return h })
	srv := server.NewMCPServer("test", "0.0.0", server.WithToolCapabilities(true))
	h.RegisterTools(srv)

	result := callRegistered(t, srv, "identity", "list")
	require.NotNil(t, result)
	assert.Contains(t, resultText(t, result), "ethos is off", "no marker enables ethos, so the call is refused")
	assert.Equal(t, 1, repairs, "the repair gate ran")
}
