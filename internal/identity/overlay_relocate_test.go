package identity

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/layout"
)

func TestRelocateLegacyOverlaysBusyLockDefers(t *testing.T) {
	s, _ := repositoryIdentityStore(t, layout.RecordBlame)
	legacy := s.legacyExtLocalPath("test", "vox")
	require.NoError(t, os.MkdirAll(filepath.Dir(legacy), 0o700))
	require.NoError(t, os.WriteFile(legacy, []byte("voice: x\n"), 0o600))

	var moves []OverlayMove
	var busy bool
	require.NoError(t, s.withLock("test", func() error {
		var err error
		moves, _, busy, err = s.RelocateLegacyOverlays()
		return err
	}))
	assert.True(t, busy, "a held identity lock defers the handle")
	assert.Empty(t, moves)
	assert.FileExists(t, legacy, "a deferred overlay is untouched")

	moves, _, busy, err := s.RelocateLegacyOverlays()
	require.NoError(t, err)
	assert.False(t, busy)
	require.Len(t, moves, 1)
	assert.NoFileExists(t, legacy)
	assert.FileExists(t, s.extLocalPath("test", "vox"))
}

func TestRelocateLegacyOverlaysUnreadableLocalKeepsLegacy(t *testing.T) {
	s, _ := repositoryIdentityStore(t, layout.RecordBlame)
	legacy := s.legacyExtLocalPath("test", "vox")
	local := s.extLocalPath("test", "vox")
	require.NoError(t, os.MkdirAll(filepath.Dir(legacy), 0o700))
	require.NoError(t, os.WriteFile(legacy, []byte("voice: x\n"), 0o600))
	require.NoError(t, os.MkdirAll(filepath.Dir(local), 0o700))
	require.NoError(t, os.WriteFile(local, []byte("{{{ not yaml"), 0o600))

	moves, residuals, busy, err := s.RelocateLegacyOverlays()
	require.NoError(t, err)
	assert.False(t, busy)
	assert.Empty(t, moves)
	require.Len(t, residuals, 1)
	assert.Equal(t, "test/vox", residuals[0].ID)
	assert.Equal(t, "local overlay unreadable; legacy copy kept", residuals[0].Reason)
	assert.FileExists(t, legacy, "the only readable copy is never deleted")
	got, err := os.ReadFile(local)
	require.NoError(t, err)
	assert.Equal(t, "{{{ not yaml", string(got), "the unreadable new copy is left as it is")
}

func TestRelocateLegacyOverlaysReadableLocalDeletesLegacy(t *testing.T) {
	s, _ := repositoryIdentityStore(t, layout.RecordBlame)
	legacy := s.legacyExtLocalPath("test", "vox")
	local := s.extLocalPath("test", "vox")
	require.NoError(t, os.MkdirAll(filepath.Dir(legacy), 0o700))
	require.NoError(t, os.WriteFile(legacy, []byte("voice: old\n"), 0o600))
	require.NoError(t, os.MkdirAll(filepath.Dir(local), 0o700))
	require.NoError(t, os.WriteFile(local, []byte("voice: new\n"), 0o600))

	moves, residuals, _, err := s.RelocateLegacyOverlays()
	require.NoError(t, err)
	assert.Empty(t, residuals)
	require.Len(t, moves, 1)
	assert.True(t, moves[0].Kept)
	assert.NoFileExists(t, legacy)
	got, err := os.ReadFile(local)
	require.NoError(t, err)
	assert.Equal(t, "voice: new\n", string(got))
}

// A key only the legacy copy holds is a credential the user set; deleting the
// legacy copy must not lose it. The kept copy still wins every shared key.
func TestRelocateLegacyOverlaysKeepsLegacyOnlyKeys(t *testing.T) {
	s, _ := repositoryIdentityStore(t, layout.RecordBlame)
	legacy := s.legacyExtLocalPath("test", "beadle")
	local := s.extLocalPath("test", "beadle")
	require.NoError(t, os.MkdirAll(filepath.Dir(legacy), 0o700))
	require.NoError(t, os.WriteFile(legacy, []byte("password: old-only\nuser: old\n"), 0o600))
	require.NoError(t, os.MkdirAll(filepath.Dir(local), 0o700))
	require.NoError(t, os.WriteFile(local, []byte("user: new\n"), 0o600))

	moves, residuals, _, err := s.RelocateLegacyOverlays()
	require.NoError(t, err)
	assert.Empty(t, residuals)
	require.Len(t, moves, 1)
	assert.True(t, moves[0].Kept)
	assert.Equal(t, []string{"password"}, moves[0].Merged)
	assert.NoFileExists(t, legacy)
	got, err := s.readExtFile(local)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"user": "new", "password": "old-only"}, got)
	info, err := os.Stat(local)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
}

// When merging would push the kept copy past the per-namespace key limit,
// nothing is deleted: the legacy copy stays and the namespace is reported.
func TestRelocateLegacyOverlaysMergeOverKeyLimitKeepsLegacy(t *testing.T) {
	s, _ := repositoryIdentityStore(t, layout.RecordBlame)
	legacy := s.legacyExtLocalPath("test", "vox")
	local := s.extLocalPath("test", "vox")
	var kept, old strings.Builder
	for i := range MaxKeysPerNS {
		fmt.Fprintf(&kept, "k%d: v\n", i)
	}
	old.WriteString("extra: secret\n")
	require.NoError(t, os.MkdirAll(filepath.Dir(legacy), 0o700))
	require.NoError(t, os.WriteFile(legacy, []byte(old.String()), 0o600))
	require.NoError(t, os.MkdirAll(filepath.Dir(local), 0o700))
	require.NoError(t, os.WriteFile(local, []byte(kept.String()), 0o600))

	moves, residuals, _, err := s.RelocateLegacyOverlays()
	require.NoError(t, err)
	assert.Empty(t, moves)
	require.Len(t, residuals, 1)
	assert.Contains(t, residuals[0].Reason, "both kept")
	assert.NotContains(t, residuals[0].Reason, "secret")
	assert.FileExists(t, legacy, "a key that cannot be merged is never deleted")
	got, err := os.ReadFile(local)
	require.NoError(t, err)
	assert.Equal(t, kept.String(), string(got), "the local copy is not rewritten")
}

// A union of exactly MaxKeysPerNS keys fits, so it merges.
func TestRelocateLegacyOverlaysMergeAtKeyLimitMerges(t *testing.T) {
	s, _ := repositoryIdentityStore(t, layout.RecordBlame)
	legacy := s.legacyExtLocalPath("test", "vox")
	local := s.extLocalPath("test", "vox")
	var kept strings.Builder
	for i := range MaxKeysPerNS - 1 {
		fmt.Fprintf(&kept, "k%d: v\n", i)
	}
	require.NoError(t, os.MkdirAll(filepath.Dir(legacy), 0o700))
	require.NoError(t, os.WriteFile(legacy, []byte("extra: secret\n"), 0o600))
	require.NoError(t, os.MkdirAll(filepath.Dir(local), 0o700))
	require.NoError(t, os.WriteFile(local, []byte(kept.String()), 0o600))

	moves, residuals, _, err := s.RelocateLegacyOverlays()
	require.NoError(t, err)
	assert.Empty(t, residuals)
	require.Len(t, moves, 1)
	assert.Equal(t, []string{"extra"}, moves[0].Merged)
	assert.NoFileExists(t, legacy)
	got, err := s.readExtFile(local)
	require.NoError(t, err)
	assert.Len(t, got, MaxKeysPerNS)
	assert.Equal(t, "secret", got["extra"])
}

// A merge whose write fails leaves both copies exactly as they were.
func TestRelocateLegacyOverlaysMergeWriteFailureKeepsLegacy(t *testing.T) {
	s, _ := repositoryIdentityStore(t, layout.RecordBlame)
	legacy := s.legacyExtLocalPath("test", "beadle")
	local := s.extLocalPath("test", "beadle")
	require.NoError(t, os.MkdirAll(filepath.Dir(legacy), 0o700))
	require.NoError(t, os.WriteFile(legacy, []byte("password: old-only\n"), 0o600))
	require.NoError(t, os.MkdirAll(filepath.Dir(local), 0o700))
	require.NoError(t, os.WriteFile(local, []byte("user: new\n"), 0o600))
	s.rename = func(string, string) error { return errors.New("injected rename failure") }

	moves, _, _, err := s.RelocateLegacyOverlays()
	require.Error(t, err)
	assert.Empty(t, moves)
	got, rerr := os.ReadFile(legacy)
	require.NoError(t, rerr, "the legacy copy survives a failed merge")
	assert.Equal(t, "password: old-only\n", string(got))
	got, rerr = os.ReadFile(local)
	require.NoError(t, rerr)
	assert.Equal(t, "user: new\n", string(got))
}

// A merge that lands but cannot be confirmed durable still finishes the delete
// and reports the merged keys, so the two copies never stay divergent.
func TestRelocateLegacyOverlaysMergeUnconfirmedReportsKeys(t *testing.T) {
	s, _ := repositoryIdentityStore(t, layout.RecordBlame)
	legacy := s.legacyExtLocalPath("test", "beadle")
	local := s.extLocalPath("test", "beadle")
	require.NoError(t, os.MkdirAll(filepath.Dir(legacy), 0o700))
	require.NoError(t, os.WriteFile(legacy, []byte("password: old-only\n"), 0o600))
	require.NoError(t, os.MkdirAll(filepath.Dir(local), 0o700))
	require.NoError(t, os.WriteFile(local, []byte("user: new\n"), 0o600))
	s.syncDir = func(string) error { return errors.New("injected directory sync failure") }

	moves, _, _, err := s.RelocateLegacyOverlays()
	var pub *PublicationError
	require.ErrorAs(t, err, &pub)
	require.Len(t, moves, 1)
	assert.Equal(t, []string{"password"}, moves[0].Merged)
	assert.NoFileExists(t, legacy)
	got, rerr := s.readExtFile(local)
	require.NoError(t, rerr)
	assert.Equal(t, "old-only", got["password"])
}

// A legacy key that is not a valid extension key is never copied or named, and
// nothing is deleted.
func TestRelocateLegacyOverlaysInvalidLegacyKeyKeepsBoth(t *testing.T) {
	s, _ := repositoryIdentityStore(t, layout.RecordBlame)
	legacy := s.legacyExtLocalPath("test", "beadle")
	local := s.extLocalPath("test", "beadle")
	require.NoError(t, os.MkdirAll(filepath.Dir(legacy), 0o700))
	require.NoError(t, os.WriteFile(legacy, []byte("\"sk live PASTEDTOKEN\": x\n"), 0o600))
	require.NoError(t, os.MkdirAll(filepath.Dir(local), 0o700))
	require.NoError(t, os.WriteFile(local, []byte("user: new\n"), 0o600))

	moves, residuals, _, err := s.RelocateLegacyOverlays()
	require.NoError(t, err)
	assert.Empty(t, moves)
	require.Len(t, residuals, 1)
	assert.NotContains(t, residuals[0].Reason, "PASTEDTOKEN")
	assert.FileExists(t, legacy)
	got, rerr := os.ReadFile(local)
	require.NoError(t, rerr)
	assert.Equal(t, "user: new\n", string(got))
}

func TestRelocateLegacyOverlaysMovedFileIs0600(t *testing.T) {
	s, _ := repositoryIdentityStore(t, layout.RecordBlame)
	legacy := s.legacyExtLocalPath("test", "vox")
	require.NoError(t, os.MkdirAll(filepath.Dir(legacy), 0o700))
	require.NoError(t, os.WriteFile(legacy, []byte("voice: x\n"), 0o644))
	require.NoError(t, os.Chmod(legacy, 0o644))

	_, _, _, err := s.RelocateLegacyOverlays()
	require.NoError(t, err)
	info, err := os.Stat(s.extLocalPath("test", "vox"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
}

func TestRelocateLegacyOverlaysSymlinkIsNotAnError(t *testing.T) {
	s, _ := repositoryIdentityStore(t, layout.RecordBlame)
	legacy := s.legacyExtLocalPath("test", "vox")
	target := filepath.Join(t.TempDir(), "elsewhere.yaml")
	require.NoError(t, os.WriteFile(target, []byte("voice: x\n"), 0o600))
	require.NoError(t, os.MkdirAll(filepath.Dir(legacy), 0o700))
	require.NoError(t, os.Symlink(target, legacy))

	moves, residuals, busy, err := s.RelocateLegacyOverlays()
	require.NoError(t, err, "a refused symlink must not fail the step")
	assert.False(t, busy)
	assert.Empty(t, moves)
	require.Len(t, residuals, 1)
	assert.Equal(t, "test/vox", residuals[0].ID)
	assert.Contains(t, residuals[0].Reason, legacy, "the residual names the path")
	_, err = os.Lstat(legacy)
	assert.NoError(t, err, "the symlink is left in place")
}

func TestRelocateLegacyOverlaysGlobalStoreIsNoOp(t *testing.T) {
	s := NewStore(t.TempDir())
	moves, residuals, busy, err := s.RelocateLegacyOverlays()
	require.NoError(t, err)
	assert.False(t, busy)
	assert.Empty(t, moves)
	assert.Empty(t, residuals)
}
