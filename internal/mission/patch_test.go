package mission

import (
	"context"
	"strings"
	"testing"

	"github.com/punt-labs/ethos/v4/internal/redact"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// SecretToken is what the redactor writes in place of a credential.
const SecretToken = redact.SecretToken

var patchGHP = "ghp_" + strings.Repeat("a", 36)

// TestPatchYAMLDoc_OnlyTheCredentialChanges: the output is the input with the
// credential's bytes replaced and nothing else, whatever the quoting, comments
// and spacing around it.
func TestPatchYAMLDoc_OnlyTheCredentialChanges(t *testing.T) {
	const tok = SecretToken
	tests := []struct{ name, in, want string }{
		{"plain with comments and odd spacing",
			"# head " + "\nmission_id:   m-1   # id\ncontext:   pushed with " + patchGHP + " ok   # why\nz:  1\n",
			"# head " + "\nmission_id:   m-1   # id\ncontext:   pushed with " + tok + " ok   # why\nz:  1\n"},
		{"plain value that is only the token",
			"note: " + patchGHP + "\nz: 1\n",
			"note: '" + tok + "'\nz: 1\n"},
		{"double quoted with escapes",
			"a:   \"tab\\there \\u00e9 " + patchGHP + " \\\"q\\\"\"   # c\n",
			"a:   \"tab\\there \\u00e9 " + tok + " \\\"q\\\"\"   # c\n"},
		{"single quoted with an escaped quote",
			"a: 'it''s " + patchGHP + " ok'\nb:    'keep'\n",
			"a: 'it''s " + tok + " ok'\nb:    'keep'\n"},
		{"literal block keeps indentation and neighbours",
			"p: |\n    line one\n      " + patchGHP + " two\n\n    three\nq:   \"x\"\n",
			"p: |\n    line one\n      " + tok + " two\n\n    three\nq:   \"x\"\n"},
		{"folded block, one line",
			"p: >-\n  see " + patchGHP + "\nq: 'x'\n",
			"p: >-\n  see " + tok + "\nq: 'x'\n"},
		{"flow mapping",
			"m: { a: \"x " + patchGHP + "\",   b:  2 }\n",
			"m: { a: \"x " + tok + "\",   b:  2 }\n"},
		{"credential key, plain value",
			"password:    hunter2   # keep\nz: 'q'\n",
			"password:    '" + tok + "'   # keep\nz: 'q'\n"},
		{"credential key, quoted value",
			"password: \"hunter2\"\nz: 'q'\n",
			"password: \"" + tok + "\"\nz: 'q'\n"},
		{"token in a comment",
			"a: 1  # see " + patchGHP + " here\nb: \"2\"\n",
			"a: 1  # see " + tok + " here\nb: \"2\"\n"},
		{"two credentials in one value",
			"a: \"" + patchGHP + " and " + patchGHP + "\"\n",
			"a: \"" + tok + " and " + tok + "\"\n"},
	}
	r := PathRedactor{}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, changed, patched, err := patchYAMLDoc(r.Content, r.Path, nil, []byte(tt.in))
			require.NoError(t, err)
			assert.True(t, changed)
			assert.True(t, patched, "the document should be patched, not re-encoded")
			assert.Equal(t, tt.want, string(out))
			again, changed, _, err := patchYAMLDoc(r.Content, r.Path, nil, out)
			require.NoError(t, err)
			assert.False(t, changed, "a second run changes nothing")
			assert.Equal(t, string(out), string(again))
		})
	}
}

// TestPatchYAMLDoc_FallsBackToReencoding: what cannot be patched provably is
// re-encoded, and the credential is still gone. Each case names why.
func TestPatchYAMLDoc_FallsBackToReencoding(t *testing.T) {
	tests := []struct{ name, in, gone string }{
		{"anchor and alias", "a: &x \"" + patchGHP + "\"\nb: *x\n", patchGHP},
		{"credential key holding a list", "tokens:\n  - one\n  - two\nz: 1\n", "one"},
		{"multi-line plain scalar", "a: first\n  second " + patchGHP + "\nz: 1\n", patchGHP},
		{"folded block that joins lines", "p: >\n  one\n  two " + patchGHP + "\nz: 1\n", patchGHP},
		{"explicit tag", "a: !!str " + patchGHP + "\n", patchGHP},
	}
	r := PathRedactor{}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, changed, patched, err := patchYAMLDoc(r.Content, r.Path, nil, []byte(tt.in))
			require.NoError(t, err)
			assert.True(t, changed)
			assert.False(t, patched)
			assert.NotContains(t, string(out), tt.gone)
		})
	}
}

// TestPatchJSONLines_OnlyTheCredentialChanges patches inside the string
// literal: spacing, key order, escapes and the other lines are untouched.
func TestPatchJSONLines_OnlyTheCredentialChanges(t *testing.T) {
	in := "{\"id\": \"m-1\",  \"text\":\"caf\\u00e9 a\\/b " + patchGHP + " \\\"q\\\"\" , \"n\": 1.50}\n" +
		"{\"id\":\"m-2\"}\n" +
		"{\"id\":\"m-3\",\"password\":\"hunter2\"}\n"
	want := "{\"id\": \"m-1\",  \"text\":\"caf\\u00e9 a\\/b " + SecretToken + " \\\"q\\\"\" , \"n\": 1.50}\n" +
		"{\"id\":\"m-2\"}\n" +
		"{\"id\":\"m-3\",\"password\":\"" + SecretToken + "\"}\n"
	r := PathRedactor{}
	out, changed, err := patchJSONLines(r.Content, r.Path, nil, []byte(in))
	require.NoError(t, err)
	assert.True(t, changed)
	assert.Equal(t, want, string(out))
	again, changed, err := patchJSONLines(r.Content, r.Path, nil, out)
	require.NoError(t, err)
	assert.False(t, changed)
	assert.Equal(t, string(out), string(again))
}

// TestScrubFilesDeferring_PatchesOnlyTheCredential runs the patch through the
// upgrade entry point: a committed record with quotes, comments and odd
// spacing comes back with only the token bytes replaced, and a second run
// changes nothing.
func TestScrubFilesDeferring_PatchesOnlyTheCredential(t *testing.T) {
	p, repo, global := deferFixture(t)
	m := ".punt-labs/ethos/missions/" + deferMission + "/"
	in := "# a committed record\nresults:\n    - mission:   " + deferMission + "   # id\n      round: 1\n" +
		"      author: 'bwk'\n      prose:  \"pushed with " + patchGHP + " ok\"   # note\n      verdict: pass\n" +
		"      evidence:\n        - name: 'it''s fine'\n          status: pass\n"
	want := strings.Replace(in, patchGHP, SecretToken, 1)
	trace := "{\"id\": \"" + deferMission + "\",  \"success_criteria\":[\"token=" + patchGHP + "\"]}\n"
	traceWant := strings.Replace(trace, patchGHP, SecretToken, 1)
	traceWant = strings.Replace(traceWant, "token="+SecretToken, "token="+SecretToken, 1)
	writeTree(t, repo, map[string]string{
		m + "results.yaml":                in,
		".punt-labs/ethos/missions.jsonl": trace,
	})
	rels := []string{m + "results.yaml", ".punt-labs/ethos/missions.jsonl"}

	res, _, err := ScrubFilesDeferring(context.Background(), p, global, rels)
	require.NoError(t, err)
	assert.ElementsMatch(t, rels, res.Changed)
	assert.Equal(t, want, readFileRel(t, repo, m+"results.yaml"))
	assert.Equal(t, traceWant, readFileRel(t, repo, ".punt-labs/ethos/missions.jsonl"))

	res, _, err = ScrubFilesDeferring(context.Background(), p, global, rels)
	require.NoError(t, err)
	assert.Empty(t, res.Changed)
	assert.Equal(t, want, readFileRel(t, repo, m+"results.yaml"))
}
