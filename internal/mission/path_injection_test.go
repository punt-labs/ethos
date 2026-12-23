package mission

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// badIDs are values an attacker controls (CLI argument, MCP argument, hook
// input, URL) that would leave the mission store if joined into a path.
var badIDs = []string{
	"..",
	".",
	"../x",
	"x/..",
	"/etc/passwd",
	"m-2026-01-01-001/..",
	"m-2026-01-01-001\x00",
	"m-2026-01-01-001/../../x",
	"a b",
}

// plantOutsideMissions writes sentinel files one level above the per-mission
// directories, where "..", used as a mission ID, would resolve.
func plantOutsideMissions(t *testing.T, repo string) {
	t.Helper()
	state := RepoStatePath(repo)
	require.NoError(t, os.MkdirAll(state, 0o700))
	for _, name := range []string{"contract.yaml", "results.yaml", "reflections.yaml", "log.jsonl"} {
		require.NoError(t, os.WriteFile(filepath.Join(state, name), []byte("sentinel: true\n"), 0o600))
	}
}

func TestMissionIDTraversalRefused(t *testing.T) {
	repo, global := t.TempDir(), t.TempDir()
	plantOutsideMissions(t, repo)
	stores := map[string]*Store{
		"repository": NewStoreWithRoots(repo, global),
		"global":     NewStore(global),
	}
	for name, s := range stores {
		for _, id := range badIDs {
			t.Run(name+"/"+id, func(t *testing.T) {
				_, err := s.Load(id)
				require.ErrorContains(t, err, "invalid mission id", "Load")
				_, err = s.LoadResults(id)
				require.ErrorContains(t, err, "invalid mission id", "LoadResults")
				_, err = s.LoadReflections(id)
				require.ErrorContains(t, err, "invalid mission id", "LoadReflections")
				_, err = s.ReadReflections(id)
				require.ErrorContains(t, err, "invalid mission id", "ReadReflections")
			})
		}
	}
}

func TestDelegationIDTraversalRefused(t *testing.T) {
	repo, global := t.TempDir(), t.TempDir()
	const mid = "m-2026-01-01-001"
	// ".." as a delegation ID resolves to the mission directory itself.
	dir := RepoStatePath(repo, "missions", mid)
	require.NoError(t, os.MkdirAll(dir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "prompt.md"), []byte("secret\n"), 0o600))
	s := NewStoreWithRoots(repo, global)
	for _, did := range badIDs {
		t.Run(did, func(t *testing.T) {
			got, err := s.LoadDelegationPrompt(mid, did)
			require.ErrorContains(t, err, "invalid delegation id")
			require.Nil(t, got)
		})
	}
	for _, mid := range badIDs {
		t.Run("mission/"+mid, func(t *testing.T) {
			_, err := s.LoadDelegationPrompt(mid, "d-2026-01-01-001")
			require.ErrorContains(t, err, "invalid mission id")
		})
	}
}

func TestValidIDsAccepted(t *testing.T) {
	require.NoError(t, checkMissionID("m-2026-01-01-001"))
	require.NoError(t, checkDelegationID("d-2026-01-01-001"))
	require.True(t, IsDelegationID("d-2026-01-01-001"))
	require.False(t, IsDelegationID(".."))
}
