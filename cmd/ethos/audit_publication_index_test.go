//go:build linux || darwin

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/audit"
	hooks "github.com/punt-labs/ethos/v4/plugin/hooks"
)

// What the next commit publishes is decided from the index and HEAD by blob,
// never from the work tree or from git's rename guesses.

func relTo(t *testing.T, root, path string) string {
	t.Helper()
	rel, err := filepath.Rel(root, path)
	require.NoError(t, err)
	return rel
}

// requireBlocked commits through the real hook and fails unless the seal blocks
// the commit, names each command, and leaves the index as it was (apart from the
// file the commit itself stages). It returns the output.
func requireBlocked(t *testing.T, root, name string, commands ...string) string {
	t.Helper()
	other := func(ls string) string {
		var keep []string
		for _, l := range strings.Split(ls, "\n") {
			if !strings.HasSuffix(l, "\t"+name) {
				keep = append(keep, l)
			}
		}
		return strings.Join(keep, "\n")
	}
	writeFile(t, filepath.Join(root, name), "package fixture\n")
	gitIn(t, root, "add", "--", name)
	before := other(gitIn(t, root, "ls-files", "-s"))
	headOf := func() string {
		cmd := exec.Command("git", "rev-parse", "--verify", "--quiet", "HEAD")
		cmd.Dir = root
		out, _ := cmd.Output() // no output before the first commit
		return string(out)
	}
	head := headOf()
	bin, hookDir := t.TempDir(), t.TempDir()
	require.NoError(t, os.Symlink(ethosBinary, filepath.Join(bin, "ethos")))
	require.NoError(t, os.WriteFile(filepath.Join(hookDir, "pre-commit"), hooks.PreCommit, 0o700))
	cmd := exec.Command("git", "-c", "core.hooksPath="+hookDir, "-c", "commit.gpgsign=false", "-c", "user.name=fixture", "commit", "-m", "fixture "+name)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"))
	out, err := cmd.CombinedOutput()
	require.Error(t, err, "the commit must be blocked: %s", out)
	for _, c := range commands {
		assert.Contains(t, string(out), c)
	}
	assert.Equal(t, before, other(gitIn(t, root, "ls-files", "-s")), "the index is as it was")
	assert.Equal(t, head, headOf(), "nothing was committed")
	return string(out)
}

// TestFullPublicationBlocksADirtyCopyBesideADeletedSimilarChunk: git pairs a
// staged dirty copy with a deleted committed chunk of similar content as a
// rename, so a listing of added paths never shows it. The seal reads the index by
// path and blob, so it still blocks the commit and names the copy.
func TestFullPublicationBlocksADirtyCopyBesideADeletedSimilarChunk(t *testing.T) {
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

	requireBlocked(t, root, "a.go", "git restore --staged -- ':(top,literal)"+filepath.ToSlash(relTo(t, root, next))+"'")
}

// TestFullPublicationBlocksAStagedEditOfACommittedChunk: a staged edit of a
// committed chunk that the guard would change is the user's, not history. The
// seal does not restore HEAD's blob; it blocks the commit and names the command.
func TestFullPublicationBlocksAStagedEditOfACommittedChunk(t *testing.T) {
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

	requireBlocked(t, root, "a.go", "git restore --staged -- ':(top,literal)"+filepath.ToSlash(rel)+"'")

	assert.Equal(t, clean, gitIn(t, root, "show", "HEAD:"+filepath.ToSlash(rel)), "HEAD keeps its clean blob")
	assert.Equal(t, dirty, gitIn(t, root, "show", ":"+filepath.ToSlash(rel)), "the staged bytes are the user's")
}

// TestFullPublicationBlocksACopyWhoseWorkTreeFileIsGone: an earlier release
// staged a copy holding an address and the file was then deleted from the work
// tree. The index still holds it and the commit would publish it, so the seal
// blocks the commit and names it.
func TestFullPublicationBlocksACopyWhoseWorkTreeFileIsGone(t *testing.T) {
	p, root := stateRepo(t)
	missions := filepath.Join(p.CheckoutRecordRoot(), "missions", stateMission)
	archive := filepath.Join(audit.ArchiveRoot(p), "missions", stateMission)
	dirty := missionRow(1000, "S1", "mail "+withheldAddr) + "\n"
	chunk := filepath.Join(missions, audit.MissionChunkFile("S1", 1000, 1000))
	require.NoError(t, audit.WriteLocalAtomic(p, filepath.Join(archive, audit.MissionChunkFile("S1", 1000, 1000)), []byte(dirty)))
	writeFile(t, chunk, dirty)
	gitIn(t, root, "add", "--", relTo(t, root, chunk))
	require.NoError(t, os.Remove(chunk))

	requireBlocked(t, root, "a.go", "git rm --cached -f -- ':(top,literal)"+filepath.ToSlash(relTo(t, root, chunk))+"'")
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

// TestFullPublicationBlocksCopiesInEveryArchiveDirectory: a session that spans
// dated archive directories has a published directory for each, and an older
// release may have staged a dirty copy in any of them, the one the seal did not
// select included. The work-tree files are gone, so only the index holds them.
// The seal names every one.
func TestFullPublicationBlocksCopiesInEveryArchiveDirectory(t *testing.T) {
	p, root := stateRepo(t)
	var commands []string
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
		commands = append(commands, "git rm --cached -f -- ':(top,literal)"+filepath.ToSlash(relTo(t, root, copyPath))+"'")
	}

	requireBlocked(t, root, "a.go", commands...)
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
// change in the middle and, unless stage is nil, puts the same chunk in the work
// tree and stages it with stage, as an earlier release left it. It returns the
// path of the copy, relative to the checkout.
func replacedChunkFixture(t *testing.T, stage func(t *testing.T, root, path, rel string)) (root, rel string) {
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
	if stage != nil {
		writeFile(t, path, chunk)
		stage(t, root, path, rel)
		require.NoError(t, os.Remove(path))
		writeFile(t, path, chunk)
	}
	return root, rel
}

// stageBody returns a stager that stages body at the path.
func stageBody(body string) func(t *testing.T, root, path, rel string) {
	return func(t *testing.T, root, path, rel string) {
		t.Helper()
		writeFile(t, path, body)
		gitIn(t, root, "add", "--", rel)
	}
}

// userRow is a clean row of the fixture session, keys in another order when
// reorder is set (the same row, other bytes), or with another file (a row that
// changes the archived one).
func userRow(ts int64, file string, reorder bool) string {
	if reorder {
		return `{"record":"full","tool_input":{"file_path":"` + file + `"},"tool":"Edit","session":"fixture","ts":"` + audit.FormatLineTS(ts) + `"}`
	}
	return `{"ts":"` + audit.FormatLineTS(ts) + `","session":"fixture","tool":"Edit","tool_input":{"file_path":"` + file + `"},"record":"full"}`
}

// TestFullPublicationNeverChangesWhatWasStagedByHand: the index holds, at the
// path the seal would publish under, something that is not the seal's copy and
// holds nothing the guard would change. The seal only adds, so it does not
// overwrite that entry: the name is taken, the clean rows go under names of
// their own, the commit succeeds, and HEAD gets exactly the entry the user
// staged.
func TestFullPublicationNeverChangesWhatWasStagedByHand(t *testing.T) {
	cases := []struct {
		name  string
		stage func(t *testing.T, root, path, rel string)
	}{
		{"a different clean version", stageBody(userRow(1000, "a.go", true) + "\n" + userRow(3000, "b.go", true) + "\n")},
		{"a symlink", func(t *testing.T, root, path, rel string) {
			t.Helper()
			require.NoError(t, os.Remove(path))
			require.NoError(t, os.Symlink("elsewhere", path))
			gitIn(t, root, "add", "--", rel)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root, rel := replacedChunkFixture(t, tc.stage)
			staged := strings.Fields(gitIn(t, root, "ls-files", "-s", "--", rel))

			withheldCommit(t, root, "a.go")

			committed := strings.Fields(gitIn(t, root, "ls-tree", "HEAD", "--", rel))
			require.Len(t, committed, 4, "the staged path is in HEAD")
			assert.Equal(t, staged[0], committed[0], "the mode the user staged")
			assert.Equal(t, staged[1], committed[2], "the blob the user staged")
			requireNoAddressInGit(t, root)
		})
	}
}

// TestFullPublicationRerunLeavesTheIndexAlone: the first seal publishes the
// clean rows of a chunk that holds one the guard would change; a second seal
// changes nothing.
func TestFullPublicationRerunLeavesTheIndexAlone(t *testing.T) {
	root, rel := replacedChunkFixture(t, nil)
	dir := filepath.ToSlash(filepath.Dir(rel))
	withheldCommit(t, root, "a.go")
	before := gitIn(t, root, "ls-files", "-s", "--", dir)

	withheldCommit(t, root, "b.go")

	assert.Equal(t, before, gitIn(t, root, "ls-files", "-s", "--", dir))
	requireNoAddressInGit(t, root)
}

// TestPreCommitHookDoesNotHoldTheIndexLock: git commit writes the index and
// releases index.lock before it runs pre-commit, so the hook is not already in
// a transaction on the index. The seal therefore takes the lock itself and
// makes its check and its stage one transaction (audit.IndexTx).
//
// For `git commit -a`, `git commit <paths>` and `git commit -i` git does hold
// it, and points GIT_INDEX_FILE at it (-a) or at a next-index file (paths).
// This records what each form shows the hook.
func TestPreCommitHookDoesNotHoldTheIndexLock(t *testing.T) {
	forms := []struct {
		name     string
		args     []string
		wantLock string
		wantFile string // suffix of GIT_INDEX_FILE, empty when unset
	}{
		{"plain", []string{"commit", "-q", "-m", "x"}, "free", ".git/index"},
		{"-a", []string{"commit", "-a", "-q", "-m", "x"}, "held", "index.lock"},
		{"paths", []string{"commit", "-q", "-m", "x", "--", "f.txt"}, "held", ".lock"},
		{"-i", []string{"commit", "-i", "-q", "-m", "x", "--", "f.txt"}, "held", ".lock"},
	}
	for _, f := range forms {
		t.Run(f.name, func(t *testing.T) {
			root := t.TempDir()
			gitIn(t, root, "init", "-q")
			writeFile(t, filepath.Join(root, "f.txt"), "x\n")
			gitIn(t, root, "add", "--", "f.txt")
			gitIn(t, root, "commit", "-q", "-m", "base")
			writeFile(t, filepath.Join(root, "f.txt"), "y\n")
			if f.name != "-a" && f.name != "paths" {
				gitIn(t, root, "add", "--", "f.txt")
			}
			hookDir, record := t.TempDir(), filepath.Join(t.TempDir(), "state")
			script := "#!/bin/sh\nif test -e \"$(git rev-parse --git-path index.lock)\"; then s=held; else s=free; fi\necho \"$s ${GIT_INDEX_FILE} $(git rev-parse --git-path index)\" > '" + record + "'\n"
			require.NoError(t, os.WriteFile(filepath.Join(hookDir, "pre-commit"), []byte(script), 0o700))

			cmd := exec.Command("git", append([]string{"-c", "core.hooksPath=" + hookDir, "-c", "commit.gpgsign=false", "-c", "user.name=fixture", "-c", "user.email=f@example.invalid"}, f.args...)...)
			cmd.Dir = root
			out, err := cmd.CombinedOutput()
			require.NoError(t, err, "%s", out)

			state, err := os.ReadFile(record)
			require.NoError(t, err)
			t.Logf("%s: lock and GIT_INDEX_FILE seen by the hook: %q", f.name, strings.TrimSpace(string(state)))
			fields := strings.Fields(string(state))
			require.NotEmpty(t, fields)
			assert.Equal(t, f.wantLock, fields[0])
			require.Len(t, fields, 3)
			assert.True(t, strings.HasSuffix(fields[1], f.wantFile), "GIT_INDEX_FILE=%s", fields[1])
			assert.Equal(t, fields[1], fields[2], "git rev-parse --git-path index follows GIT_INDEX_FILE")
		})
	}
}

// commitForm commits through the real hook with the given git commit arguments
// after the message, and returns the output.
func commitForm(t *testing.T, root string, args ...string) (string, bool) {
	t.Helper()
	return commitFormEnv(t, root, nil, args...)
}

// commitFormEnv is commitForm with extra environment entries for git, such as a
// GIT_INDEX_FILE the user chose.
func commitFormEnv(t *testing.T, root string, env []string, args ...string) (string, bool) {
	t.Helper()
	bin, hookDir := t.TempDir(), t.TempDir()
	require.NoError(t, os.Symlink(ethosBinary, filepath.Join(bin, "ethos")))
	require.NoError(t, os.WriteFile(filepath.Join(hookDir, "pre-commit"), hooks.PreCommit, 0o700))
	cmd := exec.Command("git", append([]string{"-c", "core.hooksPath=" + hookDir, "-c", "commit.gpgsign=false", "-c", "user.name=fixture", "commit"}, args...)...)
	cmd.Dir = root
	cmd.Env = append(append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH")), env...)
	out, err := cmd.CombinedOutput()
	return string(out), err != nil
}

// TestFullPublicationUnderEveryCommitForm: each way git commits shows the hook a
// different GIT_INDEX_FILE, and the seal must publish only where that file
// becomes the real index. Plain commit: the real index. -a and -i: index.lock,
// which git installs. A path list: a next-index file git discards, so nothing is
// published and the next ordinary commit does it (audit_path_commit_seal_test.go).
// An index the user chose: theirs, so the seal stages into it.
func TestFullPublicationUnderEveryCommitForm(t *testing.T) {
	forms := []struct {
		name      string
		args      []string
		stageA    bool // git add a.go first, so the commit has something to take
		ownIndex  bool // run with a GIT_INDEX_FILE the user chose
		published bool
	}{
		{"plain", []string{"-m", "edit a.go"}, true, false, true},
		{"-a", []string{"-a", "-m", "edit a.go"}, false, false, true},
		{"-i", []string{"-i", "-m", "edit a.go", "--", "a.go"}, false, false, true},
		{"paths", []string{"-m", "edit a.go", "--", "a.go"}, false, false, false},
		{"user index", []string{"-m", "edit a.go"}, true, true, true},
	}
	for _, f := range forms {
		t.Run(f.name, func(t *testing.T) {
			root, rel := replacedChunkFixture(t, nil)
			writeFile(t, filepath.Join(root, "a.go"), "package fixture\n")
			gitIn(t, root, "add", "--", "a.go")
			gitIn(t, root, "commit", "-q", "-m", "base", "--", "a.go") // not the staged audit copy
			writeFile(t, filepath.Join(root, "a.go"), "package fixture // edited\n")
			var env []string
			if f.ownIndex {
				own := filepath.Join(t.TempDir(), "my-index")
				gitIn(t, root, "read-tree", "--index-output="+own, "HEAD")
				env = []string{"GIT_INDEX_FILE=" + own}
				cmd := exec.Command("git", "add", "--", "a.go")
				cmd.Dir = root
				cmd.Env = append(os.Environ(), env...)
				staged, err := cmd.CombinedOutput()
				require.NoError(t, err, "%s", staged)
			} else if f.stageA {
				gitIn(t, root, "add", "--", "a.go")
			}

			out, failed := commitFormEnv(t, root, env, f.args...)

			assert.False(t, failed, "the commit must not be blocked: %s", out)
			assert.Equal(t, f.published, headHas(t, root, rel), "the audit chunk is in HEAD: %v", f.published)
			requireNoAddressInGit(t, root)
		})
	}
}

// overlappingChunks archives Qodo's three clean chunks of one session, whose
// time ranges overlap: [1000,1100], [1100,1500,3000] and [1500,2500,3000]. It
// returns the archive's chunk file names with their bodies.
func overlappingChunks(t *testing.T) (root string, dir string, chunks map[string]string) {
	t.Helper()
	p, root := stateRepo(t)
	s := audit.Stream{Namespace: audit.SessionNS, Session: "fixture"}
	archive, err := audit.ArchiveDir(p, s, "2026-11-04")
	require.NoError(t, err)
	r, err := filepath.Rel(audit.ArchiveRoot(p), archive)
	require.NoError(t, err)
	body := func(ts ...int64) string {
		var b strings.Builder
		for _, x := range ts {
			b.WriteString(userRow(x, "f"+audit.FormatLineTS(x)+".go", false) + "\n")
		}
		return b.String()
	}
	chunks = map[string]string{
		audit.SessionChunkFile(1000, 1100): body(1000, 1100),
		audit.SessionChunkFile(1100, 3000): body(1100, 1500, 3000),
		audit.SessionChunkFile(1500, 3000): body(1500, 2500, 3000),
	}
	for name, b := range chunks {
		require.NoError(t, audit.WriteLocalAtomic(p, filepath.Join(archive, name), []byte(b)))
	}
	return root, filepath.Join(p.CheckoutRecordRoot(), r), chunks
}

// TestFullPublicationOfOverlappingChunksPublishesEachRowOnce: the reduced row
// set of one chunk must not take the name of another, so a fresh seal succeeds
// and every row is in HEAD exactly once.
func TestFullPublicationOfOverlappingChunksPublishesEachRowOnce(t *testing.T) {
	root, _, _ := overlappingChunks(t)

	withheldCommit(t, root, "a.go")

	for _, ts := range []int64{1000, 1100, 1500, 2500, 3000} {
		publishedOnce(t, root, `"ts":"`+audit.FormatLineTS(ts)+`"`)
	}
}

// TestFullPublicationUpgradeFromCommittedChunks: the previous release committed
// each chunk whole, under its own name, so the rows of overlapping chunks are
// already in history more than once. The seal and the commit conflict with
// none of them and publish nothing new.
func TestFullPublicationUpgradeFromCommittedChunks(t *testing.T) {
	root, dir, chunks := overlappingChunks(t)
	var rels []string
	for name, b := range chunks {
		writeFile(t, filepath.Join(dir, name), b)
		rels = append(rels, relTo(t, root, filepath.Join(dir, name)))
	}
	commitPlain(t, root, rels...)
	before := gitIn(t, root, "ls-tree", "-r", "HEAD", "--", filepath.ToSlash(relTo(t, root, dir)))

	withheldCommit(t, root, "a.go")

	assert.Equal(t, before, gitIn(t, root, "ls-tree", "-r", "HEAD", "--", filepath.ToSlash(relTo(t, root, dir))))
	assert.Empty(t, strings.TrimSpace(gitIn(t, root, "status", "--porcelain", "--", filepath.ToSlash(relTo(t, root, dir)))))
}

// TestFullPublicationBlocksAVersionThatChangesAnArchivedRow: the index holds, at
// the path the seal would publish under, a version that has another payload at an
// archived timestamp. The seal still never changes what was staged by hand, but
// committing it would make archive and history disagree on that row, and every
// later seal fail, so the commit is blocked and the index is left as it was.
func TestFullPublicationBlocksAVersionThatChangesAnArchivedRow(t *testing.T) {
	root, rel := replacedChunkFixture(t, stageBody(userRow(1000, "other.go", false)+"\n"+userRow(3000, "b.go", false)+"\n"))

	out := requireBlocked(t, root, "a.go", ":(top,literal)"+rel+"'")

	assert.Contains(t, out, "disagree with the archive")
}
