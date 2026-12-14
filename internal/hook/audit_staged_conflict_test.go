package hook

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/audit"
)

// stageCopy stages, in the dated directory date, a copy of the stream holding
// body under the chunk name for ts, and leaves the work tree without it.
func (f blockFixture) stageCopy(t *testing.T, date string, ts int64, body string) string {
	t.Helper()
	file, rel := f.publication(t, date, audit.SessionChunkFile(ts, ts))
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o700))
	require.NoError(t, os.WriteFile(file, []byte(body), 0o600))
	gitOK(t, f.root, "add", "-f", "--", rel)
	require.NoError(t, os.Remove(file))
	return rel
}

// TestStagedCopyThatDisagreesWithTheArchiveBlocks: a clean staged row that reuses
// an archived timestamp with a different payload passes the redaction check, but
// once committed the archive and the published copy disagree on that row and the
// stream is rejected by every later reader. The pre-commit seal refuses it.
func TestStagedCopyThatDisagreesWithTheArchiveBlocks(t *testing.T) {
	f := newBlockFixture(t) // archived: toolRow(100, "Read")
	rel := f.stageCopy(t, "2026-11-02", 100, toolRow(100, "Write"))

	_, err := f.seal()

	require.Error(t, err, "the commit is blocked")
	assert.Contains(t, err.Error(), "disagree with the archive")
	assert.Contains(t, err.Error(), rel)
}

// TestStagedCopyThatDisagreesWithTheArchiveIsAWarningElsewhere: a seal that does
// not block a commit publishes nothing and says why.
func TestStagedCopyThatDisagreesWithTheArchiveIsAWarningElsewhere(t *testing.T) {
	f := newBlockFixture(t)
	f.stageCopy(t, "2026-11-02", 100, toolRow(100, "Write"))

	res, err := SealRepoWithPolicy(f.p, f.now, SealOptions{StartDate: func(string) string { return "2026-11-04" }})

	require.NoError(t, err)
	assert.Contains(t, res.Notice(), "disagree with the archive")
	assert.Zero(t, res.ChunksStaged)
}

// TestStagedCopyThatAgreesWithTheArchiveIsNotRefused: the same row, byte for
// byte, is the seal's own kind of copy.
func TestStagedCopyThatAgreesWithTheArchiveIsNotRefused(t *testing.T) {
	f := newBlockFixture(t)
	f.stageCopy(t, "2026-11-02", 100, toolRow(100, "Read"))

	_, err := f.seal()

	require.NoError(t, err)
}

// TestSecondSealAfterACommitReadsCleanly: the seal stages its own copy, the
// commit takes it, and the next seal finds archive, work tree and history in
// agreement.
func TestSecondSealAfterACommitReadsCleanly(t *testing.T) {
	f := newBlockFixture(t)
	res, err := f.seal()
	require.NoError(t, err)
	require.NotZero(t, res.ChunksStaged, "premise: the seal stages a copy")
	gitOK(t, f.root, "-c", "user.name=t", "-c", "user.email=t@example.org", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "audit")

	res, err = f.seal()

	require.NoError(t, err)
	assert.Zero(t, res.ChunksStaged, "nothing is left to stage")
	assert.Empty(t, res.Notice())
}
