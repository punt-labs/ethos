//go:build linux || darwin

package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/client/transport"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/require"
)

// The texts are repeated here on purpose: the test pins the wording clients
// see, so a change to serve_instructions.go must be a deliberate change here.
const (
	wantOn     = "Ethos records who did the work, under which mission, and why. Use these tools instead of running the ethos command line. Start delegated work from a pipeline: the pipeline tool lists templates (quick, standard, product, docs, coe, coverage, formal, full), shows their stages, and instantiates one mission per stage. Use mission dispatch for a single mission, and mission show, list, result, reflect, advance and close to run it. Before editing shared files, ask mission list and mission show which missions are open and which files their write sets claim. identity, team, role and session say who is working in which role; adr holds architecture decisions; doctor and status report health."
	wantOff    = "Ethos is off in this checkout, so its tools skip repository work. Run ethos enable, or call the enablement tool, to turn it on."
	wantOptOut = "Ethos is off in this repository by its committed opt-out (.punt-labs/ethos/opt-out), so its tools skip repository work. Only a person lifts the opt-out; do not run ethos enable."
)

// initializeInstructions starts the built binary as `ethos serve` in cwd,
// performs an MCP initialize through a real client, and returns the
// instructions the server sent.
func initializeInstructions(t *testing.T, home, cwd string) string {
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
	return res.Instructions
}

func gitCheckout(t *testing.T, marker string, legacy bool) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, exec.Command("git", "-C", dir, "init", "-q").Run())
	if marker != "" {
		path := filepath.Join(dir, marker)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, nil, 0o644))
	}
	if legacy {
		// The block that tells a markerless checkout it still needs repair.
		body := "# ethos runtime (never track) — DES-058 live zone + mission locks\n.punt-labs/ethos/missions/*/log.jsonl\n"
		require.NoError(t, os.WriteFile(filepath.Join(dir, ".gitignore"), []byte(body), 0o644))
	}
	return dir
}

func TestServeInitializeInstructions(t *testing.T) {
	tests := []struct {
		name   string
		marker string
		legacy bool
		want   string
	}{
		{"enabled", ".punt-labs/ethos/enabled", false, wantOn},
		{"local enable", ".punt-labs/local/ethos/enabled", false, wantOn},
		{"no marker", "", false, wantOff},
		{"opted out", ".punt-labs/ethos/opt-out", false, wantOptOut},
		{"legacy gitignore block", "", true, wantOn},
		{"locally disabled", ".punt-labs/local/ethos/disabled", false, wantOff},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := initializeInstructions(t, t.TempDir(), gitCheckout(t, tt.marker, tt.legacy))
			require.Equal(t, tt.want, got)
		})
	}
}

// Outside any git checkout the tools run (the guard only refuses inside a
// checkout), so the instructions are ON.
func TestServeInitializeInstructionsOutsideCheckout(t *testing.T) {
	got := initializeInstructions(t, t.TempDir(), t.TempDir())
	require.Equal(t, wantOn, got)
}
