//go:build linux || darwin

package main

import (
	"bytes"
	"context"
	"github.com/punt-labs/ethos/v4/internal/claudemd"
	"log/slog"
	"os/exec"
	"strings"
	"time"

	mcplib "github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"
	"github.com/punt-labs/ethos/v4/internal/autorepair"
	"github.com/punt-labs/ethos/v4/internal/mcp"
	"github.com/punt-labs/ethos/v4/internal/resolve"
	"github.com/spf13/cobra"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/testhelpers"
)

// repoState is what a command must leave alone where ethos is off: the paths
// git reports, the exclude file, and the absence of .gitignore.
func repoState(t *testing.T, se *cliSubprocessEnv) (status, exclude string, gitignore bool) {
	t.Helper()
	cmd := testhelpers.GitCommand("-C", se.repo, "status", "--porcelain", "--untracked-files=all")
	cmd.Env = se.env
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	data, err := os.ReadFile(filepath.Join(se.repo, ".git", "info", "exclude"))
	require.NoError(t, err)
	_, statErr := os.Stat(filepath.Join(se.repo, ".gitignore"))
	return string(out), string(data), statErr == nil
}

// TED-23 and TED-37: where ethos is off or opted out, no command writes into
// the repository: no exclude, no untrack, no .gitignore, no notice.
func TestCLI_OffRepositoryIsNotWritten(t *testing.T) {
	if ethosBinary == "" {
		t.Skip("ethos binary not built")
	}
	for _, tc := range []struct {
		name  string
		files map[string]string
	}{
		{"opted out", map[string]string{".punt-labs/ethos/opt-out": ""}},
		{"never enabled", map[string]string{
			".punt-labs/ethos/identities/x.yaml": "name: X\nhandle: x\nkind: human\n",
			".punt-labs/local/ethos/tracked.txt": "local\n",
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			se := enableSubprocessRepo(t)
			for rel, body := range tc.files {
				p := filepath.Join(se.repo, filepath.FromSlash(rel))
				require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
				require.NoError(t, os.WriteFile(p, []byte(body), 0o644))
			}
			gitRunEnv(t, se.repo, se.env, "add", "-f", ".")
			gitRunEnv(t, se.repo, se.env, "commit", "-q", "-m", "init", "--no-verify")
			status, exclude, gitignore := repoState(t, se)

			for range 2 {
				_, stderr, _ := runCLI(t, se, "identity", "list")
				assert.Empty(t, stderr, "no repair notice where ethos is off")
			}
			status2, exclude2, gitignore2 := repoState(t, se)
			assert.Equal(t, status, status2, "git status changed")
			assert.Equal(t, exclude, exclude2, ".git/info/exclude changed")
			assert.Equal(t, gitignore, gitignore2, ".gitignore appeared")
		})
	}
}

// The MCP gate and the CLI gate choose the repair mode with one rule, and an
// unreadable marker means no repository write, logged once.
func TestRepairModeAgreesBetweenCLIAndMCP(t *testing.T) {
	var got string
	old, oldLog := ensureStorage, processLogger
	ensureStorage = func(ctx context.Context, _ resolve.Located, _ string) (autorepair.Result, error) {
		got = autorepair.Mode(ctx)
		return autorepair.Result{}, nil
	}
	t.Cleanup(func() { ensureStorage, processLogger = old, oldLog })

	for _, tc := range []struct {
		name  string
		files map[string]string
		want  string
	}{
		{"never enabled", nil, "none"},
		{"opted out", map[string]string{resolve.ProjectOptOutFile: ""}, "none"},
		{"locally disabled", map[string]string{resolve.LocalDisabledFile: ""}, "none"},
		{"project enabled", map[string]string{resolve.ProjectEnabledFile: ""}, "full"},
		{"personally enabled", map[string]string{resolve.LocalEnabledFile: ""}, "personal"},
		{"personal marker plus legacy block", map[string]string{resolve.LocalEnabledFile: "", ".gitignore": "# ethos runtime (never track) — DES-058 live zone + mission locks\n.punt-labs/**/*.ethos-tmp*\n"}, "personal"},
		{"legacy block", map[string]string{".gitignore": "# ethos runtime (never track) — DES-058 live zone + mission locks\n.punt-labs/**/*.ethos-tmp*\n"}, "full"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for rel, body := range tc.files {
				p := filepath.Join(dir, filepath.FromSlash(rel))
				require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
				require.NoError(t, os.WriteFile(p, []byte(body), 0o644))
			}
			require.NoError(t, os.MkdirAll(filepath.Join(dir, ".punt-labs"), 0o755))
			roots := &repoRoots{Located: resolve.Located{Store: dir, Checkout: dir}}

			got = "skipped"
			ensureForCommand(&cobra.Command{Use: "x"}, roots)
			cli := got
			got = "none" // a tool call the wrapper refuses never reaches the repair gate
			mcpToolCall(t, dir)
			assert.Equal(t, tc.want, cli, "CLI mode")
			assert.Equal(t, cli, got, "MCP mode differs from CLI mode")
		})
	}

	t.Run("unreadable marker", func(t *testing.T) {
		dir := t.TempDir()
		locked := filepath.Join(dir, ".punt-labs")
		require.NoError(t, os.MkdirAll(locked, 0o755))
		require.NoError(t, os.Chmod(locked, 0))
		t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
		if _, err := resolve.EffectiveEnablement(dir); err == nil {
			t.Skip("directory permissions are not enforced")
		}
		var logs bytes.Buffer
		processLogger = slog.New(slog.NewTextHandler(&logs, nil))
		got = "skipped"
		ensureForCommand(&cobra.Command{Use: "x"}, &repoRoots{Located: resolve.Located{Store: dir, Checkout: dir}})
		assert.Equal(t, "none", got)
		assert.Equal(t, 1, strings.Count(logs.String(), "repository repair skipped"), logs.String())
	})
}

// A held exclude lock (vox, quarry, biff share it) must not hang a command: the
// guard gives up at the step budget and the command still answers.
func TestCLI_HeldExcludeLockDoesNotHangACommand(t *testing.T) {
	if ethosBinary == "" {
		t.Skip("ethos binary not built")
	}
	se := enableSubprocessRepo(t)
	_, stderr, code := runCLI(t, se, "enable")
	require.Equal(t, 0, code, stderr)
	runCLI(t, se, "whoami") // lets the first repair finish and write its stamp
	exclude := filepath.Join(se.repo, ".git", "info", "exclude")
	require.NoError(t, os.WriteFile(exclude, nil, 0o644)) // the guard now has work

	held, release := make(chan struct{}), make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = claudemd.WithLock(exclude, func() error { close(held); <-release; return nil })
	}()
	<-held
	defer func() { close(release); <-done }()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, ethosBinary, "identity", "list")
	cmd.Dir = se.repo
	cmd.Env = withForcedNotUnderClaudeCode(se.env)
	start := time.Now()
	_ = cmd.Run()
	require.NoError(t, ctx.Err(), "the command hung on the held lock")
	assert.Less(t, time.Since(start), 15*time.Second)
}

// plantDamagedChunk writes the sealed audit chunk the repair step replaces: its
// bytes do not decode. It returns the path and the bytes.
func plantDamagedChunk(t *testing.T, repo string) (string, []byte) {
	t.Helper()
	src, err := filepath.Glob("../../internal/autorepair/testdata/damage/corrupt-sealed-chunk/repo/.punt-labs/local/ethos/trace/sessions/*/audit-*.jsonl")
	require.NoError(t, err)
	require.Len(t, src, 1)
	body, err := os.ReadFile(src[0])
	require.NoError(t, err)
	rel := filepath.Join(".punt-labs", "local", "ethos", "trace", "sessions", filepath.Base(filepath.Dir(src[0])), filepath.Base(src[0]))
	dst := filepath.Join(repo, rel)
	require.NoError(t, os.MkdirAll(filepath.Dir(dst), 0o755))
	require.NoError(t, os.WriteFile(dst, body, 0o600))
	return dst, body
}

// Every repair entry point follows repairContext's decision: the SessionStart
// hook builds its own repair environment, and where ethos is off it must not
// replace a damaged audit chunk. A shared-enabled checkout does repair it, so
// the fixture is one the repair really changes.
func TestCLI_SessionStartDoesNotRepairWhereEthosIsOff(t *testing.T) {
	if ethosBinary == "" {
		t.Skip("ethos binary not built")
	}
	payload := `{"session_id":"off-s1","hook_event_name":"SessionStart"}`
	for _, tc := range []struct {
		name     string
		files    map[string]string
		repaired bool
	}{
		{"opted out", map[string]string{".punt-labs/ethos/opt-out": ""}, false},
		{"never enabled", map[string]string{".punt-labs/ethos/identities/x.yaml": "name: X\nhandle: x\nkind: human\n"}, false},
		{"locally disabled", map[string]string{resolve.ProjectEnabledFile: "", resolve.LocalDisabledFile: ""}, false},
		{"shared enabled", map[string]string{resolve.ProjectEnabledFile: ""}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			se := enableSubprocessRepo(t)
			for rel, body := range tc.files {
				p := filepath.Join(se.repo, filepath.FromSlash(rel))
				require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
				require.NoError(t, os.WriteFile(p, []byte(body), 0o644))
			}
			gitRunEnv(t, se.repo, se.env, "add", ".")
			gitRunEnv(t, se.repo, se.env, "commit", "-q", "-m", "init", "--no-verify")
			chunk, before := plantDamagedChunk(t, se.repo)
			status, exclude, gitignore := repoState(t, se)

			runHookIn(t, se, se.repo, "session-start", payload)

			after, err := os.ReadFile(chunk)
			if tc.repaired {
				assert.True(t, err != nil || !bytes.Equal(before, after), "the repair replaces the damaged chunk where ethos is on")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, string(before), string(after), "the damaged chunk is byte-identical")
			status2, exclude2, gitignore2 := repoState(t, se)
			assert.Equal(t, status, status2, "git status changed")
			assert.Equal(t, exclude, exclude2, ".git/info/exclude changed")
			assert.Equal(t, gitignore, gitignore2, ".gitignore appeared")
		})
	}
}

// The session-start repair builds its own environment; fed an opted-out
// checkout it must repair nothing there.
func TestRepairSessionsFollowsTheOffDecision(t *testing.T) {
	for _, tc := range []struct {
		name     string
		marker   string
		repaired bool
	}{
		{"opted out", resolve.ProjectOptOutFile, false},
		{"never enabled", "", false},
		{"locally disabled", resolve.LocalDisabledFile, false},
		{"shared enabled", resolve.ProjectEnabledFile, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			dir := t.TempDir()
			dir, err := filepath.EvalSymlinks(dir)
			require.NoError(t, err)
			require.NoError(t, os.MkdirAll(filepath.Join(dir, ".git"), 0o755))
			if tc.marker != "" {
				p := filepath.Join(dir, filepath.FromSlash(tc.marker))
				require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
				require.NoError(t, os.WriteFile(p, nil, 0o644))
			}
			chunk, before := plantDamagedChunk(t, dir)
			loc := resolve.Located{Store: dir, Checkout: dir}

			_, _ = repairSessions(loc)(context.Background())

			after, err := os.ReadFile(chunk)
			if tc.repaired {
				assert.True(t, err != nil || !bytes.Equal(before, after), "repaired where ethos is on")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, string(before), string(after), "the damaged chunk is byte-identical where ethos is off")
		})
	}
}

// mcpToolCall calls a registered, repair-gated tool through the MCP wrapper
// (addLocatedTool) for a store at dir, as the server does for each call.
func mcpToolCall(t *testing.T, dir string) {
	t.Helper()
	mcpCallTool(t, dir, "identity", map[string]any{"method": "list"})
}

// mcpCallTool calls the named tool through the wrapper and returns its result.
func mcpCallTool(t *testing.T, dir, tool string, args map[string]any) *mcplib.CallToolResult {
	t.Helper()
	oldRoots := cmdRoots.Load()
	t.Cleanup(func() { cmdRoots.Store(oldRoots) })
	loc := mcp.StoreLocation{Root: dir, Checkout: dir}
	h := buildServeHandler(t.TempDir(), loc)
	h.RelocateStore(loc, func() mcp.StoreLocation { return loc }, func(l mcp.StoreLocation) *mcp.Handler {
		return buildServeHandler(t.TempDir(), l)
	})
	srv := mcpserver.NewMCPServer("test", "0.0.0", mcpserver.WithToolCapabilities(true))
	h.RegisterTools(srv)
	st := srv.GetTool(tool)
	require.NotNil(t, st)
	req := mcplib.CallToolRequest{}
	req.Params.Name = tool
	req.Params.Arguments = args
	res, err := st.Handler(context.Background(), req)
	require.NoError(t, err)
	return res
}

// A checkout that holds only the legacy .gitignore block is repaired (the
// block is converted) but no marker enables ethos, so `ethos status` says off
// and a write tool is refused.
func TestMCPLegacyBlockWithoutMarkerRepairsButRefusesWrites(t *testing.T) {
	const legacy = "# ethos runtime (never track) — DES-058 live zone + mission locks\n.punt-labs/**/*.ethos-tmp*\n"
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := t.TempDir()
	gitInitDir(t, dir, home)
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".gitignore"), []byte(legacy), 0o644))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".punt-labs"), 0o755))

	res := mcpCallTool(t, dir, "identity", map[string]any{
		"method": "create", "handle": "zed", "name": "Zed", "kind": "human",
	})
	require.NotNil(t, res)
	require.True(t, res.IsError, "the write was not refused")
	assert.Contains(t, toolResultText(t, res), "ethos is off")
	_, serr := os.Stat(filepath.Join(dir, ".punt-labs", "ethos", "identities", "zed.yaml"))
	assert.True(t, os.IsNotExist(serr), "the refused call wrote an identity")
	got, err := os.ReadFile(filepath.Join(dir, ".gitignore"))
	require.NoError(t, err)
	assert.NotEqual(t, legacy, string(got), "the legacy block was not converted")
}

func toolResultText(t *testing.T, res *mcplib.CallToolResult) string {
	t.Helper()
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(mcplib.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

// The MCP enablement tool says the same when a project enable leaves the
// checkout off because of a personal disable.
func TestMCPProjectEnableSaysTheCheckoutStaysOffAfterAPersonalDisable(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := t.TempDir()
	gitInitDir(t, dir, home)
	for _, args := range []map[string]any{
		{"action": "enable"}, {"action": "disable"}, {"action": "enable", "scope": "project"},
	} {
		res := mcpCallTool(t, dir, "enablement", args)
		if args["scope"] != "project" {
			require.False(t, res.IsError, toolResultText(t, res))
			continue
		}
		require.False(t, res.IsError, toolResultText(t, res))
		text := toolResultText(t, res)
		assert.Contains(t, text, "stays off")
		assert.Contains(t, text, ".punt-labs/local/ethos/disabled")
		assert.Contains(t, text, "`ethos enable`")
	}
	assert.FileExists(t, filepath.Join(dir, ".punt-labs", "local", "ethos", "disabled"))
}

// The MCP enablement result says when a personal enable deleted the disabled marker.
func TestMCPPersonalEnableReportsTheDisabledMarkerItDeletes(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := t.TempDir()
	gitInitDir(t, dir, home)
	for _, args := range []map[string]any{{"action": "enable"}, {"action": "disable"}} {
		res := mcpCallTool(t, dir, "enablement", args)
		require.False(t, res.IsError, toolResultText(t, res))
	}
	res := mcpCallTool(t, dir, "enablement", map[string]any{"action": "enable"})
	require.False(t, res.IsError, toolResultText(t, res))
	assert.Contains(t, toolResultText(t, res), "deleted .punt-labs/local/ethos/disabled")
}
