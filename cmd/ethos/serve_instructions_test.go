//go:build linux || darwin

package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/client/transport"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/punt-labs/ethos/v4/internal/seed/sidecar"
	"github.com/stretchr/testify/require"
)

// The texts are repeated here on purpose: the test pins the wording clients
// see, so a change to serve_instructions.go must be a deliberate change here.
const (
	stale = " This reflects the state when the server started; call status for the current state."

	wantOn = "Ethos records who did the work, under which mission, and why. Use these tools instead of running the ethos command line. Start delegated work from a pipeline: the pipeline tool lists the templates with the situation each one fits, shows their stages, and starts a run with the first stage's mission; its next method makes each later mission when that stage is ready. Use mission dispatch for a single mission, and mission show, list, result, reflect, advance and close to run it. Before editing shared files, ask mission list and mission show which missions are open and which files their write sets claim. identity, team, role and session say who is working in which role; talent, personality, writing_style and ext edit an identity's attributes; vendor copies a team's content into the repo; adr holds architecture decisions; doctor and status report health; enablement turns Ethos on or off in a checkout." + stale

	wantOff = "Ethos is off in this checkout because it has no enablement marker, so its tools refuse repository work; only enablement, status and doctor run. Run ethos enable, or call the enablement tool, to turn it on." + stale

	wantOffDisabled = "Ethos is off in this checkout by a personal disable (.punt-labs/local/ethos/disabled), so its tools refuse repository work; only enablement, status and doctor run. Run ethos enable, or call the enablement tool, to turn it back on." + stale

	wantOptOut = "Ethos is off in this repository by its committed opt-out (.punt-labs/ethos/opt-out), so its tools refuse repository work; only enablement, status and doctor run. Only a person lifts the opt-out: do not run ethos enable, and do not call the enablement tool to clear it." + stale

	wantStoreProblem = "Ethos cannot use this repository's store, so its tools refuse repository writes, and reads may be refused or carry a note naming the problem. Call doctor to see why." + stale

	wantUnreadable = "Ethos cannot read its enablement state in this checkout, so its tools refuse repository work. Call doctor to see why." + stale
)

// serveSession is a running `ethos serve` and what initialize returned.
type serveSession struct {
	c            *client.Client
	instructions string
}

// startServe starts the built binary as `ethos serve` in cwd and performs an
// MCP initialize through a real client.
func startServe(t *testing.T, home, cwd string) serveSession {
	t.Helper()
	require.NotEmpty(t, ethosBinary, "the real CLI must build")
	env := withForcedNotUnderClaudeCode([]string{
		"HOME=" + home,
		"TMPDIR=" + os.TempDir(),
		"PATH=" + os.Getenv("PATH"),
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_SYSTEM=/dev/null",
	})
	c, err := client.NewStdioMCPClientWithOptions(ethosBinary, nil, []string{"serve"},
		transport.WithCommandFunc(func(ctx context.Context, command string, _ []string, args []string) (*exec.Cmd, error) {
			cmd := exec.CommandContext(ctx, command, args...)
			cmd.Dir = cwd
			cmd.Env = env
			return cmd, nil
		}))
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	req := mcp.InitializeRequest{}
	req.Params.ProtocolVersion = mcp.LATEST_PROTOCOL_VERSION
	req.Params.ClientInfo = mcp.Implementation{Name: "test", Version: "1"}
	res, err := c.Initialize(ctx, req)
	require.NoError(t, err)
	return serveSession{c: c, instructions: res.Instructions}
}

// call runs one tool and reports whether it succeeded.
func (s serveSession) call(t *testing.T, tool string, args map[string]any) bool {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	req := mcp.CallToolRequest{}
	req.Params.Name = tool
	req.Params.Arguments = args
	res, err := s.c.CallTool(ctx, req)
	require.NoError(t, err)
	return !res.IsError
}

// checkout describes what a test git checkout holds.
type checkout struct {
	files  []string // empty marker files
	dirs   []string // directories standing where a marker file should be
	legacy bool     // the legacy DES-058 .gitignore block
}

func (c checkout) build(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, exec.Command("git", "-C", dir, "init", "-q").Run())
	for _, f := range c.files {
		path := filepath.Join(dir, f)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, nil, 0o644))
	}
	for _, d := range c.dirs {
		require.NoError(t, os.MkdirAll(filepath.Join(dir, d), 0o755))
	}
	if c.legacy {
		// The block that tells a markerless checkout it still needs repair.
		body := "# ethos runtime (never track) — DES-058 live zone + mission locks\n.punt-labs/ethos/missions/*/log.jsonl\n"
		require.NoError(t, os.WriteFile(filepath.Join(dir, ".gitignore"), []byte(body), 0o644))
	}
	return dir
}

// TestServeInitializeInstructions pins the text per state and ties it to the
// tool guard: the ON text is sent if and only if a guarded tool runs, and the
// tools the other texts say still run do run.
func TestServeInitializeInstructions(t *testing.T) {
	tests := []struct {
		name string
		co   checkout
		want string
	}{
		{"enabled", checkout{files: []string{".punt-labs/ethos/enabled"}}, wantOn},
		{"local enable", checkout{files: []string{".punt-labs/local/ethos/enabled"}}, wantOn},
		{"no marker", checkout{}, wantOff},
		{"opted out", checkout{files: []string{".punt-labs/ethos/opt-out"}}, wantOptOut},
		{"opt-out beside enabled marker", checkout{files: []string{".punt-labs/ethos/opt-out", ".punt-labs/ethos/enabled"}}, wantOptOut},
		{"legacy gitignore block", checkout{legacy: true}, wantOff},
		{"locally disabled", checkout{files: []string{".punt-labs/local/ethos/disabled"}}, wantOffDisabled},
		{"locally disabled beside project enabled", checkout{files: []string{".punt-labs/local/ethos/disabled", ".punt-labs/ethos/enabled"}}, wantOffDisabled},
		{"unreadable marker", checkout{dirs: []string{".punt-labs/ethos/enabled"}}, wantUnreadable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := startServe(t, t.TempDir(), tt.co.build(t))
			require.Equal(t, tt.want, s.instructions)
			require.Contains(t, serveInstructionTexts(), s.instructions, "every text sent comes from serveInstructionTexts")

			guardedRuns := s.call(t, "adr", map[string]any{"method": "list"})
			require.Equal(t, tt.want == wantOn, guardedRuns,
				"ON text if and only if a guarded tool runs")
			if tt.want != wantOn && tt.want != wantUnreadable {
				require.True(t, s.call(t, "status", nil), "status runs while off")
				require.True(t, s.call(t, "doctor", nil), "doctor runs while off")
			}
			if tt.want != wantOn {
				require.False(t, s.call(t, "session", map[string]any{"method": "roster"}),
					"session is not in the list of tools that run while off")
			}
		})
	}
}

// Outside any git checkout the tools run (the guard only refuses inside a
// checkout), so the instructions are ON.
func TestServeInitializeInstructionsOutsideCheckout(t *testing.T) {
	s := startServe(t, t.TempDir(), t.TempDir())
	require.Equal(t, wantOn, s.instructions)
	require.True(t, s.call(t, "adr", map[string]any{"method": "list"}))
}

// An enabled checkout rooted at HOME puts the repository ADR store where the
// global legacy ADR directory is; building the handler refuses that, so the
// guarded tools refuse and the instructions must not say on.
func TestServeInitializeInstructionsCheckoutAtHome(t *testing.T) {
	dir := checkout{files: []string{".punt-labs/ethos/enabled"}}.build(t)
	s := startServe(t, dir, dir)
	guardedRuns := s.call(t, "identity", map[string]any{"method": "list"})
	require.False(t, guardedRuns, "the ADR store collision is a store error, so identity refuses")
	require.Equal(t, wantStoreProblem, s.instructions)
}

// An enabled checkout whose store cannot be used (here, an unparsable
// .punt-labs/ethos.yaml) refuses writes, so the instructions must not say on.
func TestServeInitializeInstructionsStoreProblem(t *testing.T) {
	dir := checkout{files: []string{".punt-labs/ethos/enabled"}}.build(t)
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".punt-labs", "ethos.yaml"), []byte("active_bundle: [\n"), 0o644))
	s := startServe(t, t.TempDir(), dir)
	require.Equal(t, wantStoreProblem, s.instructions)
	require.False(t, s.call(t, "identity", map[string]any{"method": "create"}),
		"a write refuses while the store cannot be used")
	require.True(t, s.call(t, "doctor", nil), "doctor runs and reports the problem")
}

// Every tool the texts name is registered, and the methods the ON text
// promises exist.
func TestServeInstructionsNameRegisteredTools(t *testing.T) {
	s := startServe(t, t.TempDir(), t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	res, err := s.c.ListTools(ctx, mcp.ListToolsRequest{})
	require.NoError(t, err)
	tools := map[string]mcp.Tool{}
	for _, tool := range res.Tools {
		tools[tool.Name] = tool
	}
	for _, name := range []string{"pipeline", "mission", "identity", "team", "role", "session", "adr", "doctor", "status", "enablement"} {
		require.Contains(t, tools, name)
	}

	methods := func(tool string) []string {
		prop, ok := tools[tool].InputSchema.Properties["method"].(map[string]any)
		require.True(t, ok, "%s has a method property", tool)
		raw, ok := prop["enum"].([]any)
		require.True(t, ok, "%s method has an enum", tool)
		var out []string
		for _, m := range raw {
			out = append(out, m.(string))
		}
		return out
	}
	require.Subset(t, methods("pipeline"), []string{"list", "show", "start"})
	require.Subset(t, methods("mission"), []string{"dispatch", "show", "list", "result", "reflect", "advance", "close"})
}

// Templates are data: a repo may carry its own and the seeded set changes. The
// ON text names none of them, so it cannot go stale; the pipeline tool's list
// is where an agent learns the names.
func TestServeInstructionsNameNoTemplate(t *testing.T) {
	entries, err := sidecar.Pipelines.ReadDir("pipelines")
	require.NoError(t, err)
	require.NotEmpty(t, entries)
	for _, e := range entries {
		name := strings.TrimSuffix(e.Name(), ".yaml")
		require.Falsef(t, word(serveInstructionsOn, name), "the instructions name the template %q", name)
	}
	for _, retired := range []string{"quick", "standard", "product", "docs", "coe", "coverage", "formal", "full"} {
		require.Falsef(t, word(serveInstructionsOn, retired), "the instructions name the retired template %q", retired)
	}
}

// word reports whether text names tool as a whole word, not as part of a
// longer word, path or flag.
func word(text, tool string) bool {
	return regexp.MustCompile(`(^|[^\w./'-])` + regexp.QuoteMeta(tool) + `([^\w./'-]|$)`).MatchString(text)
}

// The tools the instructions cover are the tools the server registers, and the
// ON text names each of them.
func TestServeInstructionsCoverRegisteredTools(t *testing.T) {
	s := startServe(t, t.TempDir(), t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	res, err := s.c.ListTools(ctx, mcp.ListToolsRequest{})
	require.NoError(t, err)
	var registered []string
	for _, tool := range res.Tools {
		registered = append(registered, tool.Name)
	}
	require.NotEmpty(t, registered)
	listed := append([]string(nil), serveInstructionsTools...)
	sort.Strings(registered)
	sort.Strings(listed)
	require.Equal(t, registered, listed, "serveInstructionsTools must equal the registered tools")

	var unnamed []string
	for _, name := range serveInstructionsTools {
		if !word(serveInstructionsOn, name) {
			unnamed = append(unnamed, name)
		}
	}
	require.Empty(t, unnamed, "tools the ON text does not name")
}

// Every text the pin tests expect, and every text a server sends, is one of
// serveInstructionTexts, so a new text cannot escape the coverage test.
func TestServeInstructionTextsAreComplete(t *testing.T) {
	all := serveInstructionTexts()
	for _, want := range []string{wantOn, wantOff, wantOffDisabled, wantOptOut, wantStoreProblem, wantUnreadable} {
		require.Contains(t, all, want)
	}
	require.Len(t, all, 6)
}

// The word matcher does not take a name inside prose-like neighbours.
func TestWordMatchesWholeWords(t *testing.T) {
	require.True(t, word("a team, a role", "team"))
	require.False(t, word("the teams", "team"))
	require.False(t, word("ethos-team", "team"))
	require.False(t, word("a/team", "team"))
	require.False(t, word("a team's content", "team"))
}
