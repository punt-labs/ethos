package audit

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestPublicationNeverRestagesAPathTheIndexHolds: a copy staged with the same
// bytes but mode 100755 is the user's entry. `git add` would rewrite its mode
// from the work tree, so the path is not passed to it.
func TestPublicationNeverRestagesAPathTheIndexHolds(t *testing.T) {
	p, path, _ := publicationFixture(t)
	root := filepath.Dir(filepath.Dir(p.CheckoutRecordRoot()))
	rel, err := filepath.Rel(root, path)
	require.NoError(t, err)
	rel = filepath.ToSlash(rel)
	runGit(t, root, "add", "--chmod=+x", "--", rel)
	require.True(t, strings.HasPrefix(runGit(t, root, "ls-files", "-s", "--", rel), "100755 "), "fixture stages the copy executable")

	require.NoError(t, stageFixturePublication(t, p, path))

	require.True(t, strings.HasPrefix(runGit(t, root, "ls-files", "-s", "--", rel), "100755 "), "the staged mode is unchanged")
}
