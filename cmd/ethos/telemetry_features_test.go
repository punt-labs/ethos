//go:build linux || darwin

package main

import (
	"bufio"
	"database/sql"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

// usageRows returns every usage row recorded under home, by signal name.
func usageRows(t *testing.T, home string) map[string][]map[string]any {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(home, ".punt-labs", "ethos", "telemetry.db"))
	require.NoError(t, err)
	defer db.Close()
	rows, err := db.Query("SELECT name, attributes FROM signals")
	require.NoError(t, err)
	defer rows.Close()
	out := map[string][]map[string]any{}
	for rows.Next() {
		var name, raw string
		require.NoError(t, rows.Scan(&name, &raw))
		require.NotContains(t, raw, "private", "a usage row carries private input: %s", raw)
		var attrs map[string]any
		require.NoError(t, json.Unmarshal([]byte(raw), &attrs))
		out[name] = append(out[name], attrs)
	}
	require.NoError(t, rows.Err())
	return out
}

// requireFeature asserts the one feature row names kind and name.
func requireFeature(t *testing.T, rows map[string][]map[string]any, kind, name string) {
	t.Helper()
	require.Equal(t, kind, rows["ethos.feature.use"][0]["kind"])
	require.Equal(t, name, rows["ethos.feature.use"][0]["name"])
}

// runHook pipes payload into `ethos hook <event>` with a temp home and returns it.
func runHook(t *testing.T, event, payload string) string {
	t.Helper()
	home, cwd := t.TempDir(), t.TempDir()
	cmd := loggingProcess(t, home, cwd, "hook", event)
	cmd.Stdin = strings.NewReader(payload)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)
	return home
}

const typedCommand = `{"hook_event_name":"UserPromptExpansion","expansion_type":"slash_command",` +
	`"command_name":"ethos:identity","command_args":"private-arguments","prompt":"/ethos:identity private-arguments"}`

const skillCall = `{"hook_event_name":"PreToolUse","tool_name":"Skill",` +
	`"tool_input":{"skill":"ethos:optimize-team","args":"private-arguments"}}`

// A person typing an ethos slash command is counted by name, without its arguments.
func TestUsageCountsTypedSlashCommands(t *testing.T) {
	rows := usageRows(t, runHook(t, "feature-use", typedCommand))
	require.Len(t, rows["ethos.feature.use"], 1, "%v", rows)
	requireFeature(t, rows, "command", "identity")
}

// The model invoking an ethos skill is counted by name, without its arguments.
func TestUsageCountsSkillsTheModelInvokes(t *testing.T) {
	rows := usageRows(t, runHook(t, "feature-use", skillCall))
	require.Len(t, rows["ethos.feature.use"], 1, "%v", rows)
	requireFeature(t, rows, "skill", "optimize-team")
}

// The general PreToolUse hook also sees a Skill call; only feature-use counts
// it, so one use is one row.
func TestUsageCountsASkillOnce(t *testing.T) {
	rows := usageRows(t, runHook(t, "pre-tool-use", skillCall))
	require.Empty(t, rows["ethos.feature.use"], "%v", rows)
}

// Counting does not depend on ethos being enabled in the checkout: /ethos:enable
// is typed exactly where it is not.
func TestUsageCountsInADisabledCheckout(t *testing.T) {
	home, cwd := t.TempDir(), t.TempDir()
	// A fresh repository where ethos was never enabled: its hooks are dormant.
	require.NoError(t, exec.Command("git", "init", "-q", cwd).Run())
	cmd := loggingProcess(t, home, cwd, "hook", "feature-use")
	cmd.Stdin = strings.NewReader(strings.Replace(typedCommand, "ethos:identity", "ethos:enable", 1))
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)
	rows := usageRows(t, home)
	require.Len(t, rows["ethos.feature.use"], 1, "%v", rows)
	requireFeature(t, rows, "command", "enable")
}

// Every MCP tool the server registers is counted, including ones added after
// the usage schema was first written (status, enablement).
func TestUsageCountsEveryMCPTool(t *testing.T) {
	for _, call := range []struct{ tool, args, action string }{
		{"status", `{}`, ""},
		{"enablement", `{"action":"disable"}`, "disable"},
	} {
		t.Run(call.tool, func(t *testing.T) {
			home, outer := t.TempDir(), t.TempDir()
			// An enabled checkout encloses the server's working directory, as
			// this repository encloses .tmp/ when TMPDIR points there.
			// enablement disable acts on whatever checkout the server resolves;
			// with a bare working directory that was the enclosing one, and a
			// run of this test switched off a real checkout on 2026-12-16.
			require.NoError(t, exec.Command("git", "init", "-q", outer).Run())
			enable := loggingProcess(t, home, outer, "enable")
			out, err := enable.CombinedOutput()
			require.NoError(t, err, "%s", out)
			// The server works in a repository of its own, so what it changes
			// is that repository.
			cwd := filepath.Join(outer, "work")
			require.NoError(t, os.Mkdir(cwd, 0o700))
			require.NoError(t, exec.Command("git", "init", "-q", cwd).Run())
			cmd := loggingProcess(t, home, cwd, "serve")
			stdin, err := cmd.StdinPipe()
			require.NoError(t, err)
			stdout, err := cmd.StdoutPipe()
			require.NoError(t, err)
			require.NoError(t, cmd.Start())
			t.Cleanup(func() { _ = cmd.Process.Kill() })
			scanner := bufio.NewScanner(stdout)
			scanner.Buffer(make([]byte, 4096), 4<<20)
			var reply string
			for _, request := range []string{
				`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"usage-test","version":"1"}}}`,
				`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"` + call.tool + `","arguments":` + call.args + `}}`,
			} {
				_, err = stdin.Write([]byte(request + "\n"))
				require.NoError(t, err)
				require.True(t, scanner.Scan(), "server must answer each request: %v", scanner.Err())
				reply = scanner.Text()
			}
			require.NoError(t, stdin.Close())
			for scanner.Scan() {
			}
			require.NoError(t, cmd.Wait())
			rows := usageRows(t, home)
			require.Len(t, rows["ethos.mcp.call"], 1, "%v", rows)
			require.Equal(t, call.tool, rows["ethos.mcp.call"][0]["tool"])
			if call.action != "" {
				require.Equal(t, call.action, rows["ethos.mcp.call"][0]["action"])
			}
			// The enclosing checkout is still on: the test never switches off
			// a checkout it does not own.
			require.NoFileExists(t, filepath.Join(outer, ".punt-labs", "local", "ethos", "disabled"), "server replied: %s", reply)
		})
	}
}
