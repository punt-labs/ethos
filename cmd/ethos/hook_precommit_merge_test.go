//go:build linux || darwin

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/gitenv"
	"github.com/punt-labs/ethos/v4/internal/provenance"
)

// stoppedMergeCLI leaves a checkout on a branch whose merge of another branch
// stopped on a CHANGELOG.md conflict, resolved and staged, with the installed
// pre-commit hook in place. The merged branch carries a publication manifest
// that a later source change made stale. The stopped branch commits the own
// files before the merge. It returns that manifest's path.
func stoppedMergeCLI(t *testing.T, own ...string) (*cliSubprocessEnv, string) {
	t.Helper()
	se, base, id := publicationFixtureCLI(t)
	stdout, stderr, exit := runCLI(t, se, "mission", "publish", id, "--base", base, "--json")
	require.Equal(t, 0, exit, stderr)
	var output struct {
		Receipt provenance.Receipt `json:"receipt"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &output))
	publicationGitCLI(t, se, "commit", "-m", "publication")
	commitFileCLI(t, se, "source.txt", "later source\n")
	commitFileCLI(t, se, "CHANGELOG.md", "merged side\n")

	publicationGitCLI(t, se, "checkout", "-b", "topic", base)
	commitFileCLI(t, se, "CHANGELOG.md", "topic side\n")
	for _, name := range own {
		commitFileCLI(t, se, name, "this branch's record\n")
	}
	_, err := gitenv.OutputEnv(se.repo, "git", se.env, "merge", "feature")
	require.Error(t, err, "the merge must stop on the conflict")
	writeFileCLI(t, se, "CHANGELOG.md", "both sides\n")
	publicationGitCLI(t, se, "add", "CHANGELOG.md")
	installHooksCLI(t, se)
	return se, output.Receipt.Manifest
}

func writeFileCLI(t *testing.T, se *cliSubprocessEnv, name, content string) {
	t.Helper()
	path := filepath.Join(se.repo, filepath.FromSlash(name))
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
}

func commitFileCLI(t *testing.T, se *cliSubprocessEnv, name, content string) {
	t.Helper()
	writeFileCLI(t, se, name, content)
	publicationGitCLI(t, se, "add", name)
	publicationGitCLI(t, se, "commit", "-m", "change "+name)
}

// installHooksCLI installs the real product hooks, with the test binary as
// ethos on PATH.
func installHooksCLI(t *testing.T, se *cliSubprocessEnv) {
	t.Helper()
	bin := t.TempDir()
	require.NoError(t, os.Symlink(ethosBinary, filepath.Join(bin, "ethos")))
	for i, entry := range se.env {
		if strings.HasPrefix(entry, "PATH=") {
			se.env[i] = "PATH=" + bin + string(os.PathListSeparator) + strings.TrimPrefix(entry, "PATH=")
		}
	}
	_, stderr, exit := runCLI(t, se, "enable", "--scope", "project", "--json")
	require.Equal(t, 0, exit, stderr)
}

// commitCLI commits through the installed hooks and returns their stderr.
func commitCLI(se *cliSubprocessEnv) (string, error) {
	var stderr bytes.Buffer
	_, err := gitenv.Run(gitenv.Spec{Git: "git", Dir: se.repo, Env: se.env, Args: []string{"commit", "-m", "commit under test"}, Stderr: &stderr})
	return stderr.String(), err
}

// staleManifestCLI stages a copy of a committed or staged manifest that names
// a source blob the index does not hold, as this branch's own publication.
func staleManifestCLI(t *testing.T, se *cliSubprocessEnv, from string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(se.repo, filepath.FromSlash(from)))
	require.NoError(t, err)
	m, err := provenance.Decode(from, data)
	require.NoError(t, err)
	require.NotEmpty(t, m.Sources)
	m.Sources[0].Blob = strings.Repeat("1", 40)
	name, encoded, err := provenance.Encode(*m)
	require.NoError(t, err)
	writeFileCLI(t, se, name, string(encoded))
	publicationGitCLI(t, se, "add", name)
}

func TestHookPreCommitConflictResolvedMergeCommits(t *testing.T) {
	se, manifest := stoppedMergeCLI(t)
	stderr, err := commitCLI(se)
	require.NoError(t, err, stderr)
	assert.Len(t, strings.Fields(publicationGitCLI(t, se, "rev-list", "--parents", "-n", "1", "HEAD")), 3)
	assert.Contains(t, publicationGitCLI(t, se, "ls-tree", "-r", "--name-only", "HEAD"), manifest)
}

func TestHookPreCommitMergeRefusesStaleOwnManifest(t *testing.T) {
	se, manifest := stoppedMergeCLI(t)
	staleManifestCLI(t, se, manifest)
	stderr, err := commitCLI(se)
	require.Error(t, err)
	assert.Contains(t, stderr, "source blob mismatch for source.txt")
}

func TestHookPreCommitMergeRefusesAlteredMergedManifest(t *testing.T) {
	se, manifest := stoppedMergeCLI(t)
	writeFileCLI(t, se, manifest, "altered in the resolution\n")
	publicationGitCLI(t, se, "add", manifest)
	stderr, err := commitCLI(se)
	require.Error(t, err)
	assert.Contains(t, stderr, "manifest content hash mismatch")
}

func TestHookPreCommitMergeRefusesAlteredMergedRecord(t *testing.T) {
	se, _ := stoppedMergeCLI(t)
	name := ".punt-labs/ethos/missions/m-2026-11-04-001/contract.yaml"
	writeFileCLI(t, se, name, "altered in the resolution\n")
	publicationGitCLI(t, se, "add", name)
	stderr, err := commitCLI(se)
	require.Error(t, err)
	assert.Contains(t, stderr, "required record altered: "+name)
}

func TestHookPreCommitMergeRefusesAddedRecord(t *testing.T) {
	for _, rel := range []string{"results.yaml", "delegations/d-two/record.yaml"} {
		t.Run(rel, func(t *testing.T) {
			se, _ := stoppedMergeCLI(t)
			name := ".punt-labs/ethos/missions/m-2026-11-04-001/" + rel
			writeFileCLI(t, se, name, "added in the resolution\n")
			publicationGitCLI(t, se, "add", name)
			stderr, err := commitCLI(se)
			require.Error(t, err)
			assert.Contains(t, stderr, "record omitted from inventory: "+name)
		})
	}
}

func TestHookPreCommitMergeCommitsOwnEarlierRecord(t *testing.T) {
	name := ".punt-labs/ethos/missions/m-2026-11-04-001/delegations/d-two/record.yaml"
	se, _ := stoppedMergeCLI(t, name)
	stderr, err := commitCLI(se)
	require.NoError(t, err, stderr)
	assert.Contains(t, publicationGitCLI(t, se, "ls-tree", "-r", "--name-only", "HEAD"), name)
}

func TestHookPreCommitRefusesEmptyMergeHead(t *testing.T) {
	se, base, id := publicationFixtureCLI(t)
	_, stderr, exit := runCLI(t, se, "mission", "publish", id, "--base", base, "--json")
	require.Equal(t, 0, exit, stderr)
	publicationGitCLI(t, se, "commit", "-m", "publication")
	publicationGitCLI(t, se, "tag", "MERGE_HEAD")
	publicationGitCLI(t, se, "reset", "--soft", "HEAD^")
	writeFileCLI(t, se, "source.txt", "changed after publication\n")
	publicationGitCLI(t, se, "add", "source.txt")
	installHooksCLI(t, se)
	path := publicationGitCLI(t, se, "rev-parse", "--path-format=absolute", "--git-path", "MERGE_HEAD")
	require.NoError(t, os.WriteFile(path, nil, 0o600))
	out, err := commitCLI(se)
	require.Error(t, err)
	assert.Contains(t, out, "MERGE_HEAD holds no object id")
}

func TestHookPreCommitRefusesStaleOwnManifest(t *testing.T) {
	se, base, id := publicationFixtureCLI(t)
	stdout, stderr, exit := runCLI(t, se, "mission", "publish", id, "--base", base, "--json")
	require.Equal(t, 0, exit, stderr)
	var output struct {
		Receipt provenance.Receipt `json:"receipt"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &output))
	installHooksCLI(t, se)
	writeFileCLI(t, se, "source.txt", "changed after publication\n")
	publicationGitCLI(t, se, "add", "source.txt")
	out, err := commitCLI(se)
	require.Error(t, err)
	assert.Contains(t, out, "source blob mismatch for source.txt")
}
