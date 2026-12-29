//go:build linux || darwin

package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/punt-labs/ethos/v4/internal/layout"
	"github.com/punt-labs/ethos/v4/internal/seed"
	"github.com/punt-labs/ethos/v4/internal/vendor"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// snapshotRepo maps everything in the repository but .git to its content, so
// that a new empty directory shows as a change too.
func snapshotRepo(t *testing.T, repo string) map[string]string {
	t.Helper()
	out := map[string]string{}
	require.NoError(t, filepath.WalkDir(repo, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(repo, path)
		if err != nil {
			return err
		}
		if d.IsDir() {
			if rel == ".git" {
				return filepath.SkipDir
			}
			out[rel+"/"] = ""
			return nil
		}
		data, err := os.ReadFile(path)
		out[rel] = string(data)
		return err
	}))
	return out
}

// assertRefused runs setup, expects an error naming every want, and expects
// the repository to be as it was.
func assertRefused(t *testing.T, repo, answers string, args []string, want ...string) {
	t.Helper()
	before := snapshotRepo(t, repo)
	stderr, err := runSetupAs(t, answers, args...)
	require.Error(t, err, "stderr: %s", stderr)
	for _, w := range want {
		assert.Contains(t, err.Error(), w)
	}
	assert.Equal(t, before, snapshotRepo(t, repo))
}

func mustSetup(t *testing.T, answers string, args ...string) string {
	t.Helper()
	stderr, err := runSetupAs(t, answers, args...)
	require.NoError(t, err, "stderr: %s", stderr)
	return stderr
}

func addRepoYAML(t *testing.T, repo, line string) {
	t.Helper()
	writeRepoYAML(t, repo, readRepoYAML(t, repo)+line)
}

// seededHome is a second developer's home, seeded and empty of identities.
func seededHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	_, err := seed.Seed(filepath.Join(home, ".punt-labs", "ethos"), filepath.Join(home, ".claude", "skills"), false)
	require.NoError(t, err)
	return home
}

// repoOnlyAfterJane sets jane up, then turns on repo-only.
func repoOnlyAfterJane(t *testing.T) (home, repo, ethos string) {
	t.Helper()
	home, repo = setupTestEnv(t)
	mustSetup(t, janeAnswers)
	addRepoYAML(t, repo, "resolution: repo-only\n")
	return home, repo, filepath.Join(repo, ".punt-labs", "ethos")
}

// Setup adds to a manifest `ethos vendor` wrote; it removes nothing from it.
func TestSetup_KeepsVendorManifestEntries(t *testing.T) {
	for _, tc := range []struct{ name, answers string }{
		{"first developer", janeAnswers},
		{"second developer", bobAnswers},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, repo := setupTestEnv(t)
			ethos := filepath.Join(repo, ".punt-labs", "ethos")
			if tc.answers == bobAnswers {
				mustSetup(t, janeAnswers)
			}
			writeSetupFile(t, filepath.Join(ethos, "identities", "zed.yaml"), "name: Zed\nhandle: zed\nkind: agent\n")
			writeSetupFile(t, filepath.Join(ethos, "identities", "zed.ext", "beadle.yaml"), "address: z@example.com\n")
			writeSetupFile(t, filepath.Join(ethos, ".vendor.yaml"),
				"version: 1\nseeds: [zed]\nidentities:\n  - handle: zed\n    ext: [beadle.yaml]\n")

			mustSetup(t, tc.answers)

			m, err := vendor.LoadManifest(ethos)
			require.NoError(t, err)
			assert.Contains(t, m.Seeds, "zed")
			assert.Equal(t, []string{"beadle.yaml"}, m.RequiredExt()["zed"])
			assert.Contains(t, m.Handles(), "claude")
		})
	}
}

func TestSetup_UnreadableManifestStopsBeforeAnyWrite(t *testing.T) {
	for _, body := range []string{"version: 99\n", "version: [\n"} {
		_, repo := setupTestEnv(t)
		writeSetupFile(t, filepath.Join(repo, ".punt-labs", "ethos", ".vendor.yaml"), body)
		for _, solo := range []string{"--solo=false", "--solo"} {
			assertRefused(t, repo, janeAnswers, []string{solo}, ".vendor.yaml")
		}
	}
}

// The .gitmodules entry alone makes .punt-labs/ethos another repository.
func TestSetup_WritesNothingWhereASubmoduleIsNotYetPresent(t *testing.T) {
	_, repo := setupTestEnv(t)
	writeGitmodulesLegacy(t, repo, "git@github.com:punt-labs/team.git")

	stderr := mustSetup(t, janeAnswers)

	assert.Contains(t, stderr, "legacy submodule detected")
	assert.NoDirExists(t, filepath.Join(repo, ".punt-labs", "ethos"))
}

func TestSetup_UnreadableGitmodulesStopsSetup(t *testing.T) {
	_, repo := setupTestEnv(t)
	require.NoError(t, os.Mkdir(filepath.Join(repo, ".gitmodules"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(repo, ".punt-labs", "ethos"), 0o755))

	assertRefused(t, repo, janeAnswers, nil, ".gitmodules")
}

// Under repo-only the only identity taken from the home is the developer's.
func TestSetup_RepoOnlyNeverTakesTheAgentFromHome(t *testing.T) {
	_, repo, ethos := repoOnlyAfterJane(t)
	require.NoError(t, os.Remove(filepath.Join(ethos, "identities", "claude.yaml")))

	for _, solo := range []string{"--solo=false", "--solo"} {
		assertRefused(t, repo, bobAnswers, []string{solo}, filepath.Join("identities", "claude.yaml"))
	}
}

func TestSetup_RepoOnlyRefusesHomeBundleBeforeAnyWrite(t *testing.T) {
	_, repo, _ := repoOnlyAfterJane(t)
	writeRepoYAML(t, repo, "agent: claude\nteam: engineering\nresolution: repo-only\n")

	assertRefused(t, repo, janeAnswers, []string{"--bundle", "foundation"}, "global bundle")

	stderr := mustSetup(t, janeAnswers)
	assert.Contains(t, stderr, `team "engineering"`)
}

// A repo-only repository that lacks an attribute gets an error, not a copy
// from the home.
func TestSetup_RepoOnlyRestoresNoTalentFromHome(t *testing.T) {
	_, repo, ethos := repoOnlyAfterJane(t)
	require.NoError(t, os.Remove(filepath.Join(ethos, "talents", "security.md")))

	assertRefused(t, repo, bobAnswers, nil, "security")
}

// An identity copied from the home must not share an email or GitHub handle
// with one the repository holds.
func TestSetup_RefusesCopyOfSecondOwner(t *testing.T) {
	for _, tc := range []struct{ name, field, want string }{
		{"email", "email: bob@example.com\n", "email"},
		{"github", "github: bob-gh\n", "GitHub handle"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home, repo := setupTestEnv(t)
			writeSetupFile(t, filepath.Join(repo, ".punt-labs", "ethos", "identities", "robert.yaml"),
				"name: Robert\nhandle: robert\nkind: human\n"+tc.field)
			upper := map[string]string{"email": "email: BOB@Example.com\n", "github": "github: Bob-GH\n"}[tc.name]
			writeSetupFile(t, filepath.Join(home, ".punt-labs", "ethos", "identities", "bob.yaml"),
				"name: Bob\nhandle: bob\nkind: human\n"+upper)

			assertRefused(t, repo, "name: Bob\nhandle: bob\nemail: other@example.com\n", nil, tc.want, `identity "robert"`)
		})
	}
}

// A link where setup copies a file is replaced; its target is not written,
// by the pre-write check or by the copy.
func TestSetup_DoesNotWriteThroughALinkInTheRepository(t *testing.T) {
	_, repo := setupTestEnv(t)
	outside := filepath.Join(t.TempDir(), "outside")
	require.NoError(t, os.WriteFile(outside, []byte("mine\n"), 0o644))
	link := filepath.Join(repo, ".punt-labs", "ethos", "talents", "engineering.md")
	require.NoError(t, os.MkdirAll(filepath.Dir(link), 0o755))
	require.NoError(t, os.Symlink(outside, link))

	mustSetup(t, janeAnswers)

	data, err := os.ReadFile(outside)
	require.NoError(t, err)
	assert.Equal(t, "mine\n", string(data))
	info, err := os.Lstat(link)
	require.NoError(t, err)
	assert.True(t, info.Mode().IsRegular(), "mode %s", info.Mode())
}

// The team copy brings the bundle's members into the repository, so a new
// developer must not share an email or GitHub handle with one of them.
func TestSetup_RefusesSecondOwnerOfABundleMember(t *testing.T) {
	for _, tc := range []struct{ name, field, want string }{
		{"email", "email: JANE@Example.com\n", "email"},
		{"github", "github: Jane-GH\n", "GitHub handle"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home, repo := setupTestEnv(t)
			member := filepath.Join(home, ".punt-labs", "ethos", "bundles", "foundation",
				"identities", "foundation-architect.yaml")
			data, err := os.ReadFile(member)
			require.NoError(t, err)
			writeSetupFile(t, member, string(data)+tc.field)

			assertRefused(t, repo, janeAnswers, nil, tc.want, `identity "foundation-architect"`)
			assert.NoFileExists(t, filepath.Join(home, ".punt-labs", "ethos", "identities", "jane.yaml"))
		})
	}
}

// A second developer whose home holds nothing sets up from the repository.
func TestSetup_SecondDeveloperWithTheirOwnHome(t *testing.T) {
	for _, tc := range []struct {
		name             string
		repoOnly, seeded bool
	}{
		{"unseeded", false, false},
		{"unseeded repo-only", true, false},
		{"seeded", false, true},
		{"seeded repo-only", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, repo := setupTestEnv(t)
			mustSetup(t, janeAnswers)
			if tc.repoOnly {
				addRepoYAML(t, repo, "resolution: repo-only\n")
			}
			home := t.TempDir()
			if tc.seeded {
				home = seededHome(t)
			}
			t.Setenv("HOME", home)
			stampFixture(t, home, repo)

			mustSetup(t, bobAnswers)

			ethos := filepath.Join(repo, ".punt-labs", "ethos")
			assert.FileExists(t, filepath.Join(ethos, "identities", "bob.yaml"))
			assert.FileExists(t, filepath.Join(home, ".punt-labs", "ethos", "identities", "bob.yaml"))
			assert.NoDirExists(t, filepath.Join(ethos, "identities", "bob.ext"))
		})
	}
}

// Extension files the repository already holds for the new identity stay, and
// setup succeeds the first time.
func TestSetup_KeepsAnExistingExtensionDirectory(t *testing.T) {
	_, _, ethos := repoOnlyAfterJane(t)
	ext := filepath.Join(ethos, "identities", "bob.ext", "beadle.yaml")
	writeSetupFile(t, ext, "address: bob@example.com\n")

	mustSetup(t, bobAnswers)

	assert.FileExists(t, ext)
}

// The repository copy of an identity is written by the repository store, which
// locks the handle and replaces the file atomically.
func TestSetup_RepoOnlyWritesThroughTheRepositoryStore(t *testing.T) {
	_, repo, _ := repoOnlyAfterJane(t)

	mustSetup(t, bobAnswers)

	policy, err := layout.NewRepository(repo, repo, layout.RecordBlame)
	require.NoError(t, err)
	lock, err := policy.LockPath("identity", "bob")
	require.NoError(t, err)
	assert.FileExists(t, lock)
}

// Only a bundle that is not there is a warning: one that cannot be listed or
// read stops setup.
func TestSetup_BrokenBundleStopsBeforeAnyWrite(t *testing.T) {
	for _, tc := range []struct {
		name, path, body, config, want string
		args                           []string
	}{
		{"unlistable", ".punt-labs/ethos-bundles", "", "active_bundle: foundation\n", "ethos-bundles", nil},
		{"bad manifest", ".punt-labs/ethos-bundles/broken/bundle.yaml", "name: [\n", "", "bundle.yaml", []string{"--bundle", "broken"}},
		{"bad bundle team", ".punt-labs/ethos-bundles/broken/teams/broken.yaml", "name: [\n", "", "broken", []string{"--bundle", "broken"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, repo := setupTestEnv(t)
			mustSetup(t, janeAnswers)
			addRepoYAML(t, repo, tc.config)
			writeSetupFile(t, filepath.Join(repo, filepath.FromSlash(tc.path)), tc.body)

			assertRefused(t, repo, janeAnswers, tc.args, tc.want)
		})
	}
}

// A team file that cannot be read is an error, not an absent team.
func TestSetup_UnreadableRepositoryTeamStopsBeforeAnyWrite(t *testing.T) {
	_, repo := setupTestEnv(t)
	writeSetupFile(t, filepath.Join(repo, ".punt-labs", "ethos", "teams", "foundation.yaml"), "name: [\n")

	assertRefused(t, repo, janeAnswers, nil, "foundation")
}

// A repo-only repository with its own bundle gets its first team: the
// developer is in the repository before the team names them.
func TestSetup_RepoOnlyFirstTeamFromARepositoryBundle(t *testing.T) {
	home, repo := setupTestEnv(t)
	bundleDir := filepath.Join(repo, ".punt-labs", "ethos-bundles", "foundation")
	require.NoError(t, os.CopyFS(bundleDir, os.DirFS(filepath.Join(home, ".punt-labs", "ethos", "bundles", "foundation"))))
	ethos := filepath.Join(repo, ".punt-labs", "ethos")
	writeSetupFile(t, filepath.Join(ethos, "identities", "claude.yaml"), "name: Claude\nhandle: claude\nkind: agent\n")
	writeSetupFile(t, filepath.Join(ethos, "personalities", "principal-engineer.md"), "# Principal engineer\n")
	writeRepoYAML(t, repo, "resolution: repo-only\n")

	mustSetup(t, janeAnswers)

	assert.FileExists(t, filepath.Join(ethos, "identities", "jane.yaml"))
	assert.FileExists(t, filepath.Join(ethos, "teams", "foundation.yaml"))
}
