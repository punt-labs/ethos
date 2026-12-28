package hook

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The dispatch hook's mission store reads types as the CLI does, so a type
// that only the active bundle defines is there for it too.
func TestDispatchStoreReadsTheBundleType(t *testing.T) {
	repo := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	for rel, body := range map[string]string{
		".punt-labs/ethos.yaml":                               "active_bundle: ops\n",
		".punt-labs/ethos-bundles/ops/bundle.yaml":            "name: ops\nversion: 1\n",
		".punt-labs/ethos-bundles/ops/archetypes/survey.yaml": "name: survey\nallow_empty_write_set: true\n",
	} {
		path := filepath.Join(repo, rel)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	}

	a, layer, err := ArchetypeStore(repo, t.TempDir()).LoadLayer("survey")
	require.NoError(t, err)
	assert.Equal(t, "bundle", layer)
	assert.True(t, a.AllowEmptyWriteSet)
}

// The built-in types are there without any caller registering them, so the
// machine store never answers one of their names.
func TestBuiltInTypesNeedNoRegistration(t *testing.T) {
	global := t.TempDir()
	path := filepath.Join(global, "archetypes", "review.yaml")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte("name: review\n"), 0o600))

	_, layer, err := ArchetypeStore("", global).LoadLayer("review")
	require.NoError(t, err)
	assert.Equal(t, "embedded", layer)
}
