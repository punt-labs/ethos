package hook

import (
	"io"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestUsesTemporaryIndexNamesOnlyGitsOwnLocks: git's temporary index is its own
// index.lock (-a, --include) or next-index-*.lock (a path list) in the git
// directory. An index the user chose with GIT_INDEX_FILE is theirs, not git's.
func TestUsesTemporaryIndexNamesOnlyGitsOwnLocks(t *testing.T) {
	checkout := t.TempDir()
	run := func(stdin io.Reader, args ...string) ([]byte, error) {
		cmd := exec.Command("git", append([]string{"-C", checkout}, args...)...)
		cmd.Stdin = stdin
		return cmd.Output()
	}
	_, err := run(nil, "init", "-q")
	require.NoError(t, err)
	gitDir := filepath.Join(checkout, ".git")

	tests := []struct {
		name  string
		index string
		want  bool
	}{
		{"default index", filepath.Join(gitDir, "index"), false},
		{"index.lock", filepath.Join(gitDir, "index.lock"), true},
		{"next-index lock", filepath.Join(gitDir, "next-index-123.lock"), true},
		{"relative index.lock", ".git/index.lock", true},
		{"user index in the git dir", filepath.Join(gitDir, "my-index"), false},
		{"user index named like a lock elsewhere", filepath.Join(t.TempDir(), "index.lock"), false},
		{"user next-index outside the git dir", filepath.Join(checkout, "next-index-1.lock"), false},
		{"user index outside the repository", filepath.Join(t.TempDir(), "alt-index"), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("GIT_INDEX_FILE", tt.index)
			got, err := usesTemporaryIndex(run, checkout)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}
