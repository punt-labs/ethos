package autorepair

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An environment the index cannot be addressed in is a finding, not silence.
func TestLiveResidualsReportAnUnusableIndexEnvironment(t *testing.T) {
	t.Setenv("GIT_INDEX_FILE", "")
	roots, _ := personalFixture(t)
	var found bool
	for _, r := range LiveResiduals(t.Context(), roots) {
		if r.ID == "index" && strings.Contains(r.Reason, "cannot read the index") {
			found = true
		}
	}
	assert.True(t, found)
}

// The personal guard that cannot read the index says so; it does not skip.
func TestPersonalGuardReportsAnUnreadableIndex(t *testing.T) {
	roots, global := personalFixture(t)
	t.Setenv("GIT_INDEX_FILE", "")
	res, err := EnsureUnbounded(WithPersonalCheckout(t.Context()), roots, global)
	require.NoError(t, err)
	var found bool
	for _, r := range res.Residuals {
		if r.Step == "untrack-local" && r.ID == "guard-index" {
			found = true
		}
	}
	assert.True(t, found, "residuals: %+v", res.Residuals)
}
