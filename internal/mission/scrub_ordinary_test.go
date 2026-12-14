package mission

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// ordinaryProse is text that holds a credential-looking name and no credential
// (PL-2173). Every entry must pass through the record writers and the scrub
// unchanged.
var ordinaryProse = []string{
	"id-token:write + contents:write",
	"id-token: write",
	"`id-token: write` / `contents: write`",
	"`id-token: write` permission",
	"permissions:\n  id-token: write\n  contents: read\nsteps: []",
	"voxd.py has _TokenRedactFilter that strips ?token= from access log messages",
}

// TestPathRedactor_OrdinaryProseUnchanged is the write-path half: the
// redactor every record writer builds leaves ordinary prose alone.
func TestPathRedactor_OrdinaryProseUnchanged(t *testing.T) {
	r := PathRedactor{}
	for _, in := range ordinaryProse {
		assert.Equal(t, in, r.Content(in))
	}
	assert.Equal(t, "`token: [redacted-secret]` next", r.Content("`token: abc123` next"))
}

// TestScrubFiles_OrdinaryProseUnchanged is the storage-upgrade half: the
// scrub step run over committed records leaves ordinary prose alone and still
// redacts a real credential in the same positions.
func TestScrubFiles_OrdinaryProseUnchanged(t *testing.T) {
	root := t.TempDir()
	checkOrdinaryProse(t, root, func(rels []string) ([]string, error) {
		res, err := ScrubFiles(root, t.TempDir(), rels, false)
		return res.Changed, err
	})
}

// TestScrubFilesDeferring_OrdinaryProseUnchanged runs the same records through
// the step the storage upgrade runs.
func TestScrubFilesDeferring_OrdinaryProseUnchanged(t *testing.T) {
	p, root, global := deferFixture(t)
	checkOrdinaryProse(t, root, func(rels []string) ([]string, error) {
		res, _, err := ScrubFilesDeferring(context.Background(), p, global, rels)
		return res.Changed, err
	})
}

func checkOrdinaryProse(t *testing.T, root string, scrub func(rels []string) ([]string, error)) {
	t.Helper()
	const mid = "m-2026-01-01-001"
	m := ".punt-labs/ethos/missions/" + mid + "/"
	const jwt = "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.abcdefghijklmnopqrstuv"

	ctxText, err := yaml.Marshal(map[string]any{"mission_id": mid, "context": strings.Join(ordinaryProse, "\n\n") + "\n\nid-token: " + jwt})
	require.NoError(t, err)
	var rows []map[string]string
	for _, p := range ordinaryProse {
		rows = append(rows, map[string]string{"prose": p})
	}
	results, err := yaml.Marshal(map[string]any{"results": rows})
	require.NoError(t, err)
	trace, err := json.Marshal(map[string]any{"id": mid, "success_criteria": append(append([]string{}, ordinaryProse...), "token=ghp_"+strings.Repeat("a", 36))})
	require.NoError(t, err)

	files := map[string]string{
		m + "contract.yaml":               string(ctxText),
		m + "results.yaml":                string(results),
		".punt-labs/ethos/missions.jsonl": string(trace) + "\n",
	}
	writeTree(t, root, files)
	rels := []string{m + "contract.yaml", m + "results.yaml", ".punt-labs/ethos/missions.jsonl"}

	_, err = scrub(rels)
	require.NoError(t, err)

	var c struct {
		Context string `yaml:"context"`
	}
	require.NoError(t, yaml.Unmarshal([]byte(readFileRel(t, root, m+"contract.yaml")), &c))
	assert.Equal(t, strings.Join(ordinaryProse, "\n\n")+"\n\nid-token: [redacted-secret]", c.Context)

	var rf struct {
		Results []struct {
			Prose string `yaml:"prose"`
		} `yaml:"results"`
	}
	require.NoError(t, yaml.Unmarshal([]byte(readFileRel(t, root, m+"results.yaml")), &rf))
	require.Len(t, rf.Results, len(ordinaryProse))
	for i, p := range ordinaryProse {
		assert.Equal(t, p, rf.Results[i].Prose)
	}

	var ts TraceSummary
	require.NoError(t, json.Unmarshal([]byte(strings.TrimSpace(readFileRel(t, root, ".punt-labs/ethos/missions.jsonl"))), &ts))
	assert.Equal(t, append(append([]string{}, ordinaryProse...), "token=[redacted-secret]"), ts.SuccessCriteria)

	changed, err := scrub(rels)
	require.NoError(t, err)
	assert.Empty(t, changed, "a second run changes nothing")
}

// TestScrubFilesDeferring_RewritesOnlyRecognizedCredentials pins the upgrade
// policy (DES-080 amendment, PL-2173): the unasked scrub over committed
// records replaces a credential recognizable by its form and a home path, and
// leaves a match that rests on a credential-looking name alone as committed,
// reporting it for review. The explicit `ethos mission scrub` still redacts it.
func TestScrubFilesDeferring_RewritesOnlyRecognizedCredentials(t *testing.T) {
	p, repo, global := deferFixture(t)
	m := ".punt-labs/ethos/missions/" + deferMission + "/"
	ghp := "ghp_" + strings.Repeat("a", 36)
	canon := func(ctx string) string {
		b, err := yaml.Marshal(map[string]any{"mission_id": deferMission, "context": ctx})
		require.NoError(t, err)
		return string(b)
	}
	named := canon("set max_tokens=4096 and token: abc123")
	shaped := canon("pushed with " + ghp + " from /home/alice/x")
	rels := []string{m + "contract.yaml", m + "reflections.yaml"}
	writeTree(t, repo, map[string]string{
		m + "contract.yaml":    named,
		m + "reflections.yaml": "reflections:\n    - reason: " + ghp + "\n",
	})
	// The first pass also puts the contract in its canonical form; the
	// assertions below are about the second.
	_, _, err := ScrubFilesDeferring(context.Background(), p, global, rels[:1])
	require.NoError(t, err)
	named = readFileRel(t, repo, m+"contract.yaml")

	res, _, err := ScrubFilesDeferring(context.Background(), p, global, rels)
	require.NoError(t, err)
	assert.Equal(t, []string{m + "reflections.yaml"}, res.Changed, "the shaped credential is rewritten")
	assert.NotContains(t, readFileRel(t, repo, m+"reflections.yaml"), ghp)
	assert.Equal(t, named, readFileRel(t, repo, m+"contract.yaml"), "a name-only match is left as committed")
	assert.Equal(t, []string{m + "contract.yaml"}, res.Review, "and reported")

	writeTree(t, repo, map[string]string{m + "contract.yaml": shaped})
	res, _, err = ScrubFilesDeferring(context.Background(), p, global, []string{m + "contract.yaml"})
	require.NoError(t, err)
	assert.Equal(t, []string{m + "contract.yaml"}, res.Changed)
	assert.Contains(t, readFileRel(t, repo, m+"contract.yaml"), "pushed with [redacted-secret] from ~[redacted-user]/x")

	writeTree(t, repo, map[string]string{m + "contract.yaml": named})
	_, err = ScrubFiles(repo, global, []string{m + "contract.yaml"}, false)
	require.NoError(t, err)
	assert.Contains(t, readFileRel(t, repo, m+"contract.yaml"), "token: [redacted-secret]", "the explicit scrub keeps the name pass")
}

// nonCanonicalResults is a committed results.yaml in an older encoding: no
// files_changed, quoted names a writer would not quote today. It holds
// ordinary text only.
const nonCanonicalResults = `results:
    - mission: m-2026-09-06-001
      round: 1
      created_at: "2026-09-06T10:00:00Z"
      author: bwk
      verdict: pass
      confidence: 0.9
      evidence:
        - name: 'Restored SLSA job: id-token:write + contents:write'
          status: pass
        - name: 'voxd.py has _TokenRedactFilter that strips ?token= from access log messages'
          status: pass
      prose: |
        permissions:
          id-token: write
          contents: write
`

// TestScrubFilesDeferring_LeavesRecordWithoutCredentialAsCommitted pins that
// the upgrade does not re-encode a committed record that holds nothing to
// remove, and that one holding a real credential is still rewritten.
func TestScrubFilesDeferring_LeavesRecordWithoutCredentialAsCommitted(t *testing.T) {
	p, repo, global := deferFixture(t)
	rel := ".punt-labs/ethos/missions/m-2026-09-06-001/results.yaml"
	writeTree(t, repo, map[string]string{rel: nonCanonicalResults})
	for i := 0; i < 2; i++ {
		res, _, err := ScrubFilesDeferring(context.Background(), p, global, []string{rel})
		require.NoError(t, err)
		assert.Empty(t, res.Changed)
		assert.Equal(t, nonCanonicalResults, readFileRel(t, repo, rel), "run %d", i+1)
	}

	leaky := strings.Replace(nonCanonicalResults, "status: pass\n      prose", "status: pass\n        - name: 'token=ghp_"+strings.Repeat("a", 36)+"'\n          status: pass\n      prose", 1)
	require.NotEqual(t, nonCanonicalResults, leaky)
	writeTree(t, repo, map[string]string{rel: leaky})
	res, _, err := ScrubFilesDeferring(context.Background(), p, global, []string{rel})
	require.NoError(t, err)
	assert.Equal(t, []string{rel}, res.Changed)
	got := readFileRel(t, repo, rel)
	assert.NotContains(t, got, "ghp_")
	assert.Contains(t, got, "id-token:write + contents:write")
	assert.Contains(t, got, "  id-token: write\n")
}
