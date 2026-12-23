package ui

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const outsideSecret = "OUTSIDE-SECRET-CONTENT"

// outsideRepo returns a repository root holding a symlink "link" to a
// directory outside it, and a symlink "secret-link" to a file outside it.
func outsideRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	outside := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(outside, "secret.txt"), []byte(outsideSecret), 0o600))
	require.NoError(t, os.Symlink(outside, filepath.Join(root, "link")))
	require.NoError(t, os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(root, "secret-link")))
	require.NoError(t, os.WriteFile(filepath.Join(root, "ok.txt"), []byte("inside"), 0o600))
	return root
}

func serveBrowse(t *testing.T, root, urlPath string) *httptest.ResponseRecorder {
	t.Helper()
	s, err := NewServer(root, t.TempDir())
	require.NoError(t, err)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.URL.Path = urlPath // set directly: the handler sees the decoded path
	s.handleBrowse(rec, req)
	return rec
}

// Alerts 11, 12, 13 (browse.go): a symlink inside the repository must not
// let a request read outside it.
func TestBrowseRejectsPathEscape(t *testing.T) {
	root := outsideRepo(t)
	tests := []struct {
		name string
		path string
	}{
		{"dotdot", "/browse/../../etc/passwd"},
		{"dotdot to sibling", "/browse/../" + filepath.Base(root) + "-private/x"},
		{"absolute", "/browse//etc/passwd"},
		{"symlinked directory listing", "/browse/link"},
		{"file through symlinked directory", "/browse/link/secret.txt"},
		{"symlinked file", "/browse/secret-link"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := serveBrowse(t, root, tt.path)
			assert.NotContains(t, rec.Body.String(), outsideSecret)
			assert.NotContains(t, rec.Body.String(), "secret.txt")
			// A refused escape is 403, lexical or through a symlink, never a
			// bare 404 that reads as "missing".
			assert.Equal(t, http.StatusForbidden, rec.Code)
		})
	}
}

// A path that exists but cannot be read is a server error, not "not found".
func TestBrowseUnreadablePathIsServerError(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads through mode 000")
	}
	root := t.TempDir()
	locked := filepath.Join(root, "locked")
	require.NoError(t, os.Mkdir(locked, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(locked, "f.txt"), []byte("x"), 0o600))
	require.NoError(t, os.Chmod(locked, 0))
	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })

	rec := serveBrowse(t, root, "/browse/locked/f.txt")
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.Contains(t, rec.Body.String(), "permission denied")

	rec = serveBrowse(t, root, "/browse/absent.txt")
	assert.Equal(t, http.StatusNotFound, rec.Code)
}

func TestBrowseServesInsideFile(t *testing.T) {
	root := outsideRepo(t)
	s, err := NewServer(root, t.TempDir())
	require.NoError(t, err)
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/browse/ok.txt", nil))
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "inside")
	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/browse/", nil))
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "ok.txt")
}

// Alert 14 (handlers.go): mission and delegation ids from the URL must not
// select a directory outside the mission store.
func TestMissionIDTraversalRejected(t *testing.T) {
	store := t.TempDir()
	s := &Server{repoRoot: t.TempDir(), storeRoot: store}
	for _, p := range []string{
		"/missions/../..",
		"/missions/..",
		"/missions/a/../../..",
		"/missions/%2e%2e",
		"/delegations/../../x",
		"/delegations/m-2026-01-01-001/..",
		"/delegations/m-2026-01-01-001/../../..",
	} {
		t.Run(p, func(t *testing.T) {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.URL.Path = p
			if len(p) > 11 && p[:10] == "/missions/" {
				s.handleMission(rec, req)
			} else {
				s.handleDelegation(rec, req)
			}
			assert.Equal(t, http.StatusNotFound, rec.Code)
		})
	}
}

func TestLoadDelegationsRejectsTraversalID(t *testing.T) {
	store := t.TempDir()
	// A directory outside missions/ shaped like a delegations tree.
	require.NoError(t, os.MkdirAll(filepath.Join(store, "delegations", "d1"), 0o700))
	s := &Server{storeRoot: store}
	for _, id := range []string{"..", "../..", "a/b", ""} {
		ds, notices := s.loadDelegations(id)
		assert.Empty(t, ds, id)
		// An unusable id is reported, never shown as "no delegations".
		require.Len(t, notices, 1, id)
		assert.Contains(t, notices[0], "not a mission id", id)
	}
}
