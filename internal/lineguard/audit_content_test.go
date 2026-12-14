package lineguard

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/redact"
)

func toJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return string(b)
}

// TestRedactSensitiveContent_SweepsEveryStringOfEveryTool pins that an address
// is removed from any string field of any tool: a Grep pattern and a field of
// an MCP tool no policy names, at any depth.
func TestRedactSensitiveContent_SweepsEveryStringOfEveryTool(t *testing.T) {
	const addr = "alice@example.com"
	for _, tc := range []struct {
		name, tool string
		input      map[string]any
	}{
		{"grep pattern", "Grep", map[string]any{"pattern": "from " + addr}},
		{"unknown mcp field", "mcp__a__b", map[string]any{"anything": addr}},
		{"nested list", "mcp__a__b", map[string]any{"n": map[string]any{"l": []any{"x " + addr}}}},
		{"unknown key of a builtin", "Glob", map[string]any{"glob": "**/" + addr}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, changed := RedactSensitiveContent(tc.tool, tc.input)
			require.True(t, changed)
			assert.NotContains(t, toJSON(t, out), addr)
			assert.Contains(t, toJSON(t, out), redact.EmailToken)
		})
	}
}

// TestRedactSensitiveContent_KeepsFilePathsAndPlainLines pins what the sweep
// leaves alone: a path under a path key, which the precondition evaluator
// compares byte-for-byte, and a line holding no address, which must come back
// as the same map.
func TestRedactSensitiveContent_KeepsFilePathsAndPlainLines(t *testing.T) {
	in := map[string]any{"file_path": "/work/a@b.example/x.go"}
	out, changed := RedactSensitiveContent("Read", in)
	assert.False(t, changed)
	assert.Equal(t, in, out)

	plain := map[string]any{"pattern": "func main", "glob": "*.go"}
	out, changed = RedactSensitiveContent("Grep", plain)
	assert.False(t, changed)
	assert.Equal(t, plain, out)
}
