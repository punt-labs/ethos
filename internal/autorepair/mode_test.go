package autorepair

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/enable"
)

const legacyBlock = "# ethos runtime (never track) — DES-058 live zone + mission locks\n.punt-labs/**/*.ethos-tmp*\n"

func legacyRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	gitIn(t, repo, "init", "-q", "-b", "main")
	require.NoError(t, os.WriteFile(filepath.Join(repo, ".gitignore"), []byte(legacyBlock), 0o644))
	require.NoError(t, os.MkdirAll(filepath.Join(repo, ".punt-labs"), 0o755))
	return repo
}

// An explicit personal disable stays off: a checkout that holds the legacy
// .gitignore block and no project marker must not fall back to the full
// conversion the next command runs, which would rewrite tracked files.
func TestPersonalDisableStaysOffWithALegacyBlock(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	repo := legacyRepo(t)

	mode, err := RepairModeFor(repo)
	require.NoError(t, err)
	require.Equal(t, RepairFull, mode, "the legacy block alone is repaired")

	_, err = enable.EnableLocal(repo, false)
	require.NoError(t, err)
	mode, err = RepairModeFor(repo)
	require.NoError(t, err)
	assert.Equal(t, RepairPersonal, mode)

	_, err = enable.DisableLocal(repo)
	require.NoError(t, err)
	mode, err = RepairModeFor(repo)
	require.NoError(t, err)
	assert.Equal(t, RepairOff, mode, "after an explicit disable the legacy block revives the full repair")
}

// A later personal enable clears the explicit disable.
func TestPersonalEnableClearsAnEarlierDisable(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	repo := legacyRepo(t)
	_, err := enable.EnableLocal(repo, false)
	require.NoError(t, err)
	_, err = enable.DisableLocal(repo)
	require.NoError(t, err)
	_, err = enable.EnableLocal(repo, false)
	require.NoError(t, err)
	mode, err := RepairModeFor(repo)
	require.NoError(t, err)
	assert.Equal(t, RepairPersonal, mode)
}
