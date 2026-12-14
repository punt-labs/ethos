//go:build linux || darwin

package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/audit"
)

// collisionFixture sets up an upgrade from a release that committed
// overlapping chunks, combined with a row the guard now withholds.
//
// The archive holds [1000,1100] and [1000,1500], the second with a dirty row at
// 1300. Rows 1000 and 1100 are published by the first, so the second's fresh
// rows are 1200 and 1500, which would be named [1200,1500]: the name of a clean
// chunk the earlier release committed with another row (1350) inside. It
// returns the repository root, the published directory, and the path of that
// committed chunk relative to root.
func collisionFixture(t *testing.T) (root, dir, takenRel string) {
	t.Helper()
	p, root := stateRepo(t)
	s := audit.Stream{Namespace: audit.SessionNS, Session: "fixture"}
	archive, err := audit.ArchiveDir(p, s, "2026-11-04")
	require.NoError(t, err)
	r, err := filepath.Rel(audit.ArchiveRoot(p), archive)
	require.NoError(t, err)
	clean := func(ts int64) string { return userRow(ts, "f"+audit.FormatLineTS(ts)+".go", false) + "\n" }
	dirty := `{"ts":"` + audit.FormatLineTS(1300) + `","session":"fixture","tool":"Grep","tool_input":{"pattern":"mail ` + withheldAddr + `"},"record":"full"}` + "\n"
	for name, body := range map[string]string{
		audit.SessionChunkFile(1000, 1100): clean(1000) + clean(1100),
		audit.SessionChunkFile(1000, 1500): clean(1000) + clean(1100) + clean(1200) + dirty + clean(1500),
	} {
		require.NoError(t, audit.WriteLocalAtomic(p, filepath.Join(archive, name), []byte(body)))
	}
	dir = filepath.Join(p.CheckoutRecordRoot(), r)
	taken := filepath.Join(dir, audit.SessionChunkFile(1200, 1500))
	writeFile(t, taken, clean(1200)+clean(1350)+clean(1500))
	takenRel = relTo(t, root, taken)
	commitPlain(t, root, takenRel)
	return root, dir, takenRel
}

// TestFullPublicationNeverTakesACommittedChunksName: a reduced chunk whose
// name is a clean committed chunk's, with other bytes, must not overwrite it or
// block the commit. Its fresh rows are published one per file, each named by
// its own timestamp.
func TestFullPublicationNeverTakesACommittedChunksName(t *testing.T) {
	root, dir, takenRel := collisionFixture(t)
	before := gitIn(t, root, "ls-tree", "HEAD", "--", takenRel)

	withheldCommit(t, root, "a.go")

	assert.Equal(t, before, gitIn(t, root, "ls-tree", "HEAD", "--", takenRel), "the committed chunk is unchanged in HEAD")
	assert.Contains(t, gitIn(t, root, "show", "HEAD:"+takenRel), audit.FormatLineTS(1350), "its row 1350 is still there")
	for _, ts := range []int64{1000, 1100} {
		publishedOnce(t, root, `"ts":"`+audit.FormatLineTS(ts)+`"`)
	}
	for _, ts := range []int64{1200, 1500} {
		single := filepath.Join(dir, audit.SessionChunkFile(ts, ts))
		assert.True(t, headHas(t, root, relTo(t, root, single)), "row %d is published in a file named by its own timestamp", ts)
	}
	requireNoAddressInGit(t, root)
	assert.Empty(t, strings.TrimSpace(gitIn(t, root, "status", "--porcelain", "--", filepath.ToSlash(relTo(t, root, dir)))))

	withheldCommit(t, root, "b.go") // a later commit is not blocked either

	assert.Equal(t, before, gitIn(t, root, "ls-tree", "HEAD", "--", takenRel))
	publishedOnce(t, root, `"ts":"`+audit.FormatLineTS(1000)+`"`)
}

// TestFullPublicationWithholdsARowWhoseOwnNameIsTaken: when even a single
// row's name holds different bytes, the row stays in the local archive, is
// reported, and the commit still succeeds.
func TestFullPublicationWithholdsARowWhoseOwnNameIsTaken(t *testing.T) {
	root, dir, takenRel := collisionFixture(t)
	other := filepath.Join(dir, audit.SessionChunkFile(1500, 1500))
	writeFile(t, other, userRow(1500, "f"+audit.FormatLineTS(1500)+".go", true)+"\n") // same row, other bytes
	otherRel := relTo(t, root, other)
	commitPlain(t, root, otherRel)
	before := gitIn(t, root, "ls-tree", "HEAD", "--", takenRel, otherRel)

	out := withheldCommit(t, root, "a.go")

	assert.Equal(t, before, gitIn(t, root, "ls-tree", "HEAD", "--", takenRel, otherRel), "committed chunks are unchanged in HEAD")
	assert.Contains(t, out, "name taken by a different published copy")
	assert.Contains(t, out, audit.FormatLineTS(1500), "the withheld row is named")
	assert.True(t, headHas(t, root, relTo(t, root, filepath.Join(dir, audit.SessionChunkFile(1200, 1200)))), "row 1200 is published")
	assert.Empty(t, strings.TrimSpace(gitIn(t, root, "status", "--porcelain", "--", filepath.ToSlash(relTo(t, root, dir)))))
}
