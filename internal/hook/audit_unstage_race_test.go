package hook

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/audit"
	"github.com/punt-labs/ethos/v4/internal/layout"
)

// TestUnstageDirtyPublications_ExcludesAConcurrentStaging: another process
// tries to stage a newer blob at the path after the seal classified the staged
// one and before it restores or removes it. The seal holds the index lock for
// the whole transaction, so that staging is refused by git and the seal's
// change applies to the entry it classified.
func TestUnstageDirtyPublications_ExcludesAConcurrentStaging(t *testing.T) {
	const addr = "alice@example.com"
	row := func(ts, text string) string {
		return `{"ts":"` + ts + `","session":"s","tool":"Grep","tool_input":{"pattern":"` + text + `"},"record":"full"}` + "\n"
	}
	for _, committed := range []bool{true, false} {
		name := "path absent from HEAD"
		if committed {
			name = "path in HEAD"
		}
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			policyGit(t, root, "init", "-q")
			p := hookPolicy(t, root, root, layout.RecordFull)
			s := audit.Stream{Namespace: audit.SessionNS, Session: "s"}
			archiveDir, err := audit.ArchiveDir(p, s, "2026-11-04")
			require.NoError(t, err)
			require.NoError(t, os.MkdirAll(archiveDir, 0o700))
			require.NoError(t, os.WriteFile(filepath.Join(archiveDir, audit.SessionChunkFile(1000, 1000)), []byte(row(audit.FormatLineTS(1000), "clean")), 0o600))
			rel := filepath.ToSlash(filepath.Join(".punt-labs", "ethos", "sessions", "2026-11-04-s", audit.SessionChunkFile(1000, 1000)))
			file := filepath.Join(root, filepath.FromSlash(rel))
			require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o700))
			commit := func() {
				policyGit(t, root, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "x", "--allow-empty")
			}
			if committed {
				require.NoError(t, os.WriteFile(file, []byte(row(audit.FormatLineTS(1000), "clean")), 0o600))
				policyGit(t, root, "add", "--", rel)
			}
			commit()
			require.NoError(t, os.WriteFile(file, []byte(row(audit.FormatLineTS(1000), "mail "+addr)), 0o600))
			policyGit(t, root, "add", "--", rel)

			otherFile := filepath.Join(root, "newer.txt")
			require.NoError(t, os.WriteFile(otherFile, []byte("newer and clean\n"), 0o600))
			newer := strings.TrimSpace(policyGit(t, root, "hash-object", "-w", otherFile))
			var out []byte
			var seamErr error
			afterClassify = func() {
				cmd := exec.Command("git", "update-index", "--add", "--cacheinfo", "100644,"+newer+","+rel)
				cmd.Dir = root
				out, seamErr = cmd.CombinedOutput()
			}
			t.Cleanup(func() { afterClassify = func() {} })

			tx := audit.BeginIndexTx(p)
			defer tx.Close()
			var removals []fileRemoval
			unstaged, _, err := unstageDirtyPublications(context.Background(), p, []streamArchive{{stream: s, dir: archiveDir}}, tx, &removals, new([]string))
			require.NoError(t, err)
			require.NoError(t, tx.Commit())

			require.Error(t, seamErr, "the concurrent staging must be refused: %s", out)
			assert.Contains(t, string(out), "index.lock")
			assert.Equal(t, []string{rel}, unstaged)
			listed := policyGit(t, root, "ls-files", "-s", "--", rel)
			if committed {
				assert.Equal(t, strings.TrimSpace(policyGit(t, root, "rev-parse", "HEAD:"+rel)), strings.Fields(listed)[1], "the entry went back to HEAD's blob")
			} else {
				assert.Empty(t, strings.TrimSpace(listed), "the entry is out of the index")
			}
		})
	}
}

// TestSealKeepsADroppedFileWhenTheIndexInstallFails: the work-tree file of a
// copy dropped from the index is removed only after the index change is
// installed. When the install fails the index is as it was, so the dirty file
// must still be there, with the error reported.
func TestSealKeepsADroppedFileWhenTheIndexInstallFails(t *testing.T) {
	root := t.TempDir()
	policyGit(t, root, "init", "-q")
	p := hookPolicy(t, root, root, layout.RecordFull)
	s := audit.Stream{Namespace: audit.SessionNS, Session: "s"}
	now := time.Date(2026, 11, 4, 0, 0, 0, 0, time.UTC)
	require.NoError(t, audit.ReplaceLocalFile(p, s.LivePath(p), []byte(`{"ts":"`+audit.FormatLineTS(100)+`","session":"s","tool":"Read","record":"full"}`+"\n")))
	dirty := filepath.Join(p.CheckoutRecordRoot(), "sessions", "2026-11-04-s", audit.SessionChunkFile(50, 50))
	require.NoError(t, os.MkdirAll(filepath.Dir(dirty), 0o700))
	row := []byte(`{"ts":"` + audit.FormatLineTS(50) + `","session":"s","tool":"Grep","tool_input":{"pattern":"mail alice@example.com"},"record":"full"}` + "\n")
	require.NoError(t, os.WriteFile(dirty, row, 0o600))
	archiveDir, err := audit.ArchiveDir(p, s, "2026-11-04")
	require.NoError(t, err)
	require.NoError(t, audit.WriteLocalAtomic(p, filepath.Join(archiveDir, audit.SessionChunkFile(50, 50)), row))
	policyGit(t, root, "add", "-f", "--", dirty)
	before := policyGit(t, root, "ls-files", "-s")

	failure := errors.New("install failed")
	commitIndex = func(*audit.IndexTx) error { return failure }
	t.Cleanup(func() { commitIndex = func(tx *audit.IndexTx) error { return tx.Commit() } })
	_, err = SealRepoWithPolicy(p, now, SealOptions{StartDate: func(string) string { return "2026-11-04" }})

	require.ErrorIs(t, err, failure)
	assert.FileExists(t, dirty, "the dirty file is still there")
	assert.Equal(t, before, policyGit(t, root, "ls-files", "-s"), "the real index is unchanged")
}

// TestSealLeavesTheIndexUnchangedWhenVerificationFails: a publication whose
// staged bytes fail verification must leave the index as it was and leave no
// candidate file in the git directory. Under `git commit -a` the hook's
// GIT_INDEX_FILE is the index.lock git holds; the seal changes a private
// candidate and renames it over that file only when everything has passed.
func TestSealLeavesTheIndexUnchangedWhenVerificationFails(t *testing.T) {
	for _, mode := range []string{"ordinary index", "index held by git"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			policyGit(t, root, "init", "-q")
			require.NoError(t, os.WriteFile(filepath.Join(root, "source.txt"), []byte("x\n"), 0o600))
			policyGit(t, root, "add", "source.txt")
			if mode == "index held by git" {
				held := filepath.Join(root, ".git", "index.lock")
				index, err := os.ReadFile(filepath.Join(root, ".git", "index"))
				require.NoError(t, err)
				require.NoError(t, os.WriteFile(held, index, 0o600))
				t.Setenv("GIT_INDEX_FILE", held)
			}

			p := hookPolicy(t, root, root, layout.RecordFull)
			s := audit.Stream{Namespace: audit.SessionNS, Session: "s"}
			now := time.Date(2026, 11, 4, 0, 0, 0, 0, time.UTC)
			row := func(tool string) string {
				return `{"ts":"` + audit.FormatLineTS(100) + `","session":"s","tool":"` + tool + `","record":"full"}` + "\n"
			}
			require.NoError(t, audit.ReplaceLocalFile(p, s.LivePath(p), []byte(row("Read"))))
			before := policyGit(t, root, "ls-files", "-s")
			gitDir := filepath.Join(root, ".git")
			entries := func() []string {
				es, err := os.ReadDir(gitDir)
				require.NoError(t, err)
				var names []string
				for _, e := range es {
					names = append(names, e.Name())
				}
				return names
			}
			dirBefore := entries()
			opts := SealOptions{StartDate: func(string) string { return "2026-11-04" }, GitHook: mode == "index held by git"}
			opts.beforeStage = func() {
				path := filepath.Join(p.CheckoutRecordRoot(), "sessions", "2026-11-04-s", audit.SessionChunkFile(100, 100))
				require.NoError(t, os.WriteFile(path, []byte(row("Other")), 0o600))
			}

			_, err := SealRepoWithPolicy(p, now, opts)

			require.ErrorContains(t, err, "differs from verified bytes")
			assert.Equal(t, before, policyGit(t, root, "ls-files", "-s"), "the index is unchanged")
			assert.Equal(t, dirBefore, entries(), "no candidate or lock file is left in the git directory")
		})
	}
}
