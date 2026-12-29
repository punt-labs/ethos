package provenance

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const topicRow = `{"id":"m-2026-11-04-090"}` + "\n"

// stoppedMergeTest stops a merge of a branch whose publication is stale into a
// branch that added its own summary row, with the rows of both sides staged. It
// returns the manifest path and the merged summary. The branch commits the own
// files before the merge.
func stoppedMergeTest(t *testing.T, own ...string) (Repository, string, []byte) {
	t.Helper()
	p, base := repositoryTest(t)
	r := p.Repository
	receipt, err := p.Publish(t.Context(), selectedTest(t), base)
	require.NoError(t, err)
	gitTest(t, r, "commit", "-m", "publication")
	writeTest(t, r.Root, "source.txt", []byte("later source\n"))
	gitTest(t, r, "add", "source.txt")
	gitTest(t, r, "commit", "-m", "later source")
	rows, err := r.read(t.Context(), "HEAD", SummaryPath)
	require.NoError(t, err)

	gitTest(t, r, "checkout", "-b", "topic", base)
	writeTest(t, r.Root, SummaryPath, []byte(topicRow))
	gitTest(t, r, "add", SummaryPath)
	for _, name := range own {
		writeTest(t, r.Root, name, []byte("this branch's record\n"))
		gitTest(t, r, "add", name)
	}
	gitTest(t, r, "commit", "-m", "topic row")
	_, err = r.git(t.Context(), "merge", "--no-ff", "--no-commit", "feature")
	require.Error(t, err, "both sides added summary rows")
	merged := append([]byte(topicRow), rows...)
	writeTest(t, r.Root, SummaryPath, merged)
	gitTest(t, r, "add", SummaryPath)
	return r, receipt.Manifest, merged
}

func TestProvenanceStagedManifestsDuringMerge(t *testing.T) {
	r, _, _ := stoppedMergeTest(t)
	names, err := r.StagedManifests(t.Context())
	require.NoError(t, err)
	assert.Empty(t, names, "manifest, records and rows all match the merged commit")
}

// A blame record the merged manifest does not list is checked when it differs
// from both sides of the merge.
func TestProvenanceStagedManifestsUnlistedRecordDuringMerge(t *testing.T) {
	name := pairPath(Association{missionA, "d-new"})
	for _, tc := range []struct {
		name    string
		own     []string
		resolve string
		refused bool
	}{
		{name: "delegation record added in the resolution", resolve: "added\n", refused: true},
		{name: "record the branch committed before the merge", own: []string{name}},
		{name: "committed record changed in the resolution", own: []string{name}, resolve: "changed\n", refused: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, manifest, _ := stoppedMergeTest(t, tc.own...)
			if tc.resolve != "" {
				writeTest(t, r.Root, name, []byte(tc.resolve))
				gitTest(t, r, "add", name)
			}
			names, err := r.StagedManifests(t.Context())
			require.NoError(t, err)
			if !tc.refused {
				assert.Empty(t, names)
				return
			}
			require.Equal(t, []string{manifest}, names)
			assert.ErrorContains(t, r.VerifyIndex(t.Context(), names), "record omitted from inventory: "+name)
		})
	}
}

func TestProvenanceStagedManifestsAlteredDuringMerge(t *testing.T) {
	prefix := ".punt-labs/ethos/missions/" + missionA + "/"
	overwrite := func(name string) func(*testing.T, Repository, []byte) {
		return func(t *testing.T, r Repository, _ []byte) {
			writeTest(t, r.Root, name, []byte("changed in the resolution\n"))
			gitTest(t, r, "add", name)
		}
	}
	// editRow rewrites the staged summary, replacing the line that names
	// missionA.
	editRow := func(replacement string) func(*testing.T, Repository, []byte) {
		return func(t *testing.T, r Repository, merged []byte) {
			var out []byte
			for _, line := range bytes.SplitAfter(merged, []byte{'\n'}) {
				if bytes.Contains(line, []byte(missionA)) {
					line = []byte(replacement)
				}
				out = append(out, line...)
			}
			require.NotEqual(t, merged, out)
			writeTest(t, r.Root, SummaryPath, out)
			gitTest(t, r, "add", SummaryPath)
		}
	}
	for _, tc := range []struct {
		name    string
		alter   func(*testing.T, Repository, []byte)
		wantErr string
	}{
		{"contract", overwrite(prefix + "contract.yaml"), "required record altered"},
		{"corrections", overwrite(prefix + "corrections.yaml"), "required record altered"},
		{"delegation record", overwrite(pairPath(Association{missionA, "d-a"})), "required record altered"},
		{"contract removed", func(t *testing.T, r Repository, _ []byte) {
			gitTest(t, r, "rm", "--cached", prefix+"contract.yaml")
		}, "required record missing"},
		{"summary row altered", editRow(`{"id":"` + missionA + `","changed":true}` + "\n"), "selected summary missing or altered: " + missionA},
		{"summary row removed", editRow(""), "selected summary missing or altered: " + missionA},
		{"summary file removed", func(t *testing.T, r Repository, _ []byte) {
			gitTest(t, r, "rm", "--cached", SummaryPath)
		}, "required record missing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, manifest, merged := stoppedMergeTest(t)
			tc.alter(t, r, merged)
			names, err := r.StagedManifests(t.Context())
			require.NoError(t, err)
			require.Equal(t, []string{manifest}, names)
			assert.ErrorContains(t, r.VerifyIndex(t.Context(), names), tc.wantErr)
		})
	}
}

func TestProvenanceStagedManifestsOwnDuringMerge(t *testing.T) {
	r, manifest, _ := stoppedMergeTest(t)
	own := Directory + strings.Repeat("c", 64) + ".yaml"
	writeTest(t, r.Root, own, []byte("this branch's manifest\n"))
	writeTest(t, r.Root, manifest, []byte("changed in the resolution\n"))
	gitTest(t, r, "add", own, manifest)
	names, err := r.StagedManifests(t.Context())
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{manifest, own}, names)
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

// A tag named MERGE_HEAD holds the staged manifest, so comparing by name would
// skip it whenever the MERGE_HEAD file holds no object id.
func TestProvenanceStagedManifestsUnreadableMergeState(t *testing.T) {
	for _, tc := range []struct{ name, content, wantErr string }{
		{"empty", "", "MERGE_HEAD holds no object id"},
		{"blank line", "\n", "MERGE_HEAD holds no object id"},
		{"not an object id", "not a commit\n", "MERGE_HEAD holds no object id"},
		{"ref name", "main\n", "MERGE_HEAD holds no object id"},
		{"missing object", strings.Repeat("1", 40) + "\n", "resolving MERGE_HEAD"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, base := repositoryTest(t)
			r := p.Repository
			_, err := p.Publish(t.Context(), selectedTest(t), base)
			require.NoError(t, err)
			gitTest(t, r, "commit", "-m", "publication")
			gitTest(t, r, "tag", "MERGE_HEAD")
			gitTest(t, r, "reset", "--soft", "HEAD^")
			writeTest(t, r.Root, ".git/MERGE_HEAD", []byte(tc.content))
			names, err := r.StagedManifests(t.Context())
			require.ErrorContains(t, err, tc.wantErr)
			assert.Empty(t, names)
		})
	}
}
