package enable

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A template that cannot be parsed fails the render and names the file: a
// table built from the rest would silently drop its row.
func TestProjectGuideFromNamesAnUnparseableTemplate(t *testing.T) {
	root := t.TempDir()
	writePipeline(t, root, "good", "when: Fine\n")
	bad := filepath.Join(root, "pipelines", "bad.yaml")
	require.NoError(t, os.WriteFile(bad, []byte("name: [unclosed\n"), 0o644))

	_, err := ProjectGuideFrom(root, "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), bad)
	assert.Contains(t, err.Error(), "pipeline table")
}

// A template whose name line differs from its file name is refused: list
// prints one and instantiate looks up the other, so no row could be right.
func TestProjectGuideFromRefusesANameThatDiffersFromTheFile(t *testing.T) {
	root := t.TempDir()
	writePipeline(t, root, "inside", "when: Fine\n")
	dir := filepath.Join(root, "pipelines")
	require.NoError(t, os.Rename(filepath.Join(dir, "inside.yaml"), filepath.Join(dir, "outside.yaml")))

	_, err := ProjectGuideFrom(root, "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), filepath.Join(dir, "outside.yaml"))
	assert.Contains(t, err.Error(), "differs from the file name")
}

// The name check does not depend on the template having a row: one with no
// when line is refused too, since list and instantiate disagree about it.
func TestProjectGuideFromRefusesAMismatchedNameWithoutAWhenLine(t *testing.T) {
	root := t.TempDir()
	writePipeline(t, root, "inner", "")
	dir := filepath.Join(root, "pipelines")
	require.NoError(t, os.Rename(filepath.Join(dir, "inner.yaml"), filepath.Join(dir, "outer.yaml")))

	_, err := ProjectGuideFrom(root, "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), filepath.Join(dir, "outer.yaml"))
	assert.Contains(t, err.Error(), "differs from the file name")
}

// A pipelines path that is not a directory fails the render.
func TestProjectGuideFromFailsWhenTheLayerCannotBeListed(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "pipelines"), []byte("not a directory"), 0o644))

	_, err := ProjectGuideFrom(root, "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "pipeline table")
}

// pipelineFile names the layer the store reads: repository, bundle, built-in,
// then machine, skipping the empty ones.
func TestPipelineFile(t *testing.T) {
	bundleRoot, machine := t.TempDir(), t.TempDir()
	writePipeline(t, machine, "mine", "")
	writePipeline(t, machine, "build", "")

	assert.Equal(t, filepath.Join(machine, "pipelines", "mine.yaml"), pipelineFile("mine", "", bundleRoot, machine))
	assert.Equal(t, "built-in template build.yaml", pipelineFile("build", "", bundleRoot, machine))
	assert.Equal(t, "missing.yaml", pipelineFile("missing", "", bundleRoot, machine))

	writePipeline(t, bundleRoot, "build", "")
	assert.Equal(t, filepath.Join(bundleRoot, "pipelines", "build.yaml"), pipelineFile("build", "", bundleRoot, machine))
}

// A guide without both table markers, in order, is returned unchanged.
func TestFillTableLeavesAGuideWithoutMarkersAlone(t *testing.T) {
	for name, guide := range map[string]string{
		"no markers":     "plain guide\n",
		"begin only":     "before\n" + tableBegin + "after\n",
		"end only":       "before\n" + tableEnd + "after\n",
		"end then begin": tableEnd + "middle\n" + tableBegin,
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, guide, string(fillTable([]byte(guide), "| row | `x` |\n")))
		})
	}
}

// A repository configuration with an unknown resolution mode, or an active
// bundle directory that is present but not a readable bundle, fails the
// render and names the configuration file.
func TestProjectGuideNamesABadConfiguration(t *testing.T) {
	for name, tc := range map[string]struct {
		config string
		setup  func(t *testing.T, root string)
	}{
		"unknown resolution": {config: "resolution: sideways\n"},
		"bundle path is a file": {
			config: "active_bundle: carried\n",
			setup: func(t *testing.T, root string) {
				dir := filepath.Join(root, ".punt-labs", "ethos-bundles")
				require.NoError(t, os.MkdirAll(dir, 0o755))
				require.NoError(t, os.WriteFile(filepath.Join(dir, "carried"), []byte("not a directory"), 0o644))
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			root := gitRepo(t)
			require.NoError(t, os.MkdirAll(filepath.Join(root, ".punt-labs", "ethos"), 0o755))
			config := filepath.Join(root, ".punt-labs", "ethos.yaml")
			require.NoError(t, os.WriteFile(config, []byte(tc.config), 0o644))
			if tc.setup != nil {
				tc.setup(t, root)
			}

			_, err := ProjectGuide(root)
			require.Error(t, err)
			assert.Contains(t, err.Error(), config)
		})
	}
}
