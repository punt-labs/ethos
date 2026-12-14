package hook

import (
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
