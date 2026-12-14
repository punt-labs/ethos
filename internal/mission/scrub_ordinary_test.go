package mission

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/punt-labs/ethos/v4/internal/redact"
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

// TestScrubFilesDeferring_RedactsByShapeAndByName pins the upgrade policy
// (DES-080 amendment, PL-2173): over committed records it runs the full pass,
// so a credential matched by its shape (a ghp_ token) and one matched by its
// name (password: `hunter2`) are both removed, and nothing else changes in the
// text.
func TestScrubFilesDeferring_RedactsByShapeAndByName(t *testing.T) {
	p, repo, global := deferFixture(t)
	m := ".punt-labs/ethos/missions/" + deferMission + "/"
	ghp := "ghp_" + strings.Repeat("a", 36)
	b, err := yaml.Marshal(map[string]any{"mission_id": deferMission,
		"context": "pushed with " + ghp + " and password: `hunter2` via `id-token: write` ok"})
	require.NoError(t, err)
	writeTree(t, repo, map[string]string{m + "contract.yaml": string(b)})

	res, _, err := ScrubFilesDeferring(context.Background(), p, global, []string{m + "contract.yaml"})
	require.NoError(t, err)
	assert.Equal(t, []string{m + "contract.yaml"}, res.Changed)
	got := readFileRel(t, repo, m+"contract.yaml")
	assert.NotContains(t, got, ghp)
	assert.NotContains(t, got, "hunter2")
	assert.Contains(t, got, "pushed with [redacted-secret] and password: `[redacted-secret]` via `id-token: write` ok")

	res, _, err = ScrubFilesDeferring(context.Background(), p, global, []string{m + "contract.yaml"})
	require.NoError(t, err)
	assert.Empty(t, res.Changed, "a second run changes nothing")
}

// TestScrubFilesDeferring_KeepsEnforcedFieldsAtTheirMode is why the upgrade
// decodes the record before it patches: a tool grant that holds a
// credential-looking name (Bash(gh auth token:*)) is acted on and must stay,
// while the same text in prose is redacted. Only the decoded document knows
// which field a string is in.
func TestScrubFilesDeferring_KeepsEnforcedFieldsAtTheirMode(t *testing.T) {
	const grant = "Bash(gh auth token:*)"
	require.NotEqual(t, grant, redact.SecretsString(grant), "a raw-text pass would change the grant")

	p, repo, global := deferFixture(t)
	m := ".punt-labs/ethos/missions/" + deferMission + "/"
	ghp := "ghp_" + strings.Repeat("a", 36)
	c := Contract{
		MissionID: deferMission, Status: "open", Type: "implement", Leader: "claude", Worker: "bwk",
		Evaluator:       Evaluator{Handle: "mdm"},
		WriteSet:        []string{"internal/x.go"},
		SuccessCriteria: []string{"prose " + ghp + " here"},
		Tools:           []string{grant},
		Budget:          Budget{Rounds: 1},
		Context:         "ctx",
	}
	b, err := yaml.Marshal(c)
	require.NoError(t, err)
	writeTree(t, repo, map[string]string{m + "contract.yaml": string(b)})

	res, _, err := ScrubFilesDeferring(context.Background(), p, global, []string{m + "contract.yaml"})
	require.NoError(t, err)
	assert.Equal(t, []string{m + "contract.yaml"}, res.Changed)
	got := readFileRel(t, repo, m+"contract.yaml")
	assert.Contains(t, got, grant, "the tool grant keeps its text")
	assert.NotContains(t, got, ghp)
}

// TestScrubFilesDeferring_AnchorNameIsRedacted pins a credential that appears
// only in a YAML anchor name: expanding aliases drops the anchor, so the
// record has changed even though no value did.
func TestScrubFilesDeferring_AnchorNameIsRedacted(t *testing.T) {
	p, repo, global := deferFixture(t)
	rel := ".punt-labs/ethos/missions/" + deferMission + "/reflections.yaml"
	ghp := "ghp_" + strings.Repeat("a", 36)
	writeTree(t, repo, map[string]string{rel: "reflections:\n    - reason: &" + ghp + " fine\n"})
	res, _, err := ScrubFilesDeferring(context.Background(), p, global, []string{rel})
	require.NoError(t, err)
	assert.Equal(t, []string{rel}, res.Changed)
	assert.NotContains(t, readFileRel(t, repo, rel), ghp)
}

// TestScrubFilesDeferring_ValidatesUnchangedRecords: a record the redaction
// does not change is still judged by the writer's checks. One with a field this
// ethos does not know is reported as refused (a residual), and left as it was.
func TestScrubFilesDeferring_ValidatesUnchangedRecords(t *testing.T) {
	p, repo, global := deferFixture(t)
	rel := ".punt-labs/ethos/missions/m-2026-09-06-001/results.yaml"
	in := strings.Replace(nonCanonicalResults, "      prose: |", "      bogus_field: x\n      prose: |", 1)
	require.NotEqual(t, nonCanonicalResults, in)
	writeTree(t, repo, map[string]string{rel: in})
	res, _, err := ScrubFilesDeferring(context.Background(), p, global, []string{rel})
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrGuardRefused)
	assert.Equal(t, 1, res.Refused)
	assert.Empty(t, res.Changed)
	assert.Equal(t, in, readFileRel(t, repo, rel))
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
