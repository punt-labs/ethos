package mission

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// Exercise the moved checkpoints against actual production sources. The
// compatibility wrappers must keep delegating, and outcome-aware forward
// writers must retain their final-payload guards and redaction boundaries. Each
// row removes every call of callee from target (the edit still type-checks) and
// expects the registry to say so.
func TestOutcomeWriterCheckpointsDetectRemovedCalls(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	require.NoError(t, err)
	funcs := scanReal(t)
	require.Empty(t, checkWriters(funcs, writerRegistry, outOfScopePackages, chokePoints))
	for _, tc := range []struct {
		target, callee string
	}{
		{"internal/mission.Store.writeBytes", "writeBytesWithOutcome"},
		{"internal/mission.Store.writeBytesWithOutcome", "guardWrite"},
		{"internal/mission.writeContractBytes", "writeContractBytesWithOutcome"},
		{"internal/mission.Store.writeContractNoteWithOutcome", "writeContractNoteAt"},
		{"internal/mission.Store.writeContractNoteAt", "RedactedYAMLNotify"},
		{"internal/mission.Store.writeContractNoteAt", "writeBytesWithOutcome"},
		{"internal/mission.Store.writeResultsLockedNoteWithOutcome", "guardWrite"},
		{"internal/mission.Store.withMissionLock", "withMissionLockWithOutcome"},
		{"internal/mission.Store.withMissionLockWithOutcome", "withAuthorityLock"},
		{"internal/mission.Store.withAuthorityLock", "withStateFileLock"},
		{"internal/mission.restoreAtomicFile", "installAtomicFile"},
		{"internal/mission.writeAtomicFile", "writeAtomicFileWithOutcome"},
		{"internal/mission.writeAtomicFileWithOutcome", "writeAtomicFileWithWarning"},
		{"internal/mission.writeAtomicFileWithWarning", "guardWrite"},
		{"internal/mission.writeAtomicFileWithWarning", "installAtomicFile"},
		{"internal/mission.Store.AppendReflection", "writeReflectionsLockedNote"},
		{"internal/mission.Store.DisclaimDelegation", "DisclaimDelegationRecord"},
	} {
		t.Run(tc.target+"/"+tc.callee, func(t *testing.T) {
			require.True(t, funcs[tc.target].callees[tc.callee], "mutation must remove a real production call")
			sources := loadSources(t, root)
			require.Positive(t, removeCalls(t, funcs, sources, root, tc.target, tc.callee))
			bad := checkWriters(scanSources(t, sources), writerRegistry, outOfScopePackages, chokePoints)
			require.Contains(t, strings.Join(bad, "\n"), tc.target+" is registered as redacting but does not call "+tc.callee)
		})
	}
}
