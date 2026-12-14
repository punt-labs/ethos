package redact

import (
	"go/parser"
	"go/token"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The package comment states which writers use the package. The identity graph
// does not, by ruling: an identity's email is its beadle binding. A comment that
// claims every writer under .punt-labs/ethos/ uses the package is false, and the
// writer-coverage scan in internal/mission is the check that the in-scope claim
// is true.
func TestPackageCommentNamesTheWritersInScope(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "redact.go", nil, parser.ParseComments|parser.PackageClauseOnly)
	require.NoError(t, err)
	require.NotNil(t, f.Doc)
	doc := strings.Join(strings.Fields(f.Doc.Text()), " ")

	assert.NotContains(t, doc, "Every writer that reaches such a tree uses this package")
	assert.Contains(t, doc, "outOfScopePackages", "the comment must point at the list of packages the claim excludes")
	assert.Contains(t, doc, "identity", "the comment must say the identity graph is excluded")
}
