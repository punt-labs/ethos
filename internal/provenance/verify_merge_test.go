package provenance

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestProvenanceStagedManifestsDuringMerge(t *testing.T) {
	p, base := repositoryTest(t)
	r := p.Repository
	name := func(c string) string { return Directory + strings.Repeat(c, 64) + ".yaml" }
	kept, altered, own := name("a"), name("b"), name("c")
	writeTest(t, r.Root, kept, []byte("merged manifest, kept\n"))
	writeTest(t, r.Root, altered, []byte("merged manifest\n"))
	gitTest(t, r, "add", kept, altered)
	gitTest(t, r, "commit", "-m", "manifests on the merged branch")
	gitTest(t, r, "checkout", "-b", "topic", base)
	gitTest(t, r, "merge", "--no-ff", "--no-commit", "feature")

	names, err := r.StagedManifests(t.Context())
	require.NoError(t, err)
	assert.Empty(t, names, "manifests taken unchanged from the merged commit")

	writeTest(t, r.Root, altered, []byte("changed in the resolution\n"))
	writeTest(t, r.Root, own, []byte("this branch's manifest\n"))
	gitTest(t, r, "add", altered, own)
	names, err = r.StagedManifests(t.Context())
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{altered, own}, names)
}

func TestProvenanceStagedManifestTypeChange(t *testing.T) {
	p, _ := repositoryTest(t)
	r := p.Repository
	name := Directory + strings.Repeat("a", 64) + ".yaml"
	writeTest(t, r.Root, name, []byte("manifest\n"))
	gitTest(t, r, "add", name)
	gitTest(t, r, "commit", "-m", "manifest")
	path := filepath.Join(r.Root, filepath.FromSlash(name))
	require.NoError(t, os.Remove(path))
	require.NoError(t, os.Symlink("elsewhere", path))
	gitTest(t, r, "add", name)
	names, err := r.StagedManifests(t.Context())
	require.NoError(t, err)
	assert.Equal(t, []string{name}, names, "a manifest replaced by a symlink is a staged change")
}

func TestProvenanceStagedManifestsUnreadableMergeState(t *testing.T) {
	p, _ := repositoryTest(t)
	r := p.Repository
	name := Directory + strings.Repeat("a", 64) + ".yaml"
	writeTest(t, r.Root, name, []byte("manifest\n"))
	gitTest(t, r, "add", name)
	writeTest(t, r.Root, ".git/MERGE_HEAD", []byte("not a commit\n"))
	_, err := r.StagedManifests(t.Context())
	require.ErrorContains(t, err, "comparing staged provenance manifests with MERGE_HEAD")
}
