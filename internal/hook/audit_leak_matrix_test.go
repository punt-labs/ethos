package hook

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAudit_NoToolPayloadLeaksToTheLiveFile feeds the PostToolUse payload of
// each common tool, carrying a token, a home path and an address in every
// string it has, through the real writer (HandleAuditLog) and reads the bytes
// it left on disk. Those lines are sealed and, under record: full, published
// into git, so none of the three may be there (PL-7).
func TestAudit_NoToolPayloadLeaksToTheLiveFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	tok := "ghp_" + strings.Repeat("a1B2", 9)
	leaks := []string{tok, "someuser", "alice@example.com", home}
	dirty := "see /home/someuser/x and alice@example.com with " + tok + " at " + home + "/w"

	tools := map[string]map[string]any{
		"Bash":      {"command": "cat /home/someuser/x; mail alice@example.com; GITHUB_TOKEN=" + tok + " go test " + home + "/w"},
		"Read":      {"file_path": "/home/someuser/x"},
		"Write":     {"file_path": "/home/someuser/x", "content": dirty},
		"Edit":      {"file_path": home + "/w/y", "old_string": dirty, "new_string": dirty},
		"Grep":      {"pattern": dirty, "path": "/home/someuser"},
		"Glob":      {"pattern": "/home/someuser/**/*.go"},
		"WebFetch":  {"url": "https://x.example/?token=" + tok, "prompt": dirty},
		"Agent":     {"description": dirty, "prompt": dirty, "subagent_type": "bwk"},
		"mcp__a__b": {"anything": dirty, "nested": map[string]any{"list": []any{dirty}}},
	}
	for name, in := range tools {
		t.Run(name, func(t *testing.T) {
			repo := t.TempDir()
			payload, err := json.Marshal(map[string]any{
				"session_id":      "s-" + name,
				"hook_event_name": "PostToolUse",
				"tool_name":       name,
				"tool_input":      in,
				"tool_response":   map[string]any{"stdout": dirty, "filePath": "/home/someuser/x"},
			})
			require.NoError(t, err)
			require.NoError(t, HandleAuditLog(bytes.NewReader(payload), repo, ""))
			data, err := os.ReadFile(liveAuditPath(repo, "s-"+name))
			require.NoError(t, err)
			for _, l := range leaks {
				assert.NotContains(t, string(data), l, "%s line holds %q", name, l)
			}

			// A line with nothing in it would pass the checks above, so also
			// require that this is the tool's own entry, kept, and that the
			// token was replaced rather than the line dropped or turned into a
			// loss marker.
			var line map[string]any
			require.NoError(t, json.Unmarshal(bytes.TrimSpace(data), &line), "one JSON line")
			assert.Equal(t, name, line["tool"], "%s line names its tool", name)
			stored, ok := line["tool_input"].(map[string]any)
			require.True(t, ok, "%s line keeps its tool_input", name)
			assert.Len(t, stored, len(in), "%s line keeps every input key", name)
			assert.NotContains(t, line, "audit_error", "%s line is not a loss marker", name)
			if strings.Contains(fmt.Sprint(in), tok) {
				assert.Contains(t, string(data), "[redacted-secret]", "%s line shows where the token was", name)
			}
		})
	}
}
