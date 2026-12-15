//go:build linux || darwin

package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/audit"
	"github.com/punt-labs/ethos/v4/internal/layout"
)

// pendingChunkRepo returns a record: full repository whose archive holds one
// clean session chunk that no commit has published, with a.go committed. It
// returns the root, the chunk's path relative to the checkout, and its path.
func pendingChunkRepo(t *testing.T) (p layout.Policy, root, rel, abs string) {
	t.Helper()
	p, root = stateRepo(t)
	s := audit.Stream{Namespace: audit.SessionNS, Session: "fixture"}
	dir, err := audit.ArchiveDir(p, s, "2026-11-04")
	require.NoError(t, err)
	chunk := userRow(1000, "a.go", false) + "\n" + userRow(2000, "b.go", false) + "\n"
	require.NoError(t, audit.WriteLocalAtomic(p, filepath.Join(dir, audit.SessionChunkFile(1000, 2000)), []byte(chunk)))
	r, err := filepath.Rel(audit.ArchiveRoot(p), dir)
	require.NoError(t, err)
	abs = filepath.Join(p.CheckoutRecordRoot(), r, audit.SessionChunkFile(1000, 2000))
	rel, err = filepath.Rel(root, abs)
	require.NoError(t, err)
	writeFile(t, filepath.Join(root, "a.go"), "package fixture\n")
	commitPlain(t, root, "a.go")
	writeFile(t, filepath.Join(root, "a.go"), "package fixture // edited\n")
	return p, root, filepath.ToSlash(rel), abs
}

// TestPathCommitSealDoesNotPublishIntoGitsThrowawayIndex: `git commit -- <path>`
// runs the hook with GIT_INDEX_FILE naming a temporary index that git commits
// from and then discards. A chunk staged there is committed, but the real index
// never gets it, so the next ordinary commit records it as deleted. The seal
// publishes nothing under that index; the next ordinary commit publishes the
// chunk, and HEAD and the index agree after every commit.
func TestPathCommitSealDoesNotPublishIntoGitsThrowawayIndex(t *testing.T) {
	_, root, rel, abs := pendingChunkRepo(t)

	out, failed := commitForm(t, root, "-m", "path commit", "--", "a.go")
	require.False(t, failed, "the path commit goes through: %s", out)
	assert.False(t, headHas(t, root, rel), "a path commit does not publish into the throwaway index")
	assert.Contains(t, out, "next commit", "the seal says the chunk waits")
	assert.NoFileExists(t, abs, "the chunk stays in the local archive, not the checkout")

	writeFile(t, filepath.Join(root, "a.go"), "package fixture // again\n")
	gitIn(t, root, "add", "--", "a.go")
	out, failed = commitForm(t, root, "-m", "ordinary commit")
	require.False(t, failed, "the ordinary commit goes through: %s", out)

	assert.True(t, headHas(t, root, rel), "the ordinary commit publishes the chunk")
	assert.FileExists(t, abs)
	assertNoDeletedPublication(t, root, rel)
}

// TestPathCommitThenOrdinaryCommitNeverDeletesAPublication drives the sequence
// that lost history: an ordinary commit publishes chunk 1; chunk 2 is sealed; a
// path-list commit runs; an ordinary commit follows. Both chunks must be in HEAD
// and the index, and neither may be recorded as deleted.
func TestPathCommitThenOrdinaryCommitNeverDeletesAPublication(t *testing.T) {
	p, root, rel1, abs1 := pendingChunkRepo(t)
	writeFile(t, filepath.Join(root, "b.go"), "package fixture\n")
	gitIn(t, root, "add", "--", "b.go")
	out, failed := commitForm(t, root, "-m", "first ordinary commit")
	require.False(t, failed, "%s", out)
	require.True(t, headHas(t, root, rel1), "premise: the first ordinary commit publishes chunk 1")

	s := audit.Stream{Namespace: audit.SessionNS, Session: "fixture"}
	dir, err := audit.ArchiveDir(p, s, "2026-11-04")
	require.NoError(t, err)
	require.NoError(t, audit.WriteLocalAtomic(p, filepath.Join(dir, audit.SessionChunkFile(3000, 4000)), []byte(userRow(3000, "c.go", false)+"\n"+userRow(4000, "d.go", false)+"\n")))
	rel2 := filepath.Join(filepath.Dir(rel1), audit.SessionChunkFile(3000, 4000))

	out, failed = commitForm(t, root, "-m", "path commit", "--", "a.go")
	require.False(t, failed, "%s", out)
	assert.False(t, headHas(t, root, rel2), "the path commit does not publish chunk 2")
	assert.True(t, headHas(t, root, rel1), "and does not lose chunk 1")

	writeFile(t, filepath.Join(root, "b.go"), "package fixture // again\n")
	gitIn(t, root, "add", "--", "b.go")
	out, failed = commitForm(t, root, "-m", "second ordinary commit")
	require.False(t, failed, "%s", out)

	for _, rel := range []string{rel1, filepath.ToSlash(rel2)} {
		assert.True(t, headHas(t, root, rel), "%s is in HEAD", rel)
		assertNoDeletedPublication(t, root, rel)
	}
	assert.FileExists(t, abs1)
}

// TestCommitAllStillPublishes: for commit -a, GIT_INDEX_FILE is index.lock, which
// git installs as the real index, so staging there is correct.
func TestCommitAllStillPublishes(t *testing.T) {
	_, root, rel, _ := pendingChunkRepo(t)

	out, failed := commitForm(t, root, "-a", "-m", "commit all")
	require.False(t, failed, "%s", out)

	assert.True(t, headHas(t, root, rel), "commit -a publishes the chunk")
	assertNoDeletedPublication(t, root, rel)
}

// assertNoDeletedPublication fails when HEAD and the index disagree about rel,
// or when the work tree still holds it but git sees it as deleted or untracked
// after having been committed.
func assertNoDeletedPublication(t *testing.T, root, rel string) {
	t.Helper()
	inIndex := strings.Contains(gitIn(t, root, "ls-files", "--", rel), rel)
	assert.Equal(t, headHas(t, root, rel), inIndex, "HEAD and the index disagree about %s", rel)
	status := gitIn(t, root, "status", "--porcelain", "--", rel)
	assert.NotContains(t, status, "D ", "status shows %s deleted: %q", rel, status)
	assert.Empty(t, strings.TrimSpace(strings.ReplaceAll(status, "??", "")), "status: %q", status)
}

// TestPathCommitSealWritesNothingIntoTheCheckout: a path-list commit publishes
// nothing, so the seal must not leave publication copies in the checkout's record
// tree either. An untracked copy there reads as a taken name at the next seal.
func TestPathCommitSealWritesNothingIntoTheCheckout(t *testing.T) {
	_, root, rel, abs := pendingChunkRepo(t)

	out, failed := commitForm(t, root, "-m", "path commit", "--", "a.go")
	require.False(t, failed, "%s", out)

	assert.NoFileExists(t, abs, "no publication copy is written to the checkout")
	assert.NotContains(t, gitIn(t, root, "status", "--porcelain", "--untracked-files=all"), "?? "+rel, "no untracked copy in the record tree")

	writeFile(t, filepath.Join(root, "b.go"), "package fixture\n")
	gitIn(t, root, "add", "--", "b.go")
	out, failed = commitForm(t, root, "-m", "ordinary")
	require.False(t, failed, "%s", out)
	assert.True(t, headHas(t, root, rel), "the next ordinary commit still publishes")
}
