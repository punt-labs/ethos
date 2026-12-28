package main

import (
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Every entry of tests/go-subprocess-tests.txt names a test that exists. A
// renamed or deleted test left in the registry selects nothing: test-subprocess
// skips the real test and test-unit runs its child processes.
func TestSubprocessRegistryNamesExistingTests(t *testing.T) {
	root := filepath.Join("..", "..")
	data, err := os.ReadFile(filepath.Join(root, "tests", "go-subprocess-tests.txt"))
	require.NoError(t, err)

	declared := map[string]map[string]bool{} // package -> test names
	entries := 0
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		entries++
		pkg, name, ok := strings.Cut(line, " ")
		require.True(t, ok, "%q: want a package directory and a test name", line)
		if declared[pkg] == nil {
			declared[pkg] = defaultTests(t, filepath.Join(root, pkg))
		}
		assert.True(t, declared[pkg][name],
			"tests/go-subprocess-tests.txt: %q names no default test of that package", line)
	}
	require.Positive(t, entries, "the registry is empty")
}

// defaultTests names the top-level functions of dir's test files that build
// without extra tags on at least one of the platforms ethos ships for.
func defaultTests(t *testing.T, dir string) map[string]bool {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*_test.go"))
	require.NoError(t, err)
	names := map[string]bool{}
	for _, file := range files {
		if !builtByDefault(t, dir, filepath.Base(file)) {
			continue
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.SkipObjectResolution)
		require.NoError(t, err)
		for _, decl := range parsed.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil {
				names[fn.Name.Name] = true
			}
		}
	}
	return names
}

func builtByDefault(t *testing.T, dir, file string) bool {
	t.Helper()
	// make test passes -race, which is a build tag as well.
	for _, goos := range []string{"linux", "darwin", "windows"} {
		ctx := build.Default
		ctx.GOOS, ctx.GOARCH, ctx.CgoEnabled = goos, "amd64", true
		match, err := ctx.MatchFile(dir, file)
		require.NoError(t, err)
		if !match {
			ctx.BuildTags = []string{"race"}
			match, err = ctx.MatchFile(dir, file)
			require.NoError(t, err)
		}
		if match {
			return true
		}
	}
	return false
}
