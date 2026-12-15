package hook

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestPreconditions_AddressInTheCheckoutDirectoryDoesNotBlockAbsolutePaths: the
// audit log keeps a path under the checkout as <repo>/..., so an address in the
// checkout's own directory name is not in what a Read recorded. An absolute
// requirement must be judged on the part below the checkout, as the relative
// form already is.
func TestPreconditions_AddressInTheCheckoutDirectoryDoesNotBlockAbsolutePaths(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	repo := filepath.Join(home, "alice@example.com")
	require.NoError(t, os.MkdirAll(repo, 0o700))
	initGitRepo(t, repo)
	global := filepath.Join(home, ".punt-labs", "ethos")
	auditRead(t, repo, global, "sess-addr", "src/a.go")

	for _, target := range []string{"src/a.go", filepath.Join(repo, "src", "a.go")} {
		reason, deny, err := EvaluatePreconditions(implicitContract(), "Write", map[string]any{"file_path": target}, "sess-addr", repo, repo)
		require.NoError(t, err)
		assert.False(t, deny, "a Write of %q after a Read of it: %s", target, reason)
	}

	_, deny, err := EvaluatePreconditions(implicitContract(), "Write", map[string]any{"file_path": filepath.Join(repo, "src", "bob@example.com.go")}, "sess-addr", repo, repo)
	require.NoError(t, err)
	assert.True(t, deny, "an address below the checkout still blocks")
}

// TestPreconditions_AddressInTheHomeDirectoryDoesNotBlockAFileOutsideTheCheckout:
// the writer keeps a path under the user's home as ~/..., so an address in the
// home directory's own name is not in what a Read recorded. A file outside the
// checkout, below that home, must be judged on the part below the home.
func TestPreconditions_AddressInTheHomeDirectoryDoesNotBlockAFileOutsideTheCheckout(t *testing.T) {
	home := filepath.Join(t.TempDir(), "alice@example.com")
	require.NoError(t, os.MkdirAll(filepath.Join(home, "notes"), 0o700))
	t.Setenv("HOME", home)
	repo := t.TempDir()
	initGitRepo(t, repo)
	global := filepath.Join(home, ".punt-labs", "ethos")
	target := filepath.Join(home, "notes", "n.txt")
	require.NoError(t, os.WriteFile(target, []byte("n"), 0o600))
	auditRead(t, repo, global, "sess-home", target)

	reason, deny, err := EvaluatePreconditions(implicitContract(), "Write", map[string]any{"file_path": target}, "sess-home", repo, repo)

	require.NoError(t, err)
	assert.False(t, deny, "a Write of %q after a Read of it: %s", target, reason)
}
