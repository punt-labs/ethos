package hook

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestAuditPathsRefuseBadSessionIDs(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, sid := range []string{"..", ".", "../x", "x/..", "/abs", "a\x00b", "_invalid", ""} {
		t.Run(sid, func(t *testing.T) {
			repo, sessions := t.TempDir(), filepath.Join(t.TempDir(), "sessions")
			for _, repoRoot := range []string{repo, ""} {
				p, err := resolveAuditWritePath(repoRoot, sessions, sid, now)
				require.Error(t, err, "repoRoot=%q", repoRoot)
				require.Empty(t, p)
			}
			require.NoDirExists(t, sessions)
			require.NoDirExists(t, filepath.Join(repo, ".punt-labs"))

			_, err := findSessionDir(repo, sid)
			require.Error(t, err)
			_, err = resolveRepoSessionDir(repo, sid, now)
			require.Error(t, err)
		})
	}
}

func TestAuditPathsAcceptRealSessionIDs(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, sid := range []string{"sess1", "s-ui", "3f1c2a4e-9b7d-4c1e-8a55-0e2f6b7d9c10", "0123456789abcdef0123456789abcdef", "a.b_c-d"} {
		repo, sessions := t.TempDir(), filepath.Join(t.TempDir(), "sessions")
		p, err := resolveAuditWritePath(repo, sessions, sid, now)
		require.NoError(t, err, sid)
		require.Equal(t, filepath.Join(repo, ".punt-labs", "ethos", "sessions", "2026-01-02-"+sid, "audit.jsonl"), p)
		p, err = resolveAuditWritePath("", sessions, sid, now)
		require.NoError(t, err, sid)
		require.Equal(t, filepath.Join(sessions, sid+".audit.jsonl"), p)
		_, statErr := os.Stat(sessions)
		require.NoError(t, statErr)
	}
}
