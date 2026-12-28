package doctor

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/punt-labs/ethos/v4/internal/identity"
	"github.com/punt-labs/ethos/v4/internal/session"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A configuration that cannot be read does not say which bundle is active,
// so the delegated-worker check has not checked anything.
func TestDelegatedWorkerCheckFailsOnAnUnreadableConfig(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	repo := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(repo, ".punt-labs"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(repo, ".punt-labs", "ethos.yaml"), []byte("agent: [\n"), 0o600))

	results := RunAll(identity.NewStore(t.TempDir()), session.NewStore(t.TempDir()), repo, nil, repo, nil, nil)
	for _, r := range results {
		if r.Name == "Code archetype delegated-worker guard" {
			assert.Equal(t, "FAIL", r.Status, r.Detail)
			assert.Contains(t, r.Detail, "ethos.yaml")
			return
		}
	}
	t.Fatal("no delegated-worker row")
}

// With no repository file and no bundle, the type that was read is the one
// built into the binary.
func TestArchetypeAttemptedPathWithoutABundle(t *testing.T) {
	layer, path := archetypeAttemptedPath(t.TempDir(), "", "implement")
	assert.Equal(t, "embedded", layer)
	assert.Equal(t, "built in", path)
}
