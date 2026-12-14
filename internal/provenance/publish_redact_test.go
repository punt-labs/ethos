package provenance

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/punt-labs/ethos/v4/internal/mission"
)

// TestPublicationRedactsSelectedRecords plants a home path, an address and a
// token in the free text of a contract and a result that are being published,
// and finds none of them in any file the publication wrote into the checkout
// (PL-7). Publish calls mission.RedactPublicationSnapshot before it copies.
func TestPublicationRedactsSelectedRecords(t *testing.T) {
	p, base := repositoryTest(t)
	tok := "ghp_" + strings.Repeat("a1B2", 9)
	dirty := "see /home/someuser/x and alice@example.com with " + tok

	snap := selectedTest(t)
	planted := map[string]bool{}
	for i, rec := range snap.Records {
		switch filepath.Base(rec.Path) {
		case "contract.yaml":
			var c mission.Contract
			require.NoError(t, yaml.Unmarshal(rec.Data, &c))
			c.Context = dirty
			snap.Records[i].Data = yamlTest(t, c)
			planted[rec.Path] = true
		case "results.yaml":
			var rf struct {
				Results []mission.Result `yaml:"results"`
			}
			require.NoError(t, yaml.Unmarshal(rec.Data, &rf))
			rf.Results[0].Prose = dirty
			snap.Records[i].Data = yamlTest(t, rf)
			planted[rec.Path] = true
		}
	}
	// Both missions' contract and results were found and made dirty: a test
	// that planted nothing would pass whether or not Publish redacts.
	require.Len(t, planted, 4, "contract and results of both missions")
	for _, rec := range snap.Records {
		if planted[rec.Path] {
			assert.Contains(t, string(rec.Data), tok, "%s is dirty before Publish", rec.Path)
			assert.Contains(t, string(rec.Data), "alice@example.com", "%s is dirty before Publish", rec.Path)
		}
	}

	_, err := p.Publish(context.Background(), snap, base)
	require.NoError(t, err)

	root := filepath.Join(p.Repository.Root, ".punt-labs", "ethos")
	var checked int
	require.NoError(t, filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, rerr := os.ReadFile(path)
		require.NoError(t, rerr)
		checked++
		for _, leak := range []string{"someuser", "alice@example.com", tok} {
			assert.NotContains(t, string(data), leak, "%s holds %q", path, leak)
		}
		return nil
	}))
	require.Positive(t, checked, "publication wrote files to inspect")

	// The redaction ran, not a different rewrite: the token's place holds the
	// placeholder in the contract and the results of both missions.
	for _, id := range []string{missionA, missionB} {
		for _, name := range []string{"contract.yaml", "results.yaml"} {
			data, err := os.ReadFile(filepath.Join(root, "missions", id, name))
			require.NoError(t, err, "%s of %s was published", name, id)
			assert.Contains(t, string(data), "[redacted-secret]", "%s of %s", name, id)
		}
	}

	// What is staged in the index is what the next commit records, so read the
	// blobs from there too: a file clean on disk and dirty in the index would
	// still be published.
	staged := strings.Fields(gitTest(t, p.Repository, "ls-files", "--", ".punt-labs/ethos"))
	require.NotEmpty(t, staged, "publication staged files")
	for _, path := range staged {
		blob := gitTest(t, p.Repository, "show", ":"+path)
		for _, leak := range []string{"someuser", "alice@example.com", tok} {
			assert.NotContains(t, blob, leak, "staged %s holds %q", path, leak)
		}
	}
}
