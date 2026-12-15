package hook

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/audit"
	"github.com/punt-labs/ethos/v4/internal/gitenv"
)

// TestCommittedRowKeysReadsAllChunksInOneGitCall: the rows HEAD holds are read
// with one batched cat-file, not one git process per committed chunk, so the
// number of git calls does not grow with the number of chunks.
func TestCommittedRowKeysReadsAllChunksInOneGitCall(t *testing.T) {
	calls := func(chunks int) (int, int) {
		f := newBlockFixture(t)
		dir := filepath.Join(f.p.CheckoutRecordRoot(), "sessions", "2026-11-04-s")
		require.NoError(t, os.MkdirAll(dir, 0o700))
		var rels []string
		for i := 0; i < chunks; i++ {
			ts := int64(1000 + i)
			file := filepath.Join(dir, audit.SessionChunkFile(ts, ts))
			require.NoError(t, os.WriteFile(file, []byte(toolRow(ts, "Read")), 0o600))
			rel, err := filepath.Rel(f.root, file)
			require.NoError(t, err)
			rels = append(rels, filepath.ToSlash(rel))
		}
		gitOK(t, f.root, append([]string{"add", "-f", "--"}, rels...)...)
		gitOK(t, f.root, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-q", "-m", "chunks")

		n := 0
		orig := gitRun
		gitRun = func(s gitenv.Spec) ([]byte, error) {
			n++
			return orig(s)
		}
		defer func() { gitRun = orig }()
		keys, err := committedRowKeys(context.Background(), f.p, f.s, nil, f.archiveDir, func(bool) bool { return true })
		require.NoError(t, err)
		return n, len(keys)
	}
	few, fewKeys := calls(2)
	many, manyKeys := calls(30)

	assert.Equal(t, 2, fewKeys)
	assert.Equal(t, 30, manyKeys, "every committed row is found")
	assert.Equal(t, few, many, "the same number of git calls for 2 and 30 chunks")
	assert.LessOrEqual(t, many, 5)
}
