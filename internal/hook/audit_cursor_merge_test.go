package hook

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestTwoSealsAcknowledgingFromOldSnapshotsKeepBothRows: two seals read the
// withheld-row record before either saved it. Each saves only what it found, so
// the second save must merge with what the first wrote, not replace it.
func TestTwoSealsAcknowledgingFromOldSnapshotsKeepBothRows(t *testing.T) {
	f := newBlockFixture(t)
	_, first, err := pendingReported(f.p, f.s, "withheld", []int64{100}, nil)
	require.NoError(t, err)
	_, second, err := pendingReported(f.p, f.s, "withheld", []int64{200}, nil)
	require.NoError(t, err)
	require.NotNil(t, first)
	require.NotNil(t, second)

	require.NoError(t, first.save())
	require.NoError(t, second.save())

	raw, err := os.ReadFile(first.path)
	require.NoError(t, err)
	var known []int64
	require.NoError(t, json.Unmarshal(raw, &known))
	assert.ElementsMatch(t, []int64{100, 200}, known, "both acknowledgements are kept")
}
