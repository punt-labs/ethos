//go:build linux || darwin

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/provenance"
)

// checkFixtureCLI returns a bare scratch repository, as CI sees a consumer's
// checkout, and the base commit.
func checkFixtureCLI(t *testing.T) (*cliSubprocessEnv, string) {
	t.Helper()
	require.NotEmpty(t, ethosBinary, "check acceptance requires the actual CLI")
	se := &cliSubprocessEnv{home: t.TempDir(), repo: t.TempDir()}
	se.env = []string{"HOME=" + se.home, "PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_SYSTEM=" + os.DevNull}
	publicationGitCLI(t, se, "init", "-b", "main")
	publicationGitCLI(t, se, "config", "user.name", "Fixture")
	publicationGitCLI(t, se, "config", "user.email", "fixture@example.invalid")
	checkCommitCLI(t, se, "source.go", "base")
	return se, publicationGitCLI(t, se, "rev-parse", "HEAD")
}

func checkCommitCLI(t *testing.T, se *cliSubprocessEnv, name, message string) {
	t.Helper()
	p := filepath.Join(se.repo, filepath.FromSlash(name))
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o700))
	require.NoError(t, os.WriteFile(p, []byte(message+"\n"), 0o600))
	publicationGitCLI(t, se, "add", name)
	publicationGitCLI(t, se, "commit", "-m", message)
}

func TestProvenanceCheckCLI(t *testing.T) {
	se, base := checkFixtureCLI(t)
	checkCommitCLI(t, se, "source.go", "change code")

	stdout, stderr, exit := runCLI(t, se, "provenance", "check", "--base", base)
	require.Equal(t, 1, exit, stdout+stderr)
	assert.Contains(t, stderr, "source.go")
	assert.Contains(t, stderr, "ethos mission publish <id>...")
	assert.Contains(t, stderr, "ethos provenance message <head>")
	assert.Contains(t, stderr, "Ethos-Provenance-Exempt: <reason>")

	stdout, stderr, exit = runCLI(t, se, "provenance", "check", "--base", base, "--json")
	require.Equal(t, 1, exit, stderr)
	var got provenance.CheckResult
	require.NoError(t, json.Unmarshal([]byte(stdout), &got))
	assert.False(t, got.Passed)
	assert.Equal(t, []string{"source.go"}, got.CodePaths)

	manifest := provenance.Directory + "fixture.yaml"
	checkCommitCLI(t, se, manifest, "publish")
	stdout, stderr, exit = runCLI(t, se, "provenance", "check", "--base", base)
	require.Equal(t, 0, exit, stderr)
	assert.Contains(t, stdout, manifest)

	stdout, stderr, exit = runCLI(t, se, "provenance", "check", "--base", base, "--json")
	require.Equal(t, 0, exit, stderr)
	require.NoError(t, json.Unmarshal([]byte(stdout), &got))
	assert.True(t, got.Passed)
	assert.Equal(t, []string{manifest}, got.Manifests)
}

func TestProvenanceCheckCLIPrintsExemption(t *testing.T) {
	se, base := checkFixtureCLI(t)
	checkCommitCLI(t, se, "source.go", "chore: bump\n\nEthos-Provenance-Exempt: dependency bump")
	stdout, stderr, exit := runCLI(t, se, "provenance", "check", "--base", base)
	require.Equal(t, 0, exit, stderr)
	assert.Contains(t, stdout, "Exempt: dependency bump")
}

func TestProvenanceCheckCLIDocsOnly(t *testing.T) {
	se, base := checkFixtureCLI(t)
	checkCommitCLI(t, se, "docs/guide.txt", "docs")
	stdout, stderr, exit := runCLI(t, se, "provenance", "check", "--base", base)
	require.Equal(t, 0, exit, stderr)
	assert.Contains(t, stdout, "no code changed")
}

func TestProvenanceCheckCLIUsage(t *testing.T) {
	se, _ := checkFixtureCLI(t)
	_, stderr, exit := runCLI(t, se, "provenance", "check")
	assert.Equal(t, 2, exit, stderr)
	_, stderr, exit = runCLI(t, se, "provenance", "check", "--base", "no-such-ref")
	assert.Equal(t, 1, exit, stderr)
}

func TestProvenanceCheckCLIMergedMain(t *testing.T) {
	se, base := checkFixtureCLI(t)
	publicationGitCLI(t, se, "checkout", "-b", "feature")
	publicationGitCLI(t, se, "checkout", "main")
	manifest := provenance.Directory + "other-pr.yaml"
	checkCommitCLI(t, se, manifest, "other change\n\nEthos-Provenance-Exempt: other PR's reason")
	publicationGitCLI(t, se, "checkout", "feature")
	checkCommitCLI(t, se, "feature.go", "feature")
	publicationGitCLI(t, se, "merge", "--no-edit", "main")

	stdout, stderr, exit := runCLI(t, se, "provenance", "check", "--base", base)
	require.Equal(t, 1, exit, stdout+stderr)
	assert.Contains(t, stderr, "older than history merged into HEAD")

	stdout, stderr, exit = runCLI(t, se, "provenance", "check", "--base", "main")
	require.Equal(t, 1, exit, stdout+stderr)
	assert.Contains(t, stderr, "feature.go")
}

func TestProvenanceCheckCLINoCommits(t *testing.T) {
	se, base := checkFixtureCLI(t)
	stdout, stderr, exit := runCLI(t, se, "provenance", "check", "--base", base)
	require.Equal(t, 0, exit, stderr)
	assert.Contains(t, stdout, "HEAD has no commits beyond the base")
	assert.NotContains(t, stdout, "no code changed")
}

func TestProvenanceCheckCLIRenamedManifest(t *testing.T) {
	se, _ := checkFixtureCLI(t)
	old := provenance.Directory + "old.yaml"
	checkCommitCLI(t, se, old, "earlier publication")
	base := publicationGitCLI(t, se, "rev-parse", "HEAD")
	publicationGitCLI(t, se, "mv", old, provenance.Directory+"moved.yaml")
	checkCommitCLI(t, se, "source.go", "change code")

	stdout, stderr, exit := runCLI(t, se, "provenance", "check", "--base", base)
	require.Equal(t, 1, exit, stdout+stderr)
	assert.Contains(t, stderr, "deleted or renamed: "+old)
}
