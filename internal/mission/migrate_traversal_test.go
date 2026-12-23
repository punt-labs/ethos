package mission

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// A supplied ID that ends in a valid ID must not migrate that mission: the
// caller named a different path, and a dry run must agree with the real run.
func TestMigrateRefusesTraversalLacedIDs(t *testing.T) {
	const real = "m-2026-01-01-001"
	for _, id := range []string{
		"../../" + real,
		"x/" + real,
		"/" + real,
		"..",
		".",
		"_invalid",
		real + "/..",
		real + "\x00",
	} {
		for _, dryRun := range []bool{true, false} {
			t.Run(id, func(t *testing.T) {
				global, repo := t.TempDir(), t.TempDir()
				legacy := legacyMissionFiles(t, global, real, map[string][]byte{
					".yaml": []byte("mission_id: " + real + "\nstatus: open\n"),
				})
				repoAuditWithMission(t, repo, "sess-1", real)
				repoDir := RepoStatePath(repo, "missions")
				repoMissions := map[string]struct{}{real: {}, "_invalid": {}}

				decision, err := migrateOneMissionQ(filepath.Dir(legacy), repoDir, repo, id, repoMissions, dryRun, true, nil)
				require.ErrorContains(t, err, "invalid mission id")
				require.Empty(t, decision)
				require.FileExists(t, legacy, "the real mission must not be migrated")
				require.NoDirExists(t, filepath.Join(repoDir, real))

				var out bytes.Buffer
				err = MigrateMission(global, repo, repo, id, dryRun, &out)
				require.ErrorContains(t, err, "invalid mission id")
				require.NoDirExists(t, filepath.Join(repoDir, real))
				_, statErr := os.Stat(legacy)
				require.NoError(t, statErr)
			})
		}
	}
}
