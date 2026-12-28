//go:build linux || darwin

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/provenance"
)

// runProvenanceCheckInProcess runs the check handler in this process, in the
// fixture repository, and returns what it printed and its error. The
// subprocess tests in provenance_check_test.go prove the real entry point;
// these count toward the package's statement coverage.
func runProvenanceCheckInProcess(t *testing.T, se *cliSubprocessEnv, base string, asJSON bool) (string, error) {
	t.Helper()
	t.Setenv("HOME", se.home)
	t.Chdir(se.repo)
	previous := jsonOutput
	jsonOutput = asJSON
	t.Cleanup(func() { jsonOutput = previous })
	var out bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&out)
	cmd.SetContext(context.Background())
	err := runProvenanceCheck(cmd, base)
	return out.String(), err
}

func TestRunProvenanceCheck_CodeWithoutManifestFails(t *testing.T) {
	se, base := checkFixtureCLI(t)
	checkCommitCLI(t, se, "source.go", "change code")

	out, err := runProvenanceCheckInProcess(t, se, base, false)
	require.Error(t, err)
	assert.Empty(t, out)
	assert.Contains(t, err.Error(), "source.go")
	assert.Contains(t, err.Error(), "ethos mission publish <id>...")
	assert.Contains(t, err.Error(), provenance.ExemptTrailer+": <reason>")

	out, err = runProvenanceCheckInProcess(t, se, base, true)
	require.Error(t, err)
	var got provenance.CheckResult
	require.NoError(t, json.Unmarshal([]byte(out), &got))
	assert.False(t, got.Passed)
	assert.Equal(t, []string{"source.go"}, got.CodePaths)
}

func TestRunProvenanceCheck_PassesAndSaysWhy(t *testing.T) {
	manifest := provenance.Directory + "fixture.yaml"
	for _, c := range []struct {
		name, path, message, want string
	}{
		{"manifest", manifest, "publish", "Manifest added: " + manifest},
		{"exempt", "other.go", "chore: bump\n\n" + provenance.ExemptTrailer + ": dependency bump", "Exempt: dependency bump"},
		{"docs only", "docs/guide.txt", "docs", "Passed: no code changed"},
	} {
		t.Run(c.name, func(t *testing.T) {
			se, base := checkFixtureCLI(t)
			checkCommitCLI(t, se, c.path, c.message)
			out, err := runProvenanceCheckInProcess(t, se, base, false)
			require.NoError(t, err)
			assert.Contains(t, out, c.want)
		})
	}
}

func TestRunProvenanceCheck_UnknownBaseFails(t *testing.T) {
	se, _ := checkFixtureCLI(t)
	_, err := runProvenanceCheckInProcess(t, se, "no-such-ref", false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "provenance check:")
}

func TestRunProvenanceCheck_NoCommitsSaysSo(t *testing.T) {
	se, base := checkFixtureCLI(t)
	out, err := runProvenanceCheckInProcess(t, se, base, false)
	require.NoError(t, err)
	assert.Equal(t, "Passed: HEAD has no commits beyond the base\n", out)
}

func TestRunProvenanceCheck_DeletedManifestIsNamed(t *testing.T) {
	se, _ := checkFixtureCLI(t)
	old := provenance.Directory + "old.yaml"
	checkCommitCLI(t, se, old, "earlier publication")
	base := publicationGitCLI(t, se, "rev-parse", "HEAD")
	publicationGitCLI(t, se, "rm", "-q", old)
	checkCommitCLI(t, se, "source.go", "change code")

	_, err := runProvenanceCheckInProcess(t, se, base, false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "deleted or renamed: "+old)
}
