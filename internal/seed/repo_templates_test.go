package seed

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// This repository resolves repo-only, so it carries its own copy of every
// template ethos ships, under .punt-labs/ethos/pipelines. The two sets must
// hold the same file names with the same bytes: a template added, removed or
// edited in sidecar/pipelines without the copy fails here.
func TestRepoCarriesTheShippedTemplates(t *testing.T) {
	shipped := filepath.Join("sidecar", "pipelines")
	carried := filepath.Join("..", "..", ".punt-labs", "ethos", "pipelines")

	names := func(dir string) []string {
		entries, err := os.ReadDir(dir)
		require.NoError(t, err)
		var out []string
		for _, e := range entries {
			out = append(out, e.Name())
		}
		return out
	}
	want := names(shipped)
	require.NotEmpty(t, want)
	require.Equal(t, want, names(carried), "the repo's templates and the shipped ones must be the same files")

	for _, name := range want {
		a, err := os.ReadFile(filepath.Join(shipped, name))
		require.NoError(t, err)
		b, err := os.ReadFile(filepath.Join(carried, name))
		require.NoError(t, err)
		assert.Equal(t, string(a), string(b), "%s differs between sidecar/pipelines and .punt-labs/ethos/pipelines", name)
	}
}
