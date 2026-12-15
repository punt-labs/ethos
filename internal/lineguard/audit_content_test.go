package lineguard

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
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

// TestSweepSecrets_PathKeysKeepCredentialShapedNames pins a decision: the
// credential pass skips the string under file_path, path and notebook_path, so
// a recorded Read of cfg/token=abc still matches require_read. The same text
// under any other key is replaced. Home paths and addresses are removed from a
// path key as from every other string (the path pass and the address sweep).
func TestSweepSecrets_PathKeysKeepCredentialShapedNames(t *testing.T) {
	tok := "ghp_" + strings.Repeat("a1B2", 9)
	path := "cfg/token=" + tok
	in := map[string]any{"file_path": path, "pattern": "x " + tok}
	out, changed := SweepSecrets(in)
	require.True(t, changed)
	assert.Equal(t, path, out["file_path"], "a credential-shaped path is recorded as read")
	assert.NotContains(t, out["pattern"], tok)
	assert.Equal(t, "x "+redact.SecretToken, out["pattern"])
}

// TestCredentialPassLine_SweepsAPreviewWithoutAnObjectInput: the v3.11.0 line
// kept only tool_input_preview, and a damaged one can hold a string
// tool_input. With no object to derive the preview from, both are swept as
// plain strings.
func TestCredentialPassLine_SweepsAPreviewWithoutAnObjectInput(t *testing.T) {
	for _, tc := range []struct{ name, line string }{
		{"preview only", `{"ts":"1","tool":"Bash","tool_input_preview":"git config user.email bob@x.com"}`},
		{"string input", `{"ts":"1","tool":"Bash","tool_input":"git config user.email bob@x.com"}`},
		{"string input and preview", `{"ts":"1","tool":"Bash","tool_input":"bob@x.com","tool_input_preview":"bob@x.com"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, changed, _ := CredentialPassLine([]byte(tc.line), false)
			require.True(t, changed)
			assert.NotContains(t, string(out), "bob@x.com")
			assert.Contains(t, string(out), redact.EmailToken)
		})
	}
}

// TestSweepKeys_ManyCollapsingKeysAreLinear: the sweep runs inside a
// synchronous hook, so N address keys that collapse to one name must not cost
// N² suffix probes. 20,000 keys took tens of seconds when each key restarted
// its search at "#2". The bound is a count of collision checks, not a clock,
// so a loaded machine cannot fail it. The names and their order stay as
// before: the first key in sorted order keeps the bare token, the rest take
// "#2", "#3", ....
func TestSweepKeys_ManyCollapsingKeysAreLinear(t *testing.T) {
	const n = 20000
	in := make(map[string]any, n)
	for i := 0; i < n; i++ {
		in[fmt.Sprintf("user%05d@example.com", i)] = i
	}
	probes := 0
	sweepProbe = func() { probes++ }
	t.Cleanup(func() { sweepProbe = nil })
	out, changed := RedactSensitiveContent("mcp__a__b", in)
	require.True(t, changed)
	require.Len(t, out, n)
	// Each key needs at most two checks: the name it is offered and the one
	// that is free. Restarting at "#2" costs about n²/2.
	assert.LessOrEqual(t, probes, 2*n, "sweeping %d collapsing keys must be linear in collision checks", n)
	m := out
	assert.Equal(t, 0, m[redact.EmailToken])
	for _, i := range []int{1, 2, 9, 10, 19999} {
		assert.Equal(t, i, m[fmt.Sprintf("%s#%d", redact.EmailToken, i+1)], "key %d", i)
	}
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

// TestScaleNameIsExemptOnlyAsAPath: logo@2x.png is a file under a path key and
// an address anywhere else, among them beadle's contact query and sender filter,
// by live redaction and by the seal guard.
func TestScaleNameIsExemptOnlyAsAPath(t *testing.T) {
	const name = "logo@2x.png"
	for _, tc := range []struct{ tool, key string }{
		{"mcp__plugin_beadle_email__find_contact", "query"},
		{"mcp__plugin_beadle_email__search_messages", "from"},
	} {
		t.Run(tc.key, func(t *testing.T) {
			out, changed := RedactSensitiveContent(tc.tool, map[string]any{tc.key: name})
			require.True(t, changed)
			assert.NotContains(t, toJSON(t, out), name)

			line := toJSON(t, map[string]any{
				"ts": "2026-01-02T03:04:05Z", "session": "s1", "tool": tc.tool,
				"tool_input": map[string]any{tc.key: name},
			})
			guarded, rule, _ := SessionLineGuardFor(t.TempDir())([]byte(line))
			assert.NotEmpty(t, rule)
			assert.NotContains(t, string(guarded), name)
		})
	}
	for _, k := range []string{"file_path", "path", "notebook_path"} {
		in := map[string]any{k: "web/assets/" + name}
		out, changed := RedactSensitiveContent("Read", in)
		assert.False(t, changed, k)
		assert.Equal(t, in, out, k)
	}
	// Only a string directly under a top-level path key is a path. The same key
	// deeper in the input, or an array or object under it, holds no file the tool
	// acts on, so the name there is an address.
	for _, k := range slices.Sorted(maps.Keys(pathKeys)) {
		for shape, in := range map[string]map[string]any{
			"nested under another key": {"query": map[string]any{k: name}},
			"array under the key":      {k: []any{name}},
			"object under the key":     {k: map[string]any{"x": name}},
			"array of nested objects":  {"items": []any{map[string]any{k: name}}},
		} {
			t.Run(k+"/"+shape, func(t *testing.T) {
				out, changed := RedactSensitiveContent("Read", in)
				require.True(t, changed)
				assert.NotContains(t, toJSON(t, out), name)

				line := toJSON(t, map[string]any{
					"ts": "2026-01-02T03:04:05Z", "session": "s1", "tool": "Read", "tool_input": in,
				})
				guarded, rule, _ := SessionLineGuardFor(t.TempDir())([]byte(line))
				assert.NotEmpty(t, rule)
				assert.NotContains(t, string(guarded), name)
			})
		}
	}
	out, changed := RedactSensitiveContent("Read", map[string]any{"file_path": "x/" + name + "@corp.com"})
	require.True(t, changed)
	assert.NotContains(t, toJSON(t, out), "corp.com")
}
