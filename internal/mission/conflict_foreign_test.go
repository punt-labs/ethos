//go:build !windows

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

// A mission in the global tree loads in every repository. A pending dispatch of
// it is live only where the repository holds it, or where there is none.
func TestClassifyPendingEntry_MissionTheRepositoryDoesNotHold(t *testing.T) {
	global := t.TempDir()
	const id = "m-2026-04-08-942"
	require.NoError(t, NewStore(global).Create(disjointContract(id)))

	status, _ := ClassifyPendingEntry(NewStore(global), id)
	assert.Equal(t, PendingEntryOpen, status)

	status, reason := ClassifyPendingEntry(NewStoreWithRoots(t.TempDir(), global), id)
	assert.Equal(t, PendingEntryUnresolvable, status)
	assert.Contains(t, reason, "does not hold")
}
