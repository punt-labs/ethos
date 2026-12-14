package hook

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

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
			unstaged, _, err := unstageDirtyPublications(context.Background(), p, []streamArchive{{stream: s, dir: archiveDir}}, tx)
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
