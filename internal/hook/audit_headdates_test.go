package hook

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/audit"
)

// TestSealFindsPublishedRowsUnderADateDirectoryOnlyHeadHolds: HEAD holds the row
// under an older date whose directory exists neither in the archive nor in the
// work tree. The row is history, so the seal does not stage it again under
// today's date.
func TestSealFindsPublishedRowsUnderADateDirectoryOnlyHeadHolds(t *testing.T) {
	f := newBlockFixture(t)
	old, oldRel := f.publication(t, "2026-10-01", audit.SessionChunkFile(100, 100))
	require.NoError(t, os.MkdirAll(filepath.Dir(old), 0o700))
	require.NoError(t, os.WriteFile(old, []byte(toolRow(100, "Read")), 0o600))
	gitOK(t, f.root, "add", "-f", "--", oldRel)
	gitOK(t, f.root, "commit", "-q", "-m", "published earlier")
	require.NoError(t, os.RemoveAll(filepath.Dir(old)))

	_, err := f.seal()

	require.NoError(t, err)
	staged := gitOK(t, f.root, "diff", "--cached", "--name-only")
	assert.False(t, strings.Contains(staged, audit.SessionChunkFile(100, 100)), "row 100 is in HEAD already, so no copy of it is staged: %q", staged)
}
