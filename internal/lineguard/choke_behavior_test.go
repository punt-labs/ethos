package lineguard

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/mission"
)

// TestChokePoints_RemovePlantedValues calls the tool-input redactors the audit
// writers reach through internal/hook, on an input that holds a credential, an
// address and this machine's home path. None may survive. A redactor that
// returns its input passes the writer scan and fails here.
func TestChokePoints_RemovePlantedValues(t *testing.T) {
	root := t.TempDir()
	r, err := mission.NewPathRedactor(root)
	require.NoError(t, err)
	tok := "ghp_" + strings.Repeat("a1B2", 9)
	addr := "person@example.com"
	text := "token=" + tok + " mail " + addr + " file " + r.Home + "/proj/notes.txt"
	values := []string{tok, addr, r.Home}
	input := func() map[string]any {
		return map[string]any{"tool_input": map[string]any{"command": text}}
	}

	check := func(t *testing.T, out map[string]any) {
		t.Helper()
		// An empty result would pass the loop below for the wrong reason.
		require.Contains(t, out, "command", "the redacted input lost the field it was meant to keep")
		b, err := json.Marshal(out)
		require.NoError(t, err)
		for _, v := range values {
			assert.NotContains(t, string(b), v, "a planted value survived")
		}
	}
	t.Run("RedactToolInput", func(t *testing.T) {
		out, _ := RedactToolInput(input(), "Bash", root)
		check(t, out)
	})
	t.Run("RedactToolInputQuiet", func(t *testing.T) {
		out, _, say := RedactToolInputQuiet(input(), "Bash", root)
		assert.True(t, say, "the writer reports a value it rewrote")
		check(t, out)
	})
}
