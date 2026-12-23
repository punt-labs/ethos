package mission

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

var badSessionIDs = []string{"..", ".", "../x", "x/..", "/abs", "a/b", "a\x00b", "_invalid", ".hidden", "a b", "-x"}

var goodSessionIDs = []string{
	"sess1", "sess-1", "s-ui",
	"3f1c2a4e-9b7d-4c1e-8a55-0e2f6b7d9c10", // a harness UUID
	"0123456789abcdef0123456789abcdef",     // an ethos 32-hex mint
	"a.b_c-d",
}

// everything under root, as relative paths.
func filesUnder(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	require.NoError(t, filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		out = append(out, rel)
		return nil
	}))
	return out
}

func TestSessionSidecarWritersRefuseBadSessionIDs(t *testing.T) {
	const mid = "m-2026-01-01-001"
	for _, sid := range badSessionIDs {
		t.Run(sid, func(t *testing.T) {
			global := t.TempDir()
			require.ErrorContains(t, WriteDispatchPending(global, sid, mid, "bwk"), "invalid session id")
			require.ErrorContains(t, ConsumeDispatchPending(global, sid, mid), "invalid session id")
			require.ErrorContains(t, WriteActiveMission(global, sid, mid), "invalid session id")
			require.ErrorContains(t, WriteDelegationBinding(global, sid, DelegationBinding{DelegationID: "d-2026-01-01-001", MissionID: mid}), "invalid session id")
			_, err := AcquireDispatchPendingLock(global, sid)
			require.ErrorContains(t, err, "invalid session id")

			require.Empty(t, ActiveMissionPath(global, sid))
			require.Empty(t, ActiveMissionOriginPath(global, sid))
			require.Empty(t, DelegationBindingPath(global, sid))
			require.Empty(t, DispatchPendingPath(global, sid, mid))
			// Reads and clears of a bad ID are no-ops, never an escape.
			got, err := ReadActiveMission(global, sid)
			require.NoError(t, err)
			require.Empty(t, got)
			require.NoError(t, ClearActiveMission(global, sid))
			require.NoError(t, ClearDispatchPending(global, sid))

			require.Equal(t, []string{"."}, filesUnder(t, global), "nothing may be created under the global root")
		})
	}
}

func TestSessionSidecarWritersAcceptRealSessionIDs(t *testing.T) {
	const mid = "m-2026-01-01-001"
	for _, sid := range goodSessionIDs {
		global := t.TempDir()
		require.NoError(t, WriteActiveMission(global, sid, mid), sid)
		require.NoError(t, WriteDispatchPending(global, sid, mid, "bwk"), sid)
		require.FileExists(t, DispatchPendingPath(global, sid, mid), sid)
		require.FileExists(t, filepath.Join(global, "sessions", sid, "active-mission"), sid)
	}
}
