package auditimport

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/layout"
)

func sessionsWithToken(t *testing.T) (dir, file string) {
	t.Helper()
	dir = filepath.Join(t.TempDir(), "sessions")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	file = filepath.Join(dir, "s1.audit.jsonl")
	require.NoError(t, os.WriteFile(file, []byte(tokenLine), 0o600))
	return dir, file
}

func injectSync(t *testing.T, file func(*os.File) error, dir func(string) error) {
	t.Helper()
	oldF, oldD := syncFile, syncDir
	t.Cleanup(func() { syncFile, syncDir = oldF, oldD })
	if file != nil {
		syncFile = file
	}
	if dir != nil {
		syncDir = dir
	}
}

// A payload that cannot be synced is not installed: the original stays, no
// staging file is left, and the failure is reported for a retry.
func TestRedactGlobalAuditDoesNotInstallAFileItCouldNotSync(t *testing.T) {
	dir, file := sessionsWithToken(t)
	injectSync(t, func(*os.File) error { return errors.New("injected fsync failure") }, nil)

	done, failed, err := RedactGlobalAudit(context.Background(), dir)
	require.NoError(t, err)
	assert.Empty(t, done)
	require.Len(t, failed, 1)
	assert.Contains(t, failed[0].Reason, "injected fsync failure")
	got, rerr := os.ReadFile(file)
	require.NoError(t, rerr)
	assert.Equal(t, tokenLine, string(got), "the original is kept")
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		assert.False(t, strings.Contains(e.Name(), StagedSuffix) || strings.HasPrefix(e.Name(), "."), "staging file left: %s", e.Name())
	}
}

// A redaction whose directory entry cannot be synced is in place but reported
// as unconfirmed, and the next run confirms it.
func TestRedactGlobalAuditReportsAndLaterConfirmsAnUnsyncedDirectory(t *testing.T) {
	dir, file := sessionsWithToken(t)
	injectSync(t, nil, func(string) error { return errors.New("injected directory sync failure") })

	_, failed, err := RedactGlobalAudit(context.Background(), dir)
	require.NoError(t, err)
	require.Len(t, failed, 1)
	var durable *layout.InstallDurabilityError
	require.ErrorAs(t, failed[0].Err, &durable)
	got, rerr := os.ReadFile(file)
	require.NoError(t, rerr)
	assert.NotContains(t, string(got), "ghp_FAKE", "the redaction is in place")

	// The retry finds nothing to rewrite and confirms the entry.
	synced := 0
	injectSync(t, nil, func(string) error { synced++; return nil })
	done, failed, err := RedactGlobalAudit(context.Background(), dir)
	require.NoError(t, err)
	assert.Empty(t, done)
	assert.Empty(t, failed)
	assert.Positive(t, synced, "the retry did not confirm the directory")
}
