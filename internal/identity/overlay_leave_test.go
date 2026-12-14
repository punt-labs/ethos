package identity

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/layout"
)

// A legacy overlay the caller asks to leave stays where it is, with the
// caller's reason; one it does not name still moves.
func TestLeaveLegacyOverlaysWhereKeepsOnlyTheNamedOnes(t *testing.T) {
	s, _ := repositoryIdentityStore(t, layout.RecordBlame)
	kept := s.legacyExtLocalPath("test", "vox")
	moved := s.legacyExtLocalPath("test", "biff")
	for _, p := range []string{kept, moved} {
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o700))
		require.NoError(t, os.WriteFile(p, []byte("k: v\n"), 0o600))
	}
	var asked []string
	s.LeaveLegacyOverlaysWhere(func(legacy, local string) string {
		asked = append(asked, legacy)
		if legacy == kept {
			return "tracked by git"
		}
		return ""
	})

	moves, residuals, busy, err := s.RelocateLegacyOverlays()
	require.NoError(t, err)
	assert.False(t, busy)
	assert.ElementsMatch(t, []string{kept, moved}, asked)
	require.Len(t, moves, 1)
	assert.Equal(t, moved, moves[0].Legacy)
	require.Len(t, residuals, 1)
	assert.Equal(t, "test/vox", residuals[0].ID)
	assert.Equal(t, "tracked by git", residuals[0].Reason)
	assert.FileExists(t, kept, "a left overlay is untouched")
	assert.NoFileExists(t, s.extLocalPath("test", "vox"))
	assert.NoFileExists(t, moved)
	assert.FileExists(t, s.extLocalPath("test", "biff"))
}
