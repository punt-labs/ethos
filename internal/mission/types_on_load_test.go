package mission

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A store with no type store wired still reads a contract under the
// repository's own version of its type.
func TestStoreWithoutATypeStoreReadsTheRepositoryType(t *testing.T) {
	repo, global := t.TempDir(), t.TempDir()
	ethosRoot := filepath.Join(repo, ".punt-labs", "ethos")
	path := filepath.Join(ethosRoot, "archetypes", "review.yaml")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte("name: review\nallow_empty_write_set: true\n"), 0o600))

	c := newContract("m-2026-04-07-001")
	c.Type = "review"
	c.WriteSet = nil
	writer := NewStoreWithRoots(repo, global).WithArchetypeStore(NewArchetypeStore(ethosRoot, global))
	require.NoError(t, writer.Create(c))

	got, err := NewStoreWithRoots(repo, global).Load(c.MissionID)
	require.NoError(t, err)
	assert.Empty(t, got.WriteSet)
}
