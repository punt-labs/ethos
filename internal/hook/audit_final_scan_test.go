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

// TestPreCommitSealRechecksTheIndexWhenThereIsNothingToStage: another git
// process can stage a flagged audit copy after the unlocked scan. With nothing
// of its own to stage (here the only sealed row is withheld) the seal used to
// return success without looking at the index again.
func TestPreCommitSealRechecksTheIndexWhenThereIsNothingToStage(t *testing.T) {
	root := t.TempDir()
	gitOK(t, root, "init", "-q", "-b", "main")
	f := blockFixture{root: root, p: hookPolicy(t, root, root, layout.RecordFull), s: audit.Stream{Namespace: audit.SessionNS, Session: "s"}, now: time.Date(2026, 11, 4, 0, 0, 0, 0, time.UTC)}
	dir, err := audit.ArchiveDir(f.p, f.s, "2026-11-04")
	require.NoError(t, err)
	require.NoError(t, audit.WriteLocalAtomic(f.p, filepath.Join(dir, audit.SessionChunkFile(100, 100)), []byte(addressRow(100))))

	opts := SealOptions{BlockStaged: true, StartDate: func(string) string { return "2026-11-04" }}
	opts.beforeStage = func() { f.stageIndexOnly(t, "elsewhere", addressRow(10)) }
	_, err = SealRepoWithPolicy(f.p, f.now, opts)

	require.Error(t, err, "the commit is blocked: a flagged copy was staged after the scan")
	assert.Contains(t, err.Error(), "staged audit copy")
}

// TestStagedCopyAfterTheScanIsAWarningWhenTheCommitIsNotBlocked: a seal that does
// not block a commit (mission close, export) reports a flagged copy staged
// between the first scan and the locked one as a warning and publishes nothing,
// as it does for the first scan. It used to fail with "the commit is blocked"
// though there is no commit.
func TestStagedCopyAfterTheScanIsAWarningWhenTheCommitIsNotBlocked(t *testing.T) {
	f := newBlockFixture(t)
	opts := SealOptions{StartDate: func(string) string { return "2026-11-04" }}
	opts.beforeStage = func() { f.stageIndexOnly(t, "elsewhere", addressRow(10)) }

	res, err := SealRepoWithPolicy(f.p, f.now, opts)

	require.NoError(t, err)
	assert.Contains(t, res.Notice(), "publication skipped")
	assert.Zero(t, res.ChunksStaged)
}

// TestBlockedCommitSaysTheIndexWasNotChanged: by the time the locked scan runs,
// the seal has archived and written work-tree copies, so "nothing was changed"
// is untrue. The index is what it promises to leave alone.
func TestBlockedCommitSaysTheIndexWasNotChanged(t *testing.T) {
	f := newBlockFixture(t)
	opts := SealOptions{BlockStaged: true, StartDate: func(string) string { return "2026-11-04" }}
	opts.beforeStage = func() { f.stageIndexOnly(t, "elsewhere", addressRow(10)) }

	_, err := SealRepoWithPolicy(f.p, f.now, opts)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "the index was not changed")
	assert.NotContains(t, err.Error(), "nothing was changed")
}

// corruptIndexFixture is a repository whose only archived row is withheld (so the
// seal has nothing to stage) and whose index git cannot read.
func corruptIndexFixture(t *testing.T) blockFixture {
	t.Helper()
	root := t.TempDir()
	gitOK(t, root, "init", "-q", "-b", "main")
	f := blockFixture{root: root, p: hookPolicy(t, root, root, layout.RecordFull), s: audit.Stream{Namespace: audit.SessionNS, Session: "s"}, now: time.Date(2026, 11, 4, 0, 0, 0, 0, time.UTC)}
	dir, err := audit.ArchiveDir(f.p, f.s, "2026-11-04")
	require.NoError(t, err)
	require.NoError(t, audit.WriteLocalAtomic(f.p, filepath.Join(dir, audit.SessionChunkFile(100, 100)), []byte(addressRow(100))))
	require.NoError(t, os.WriteFile(filepath.Join(root, ".git", "index"), []byte("not an index, but not empty"), 0o600))
	return f
}

// TestPreCommitSealBlocksOnAnIndexItCannotReadWhenThereIsNothingToStage: the
// seal must not report success for a commit whose staged copies it could not
// check.
func TestPreCommitSealBlocksOnAnIndexItCannotReadWhenThereIsNothingToStage(t *testing.T) {
	f := corruptIndexFixture(t)

	_, err := f.seal()

	require.Error(t, err, "the staged copies were not verified")
	assert.Contains(t, err.Error(), "reading the index")
}

// TestOtherSealsWarnOnAnIndexItCannotRead: a caller that does not block a commit
// is told the check did not happen.
func TestOtherSealsWarnOnAnIndexItCannotRead(t *testing.T) {
	f := corruptIndexFixture(t)

	res, err := SealRepoWithPolicy(f.p, f.now, SealOptions{StartDate: func(string) string { return "2026-11-04" }})

	require.NoError(t, err)
	assert.Contains(t, res.Notice(), "could not be checked")
}
