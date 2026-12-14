package hook

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSkippedPublicationIsInTheResultNotOnlyOnStderr: a caller that is not the
// pre-commit seal archives and publishes nothing when a staged copy would
// change. The refusal is in the result's Notice, so close, abandon, correct and
// their JSON and MCP responses carry it; stderr alone reaches none of them.
func TestSkippedPublicationIsInTheResultNotOnlyOnStderr(t *testing.T) {
	f := newBlockFixture(t)
	f.stageIndexOnly(t, "elsewhere", addressRow(10))
	var diag bytes.Buffer
	old := sealDiag
	sealDiag = &diag
	t.Cleanup(func() { sealDiag = old })

	res, err := SealRepoWithPolicy(f.p, f.now, SealOptions{StartDate: func(string) string { return "2026-11-04" }})

	require.NoError(t, err)
	assert.Contains(t, res.Notice(), "publication skipped")
	assert.Contains(t, res.Notice(), "git rm --cached -f --", "and names the command that unstages it")
	assert.Empty(t, diag.String(), "the notice is shown once, by whoever shows the result")
}
