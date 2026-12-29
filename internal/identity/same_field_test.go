package identity

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSameFieldValue(t *testing.T) {
	for _, tc := range []struct {
		field, a, b string
		want        bool
	}{
		{"email", "Jane@Example.com", "jane@example.com", true},
		{"github", "\u017fam", "sam", true},
		{"handle", "Jane", "jane", false},
		{"handle", "jane", "jane", true},
	} {
		assert.Equal(t, tc.want, SameFieldValue(tc.field, tc.a, tc.b), "%s %q %q", tc.field, tc.a, tc.b)
	}
}

// SaveGlobal writes to the global layer an identity whose attributes another
// layer holds, and still refuses one that no layer holds.
func TestLayeredStore_SaveGlobal(t *testing.T) {
	repo, global := NewStore(t.TempDir()), NewStore(t.TempDir())
	require.NoError(t, os.MkdirAll(filepath.Join(repo.Root(), "talents"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(repo.Root(), "talents", "sailing.md"), []byte("# Sailing\n"), 0o644))
	ls := NewLayeredStore(repo, global)
	id := &Identity{Name: "Sam", Handle: "sam", Kind: "human", Talents: []string{"sailing"}}

	require.NoError(t, ls.SaveGlobal(id))
	assert.True(t, global.Exists("sam"))
	assert.False(t, repo.Exists("sam"))

	err := ls.SaveGlobal(&Identity{Name: "Pat", Handle: "pat", Kind: "human", Talents: []string{"flying"}})
	require.Error(t, err)
	assert.False(t, global.Exists("pat"))
}
