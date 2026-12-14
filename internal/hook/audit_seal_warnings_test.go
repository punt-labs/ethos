package hook

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/audit"
)

// TestDamagedWithheldRecordIsInTheSealResult: callers other than the CLI (the MCP
// mission tools) never see stderr, so a damaged withheld-row record must reach
// them in SealResult.Warnings, and so Notice, not only a diagnostic stream.
func TestDamagedWithheldRecordIsInTheSealResult(t *testing.T) {
	f := newBlockFixture(t)
	require.NoError(t, audit.WriteLocalAtomic(f.p, filepath.Join(f.archiveDir, audit.SessionChunkFile(50, 50)), []byte(addressRow(50))))
	opts := SealOptions{StartDate: func(string) string { return "2026-11-04" }}
	res, err := SealRepoWithPolicy(f.p, f.now, opts)
	require.NoError(t, err)
	require.NoError(t, res.Acknowledge())
	records, err := filepath.Glob(filepath.Join(f.p.LocalRoot(), "cursors", "withheld-*.json"))
	require.NoError(t, err)
	require.Len(t, records, 1)
	require.NoError(t, os.WriteFile(records[0], []byte("{not json"), 0o600))

	res, err = SealRepoWithPolicy(f.p, f.now, opts)

	require.NoError(t, err)
	assert.Contains(t, res.Notice(), records[0], "the warning names the damaged record")
}

// TestRowsOnlyInAWorkTreeCopyAreReportedOnce: a flagged row in an unpublished
// work-tree copy is not archived and not published, so it exists in that file
// alone. The seal says so once, naming the file, and stays quiet afterwards.
func TestRowsOnlyInAWorkTreeCopyAreReportedOnce(t *testing.T) {
	f := newBlockFixture(t)
	file, _ := f.publication(t, "2026-11-04", audit.SessionChunkFile(300, 300))
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o700))
	require.NoError(t, os.WriteFile(file, []byte(addressRow(300)), 0o600))

	res, err := f.seal()
	require.NoError(t, err)

	n := res.Notice()
	assert.Contains(t, n, "not archived", "the row is in no archive")
	assert.Contains(t, n, file, "the notice names the file that holds it")
	require.NoError(t, res.Acknowledge())

	res, err = f.seal()
	require.NoError(t, err)
	assert.NotContains(t, res.Notice(), "not archived", "reported once")
}
