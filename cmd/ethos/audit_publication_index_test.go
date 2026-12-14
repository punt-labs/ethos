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

// What the next commit publishes is decided from the index and HEAD by blob,
// never from the work tree or from git's rename guesses.

func relTo(t *testing.T, root, path string) string {
	t.Helper()
	rel, err := filepath.Rel(root, path)
	require.NoError(t, err)
	return rel
}

// TestFullPublicationDirtyCopyBesideADeletedSimilarChunk: git pairs a staged
// dirty copy with a deleted committed chunk of similar content as a rename, so a
// listing of added paths never shows it. The dirty copy must not reach HEAD.
func TestFullPublicationDirtyCopyBesideADeletedSimilarChunk(t *testing.T) {
	p, root := stateRepo(t)
	missions := filepath.Join(p.CheckoutRecordRoot(), "missions", stateMission)
	archive := filepath.Join(audit.ArchiveRoot(p), "missions", stateMission)
	clean := missionRow(1000, "S1", "one") + "\n" + missionRow(2000, "S1", "two") + "\n" + missionRow(2500, "S1", "three") + "\n"
	dirty := clean + missionRow(3000, "S1", "mail "+withheldAddr) + "\n"
	// The committed file the dirty copy resembles is not a chunk, so the seal
	// does not put it back.
	old := filepath.Join(missions, "artifacts", "old.jsonl")
	next := filepath.Join(missions, audit.MissionChunkFile("S1", 1000, 3000))
	// It is closer to the dirty copy than the clean copy the seal stages, so git
	// pairs it with the dirty copy as a rename.
	writeFile(t, old, dirty+missionRow(3500, "S1", "five")+"\n")
	require.NoError(t, audit.WriteLocalAtomic(p, filepath.Join(archive, audit.MissionChunkFile("S1", 1000, 3000)), []byte(dirty)))
	commitPlain(t, root, relTo(t, root, old))
	gitIn(t, root, "rm", "-q", "--", relTo(t, root, old))
	writeFile(t, next, dirty)
	gitIn(t, root, "add", "--", relTo(t, root, next))

	assert.Contains(t, gitIn(t, root, "diff", "--cached", "--name-status"), "R", "the fixture must show git a rename")
	withheldCommit(t, root, "a.go")

	requireNoAddressInGit(t, root)
}

// TestFullPublicationRestoresACommittedChunkEditedOnlyInTheIndex: a staged
// edit of a committed chunk that the guard would change is new content, not
// history. The index goes back to HEAD's blob and the commit keeps it.
func TestFullPublicationRestoresACommittedChunkEditedOnlyInTheIndex(t *testing.T) {
	p, root := stateRepo(t)
	missions := filepath.Join(p.CheckoutRecordRoot(), "missions", stateMission)
	archive := filepath.Join(audit.ArchiveRoot(p), "missions", stateMission)
	clean := missionRow(1000, "S1", "clean") + "\n"
	dirty := missionRow(1000, "S1", "mail "+withheldAddr) + "\n"
	chunk := filepath.Join(missions, audit.MissionChunkFile("S1", 1000, 1000))
	// The archive holds the row in a chunk of another name, so the seal has no
	// reason to rewrite this copy.
	require.NoError(t, audit.WriteLocalAtomic(p, filepath.Join(archive, audit.MissionChunkFile("S1", 1000, 1500)), []byte(clean+missionRow(1500, "S1", "more")+"\n")))
	writeFile(t, chunk, clean)
	rel := relTo(t, root, chunk)
	commitPlain(t, root, rel)
	writeFile(t, chunk, dirty)
	gitIn(t, root, "add", "--", rel)
	writeFile(t, chunk, clean)

	out := withheldCommit(t, root, "a.go")

	assert.Equal(t, clean, gitIn(t, root, "show", "HEAD:"+filepath.ToSlash(rel)), "the commit keeps HEAD's clean blob")
	assert.NotContains(t, out, "they are in history", "HEAD's own blob is clean")
	requireNoAddressInGit(t, root)
}

// TestFullPublicationUnstagesACopyWhoseWorkTreeFileIsGone: an earlier release
// staged a copy holding an address and the file was then deleted from the work
// tree. The index still holds it and the commit would publish it.
func TestFullPublicationUnstagesACopyWhoseWorkTreeFileIsGone(t *testing.T) {
	p, root := stateRepo(t)
	missions := filepath.Join(p.CheckoutRecordRoot(), "missions", stateMission)
	archive := filepath.Join(audit.ArchiveRoot(p), "missions", stateMission)
	dirty := missionRow(1000, "S1", "mail "+withheldAddr) + "\n"
	chunk := filepath.Join(missions, audit.MissionChunkFile("S1", 1000, 1000))
	require.NoError(t, audit.WriteLocalAtomic(p, filepath.Join(archive, audit.MissionChunkFile("S1", 1000, 1000)), []byte(dirty)))
	writeFile(t, chunk, dirty)
	gitIn(t, root, "add", "--", relTo(t, root, chunk))
	require.NoError(t, os.Remove(chunk))

	withheldCommit(t, root, "a.go")

	requireNoAddressInGit(t, root)
}

// TestFullPublicationPublishesACleanRowOfAnotherArchiveDirectory: a session
// with several dated archive directories publishes the eligible rows of all of
// them, the set the seal reads, not only the selected one.
func TestFullPublicationPublishesACleanRowOfAnotherArchiveDirectory(t *testing.T) {
	p, root := stateRepo(t)
	sessions := filepath.Join(audit.ArchiveRoot(p), "sessions")
	row := func(ts int64, file string) string {
		return `{"ts":"` + audit.FormatLineTS(ts) + `","session":"fixture","tool":"Edit","tool_input":{"file_path":"` + file + `"},"record":"full"}`
	}
	require.NoError(t, audit.WriteLocalAtomic(p, filepath.Join(sessions, "2026-11-04-fixture", audit.SessionChunkFile(2000, 2000)), []byte(row(2000, "one.go")+"\n")))
	require.NoError(t, audit.WriteLocalAtomic(p, filepath.Join(sessions, "2026-11-05-fixture", audit.SessionChunkFile(1000, 1000)), []byte(row(1000, "two.go")+"\n")))

	withheldCommit(t, root, "a.go")

	for _, ts := range []int64{1000, 2000} {
		out := gitIn(t, root, "grep", "-l", audit.FormatLineTS(ts), "HEAD")
		assert.NotEmpty(t, out, "row %d was not published", ts)
	}
}

// TestFullPublicationUnstagesCopiesInEveryArchiveDirectory: a session that spans
// dated archive directories has a published directory for each, and an older
// release may have staged a dirty copy in any of them, the one the seal did not
// select included. The work-tree files are gone, so only the index holds them.
func TestFullPublicationUnstagesCopiesInEveryArchiveDirectory(t *testing.T) {
	p, root := stateRepo(t)
	row := func(ts int64) string {
		return `{"ts":"` + audit.FormatLineTS(ts) + `","session":"fixture","tool":"Grep","tool_input":{"pattern":"mail ` + withheldAddr + `"},"record":"full"}` + "\n"
	}
	for i, date := range []string{"2026-11-04", "2026-11-05"} {
		ts := int64(1000 * (i + 1))
		name := audit.SessionChunkFile(ts, ts)
		sub := filepath.Join("sessions", date+"-fixture")
		require.NoError(t, audit.WriteLocalAtomic(p, filepath.Join(audit.ArchiveRoot(p), sub, name), []byte(row(ts))))
		copyPath := filepath.Join(p.CheckoutRecordRoot(), sub, name)
		writeFile(t, copyPath, row(ts))
		gitIn(t, root, "add", "--", relTo(t, root, copyPath))
		require.NoError(t, os.Remove(copyPath))
	}

	withheldCommit(t, root, "a.go")

	requireNoAddressInGit(t, root)
}

// publishedOnce fails unless needle appears exactly once in HEAD.
func publishedOnce(t *testing.T, root, needle string) {
	t.Helper()
	out := gitIn(t, root, "grep", "-h", "-o", needle, "HEAD")
	assert.Equal(t, 1, strings.Count(out, needle), "%s must be published exactly once", needle)
}

// TestFullPublicationOfChunksWithTheSameEndpointsInTwoDirectories: chunks of
// one session in two dated archive directories can share their first and last
// timestamps and differ inside, or in how a row is encoded. They must not name
// the same immutable file with different bytes: the commit succeeds and every
// clean row is published exactly once.
func TestFullPublicationOfChunksWithTheSameEndpointsInTwoDirectories(t *testing.T) {
	row := func(ts int64, file string, reorder bool) string {
		if reorder {
			return `{"record":"full","tool_input":{"file_path":"` + file + `"},"tool":"Edit","session":"fixture","ts":"` + audit.FormatLineTS(ts) + `"}`
		}
		return `{"ts":"` + audit.FormatLineTS(ts) + `","session":"fixture","tool":"Edit","tool_input":{"file_path":"` + file + `"},"record":"full"}`
	}
	cases := []struct {
		name    string
		first   []string
		second  []string
		needles []string
	}{
		{"different interior rows",
			[]string{row(1000, "a.go", false), row(2000, "b.go", false), row(3000, "c.go", false)},
			[]string{row(1000, "a.go", false), row(2500, "d.go", false), row(3000, "c.go", false)},
			[]string{`"file_path":"a.go"`, `"file_path":"b.go"`, `"file_path":"c.go"`, `"file_path":"d.go"`}},
		{"same rows encoded differently",
			[]string{row(1000, "a.go", false), row(3000, "c.go", false)},
			[]string{row(1000, "a.go", true), row(3000, "c.go", true)},
			[]string{`"file_path":"a.go"`, `"file_path":"c.go"`}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p, root := stateRepo(t)
			sessions := filepath.Join(audit.ArchiveRoot(p), "sessions")
			chunk := func(rows []string) []byte { return []byte(strings.Join(rows, "\n") + "\n") }
			require.NoError(t, audit.WriteLocalAtomic(p, filepath.Join(sessions, "2026-11-04-fixture", audit.SessionChunkFile(1000, 3000)), chunk(tc.first)))
			require.NoError(t, audit.WriteLocalAtomic(p, filepath.Join(sessions, "2026-11-05-fixture", audit.SessionChunkFile(1000, 3000)), chunk(tc.second)))

			withheldCommit(t, root, "a.go")

			for _, n := range tc.needles {
				publishedOnce(t, root, n)
			}
		})
	}
}

// replacedChunkFixture archives a session chunk with a row the guard would
// change in the middle and puts the same chunk in the work tree, as an earlier
// release left it. It returns the work-tree path relative to the checkout.
func replacedChunkFixture(t *testing.T) (root, rel string) {
	t.Helper()
	p, root := stateRepo(t)
	s := audit.Stream{Namespace: audit.SessionNS, Session: "fixture"}
	dir, err := audit.ArchiveDir(p, s, "2026-11-04")
	require.NoError(t, err)
	row := func(ts int64, tool, in string) string {
		return `{"ts":"` + audit.FormatLineTS(ts) + `","session":"fixture","tool":"` + tool + `","tool_input":{"` + in + `"},"record":"full"}`
	}
	chunk := row(1000, "Edit", `file_path":"a.go`) + "\n" + row(2000, "Grep", `pattern":"mail `+withheldAddr) + "\n" + row(3000, "Edit", `file_path":"b.go`) + "\n"
	require.NoError(t, audit.WriteLocalAtomic(p, filepath.Join(dir, audit.SessionChunkFile(1000, 3000)), []byte(chunk)))
	r, err := filepath.Rel(audit.ArchiveRoot(p), dir)
	require.NoError(t, err)
	path := filepath.Join(p.CheckoutRecordRoot(), r, audit.SessionChunkFile(1000, 3000))
	rel, err = filepath.Rel(root, path)
	require.NoError(t, err)
	rel = filepath.ToSlash(rel)
	// The user's version holds the clean rows with their keys in another
	// order: the same rows, so no divergence, but not the seal's bytes.
	reordered := func(ts int64, file string) string {
		return `{"record":"full","tool_input":{"file_path":"` + file + `"},"tool":"Edit","session":"fixture","ts":"` + audit.FormatLineTS(ts) + `"}`
	}
	user := reordered(1000, "a.go") + "\n" + reordered(3000, "b.go") + "\n"
	writeFile(t, path, user)
	gitIn(t, root, "add", "--", rel)
	writeFile(t, path, chunk)
	return root, rel
}

// TestFullPublicationKeepsAVersionTheUserStaged: a copy in the work tree holds
// a row the guard would change, and a different clean version of it is staged
// at the same path. The seal does not stage over that version: the commit
// holds what the user staged.
func TestFullPublicationKeepsAVersionTheUserStaged(t *testing.T) {
	root, rel := replacedChunkFixture(t)

	out := withheldCommit(t, root, "a.go")

	assert.Contains(t, out, "staged version kept")
	assert.Contains(t, gitIn(t, root, "show", "HEAD:"+rel), `{"record":"full","tool_input"`)
	requireNoAddressInGit(t, root)
}

// TestFullPublicationRerunLeavesTheIndexAlone: a second seal after the first
// changes nothing it published or kept.
func TestFullPublicationRerunLeavesTheIndexAlone(t *testing.T) {
	root, rel := replacedChunkFixture(t)
	dir := filepath.ToSlash(filepath.Dir(rel))
	withheldCommit(t, root, "a.go")
	before := gitIn(t, root, "ls-files", "-s", "--", dir)

	withheldCommit(t, root, "b.go")

	assert.Equal(t, before, gitIn(t, root, "ls-files", "-s", "--", dir))
	assert.Contains(t, gitIn(t, root, "show", "HEAD:"+rel), `{"record":"full","tool_input"`)
}

// TestFullPublicationKeptVersionLeavesNoDirtyBytesInTheWorkTree: when the
// user's staged version is kept, the work-tree copy that holds the address is
// brought to that version, so staging the work tree later cannot bring the
// address back.
func TestFullPublicationKeptVersionLeavesNoDirtyBytesInTheWorkTree(t *testing.T) {
	root, rel := replacedChunkFixture(t)

	withheldCommit(t, root, "a.go")

	body, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	require.NoError(t, err)
	assert.NotContains(t, string(body), withheldAddr)
	assert.Equal(t, gitIn(t, root, "show", "HEAD:"+rel), string(body), "the work tree matches what was staged")

	// The local archive is ignored in a real repository; this fixture has no
	// .gitignore, so it is left out by pathspec.
	gitIn(t, root, "add", "-A", "--", ".", ":!.punt-labs/local")
	gitIn(t, root, "commit", "-q", "--no-verify", "--allow-empty", "-m", "stage the work tree")
	requireNoAddressInGit(t, root)
}
