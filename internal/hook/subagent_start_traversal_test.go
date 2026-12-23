package hook

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// MISSION_ID and DELEGATION_ID come from the spawning process's environment.
// A value of ".." must not let the hash-refusal close rewrite a record above
// the delegation directory.
func TestCloseSkeletonOnHashRefusalIgnoresTraversalIDs(t *testing.T) {
	cases := []struct{ mission, delegation string }{
		{"..", ".."},
		{"m-2026-01-01-001", ".."},
		{"m-2026-01-01-001", "."},
		{"m-2026-01-01-001", "../x"},
	}
	for _, tc := range cases {
		t.Run(tc.mission+"|"+tc.delegation, func(t *testing.T) {
			repo := t.TempDir()
			t.Setenv("HOME", t.TempDir())
			state := filepath.Join(repo, ".punt-labs", "ethos")
			dirs := []string{state, filepath.Join(state, "missions", "m-2026-01-01-001")}
			var records []string
			for _, d := range dirs {
				require.NoError(t, os.MkdirAll(d, 0o700))
				p := filepath.Join(d, "record.yaml")
				require.NoError(t, os.WriteFile(p, []byte("verdict: open\nopened_at: \"2026-01-01T00:00:00Z\"\n"), 0o600))
				records = append(records, p)
			}
			t.Setenv("MISSION_ID", tc.mission)
			t.Setenv("DELEGATION_ID", tc.delegation)

			closeSkeletonOnHashRefusal(repo)

			for _, p := range records {
				b, err := os.ReadFile(p)
				require.NoError(t, err)
				require.Equal(t, "verdict: open\nopened_at: \"2026-01-01T00:00:00Z\"\n", string(b), p)
			}
		})
	}
}
