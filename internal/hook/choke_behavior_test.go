package hook

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/mission"
)

// TestChokePoints_RemovePlantedValues: the loss-marker reason is written to the
// audit trail, so a credential, an address or this machine's home in it must go.
func TestChokePoints_RemovePlantedValues(t *testing.T) {
	r, err := mission.NewPathRedactor(t.TempDir())
	require.NoError(t, err)
	tok := "ghp_" + strings.Repeat("a1B2", 9)
	addr := "person@example.com"
	got := redactReason("open " + r.Home + "/x: token=" + tok + " " + addr)
	assert.NotEmpty(t, got)
	for _, v := range []string{tok, addr, r.Home} {
		assert.NotContains(t, got, v)
	}
}

// TestChokePoints_AuditEntryNoteRemovesPlantedValues: the entry that goes to the
// audit trail carries tool_input, its hash and its preview, so a credential, an
// address or this machine's home planted in the input must be in none of them.
func TestChokePoints_AuditEntryNoteRemovesPlantedValues(t *testing.T) {
	repo := t.TempDir()
	r, err := mission.NewPathRedactor(repo)
	require.NoError(t, err)
	tok := "ghp_" + strings.Repeat("a1B2", 9)
	addr := "person@example.com"
	input := map[string]any{
		"tool_name": "Bash",
		"tool_input": map[string]any{
			"command": "curl -H 'X-Token: " + tok + "' " + addr + " " + r.Home + "/x",
		},
	}
	entry, rewritten := buildAuditEntryNote(input, "s-1", repo, time.Now())
	assert.True(t, rewritten, "the redaction passes changed the input")
	b, err := json.Marshal(entry)
	require.NoError(t, err)
	for _, v := range []string{tok, addr, r.Home} {
		assert.NotContains(t, string(b), v)
	}
}
