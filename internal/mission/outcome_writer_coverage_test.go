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
		{"internal/mission.Store.writeBytes", "internal/mission.Store.writeBytesWithOutcome"},
		{"internal/mission.Store.writeBytesWithOutcome", "internal/mission.guardWrite"},
		{"internal/mission.writeContractBytes", "internal/mission.writeContractBytesWithOutcome"},
		{"internal/mission.Store.writeContractNoteWithOutcome", "internal/mission.Store.writeContractNoteAt"},
		{"internal/mission.Store.writeContractNoteAt", "internal/mission.RedactedYAMLNotify"},
		{"internal/mission.Store.writeContractNoteAt", "internal/mission.Store.writeBytesWithOutcome"},
		{"internal/mission.Store.writeResultsLockedNoteWithOutcome", "internal/mission.guardWrite"},
		{"internal/mission.Store.withMissionLock", "internal/mission.Store.withMissionLockWithOutcome"},
		{"internal/mission.Store.withMissionLockWithOutcome", "internal/mission.Store.withAuthorityLock"},
		{"internal/mission.Store.withAuthorityLock", "internal/mission.Store.withStateFileLock"},
		{"internal/mission.restoreAtomicFile", "internal/mission.installAtomicFile"},
		{"internal/mission.writeAtomicFile", "internal/mission.writeAtomicFileWithOutcome"},
		{"internal/mission.writeAtomicFileWithOutcome", "internal/mission.writeAtomicFileWithWarning"},
		{"internal/mission.writeAtomicFileWithWarning", "internal/mission.guardWrite"},
		{"internal/mission.writeAtomicFileWithWarning", "internal/mission.installAtomicFile"},
		{"internal/mission.Store.AppendReflection", "internal/mission.Store.writeReflectionsLockedNote"},
		{"internal/mission.Store.DisclaimDelegation", "internal/mission.DisclaimDelegationRecord"},
	} {
		t.Run(tc.target+"/"+tc.callee, func(t *testing.T) {
			t.Parallel()
			require.True(t, calls(funcs[tc.target], tc.callee), "mutation must remove a real production call")
			sources := loadSources(t, root)
			require.Positive(t, removeCalls(t, funcs, sources, root, tc.target, tc.callee))
			bad := checkWriters(scanSources(t, sources), writerRegistry, outOfScopePackages, chokePoints)
			require.Contains(t, strings.Join(bad, "\n"), tc.target+" is registered as redacting but does not call "+tc.callee)
		})
	}
}
