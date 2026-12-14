package hook

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/audit"
	"github.com/punt-labs/ethos/v4/internal/layout"
)

// stagedBlob returns the index's blob id for rel.
func stagedBlob(t *testing.T, root, rel string) string {
	t.Helper()
	f := strings.Fields(policyGit(t, root, "ls-files", "-s", "--", rel))
	require.GreaterOrEqual(t, len(f), 2, "%s is not in the index", rel)
	return f[1]
}

// TestUnstageDirtyPublications_KeepsANewerStaging: something stages a newer
// blob after the seal classified the staged one and before it restores or
// removes it. The newer staging is not the one that was classified, so it is
// left as it is and reported.
func TestUnstageDirtyPublications_KeepsANewerStaging(t *testing.T) {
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
				policyGit(t, root, "add", "--", rel)
				policyGit(t, root, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "x", "--allow-empty")
			}
			if committed {
				require.NoError(t, os.WriteFile(file, []byte(row(audit.FormatLineTS(1000), "clean")), 0o600))
				commit()
			} else {
				// An unborn HEAD is fine; a commit of something else makes HEAD exist.
				policyGit(t, root, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "x", "--allow-empty")
			}
			require.NoError(t, os.WriteFile(file, []byte(row(audit.FormatLineTS(1000), "mail "+addr)), 0o600))
			policyGit(t, root, "add", "--", rel)

			newer := row(audit.FormatLineTS(1000), "newer and clean")
			afterClassify = func() {
				require.NoError(t, os.WriteFile(file, []byte(newer), 0o600))
				policyGit(t, root, "add", "--", rel)
			}
			t.Cleanup(func() { afterClassify = func() {} })

			unstaged, _, skipped, err := unstageDirtyPublications(context.Background(), p, []streamArchive{{stream: s, dir: archiveDir}})
			require.NoError(t, err)

			assert.Equal(t, []string{rel}, skipped, "the entry changed while sealing")
			assert.Empty(t, unstaged)
			want := strings.TrimSpace(policyGit(t, root, "hash-object", file))
			assert.Equal(t, want, stagedBlob(t, root, rel), "the newer staged blob survives")
		})
	}
}
