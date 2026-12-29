//go:build linux || darwin

package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const janeAnswers = "name: Jane Doe\nhandle: jane\nemail: jane@example.com\ngithub: jane-gh\n"

// runSetupAs writes the answers outside the repository and runs setup.
func runSetupAs(t *testing.T, answers string, args ...string) (string, error) {
	t.Helper()
	setupBundle, setupSolo, setupFile = "foundation", false, ""
	setupCmd.Flags().Lookup("bundle").Changed = false
	path := filepath.Join(t.TempDir(), "answers.yaml")
	writeSetupFile(t, path, answers)
	_, stderr, err := execHandler(t, append([]string{"setup", "--file", path}, args...)...)
	return stderr, err
}

// treeOf maps every file under root to its content.
func treeOf(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	require.NoError(t, filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		out[rel] = string(data)
		return err
	}))
	return out
}

func TestSetup_CopiesNoExtensionFiles(t *testing.T) {
	for _, solo := range []string{"--solo=false", "--solo"} {
		t.Run(solo, func(t *testing.T) {
			home, repo := setupTestEnv(t)
			ids := filepath.Join(home, ".punt-labs", "ethos", "identities")
			writeSetupFile(t, filepath.Join(ids, "jane.ext", "beadle.yaml"), "address: jane@example.com\n")
			writeSetupFile(t, filepath.Join(ids, "claude.ext", "vox.yaml"), "voice: matilda\n")

			stderr, err := runSetupAs(t, janeAnswers, solo)
			require.NoError(t, err, "stderr: %s", stderr)

			for path := range treeOf(t, repo) {
				assert.NotContains(t, path, ".ext"+string(filepath.Separator))
			}
			matches, err := filepath.Glob(filepath.Join(repo, ".punt-labs", "ethos", "identities", "*.ext"))
			require.NoError(t, err)
			assert.Empty(t, matches)
			assert.FileExists(t, filepath.Join(repo, ".punt-labs", "ethos", "identities", "jane.yaml"))
		})
	}
}

// A credential in a home extension file is not setup's to read: the file
// never enters the repository.
func TestSetup_CredentialInHomeExtensionDoesNotStopSetup(t *testing.T) {
	home, _ := setupTestEnv(t)
	writeSetupFile(t, filepath.Join(home, ".punt-labs", "ethos", "identities", "claude.ext", "biff.yaml"), "relay_token: hunter2\n")

	stderr, err := runSetupAs(t, janeAnswers)
	require.NoError(t, err, "stderr: %s", stderr)
}

func writeRepoYAML(t *testing.T, repo, body string) {
	t.Helper()
	writeSetupFile(t, filepath.Join(repo, ".punt-labs", "ethos.yaml"), body)
}

func readRepoYAML(t *testing.T, repo string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repo, ".punt-labs", "ethos.yaml"))
	require.NoError(t, err)
	return string(data)
}

// A team: the user wrote is theirs. Without --bundle setup keeps it, whether
// or not it can copy that team.
func TestSetup_KeepsConfiguredTeam(t *testing.T) {
	for _, tc := range []struct{ name, config string }{
		{"with active bundle", "active_bundle: foundation\nteam: engineering\n"},
		{"without active bundle", "team: engineering\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, repo := setupTestEnv(t)
			writeRepoYAML(t, repo, tc.config)

			stderr, err := runSetupAs(t, janeAnswers)
			require.NoError(t, err, "stderr: %s", stderr)

			assert.Contains(t, readRepoYAML(t, repo), "team: engineering")
			assert.Contains(t, stderr, `team "engineering"`)
			assert.Contains(t, stderr, "--bundle")
			assert.FileExists(t, filepath.Join(repo, ".punt-labs", "ethos", "identities", "jane.yaml"))
			assert.NoFileExists(t, filepath.Join(repo, ".punt-labs", "ethos", "teams", "foundation.yaml"))
		})
	}
}

func TestSetup_BundleFlagSaysWhichTeamItReplaced(t *testing.T) {
	_, repo := setupTestEnv(t)
	writeRepoYAML(t, repo, "team: engineering\n")

	stderr, err := runSetupAs(t, janeAnswers, "--bundle", "foundation")
	require.NoError(t, err, "stderr: %s", stderr)

	assert.Contains(t, readRepoYAML(t, repo), "team: foundation")
	assert.Contains(t, stderr, `replaced: team "engineering" with "foundation"`)
}

// A submodule at .punt-labs/ethos is another repository: setup writes nothing
// into it, checked out or not.
func TestSetup_WritesNothingIntoLegacySubmodule(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files map[string]string
	}{
		{"not checked out", nil},
		{"checked out", map[string]string{".git": "gitdir: ../../.git/modules/ethos\n", "README.md": "team\n"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, repo := setupTestEnv(t)
			sub := filepath.Join(repo, ".punt-labs", "ethos")
			require.NoError(t, os.MkdirAll(sub, 0o755))
			for name, body := range tc.files {
				writeSetupFile(t, filepath.Join(sub, name), body)
			}
			writeGitmodulesLegacy(t, repo, "git@github.com:punt-labs/team.git")
			before := treeOf(t, sub)

			stderr, err := runSetupAs(t, janeAnswers)
			require.NoError(t, err, "stderr: %s", stderr)

			assert.Equal(t, before, treeOf(t, sub))
			entries, err := os.ReadDir(sub)
			require.NoError(t, err)
			assert.Len(t, entries, len(tc.files))
			assert.Contains(t, stderr, "skipped: copying into .punt-labs/ethos")
			assert.NotContains(t, readRepoYAML(t, repo), "team:")
		})
	}
}
