package hook

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/audit"
	"github.com/punt-labs/ethos/v4/internal/layout"
)

// TestSealWithNothingToPublishLeavesTheIndexAlone: a full-mode seal that has no
// copy to stage opens no index transaction, takes no lock and installs nothing
// over .git/index, so git's racily-clean protection for the index is kept.
func TestSealWithNothingToPublishLeavesTheIndexAlone(t *testing.T) {
	root := t.TempDir()
	gitOK(t, root, "init", "-q", "-b", "main")
	p := hookPolicy(t, root, root, layout.RecordFull)
	s := audit.Stream{Namespace: audit.SessionNS, Session: "s"}
	require.NoError(t, audit.ReplaceLocalFile(p, s.LivePath(p), []byte(toolRow(200, "Read"))))
	now := time.Date(2026, 11, 4, 0, 0, 0, 0, time.UTC)
	res, err := SealRepoWithPolicy(p, now, SealOptions{})
	require.NoError(t, err)
	require.Equal(t, 1, res.ChunksStaged, "the first seal publishes the row")
	gitOK(t, root, "-c", "user.name=fixture", "-c", "user.email=f@example.com", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "publish")
	index := filepath.Join(root, ".git", "index")
	old := time.Now().Add(-time.Hour)
	require.NoError(t, os.Chtimes(index, old, old))
	before, err := os.Stat(index)
	require.NoError(t, err)

	res, err = SealRepoWithPolicy(p, now, SealOptions{})

	require.NoError(t, err)
	require.Zero(t, res.ChunksStaged)
	after, err := os.Stat(index)
	require.NoError(t, err)
	assert.True(t, os.SameFile(before, after), "the index file was replaced")
	assert.True(t, before.ModTime().Equal(after.ModTime()), "the index was rewritten: %v -> %v", before.ModTime(), after.ModTime())
	_, err = os.Stat(index + ".lock")
	assert.True(t, os.IsNotExist(err), "no lock is left")
}
