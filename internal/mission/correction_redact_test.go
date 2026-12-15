package mission

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCorrect_RedactsTheSharedCorrectionsRecord plants a home path, an address
// and credentials in the free text of a correction and finds none of them in
// corrections.yaml, the tracked file Correct writes (PL-7). The writer is
// applySharedCorrection, which builds the file with RedactedYAMLNotify.
func TestCorrect_RedactsTheSharedCorrectionsRecord(t *testing.T) {
	f := newLeakFixture(t)
	s, c := authorityStore(t, 2)
	require.NoError(t, s.AppendResult(c.MissionID, resultFor(c, VerdictPass)))
	_, err := s.Close(c.MissionID, StatusClosed)
	require.NoError(t, err)

	require.NoError(t, s.Correct(c.MissionID, Correction{
		Mission: c.MissionID, Author: "claude", Kind: CorrectionFactual,
		Claim: f.text, Corrected: f.text,
	}))

	path := s.correctionsPath(c.MissionID)
	f.assertClean(t, path)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Contains(t, string(data), "claim:", "the correction itself was written")
	assert.True(t, strings.Contains(string(data), "[redacted-secret]"), "a credential was replaced, not dropped with the entry")
}
