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
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/seed"
)

// The texts are repeated here on purpose: the test pins the wording clients
// see, so a change to serve_instructions.go must be a deliberate change here.
const (
	stale = " This reflects the state when the server started; call status for the current state."

	wantOn = "Ethos records who did the work, under which mission, and why. Use these tools instead of running the ethos command line. Start delegated work from a pipeline: the pipeline tool lists templates (quick, standard, product, docs, coe, coverage, formal, full), shows their stages, and instantiates one mission per stage. Use mission dispatch for a single mission, and mission show, list, result, reflect, advance and close to run it. Before editing shared files, ask mission list and mission show which missions are open and which files their write sets claim. identity, team, role and session say who is working in which role; talent, personality, writing_style and ext edit an identity's attributes; vendor copies a team's content into the repo; adr holds architecture decisions; doctor and status report health." + stale

	wantOff = "Ethos is off in this checkout because it has no enablement marker, so its tools refuse repository work; only enablement, enable, disable, status and doctor run. Run ethos enable, or call the enablement tool, to turn it on." + stale

	wantOffDisabled = "Ethos is off in this checkout by a personal disable (.punt-labs/local/ethos/disabled), so its tools refuse repository work; only enablement, enable, disable, status and doctor run. Run ethos enable, or call the enablement tool, to turn it back on." + stale

	wantOptOut = "Ethos is off in this repository by its committed opt-out (.punt-labs/ethos/opt-out), so its tools refuse repository work; only enablement, enable, disable, status and doctor run. Only a person lifts the opt-out: do not run ethos enable, and do not call the enablement or enable tool to clear it." + stale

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
	for _, name := range []string{"pipeline", "mission", "identity", "team", "role", "session", "adr", "doctor", "status", "enablement", "enable", "disable"} {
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
	require.Subset(t, methods("pipeline"), []string{"list", "show", "instantiate"})
	require.Subset(t, methods("mission"), []string{"dispatch", "show", "list", "result", "reflect", "advance", "close"})
}

// The templates the ON text names are the pipelines ethos seeds.
func TestServeInstructionsTemplateListMatchesSeed(t *testing.T) {
	entries, err := seed.Pipelines.ReadDir("sidecar/pipelines")
	require.NoError(t, err)
	var names []string
	for _, e := range entries {
		names = append(names, strings.TrimSuffix(e.Name(), ".yaml"))
	}
	sort.Strings(names)

	const open = "lists templates ("
	i := strings.Index(wantOn, open)
	require.GreaterOrEqual(t, i, 0)
	rest := wantOn[i+len(open):]
	list := rest[:strings.Index(rest, ")")]
	named := strings.Split(list, ", ")
	sort.Strings(named)
	require.Equal(t, names, named)
	require.Contains(t, serveInstructionsOn, list)
}

// serveTexts are every instruction text a client can receive.
var serveTexts = []string{wantOn, wantOff, wantOffDisabled, wantOptOut, wantUnreadable, wantStoreProblem}

// claimedTools returns the tool names the texts use: a name before "tool", a
// list before "say", "holds", "report" or "run", and "mission" before a method.
func claimedTools(texts []string) map[string]bool {
	patterns := []*regexp.Regexp{
		regexp.MustCompile(`(\w+) tool\b`),
		regexp.MustCompile(`(\w+) or (\w+) tool\b`),
		regexp.MustCompile(`(\w+(?:, \w+)*(?: and \w+)?) (?:say|holds|report|edit|copies)\b`),
		regexp.MustCompile(`only (\w+(?:, \w+)*(?: and \w+)?) run\b`),
		regexp.MustCompile(`\b(mission) (?:dispatch|show|list|result|reflect|advance|close)\b`),
	}
	claimed := map[string]bool{}
	for _, text := range texts {
		for _, p := range patterns {
			for _, m := range p.FindAllStringSubmatch(text, -1) {
				for _, group := range m[1:] {
					for _, name := range regexp.MustCompile(`\w+`).FindAllString(group, -1) {
						if name != "and" && name != "or" {
							claimed[name] = true
						}
					}
				}
			}
		}
	}
	return claimed
}

// namedIn reports whether text names tool as a word. In the guide a bare
// word proves nothing (it says "personality" of identities), so there a tool
// is named only as `ethos <tool>` or in backticks.
func namedIn(text, tool string, guide bool) bool {
	q := regexp.QuoteMeta(tool)
	if guide {
		return regexp.MustCompile("(`|ethos )" + q + `\b`).MatchString(text)
	}
	return regexp.MustCompile(`(^|[^\w./-])` + q + `([^\w./-]|$)`).MatchString(text)
}

// Every registered tool is named in the instructions or the deposited guide,
// and every tool the instructions use is registered.
func TestServeInstructionsCoverRegisteredTools(t *testing.T) {
	s := startServe(t, t.TempDir(), t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	res, err := s.c.ListTools(ctx, mcp.ListToolsRequest{})
	require.NoError(t, err)
	registered := map[string]bool{}
	for _, tool := range res.Tools {
		registered[tool.Name] = true
	}
	require.NotEmpty(t, registered)

	guide, err := os.ReadFile(filepath.Join("..", "..", "internal", "enable", "guide", "CLAUDE.md"))
	require.NoError(t, err)

	var unnamed []string
	for name := range registered {
		named := namedIn(string(guide), name, true)
		for _, text := range serveTexts {
			named = named || namedIn(text, name, false)
		}
		if !named {
			unnamed = append(unnamed, name)
		}
	}
	sort.Strings(unnamed)
	require.Empty(t, unnamed, "registered tools named in neither the server instructions nor the guide")

	var unregistered []string
	for name := range claimedTools(serveTexts) {
		if !registered[name] {
			unregistered = append(unregistered, name)
		}
	}
	sort.Strings(unregistered)
	require.Empty(t, unregistered, "tools the instructions use but the server does not register")
}

// The claim extractor finds the names the texts use, so the registered-tools
// test cannot pass by finding nothing.
func TestClaimedToolsFindsTheNamesTheTextsUse(t *testing.T) {
	got := claimedTools(serveTexts)
	for _, name := range []string{"pipeline", "mission", "identity", "team", "role", "session", "adr", "doctor", "status", "enablement", "enable", "disable", "talent", "personality", "writing_style", "ext", "vendor"} {
		require.True(t, got[name], name)
	}
	require.True(t, claimedTools([]string{"the bogus tool runs"})["bogus"])
}
