package hook

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestOnlyThePreCommitSealBlocksOnAStagedCopy: local archival always runs. A
// staged copy the guard would change keeps the seal from publishing, and blocks
// the commit only for the pre-commit seal. Every other caller (mission close,
// export, SessionEnd) archives, reports a warning and goes on.
func TestOnlyThePreCommitSealBlocksOnAStagedCopy(t *testing.T) {
	f := newBlockFixture(t)
	f.stageIndexOnly(t, "elsewhere", addressRow(10))
	index := gitOK(t, f.root, "ls-files", "-s")
	var diag bytes.Buffer
	old := sealDiag
	sealDiag = &diag
	t.Cleanup(func() { sealDiag = old })

	res, err := SealRepoWithPolicy(f.p, f.now, SealOptions{StartDate: func(string) string { return "2026-11-04" }})

	require.NoError(t, err, "an unrelated seal is not blocked by someone's staged copy")
	assert.Equal(t, 1, res.LinesSealed, "the live row was archived")
	assert.Zero(t, res.ChunksStaged, "nothing is published while the copy is staged")
	assert.Contains(t, res.Notice(), "publication skipped")
	assert.Empty(t, diag.String(), "the result carries it; nothing prints on its own")
	assert.Equal(t, index, gitOK(t, f.root, "ls-files", "-s"), "the index is as it was")

	_, err = SealRepoWithPolicy(f.p, f.now, SealOptions{BlockStaged: true, StartDate: func(string) string { return "2026-11-04" }})

	require.Error(t, err, "the pre-commit seal blocks the commit")
	assert.Contains(t, err.Error(), "staged audit copy")
}
