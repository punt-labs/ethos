package hook

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAudit_NoCredentialFragmentReachesTheLog drives credentials that once left
// a fragment through the audit writer, twice, and reads the bytes of the live
// log: no part of the credential remains anywhere in them and every line still
// parses (PL-2173).
func TestAudit_NoCredentialFragmentReachesTheLog(t *testing.T) {
	tests := []struct{ name, command, fragment string }{
		{"lowercase bearer", "curl -H 'Authorization: Bearer abcdefghijklmnopqrstuv' https://x.example", "abcdefghijklmnop"},
		{"bare lowercase bearer", "echo Bearer abcdef-ghijkl-mnopqrst", "mnopqrst"},
		{"backtick then more secret", "echo `password=abc`defsecret`", "defsecret"},
		{"query value with a backtick", "curl 'https://x.example/cb?token=abc`/moresecret'", "moresecret"},
		{"quoted password with a backtick", "echo `a` password=\"x`ysecret\"", "ysecret"},
		{"quoted TOML Authorization", "echo 'Authorization = \"Bearer tomlsecret\"'", "tomlsecret"},
		{"JSON Authorization key", `echo '{"Authorization": "jsonsecret"}'`, "jsonsecret"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			repo := t.TempDir()
			payload, err := json.Marshal(map[string]any{
				"session_id": "s1", "tool_name": "Bash",
				"tool_input": map[string]any{"command": tt.command},
			})
			require.NoError(t, err)
			for i := 0; i < 2; i++ {
				require.NoError(t, HandleAuditLog(bytes.NewReader(payload), repo, ""))
			}
			data, err := os.ReadFile(liveAuditPath(repo, "s1"))
			require.NoError(t, err)
			assert.NotContains(t, string(data), tt.fragment)
			lines := bytes.Split(bytes.TrimSpace(data), []byte("\n"))
			require.Len(t, lines, 2)
			for _, l := range lines {
				assert.True(t, json.Valid(l), "line must parse: %s", l)
			}
		})
	}
}
