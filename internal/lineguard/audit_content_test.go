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

// TestRedactSensitiveContent_SweepsPathKeys pins that an address inside a path
// is removed under file_path, path and notebook_path, and that an ordinary
// path comes back as the same map.
func TestRedactSensitiveContent_SweepsPathKeys(t *testing.T) {
	const addr = "alice@example.com"
	for _, k := range []string{"file_path", "path", "notebook_path"} {
		t.Run(k, func(t *testing.T) {
			out, changed := RedactSensitiveContent("Read", map[string]any{k: "/work/" + addr + "/x.go"})
			require.True(t, changed)
			assert.Equal(t, map[string]any{k: "/work/" + redact.EmailToken + "/x.go"}, out)
		})
	}
	in := map[string]any{"file_path": "/work/pkg/x.go"}
	out, changed := RedactSensitiveContent("Read", in)
	assert.False(t, changed)
	assert.Equal(t, in, out)
}

// TestRedactSensitiveContent_SweepsMapKeys pins that an address used as an
// object key is removed at any depth, for an ordinary tool and for an enrolled
// one, and that keys which collapse to one redacted key keep every value.
func TestRedactSensitiveContent_SweepsMapKeys(t *testing.T) {
	const a, b = "alice@example.com", "bob@example.com"
	for _, tc := range []struct {
		name, tool string
		input      map[string]any
	}{
		{"top level", "mcp__a__b", map[string]any{a: "x"}},
		{"nested", "mcp__a__b", map[string]any{"n": map[string]any{a: "x"}}},
		{"in a list", "mcp__a__b", map[string]any{"l": []any{map[string]any{a: "x"}}}},
		{"enrolled tool", "send_email", map[string]any{a: "x", "subject": "s"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, changed := RedactSensitiveContent(tc.tool, tc.input)
			require.True(t, changed)
			assert.NotContains(t, toJSON(t, out), a)
			assert.Contains(t, toJSON(t, out), redact.EmailToken)
		})
	}

	t.Run("collapsed keys keep both values", func(t *testing.T) {
		out, changed := RedactSensitiveContent("mcp__a__b", map[string]any{a: "one", b: "two"})
		require.True(t, changed)
		assert.Equal(t, map[string]any{
			redact.EmailToken:        "one",
			redact.EmailToken + "#2": "two",
		}, out)
	})
	t.Run("a collapsed key beside a literal one keeps all three", func(t *testing.T) {
		out, _ := RedactSensitiveContent("mcp__a__b", map[string]any{a: "one", b: "two", redact.EmailToken: "three"})
		assert.Len(t, out, 3)
		assert.NotContains(t, toJSON(t, out), "example.com")
	})
}

// TestRedactSensitiveContent_KeepsPlainLines pins that a line holding no
// address comes back as the same map.
func TestRedactSensitiveContent_KeepsPlainLines(t *testing.T) {
	plain := map[string]any{"pattern": "func main", "glob": "*.go"}
	out, changed := RedactSensitiveContent("Grep", plain)
	assert.False(t, changed)
	assert.Equal(t, plain, out)
}
