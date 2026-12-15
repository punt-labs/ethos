//go:build linux || darwin

package main

import (
	"os"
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
	// The copy is in the work tree and in no commit, so HEAD does not make its
	// rows published, but the name the reduced chunk derives is taken by it.
	writeFile(t, taken, clean(1200)+clean(1350)+clean(1500))
	return root, dir, relTo(t, root, taken)
}

// requireStillUntracked fails unless the file at rel is untouched and in no
// commit or index.
func requireStillUntracked(t *testing.T, root, rel, body string) {
	t.Helper()
	got, err := os.ReadFile(filepath.Join(root, rel))
	require.NoError(t, err)
	assert.Equal(t, body, string(got), "%s is untouched", rel)
	assert.Contains(t, gitIn(t, root, "status", "--porcelain", "--", rel), "?? "+rel, "%s is neither staged nor committed", rel)
}

// TestFullPublicationNeverTakesACommittedChunksName: a reduced chunk whose
// name is a clean committed chunk's, with other bytes, must not overwrite it or
// block the commit. Its fresh rows are published one per file, each named by
// its own timestamp.
func TestFullPublicationNeverTakesACommittedChunksName(t *testing.T) {
	root, dir, takenRel := collisionFixture(t)
	body, err := os.ReadFile(filepath.Join(root, takenRel))
	require.NoError(t, err)

	withheldCommit(t, root, "a.go")

	requireStillUntracked(t, root, takenRel, string(body))
	for _, ts := range []int64{1000, 1100} {
		publishedOnce(t, root, `"ts":"`+audit.FormatLineTS(ts)+`"`)
	}
	for _, ts := range []int64{1200, 1500} {
		single := filepath.Join(dir, audit.SessionChunkFile(ts, ts))
		assert.True(t, headHas(t, root, relTo(t, root, single)), "row %d is published in a file named by its own timestamp", ts)
	}
	requireNoAddressInGit(t, root)

	withheldCommit(t, root, "b.go") // a later commit is not blocked either

	requireStillUntracked(t, root, takenRel, string(body))
	publishedOnce(t, root, `"ts":"`+audit.FormatLineTS(1000)+`"`)
}

// TestFullPublicationWithholdsARowWhoseOwnNameIsTaken: when even a single
// row's name holds different bytes, the row stays in the local archive, is
// reported, and the commit still succeeds.
func TestFullPublicationWithholdsARowWhoseOwnNameIsTaken(t *testing.T) {
	root, dir, _ := collisionFixture(t)
	other := filepath.Join(dir, audit.SessionChunkFile(1500, 1500))
	otherBody := userRow(1500, "f"+audit.FormatLineTS(1500)+".go", true) + "\n" // the same row, other bytes
	writeFile(t, other, otherBody)
	otherRel := relTo(t, root, other)

	out := withheldCommit(t, root, "a.go")

	requireStillUntracked(t, root, otherRel, otherBody)
	assert.Contains(t, out, "name taken by a different published copy")
	assert.Contains(t, out, audit.FormatLineTS(1500), "the withheld row is named")
	assert.True(t, headHas(t, root, relTo(t, root, filepath.Join(dir, audit.SessionChunkFile(1200, 1200)))), "row 1200 is published")
	assert.False(t, headHas(t, root, otherRel), "the withheld row is not published")
}

// TestFullPublicationDoesNotPublishARowCommittedUnderAnotherDirectory: a
// session spans two dated directories. An earlier release committed row 1100
// in the second directory; the archive also holds it in the first. It is
// already in history, so a new seal must not publish it again.
func TestFullPublicationDoesNotPublishARowCommittedUnderAnotherDirectory(t *testing.T) {
	p, root := stateRepo(t)
	s := audit.Stream{Namespace: audit.SessionNS, Session: "fixture"}
	clean := func(ts int64) string { return userRow(ts, "f"+audit.FormatLineTS(ts)+".go", false) + "\n" }
	archive := func(date string, rows ...int64) string {
		dir, err := audit.ArchiveDir(p, s, date)
		require.NoError(t, err)
		var b strings.Builder
		for _, ts := range rows {
			b.WriteString(clean(ts))
		}
		require.NoError(t, audit.WriteLocalAtomic(p, filepath.Join(dir, audit.SessionChunkFile(rows[0], rows[len(rows)-1])), []byte(b.String())))
		r, err := filepath.Rel(audit.ArchiveRoot(p), dir)
		require.NoError(t, err)
		return filepath.Join(p.CheckoutRecordRoot(), r)
	}
	archive("2026-11-04", 1000, 1100)
	second := archive("2026-11-05", 1100, 1500)
	old := filepath.Join(second, audit.SessionChunkFile(1100, 1100))
	writeFile(t, old, clean(1100))
	commitPlain(t, root, relTo(t, root, old))

	withheldCommit(t, root, "a.go")

	for _, ts := range []int64{1000, 1100, 1500} {
		publishedOnce(t, root, `"ts":"`+audit.FormatLineTS(ts)+`"`)
	}
}

// TestFullPublicationDoesNotBlockOnARowCommittedBeforeTheGuard: a teammate's
// older release committed a chunk whose row holds an address in a field it did
// not sweep. A clone has it in HEAD and not in its local archive. The current
// guard would change that row, but it is already in history: an unrelated
// commit must succeed, and the seal says once that the row was published
// before the current guard.
func TestFullPublicationDoesNotBlockOnARowCommittedBeforeTheGuard(t *testing.T) {
	p, root := stateRepo(t)
	dir := filepath.Join(p.CheckoutRecordRoot(), "sessions", "2026-11-04-fixture")
	old := filepath.Join(dir, audit.SessionChunkFile(1000, 1000))
	writeFile(t, old, `{"ts":"`+audit.FormatLineTS(1000)+`","session":"fixture","tool":"Grep","tool_input":{"pattern":"mail `+withheldAddr+`"},"record":"full"}`+"\n")
	oldRel := relTo(t, root, old)
	commitPlain(t, root, oldRel)
	head := gitIn(t, root, "ls-tree", "HEAD", "--", oldRel)

	out := withheldCommit(t, root, "a.go")

	assert.Equal(t, head, gitIn(t, root, "ls-tree", "HEAD", "--", oldRel), "history is left as it is")
	assert.Contains(t, out, "published before the current guard")
	assert.Contains(t, out, audit.FormatLineTS(1000), "the row is named")

	out = withheldCommit(t, root, "b.go")

	assert.NotContains(t, out, "published before the current guard", "reported once")
}
