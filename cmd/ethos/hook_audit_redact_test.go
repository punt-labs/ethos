//go:build linux || darwin

package main

import (
	"os"
	"strings"
	"testing"

	"github.com/punt-labs/ethos/v4/internal/audit"
	"github.com/punt-labs/ethos/v4/internal/layout"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCLI_HookAuditLogRedactsThePayloadOnDisk runs the built binary's
// audit-log hook (the PostToolUse entry point) with a payload that carries a
// token, a home path and an address, and reads the session audit line it
// wrote. Those lines are sealed and, under record: full, published (PL-7).
func TestCLI_HookAuditLogRedactsThePayloadOnDisk(t *testing.T) {
	require.NotEmpty(t, ethosBinary, "the real CLI must build; this acceptance must not skip")
	se := setupCLISubprocessEnv(t)
	const sid = "redact1"
	tok := "ghp_" + strings.Repeat("a1B2", 9)
	payload := `{"session_id":"` + sid + `","hook_event_name":"PostToolUse","tool_name":"Bash",` +
		`"tool_input":{"command":"cat /home/someuser/x; mail alice@example.com; GITHUB_TOKEN=` + tok + ` go test"},` +
		`"tool_response":{"stdout":"/home/someuser/x ` + tok + `"}}`
	_, stderr, code := runHookIn(t, se, se.repo, "audit-log", payload)
	require.Equal(t, 0, code, stderr)

	policy, err := layout.NewRepository(se.repo, se.repo, layout.RecordBlame)
	require.NoError(t, err)
	stream := audit.Stream{Namespace: audit.SessionNS, Session: sid}
	data, err := os.ReadFile(stream.LivePath(policy))
	require.NoError(t, err)
	for _, leak := range []string{tok, "someuser", "alice@example.com"} {
		assert.NotContains(t, string(data), leak)
	}
	assert.Contains(t, string(data), "[redacted-secret]")
}
