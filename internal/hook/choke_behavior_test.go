package hook

import (
	"strings"
	"testing"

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
