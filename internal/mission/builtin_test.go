package mission

import (
	"testing"

	"github.com/punt-labs/ethos/v4/internal/seed"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Load answers for the types compiled into the binary, so Exists and List
// must too: a host that never ran seed still creates missions of them.
func TestArchetypeStoreExistsAndListIncludeBuiltins(t *testing.T) {
	SetEmbeddedArchetypes(seed.Archetypes)
	t.Cleanup(func() { SetEmbeddedArchetypes(nil) })

	global := t.TempDir()
	writeArchetypeFile(t, global, "implement", "name: implement\n")
	writeArchetypeFile(t, global, "mine", "name: mine\n")

	tests := []struct {
		name  string
		store *ArchetypeStore
		want  []string
	}{
		{name: "no layers", store: NewArchetypeStore("", ""), want: []string{"git", "implement"}},
		{name: "empty layers", store: NewArchetypeStore(t.TempDir(), t.TempDir()), want: []string{"git", "implement"}},
		{name: "machine layer", store: NewArchetypeStore("", global), want: []string{"git", "implement", "mine"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			names, err := tc.store.List()
			require.NoError(t, err)
			seen := map[string]int{}
			for _, n := range names {
				seen[n]++
				assert.True(t, tc.store.Exists(n), "listed type %q does not exist", n)
			}
			for _, n := range tc.want {
				assert.True(t, tc.store.Exists(n), "Exists(%q)", n)
				assert.Equal(t, 1, seen[n], "List holds %q that many times: %v", n, names)
			}
			assert.False(t, tc.store.Exists("no-such-type"))
		})
	}
}
