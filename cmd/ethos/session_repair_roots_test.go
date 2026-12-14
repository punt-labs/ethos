package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/resolve"
)

// Session start repairs the repository only where a shared marker says so. A
// personal checkout writes nothing outside machine-local storage, so its
// session-start pass gets no repository.
func TestSessionRepairRootsFollowTheRepairMode(t *testing.T) {
	repo := func(t *testing.T, marker string) resolve.Located {
		d, err := filepath.EvalSymlinks(t.TempDir())
		require.NoError(t, err)
		out, err := exec.Command("git", "init", "-q", d).CombinedOutput()
		require.NoError(t, err, string(out))
		p := filepath.Join(d, filepath.FromSlash(marker))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, nil, 0o644))
		return resolve.Located{Store: d, Checkout: d}
	}
	t.Run("shared keeps the repository", func(t *testing.T) {
		loc := repo(t, resolve.ProjectEnabledFile)
		assert.Equal(t, loc, sessionRepairRoots(t.Context(), loc))
	})
	t.Run("personal gets none", func(t *testing.T) {
		loc := repo(t, resolve.LocalEnabledFile)
		assert.Equal(t, resolve.Located{}, sessionRepairRoots(t.Context(), loc))
	})
	t.Run("off gets none", func(t *testing.T) {
		loc := repo(t, resolve.ProjectOptOutFile)
		assert.Equal(t, resolve.Located{}, sessionRepairRoots(t.Context(), loc))
	})
}
