//go:build linux || darwin

package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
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
	const crew = "name: crew\nmembers:\n  - identity: claude\n    role: helper\n"
	for _, tc := range []struct {
		name, config, team string
		files              map[string]string
	}{
		{"with active bundle", "active_bundle: foundation\nteam: engineering\n", "engineering", nil},
		{"without active bundle", "team: engineering\n", "engineering", nil},
		{"in the repository", "team: crew\n", "crew", map[string]string{
			"ethos/teams/crew.yaml":   crew,
			"ethos/roles/helper.yaml": "name: helper\n",
		}},
		{"a bundle of that name", "team: crew\n", "crew", map[string]string{
			"ethos-bundles/crew/teams/crew.yaml":   crew,
			"ethos-bundles/crew/roles/helper.yaml": "name: helper\n",
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, repo := setupTestEnv(t)
			writeRepoYAML(t, repo, tc.config)
			for name, body := range tc.files {
				writeSetupFile(t, filepath.Join(repo, ".punt-labs", filepath.FromSlash(name)), body)
			}

			stderr, err := runSetupAs(t, janeAnswers)
			require.NoError(t, err, "stderr: %s", stderr)

			assert.Contains(t, readRepoYAML(t, repo), "team: "+tc.team)
			assert.NotContains(t, stderr, "replaced:")
			assert.FileExists(t, filepath.Join(repo, ".punt-labs", "ethos", "identities", "jane.yaml"))
			assert.NoFileExists(t, filepath.Join(repo, ".punt-labs", "ethos", "teams", "foundation.yaml"))
			if tc.files == nil {
				assert.Contains(t, stderr, `team "engineering"`)
				assert.Contains(t, stderr, "--bundle")
				return
			}
			assert.FileExists(t, filepath.Join(repo, ".punt-labs", "ethos", "teams", "crew.yaml"))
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

// Email addresses and GitHub handles name one account whatever their case.
func TestSetup_RefusesSecondOwnerWhateverTheCase(t *testing.T) {
	for _, tc := range []struct{ name, second, want string }{
		{"email", "email: Jane@Example.com\n", "email"},
		{"github", "email: pat@example.com\ngithub: Jane-GH\n", "GitHub handle"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupTestEnv(t)
			stderr, err := runSetupAs(t, janeAnswers, "--solo")
			require.NoError(t, err, "stderr: %s", stderr)

			_, err = runSetupAs(t, "name: Pat\nhandle: pat\n"+tc.second, "--solo")
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
			assert.Contains(t, err.Error(), `identity "jane"`)
		})
	}
}

const bobAnswers = "name: Bob Roe\nhandle: bob\nemail: bob@example.com\n"

// The second developer's repository already holds its team: their setup adds
// one identity and needs nothing from the home bundle, repo-only included.
func TestSetup_SecondDeveloperInRepoOnlyRepository(t *testing.T) {
	home, repo := setupTestEnv(t)
	stderr, err := runSetupAs(t, janeAnswers)
	require.NoError(t, err, "stderr: %s", stderr)
	writeRepoYAML(t, repo, readRepoYAML(t, repo)+"resolution: repo-only\n")
	ethos := filepath.Join(repo, ".punt-labs", "ethos")
	before := treeOf(t, ethos)

	stderr, err = runSetupAs(t, bobAnswers)
	require.NoError(t, err, "stderr: %s", stderr)

	after := treeOf(t, ethos)
	var added []string
	for path, body := range after {
		old, ok := before[path]
		switch {
		case !ok:
			added = append(added, path)
		case path != ".vendor.yaml":
			assert.Equal(t, old, body, path)
		}
	}
	assert.Equal(t, []string{filepath.Join("identities", "bob.yaml")}, added)
	assert.Equal(t, treeOf(t, filepath.Join(home, ".punt-labs", "ethos", "identities"))["bob.yaml"],
		after[filepath.Join("identities", "bob.yaml")])
	matches, err := filepath.Glob(filepath.Join(ethos, "identities", "*.ext"))
	require.NoError(t, err)
	assert.Empty(t, matches)
}

// A repo-only repository takes no home content but the new developer's own
// identity: an attribute it lacks is an error, not a copy.
func TestSetup_RepoOnlyTakesNoHomeAttribute(t *testing.T) {
	home, repo := setupTestEnv(t)
	writeSetupFile(t, filepath.Join(home, ".punt-labs", "ethos", "writing-styles", "home-only.md"), "# Home only\n")
	stderr, err := runSetupAs(t, janeAnswers)
	require.NoError(t, err, "stderr: %s", stderr)
	writeRepoYAML(t, repo, readRepoYAML(t, repo)+"resolution: repo-only\n")
	ethos := filepath.Join(repo, ".punt-labs", "ethos")
	before := treeOf(t, ethos)

	_, err = runSetupAs(t, bobAnswers+"writing_style: home-only\n")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "home-only")
	assert.Contains(t, err.Error(), `run "ethos setup" again`)
	assert.Equal(t, before, treeOf(t, ethos))
}

// A second run changes no file in the repository.
func TestSetup_RerunLeavesTheRepositoryUnchanged(t *testing.T) {
	_, repo := setupTestEnv(t)
	stderr, err := runSetupAs(t, janeAnswers)
	require.NoError(t, err, "stderr: %s", stderr)
	manifest := filepath.Join(repo, ".punt-labs", "ethos", ".vendor.yaml")
	data, err := os.ReadFile(manifest)
	require.NoError(t, err)
	// An older timestamp makes a rewrite visible within the same second.
	old := regexp.MustCompile(`generated_at: .*`).ReplaceAll(data, []byte("generated_at: 2001-01-01T00:00:00Z"))
	require.NoError(t, os.WriteFile(manifest, old, 0o644))
	before := snapshotRepo(t, repo)

	stderr, err = runSetupAs(t, janeAnswers)
	require.NoError(t, err, "stderr: %s", stderr)

	assert.Equal(t, before, snapshotRepo(t, repo))
}

// A copy that stops part way says how to recover, and the next run completes it.
func TestSetup_RerunCompletesAPartialCopy(t *testing.T) {
	_, repo := setupTestEnv(t)
	ethos := filepath.Join(repo, ".punt-labs", "ethos")
	// A file where the talents directory goes stops the copy there.
	writeSetupFile(t, filepath.Join(ethos, "talents"), "")

	_, err := runSetupAs(t, janeAnswers)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "talents")
	assert.Contains(t, err.Error(), `run "ethos setup" again`)

	require.NoError(t, os.Remove(filepath.Join(ethos, "talents")))
	stderr, err := runSetupAs(t, janeAnswers)
	require.NoError(t, err, "stderr: %s", stderr)
	assert.FileExists(t, filepath.Join(ethos, "talents", "engineering.md"))
	assert.FileExists(t, filepath.Join(ethos, "roles", "product.yaml"))
}

func TestSetup_ReportsDroppedDefaultSkills(t *testing.T) {
	home, _ := setupTestEnv(t)
	manifest := filepath.Join(home, ".punt-labs", "ethos", "bundles", "foundation", "bundle.yaml")
	data, err := os.ReadFile(manifest)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(manifest, append(data, "\ndefault_skills:\n  - mission\n"...), 0o644))

	stderr, err := runSetupAs(t, janeAnswers)
	require.NoError(t, err, "stderr: %s", stderr)

	assert.Contains(t, stderr, `bundle "foundation" default_skills (mission) are not applied`)
}
