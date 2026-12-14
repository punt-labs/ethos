//go:build linux || darwin

package autorepair

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The comparison of candidates with the index and HEAD gives git a bounded
// list per call, as removal does: a list above the process argument limit
// would otherwise never start, and every retry would defer the whole set.
func TestHoldOnlyCopiesBatchesItsPathLists(t *testing.T) {
	r := newRig(t, true)
	rels := trackLocalFiles(t, r.store, 12)
	calls := gitShim(t, "")
	old := holdBatch
	holdBatch = 5
	t.Cleanup(func() { holdBatch = old })
	env, err := hookEnv(r.roots, r.global, r.opts)
	require.NoError(t, err)

	out, err := untrackLocal(t.Context(), env)
	require.NoError(t, err)
	assert.Equal(t, 12, out.Items, "every file is decided across the batches")

	data, err := os.ReadFile(calls)
	require.NoError(t, err)
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if !strings.Contains(line, "ls-files") && !strings.Contains(line, "ls-tree") {
			continue
		}
		n := 0
		for _, f := range strings.Fields(line) {
			if strings.HasPrefix(f, ".punt-labs/local/ethos/f") {
				n++
			}
		}
		assert.LessOrEqual(t, n, 5, "paths per git call: %s", line)
	}
	assert.Len(t, rels, 12)
}

// A candidate whose working-tree parent is a link out of the checkout is never
// handed to git for hashing: the file outside is not ours to read, and the
// index entry stays.
func TestHoldOnlyCopiesDoesNotReadThroughAParentLink(t *testing.T) {
	r := newRig(t, true)
	rels := trackLocalFiles(t, r.store, 1) // index holds v2, HEAD v1
	outside := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(outside, filepath.Base(rels[0])), []byte("v2\n"), 0o600))
	dir := filepath.Join(r.store, ".punt-labs", "local", "ethos")
	require.NoError(t, os.Rename(dir, dir+".moved"))
	require.NoError(t, os.Symlink(outside, dir))
	calls := gitShim(t, "")
	env, err := hookEnv(r.roots, r.global, r.opts)
	require.NoError(t, err)

	out, err := untrackLocal(t.Context(), env)
	require.NoError(t, err)
	assert.Zero(t, out.Items, "the entry is kept: its working file is not inside the checkout")
	assert.NotEmpty(t, gitIn(t, r.store, "ls-files", "--", rels[0]))
	require.Len(t, out.Residuals, 1)
	data, rerr := os.ReadFile(calls)
	require.NoError(t, rerr)
	assert.NotContains(t, string(data), "hash-object", "git was not asked to hash a file outside the checkout")
}

// A file name with a newline is hashed like any other: the working copy equals
// the index, so the index holds no copy of its own and the entry is untracked.
func TestHoldOnlyCopiesHashesANameWithANewline(t *testing.T) {
	r := newRig(t, true)
	gitIn(t, r.store, "init", "-q", "-b", "main")
	rel := ".punt-labs/local/ethos/odd\nname.txt"
	path := filepath.Join(r.store, filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte("v1\n"), 0o600))
	gitIn(t, r.store, "add", "-f", "--", rel)
	gitIn(t, r.store, "-c", "commit.gpgsign=false", "commit", "-q", "-m", "fixture")
	require.NoError(t, os.WriteFile(path, []byte("v2\n"), 0o600))
	gitIn(t, r.store, "add", "--", rel) // index and working file hold v2, HEAD v1
	env, err := hookEnv(r.roots, r.global, r.opts)
	require.NoError(t, err)

	out, err := untrackLocal(t.Context(), env)
	require.NoError(t, err)
	assert.Equal(t, 1, out.Items, "the index held no copy the working file lacks")
	assert.Empty(t, gitIn(t, r.store, "ls-files", "-z", "--", ".punt-labs/local/ethos"))
}
