package hook

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/audit"
	"github.com/punt-labs/ethos/v4/internal/layout"
)

// TestSealLeavesTheIndexUnchangedWhenVerificationFails: a publication whose
// staged bytes fail verification must leave the index as it was and leave no
// candidate or lock file in the git directory. Under `git commit -a` the hook's
// GIT_INDEX_FILE is the index.lock git holds; the seal locks "index.lock.lock",
// changes a private candidate, and renames it over that file only when
// everything has passed.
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
			opts := SealOptions{StartDate: func(string) string { return "2026-11-04" }}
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
