//go:build !windows

package ui

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/punt-labs/ethos/v4/internal/hook"
	"github.com/punt-labs/ethos/v4/internal/mission"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The mission page reads a mission under the active bundle's version of its
// type: the built-in review type refuses the empty write set.
func TestMissionPageReadsABundleOnlyTypeOverride(t *testing.T) {
	root, global := t.TempDir(), t.TempDir()
	for rel, body := range map[string]string{
		".punt-labs/ethos.yaml":                               "agent: test-agent\nactive_bundle: ops\n",
		".punt-labs/ethos-bundles/ops/bundle.yaml":            "name: ops\nversion: 1\n",
		".punt-labs/ethos-bundles/ops/archetypes/review.yaml": "name: review\nallow_empty_write_set: true\n",
	} {
		path := filepath.Join(root, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	}
	const id = "m-2026-12-28-900"
	c := uiTestContract(id)
	c.Type = "review"
	c.WriteSet = nil
	store := mission.NewStoreWithRoots(root, global).WithArchetypeStore(hook.ArchetypeStore(root, global))
	require.NoError(t, store.Create(c))

	srv, err := NewServer(root, root)
	require.NoError(t, err)
	srv.globalRoot = global
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/missions/"+id, nil))
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}
