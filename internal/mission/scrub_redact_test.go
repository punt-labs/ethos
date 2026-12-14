package mission

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// TestScrubFiles_RemovesAHomePathAnAddressAndCredentials plants all three in
// a tracked contract, a results file and a delegation prompt, scrubs them, and
// finds none on disk (PL-7). ScrubFiles is the writer behind
// `ethos mission scrub`; it rewrites existing tracked records in place.
func TestScrubFiles_RemovesAHomePathAnAddressAndCredentials(t *testing.T) {
	f := newLeakFixture(t)
	quoted, err := yaml.Marshal(f.text)
	require.NoError(t, err)

	root := t.TempDir()
	const mid = "m-2026-01-01-001"
	m := ".punt-labs/ethos/missions/" + mid + "/"
	files := map[string]string{
		m + "contract.yaml":               "mission_id: " + mid + "\ncontext: " + string(quoted),
		m + "results.yaml":                "results:\n    - prose: " + string(quoted),
		m + "delegations/d-1/prompt.md":   f.text + "\n",
		m + "delegations/d-1/record.yaml": "id: d-1\nsession: " + string(quoted),
	}
	writeTree(t, root, files)
	rels := make([]string, 0, len(files))
	for rel := range files {
		rels = append(rels, rel)
	}

	res, err := ScrubFiles(root, t.TempDir(), rels, false)
	require.NoError(t, err)
	require.ElementsMatch(t, rels, res.Changed, "every planted file was rewritten")

	for _, rel := range rels {
		f.assertClean(t, filepath.Join(root, filepath.FromSlash(rel)))
	}
}
