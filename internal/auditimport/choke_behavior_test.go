package auditimport

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/mission"
)

// TestChokePoints_RemovePlantedValues: a legacy line migrated into the tracked
// tree is redacted, whatever it holds.
func TestChokePoints_RemovePlantedValues(t *testing.T) {
	root := t.TempDir()
	r, err := mission.NewPathRedactor(root)
	require.NoError(t, err)
	tok := "ghp_" + strings.Repeat("a1B2", 9)
	addr := "person@example.com"
	text := "token=" + tok + " mail " + addr + " file " + r.Home + "/proj/notes.txt"
	raw, err := json.Marshal(map[string]any{
		"ts": "2026-11-04T10:00:00Z", "session": "s-1", "tool": "Bash",
		"tool_input": map[string]any{"command": text},
	})
	require.NoError(t, err)
	out, err := RedactLegacyLines(context.Background(), []Line{{Raw: raw}}, root)
	require.NoError(t, err)
	require.Len(t, out, 1)
	assert.Contains(t, string(out[0].Raw), "mail", "the line lost its surrounding text")
	for _, v := range []string{tok, addr, r.Home} {
		assert.NotContains(t, string(out[0].Raw), v)
	}
}
