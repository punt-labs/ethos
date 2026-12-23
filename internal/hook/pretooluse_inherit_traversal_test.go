package hook

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// plantParentRecord writes a readable record where "..", used as a delegation
// ID, resolves: missions/<id>/record.yaml.
func plantParentRecord(t *testing.T, repo string) {
	t.Helper()
	dir := filepath.Join(repo, ".punt-labs", "ethos", "missions", "m-2026-01-01-001")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "delegations"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "record.yaml"), []byte("id: planted\nverdict: pass\nagent_type: bwk\n"), 0o600))
}

// PARENT_DELEGATION_ID and a record's parent_delegation are untrusted: a
// traversal value must be refused, not reduced to the mission directory's own
// record.yaml.
func TestFindDelegationByIDRefusesTraversal(t *testing.T) {
	for _, id := range []string{"..", ".", "x/..", "../x", "/abs", "a\x00b", "_invalid", ""} {
		t.Run(id, func(t *testing.T) {
			repo := t.TempDir()
			plantParentRecord(t, repo)
			d, mID, err := findDelegationByID(repo, id)
			require.Error(t, err)
			require.Nil(t, d)
			require.Empty(t, mID)
			require.ErrorContains(t, err, "invalid parent delegation id")
		})
	}
}

func TestLoadParentDelegationFromEnvRefusesTraversal(t *testing.T) {
	repo := t.TempDir()
	plantParentRecord(t, repo)
	d, mID, ok := loadParentDelegation(repo, "..")
	require.False(t, ok)
	require.Nil(t, d)
	require.Empty(t, mID)
}

// The depth walker loads each ancestor through delegationLoader using the
// parent_delegation field of the previous record.
func TestDelegationLoaderRefusesTraversalParent(t *testing.T) {
	repo := t.TempDir()
	plantParentRecord(t, repo)
	load := delegationLoader(repo)
	for _, id := range []string{"..", "x/..", "."} {
		d, err := load(id)
		require.Error(t, err, id)
		require.Nil(t, d, id)
	}
}
