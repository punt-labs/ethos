//go:build !windows

// Not built on Windows, like every other test in this package that drives a
// mission store: it needs uiTestContract and writeUIFixture, which live in
// !windows files, and the mission store's own tests are excluded there too.

package ui

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/layout"
	"github.com/punt-labs/ethos/v4/internal/mission"
)

// A malformed mission ID is "not found", never a server error.
func TestMissionPageMalformedIDIsNotFound(t *testing.T) {
	storeRoot, checkoutRoot := t.TempDir(), t.TempDir()
	srv, err := NewServer(checkoutRoot, storeRoot)
	require.NoError(t, err)
	srv.globalRoot, srv.globalSessionsDir = t.TempDir(), t.TempDir()
	for _, path := range []string{"/missions/foo", "/missions/m-2026-1-1-1", "/missions/"} {
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		assert.Equal(t, http.StatusNotFound, rec.Code, path+": "+rec.Body.String())
	}
	// The mux redirects dotted paths to their cleaned form before the handler runs.
	for _, path := range []string{"/missions/..", "/missions/%2e%2e"} {
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		assert.NotEqual(t, http.StatusOK, rec.Code, path)
		assert.Less(t, rec.Code, http.StatusInternalServerError, path)
	}
}

// A traversal ID in the /delegations/ URL must never reach the record loader,
// even when a readable record sits where ".." would resolve.
func TestDelegationPageRefusesTraversalIDs(t *testing.T) {
	storeRoot, checkoutRoot := t.TempDir(), t.TempDir()
	p, err := layout.NewRepository(storeRoot, checkoutRoot, layout.RecordBlame)
	require.NoError(t, err)
	id := "m-2026-11-04-969"
	store := mission.NewRepositoryStore(p, t.TempDir()).WithSessionID("s-ui")
	require.NoError(t, store.Create(uiTestContract(id)))
	const marker = "PLANTED-TRAVERSAL-MARKER"
	for _, dir := range []string{
		filepath.Join(storeRoot, ".punt-labs", "ethos", "missions", id),
		filepath.Join(storeRoot, ".punt-labs", "ethos"),
	} {
		writeUIFixture(t, filepath.Join(dir, "record.yaml"), []byte("id: "+marker+"\nverdict: pass\nagent_type: "+marker+"\n"))
	}
	srv, err := NewServer(checkoutRoot, storeRoot)
	require.NoError(t, err)
	srv.globalRoot, srv.globalSessionsDir = t.TempDir(), t.TempDir()

	for _, path := range []string{
		"/delegations/" + id + "/..",
		"/delegations/" + id + "/%2e%2e",
		"/delegations/" + id + "/.",
		"/delegations/" + id + "/%2e",
		"/delegations/../d-1",
		"/delegations/%2e%2e/%2e%2e",
		"/delegations/" + id + "/..%2fx",
	} {
		t.Run(path, func(t *testing.T) {
			rec := httptest.NewRecorder()
			srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
			assert.NotEqual(t, http.StatusOK, rec.Code, rec.Body.String())
			assert.NotContains(t, rec.Body.String(), marker)
		})
	}
}
