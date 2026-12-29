package mission

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An audit line can name a mission of another repository, which this one has
// no contract for. That is nothing to warn about.
func TestStore_CreateIsSilentAboutAnAuditReferenceWithNoContract(t *testing.T) {
	repoRoot := t.TempDir()
	writeAuditContractIDLine(t, repoRoot, "sess-foreign", "m-2026-04-08-940")

	s := NewStoreWithRoots(repoRoot, t.TempDir())
	stderr := captureStderr(t, func() {
		require.NoError(t, s.Create(disjointContract("m-2026-04-08-941")))
	})
	assert.Empty(t, stderr)
}
