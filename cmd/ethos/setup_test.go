//go:build linux || darwin

package main

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/punt-labs/ethos/v4/internal/attribute"
	"github.com/punt-labs/ethos/v4/internal/identity"
	"github.com/punt-labs/ethos/v4/internal/resolve"
	"github.com/punt-labs/ethos/v4/internal/seed"
	"github.com/punt-labs/ethos/v4/internal/session"
	"github.com/punt-labs/ethos/v4/internal/team"
	"github.com/punt-labs/ethos/v4/internal/testhelpers"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// setupTestEnv creates a minimal environment for setup tests: a fake
// HOME with seeded content, a git-init'd repo, and the required env vars.
// Returns the home dir and repo dir.
func setupTestEnv(t *testing.T) (home, repo string) {
	t.Helper()

	// Reset setup-specific flag state.
	setupBundle = "foundation"
	setupSolo = false
	setupFile = ""
	t.Cleanup(func() {
		setupBundle = "foundation"
		setupSolo = false
		setupFile = ""
	})

	home = t.TempDir()
	repo = t.TempDir()
	gitInitDir(t, repo, home)

	t.Setenv("HOME", home)
	t.Setenv("USER", "test-user")
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_SYSTEM", "/dev/null")
	t.Chdir(repo)
	stampFixture(t, home, repo)

	// Run seed to deploy bundles, personalities, writing styles, etc.
	globalRoot := filepath.Join(home, ".punt-labs", "ethos")
	skillsRoot := filepath.Join(home, ".claude", "skills")
	_, err := seed.Seed(globalRoot, skillsRoot, false)
	require.NoError(t, err, "seed failed")

	return home, repo
}

// writeSetupFile creates a YAML setup config at the given path.
func writeSetupFile(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
}

func TestSetup_FileMode(t *testing.T) {
	home, repo := setupTestEnv(t)

	cfgPath := filepath.Join(repo, "setup.yaml")
	writeSetupFile(t, cfgPath, `
name: Priya Chandran
handle: priya-chandran
writing_style: concise-quantified
`)

	stdout, stderr, err := execHandler(t, "setup", "--file", cfgPath)
	require.NoError(t, err, "stderr: %s\nstdout: %s", stderr, stdout)

	// Verify human identity created.
	humanPath := filepath.Join(home, ".punt-labs", "ethos", "identities", "priya-chandran.yaml")
	assert.FileExists(t, humanPath)

	// Verify agent identity created.
	agentPath := filepath.Join(home, ".punt-labs", "ethos", "identities", "claude.yaml")
	assert.FileExists(t, agentPath)

	// Verify agent has engineering talent.
	agentID, err := identity.NewStore(filepath.Join(home, ".punt-labs", "ethos")).Load("claude", identity.Reference(true))
	require.NoError(t, err)
	assert.Equal(t, "agent", agentID.Kind)
	assert.Contains(t, agentID.Talents, "engineering")

	// Verify repo config created.
	configPath := filepath.Join(repo, ".punt-labs", "ethos.yaml")
	assert.FileExists(t, configPath)
	configData, err := os.ReadFile(configPath)
	require.NoError(t, err)
	assert.Contains(t, string(configData), "agent: claude")

	// Verify bundle activated.
	assert.Contains(t, string(configData), "active_bundle: foundation")

	// Verify agent files generated.
	agentsDir := filepath.Join(repo, ".claude", "agents")
	entries, err := os.ReadDir(agentsDir)
	require.NoError(t, err)
	assert.NotEmpty(t, entries, "agent files should be generated")

	// Non-JSON mode prints a summary table to stdout.
	assert.Contains(t, stdout, "human identity")
	assert.Contains(t, stdout, "agent identity")
	assert.Contains(t, stdout, "bundle")
}

func TestSetup_FileMode_JSON(t *testing.T) {
	_, repo := setupTestEnv(t)

	cfgPath := filepath.Join(repo, "setup.yaml")
	writeSetupFile(t, cfgPath, `
name: Alice Test
handle: alice-test
`)

	stdout, _, err := execHandler(t, "setup", "--file", cfgPath, "--json")
	require.NoError(t, err)

	var result setupResult
	require.NoError(t, json.Unmarshal([]byte(stdout), &result))
	assert.Equal(t, "alice-test", result.HumanIdentity)
	assert.Equal(t, "claude", result.AgentIdentity)
	assert.Equal(t, ".punt-labs/ethos.yaml", result.RepoConfig)
	assert.Equal(t, "foundation", result.Bundle)
	assert.NotNil(t, result.Skipped)
}

func TestSetup_SoloMode(t *testing.T) {
	home, repo := setupTestEnv(t)

	cfgPath := filepath.Join(repo, "setup.yaml")
	writeSetupFile(t, cfgPath, `
name: Solo Dev
handle: solo-dev
`)

	_, stderr, err := execHandler(t, "setup", "--file", cfgPath, "--solo")
	require.NoError(t, err, "stderr: %s", stderr)

	// Identities created.
	assert.FileExists(t, filepath.Join(home, ".punt-labs", "ethos", "identities", "solo-dev.yaml"))
	assert.FileExists(t, filepath.Join(home, ".punt-labs", "ethos", "identities", "claude.yaml"))

	// Repo config has agent but no team or active_bundle.
	configData, err := os.ReadFile(filepath.Join(repo, ".punt-labs", "ethos.yaml"))
	require.NoError(t, err)
	assert.Contains(t, string(configData), "agent: claude")
	assert.NotContains(t, string(configData), "active_bundle")
	assert.NotContains(t, string(configData), "team:")

	// No agent files generated.
	_, err = os.ReadDir(filepath.Join(repo, ".claude", "agents"))
	assert.True(t, os.IsNotExist(err), "agents dir should not exist in solo mode")
}

// memberIdentity returns the identity bound to role on t, or "" if the
// role is not filled.
func memberIdentity(t *team.Team, role string) string {
	for _, m := range t.Members {
		if m.Role == role {
			return m.Identity
		}
	}
	return ""
}

// TestSetup_AssignsLeadershipTeam pins the default org shape: after setup
// the repo-local team binds the human to the ceo seat and claude to the
// coo seat, the bundle's placeholder seats do not survive, and a second
// setup is a no-op.
func TestSetup_AssignsLeadershipTeam(t *testing.T) {
	_, repo := setupTestEnv(t)

	cfgPath := filepath.Join(repo, "setup.yaml")
	writeSetupFile(t, cfgPath, `name: Ada Byron
handle: ada-byron
`)

	stdout, stderr, err := execHandler(t, "setup", "--file", cfgPath)
	require.NoError(t, err, "stderr: %s\nstdout: %s", stderr, stdout)

	ethosRoot := filepath.Join(repo, ".punt-labs", "ethos")
	tm, err := team.NewStore(ethosRoot).Load("foundation")
	require.NoError(t, err, "repo-local team should exist after setup")

	assert.Equal(t, "ada-byron", memberIdentity(tm, "ceo"), "human bound to ceo seat")
	assert.Equal(t, "claude", memberIdentity(tm, "coo"), "claude bound to coo seat")
	for _, m := range tm.Members {
		assert.NotEqual(t, "foundation-ceo", m.Identity, "placeholder ceo seat must be rebound")
		assert.NotEqual(t, "foundation-coo", m.Identity, "placeholder coo seat must be rebound")
	}

	// Second run is idempotent: reports the team already assigned and leaves
	// the seats untouched.
	_, stderr2, err := execHandler(t, "setup", "--file", cfgPath)
	require.NoError(t, err, "stderr: %s", stderr2)
	assert.Contains(t, stderr2, "already assigned")

	tm2, err := team.NewStore(ethosRoot).Load("foundation")
	require.NoError(t, err)
	assert.Equal(t, "ada-byron", memberIdentity(tm2, "ceo"))
	assert.Equal(t, "claude", memberIdentity(tm2, "coo"))
}

// TestSetup_ReservedHandleFailsClean pins guard (b) as an EARLY check: a
// human handle equal to the reserved COO agent handle (claude) is rejected
// before any write, so setup leaves no identity and no repo config behind.
func TestSetup_ReservedHandleFailsClean(t *testing.T) {
	home, repo := setupTestEnv(t)

	cfgPath := filepath.Join(repo, "setup.yaml")
	writeSetupFile(t, cfgPath, `name: Claude
handle: claude
email: claude@example.com
`)

	_, stderr, err := execHandler(t, "setup", "--file", cfgPath)
	require.Error(t, err, "handle 'claude' must fail; stderr: %s", stderr)
	assert.Contains(t, err.Error(), "reserved for the COO agent")

	// Nothing persisted: no human identity, no repo config, no bundle switch.
	assert.NoFileExists(t, filepath.Join(home, ".punt-labs", "ethos", "identities", "claude.yaml"),
		"no identity may be written when the handle is rejected")
	assert.NoFileExists(t, filepath.Join(repo, ".punt-labs", "ethos.yaml"),
		"no repo config may be written when the handle is rejected")
}

// mkLeadershipBundle writes a global bundle named name under home, a copy of
// the embedded foundation bundle with its team renamed to match.
func mkLeadershipBundle(t *testing.T, home, name string) string {
	t.Helper()
	dir := filepath.Join(home, ".punt-labs", "ethos", "bundles", name)
	src, err := fs.Sub(seed.Bundles, "sidecar/bundles/foundation")
	require.NoError(t, err)
	require.NoError(t, os.CopyFS(dir, src))
	rename := func(from, to string) {
		data, err := os.ReadFile(filepath.Join(dir, from))
		require.NoError(t, err)
		require.NoError(t, os.Remove(filepath.Join(dir, from)))
		data = bytes.Replace(data, []byte("name: foundation"), []byte("name: "+name), 1)
		require.NoError(t, os.WriteFile(filepath.Join(dir, to), data, 0o644))
	}
	rename("bundle.yaml", "bundle.yaml")
	rename(filepath.Join("teams", "foundation.yaml"), filepath.Join("teams", name+".yaml"))
	return dir
}

// TestTeamActivate_AppliesLeadership pins that `ethos team activate` applies
// the same CEO/COO default as setup: switching to a new bundle writes a
// repo-local team with the caller bound to ceo and claude to coo. The
// caller resolves via USER=test-user (setupTestEnv) → the created handle.
func TestTeamActivate_AppliesLeadership(t *testing.T) {
	home, repo := setupTestEnv(t)
	mkLeadershipBundle(t, home, "sample")

	cfgPath := filepath.Join(repo, "setup.yaml")
	writeSetupFile(t, cfgPath, `name: Test User
handle: test-user
email: test-user@example.com
`)
	_, stderr, err := execHandler(t, "setup", "--file", cfgPath)
	require.NoError(t, err, "setup stderr: %s", stderr)

	// Switch bundles; activate must apply the CEO/COO default to sample too.
	_, stderr, err = execHandler(t, "team", "activate", "sample")
	require.NoError(t, err, "activate stderr: %s", stderr)

	ethosRoot := filepath.Join(repo, ".punt-labs", "ethos")
	tm, err := team.NewStore(ethosRoot).Load("sample")
	require.NoError(t, err, "activate should write a repo-local sample team")
	assert.Equal(t, "test-user", memberIdentity(tm, "ceo"), "caller bound to ceo seat on activate")
	assert.Equal(t, "claude", memberIdentity(tm, "coo"), "claude bound to coo seat on activate")
	assert.Equal(t, "foundation-architect", memberIdentity(tm, "architect"), "specialist seats intact")
}

// TestTeamActivate_AgentCallerSkipsLeadership pins the fix for the collision
// bug: an agent persona (claude, via `ethos iam`) running `ethos team
// activate` must SUCCEED — the caller resolves to "claude", which must not
// be bound as the CEO (that would collide with the COO seat and hard-fail).
// The bundle switch persists, leadership is skipped with a warning, and no
// repo-local team is written for the new bundle.
func TestTeamActivate_AgentCallerSkipsLeadership(t *testing.T) {
	home, repo := setupTestEnv(t)
	mkLeadershipBundle(t, home, "sample")

	cfgPath := filepath.Join(repo, "setup.yaml")
	writeSetupFile(t, cfgPath, `name: Test User
handle: test-user
email: test-user@example.com
`)
	_, stderr, err := execHandler(t, "setup", "--file", cfgPath)
	require.NoError(t, err, "setup stderr: %s", stderr)

	// Act as the claude agent persona. resolve.Resolve tries git email
	// (Step 3) before USER (Step 4); repoint git email to a non-identity
	// address so resolution falls through to USER→handle="claude" (the agent
	// identity setup created).
	gitEnv := []string{
		"HOME=" + home,
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_SYSTEM=/dev/null",
		"PATH=" + os.Getenv("PATH"),
	}
	cfg := testhelpers.GitCommand("-C", repo, "config", "user.email", "nobody@example.invalid")
	cfg.Env = gitEnv
	require.NoError(t, cfg.Run(), "repointing git email")
	t.Setenv("USER", "claude")

	_, stderr, err = execHandler(t, "team", "activate", "sample")
	require.NoError(t, err, "activate as an agent must exit 0; stderr: %s", stderr)
	assert.Contains(t, stderr, "skipping CEO/COO assignment")
	assert.Contains(t, stderr, "agent")

	// The bundle switch persisted (activation itself succeeded)...
	body := readRepoConfigFile(t, repo)
	assert.Contains(t, body, "active_bundle: sample")
	// ...but no leadership team was written for sample — the agent can't
	// determine the human, so it leaves leadership to a human-driven setup.
	ethosRoot := filepath.Join(repo, ".punt-labs", "ethos")
	assert.False(t, team.NewStore(ethosRoot).Exists("sample"),
		"agent-driven activate must not write a sample leadership team")
}

// TestTeamActivate_IncompletePairNoPartialState pins the atomicity fix: when
// the target bundle's leadership rebind is illegal (here an incomplete
// ceo/coo pair), activation fails BEFORE the bundle switch is persisted, so
// no active_bundle/team config is left behind.
func TestTeamActivate_IncompletePairNoPartialState(t *testing.T) {
	home, repo := setupTestEnv(t)

	cfgPath := filepath.Join(repo, "setup.yaml")
	writeSetupFile(t, cfgPath, `name: Test User
handle: test-user
email: test-user@example.com
`)
	_, stderr, err := execHandler(t, "setup", "--file", cfgPath)
	require.NoError(t, err, "setup stderr: %s", stderr)

	// A custom global bundle whose team ships a ceo seat but no coo seat.
	// The team loads structurally; validateLeadership rejects the incomplete
	// pair. Identities/roles need not exist — validation inspects only roles.
	blDir := filepath.Join(home, ".punt-labs", "ethos", "bundles", "brokenlead")
	require.NoError(t, os.MkdirAll(filepath.Join(blDir, "teams"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(blDir, "bundle.yaml"),
		[]byte("name: brokenlead\nversion: 1\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(blDir, "teams", "brokenlead.yaml"),
		[]byte("name: brokenlead\nmembers:\n  - identity: x-ceo\n    role: ceo\n"+
			"  - identity: x-arch\n    role: architect\ncollaborations:\n"+
			"  - from: architect\n    to: ceo\n    type: reports_to\n"), 0o644))

	// The caller is the human test-user, so bindCEO is true and the rebind is
	// attempted — and must fail on the incomplete pair before any config write.
	_, stderr, err = execHandler(t, "team", "activate", "brokenlead")
	require.Error(t, err, "incomplete-pair bundle must fail activation; stderr: %s", stderr)
	assert.Contains(t, err.Error(), "incomplete leadership pair")

	body := readRepoConfigFile(t, repo)
	assert.NotContains(t, body, "active_bundle: brokenlead", "no bundle switch may persist on a failed rebind")
	assert.NotContains(t, body, "team: brokenlead")
}

// TestRebindLeadershipSeats exercises the pure rebind + guard logic across
// every shape: the happy pair, a team with no leadership seats, each
// incomplete pair, and the human/coo handle collision.
func TestRebindLeadershipSeats(t *testing.T) {
	specialist := team.Member{Identity: "foundation-architect", Role: "architect"}

	t.Run("happy path rebinds both seats", func(t *testing.T) {
		tm := &team.Team{Name: "foundation", Members: []team.Member{
			{Identity: "foundation-ceo", Role: "ceo"},
			{Identity: "foundation-coo", Role: "coo"},
			specialist,
		}}
		rebound, err := rebindLeadershipSeats(tm, "ada", "claude")
		require.NoError(t, err)
		assert.True(t, rebound)
		assert.Equal(t, "ada", memberIdentity(tm, "ceo"))
		assert.Equal(t, "claude", memberIdentity(tm, "coo"))
		assert.Equal(t, "foundation-architect", memberIdentity(tm, "architect"), "specialist seat untouched")
	})

	t.Run("no leadership seats is a no-op", func(t *testing.T) {
		tm := &team.Team{Name: "custom", Members: []team.Member{specialist}}
		rebound, err := rebindLeadershipSeats(tm, "ada", "claude")
		require.NoError(t, err)
		assert.False(t, rebound)
	})

	t.Run("ceo without coo fails", func(t *testing.T) {
		tm := &team.Team{Name: "half", Members: []team.Member{
			{Identity: "x", Role: "ceo"}, specialist,
		}}
		_, err := rebindLeadershipSeats(tm, "ada", "claude")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "incomplete leadership pair")
	})

	t.Run("coo without ceo fails", func(t *testing.T) {
		tm := &team.Team{Name: "half", Members: []team.Member{
			{Identity: "x", Role: "coo"}, specialist,
		}}
		_, err := rebindLeadershipSeats(tm, "ada", "claude")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "incomplete leadership pair")
	})

	t.Run("human handle colliding with coo fails", func(t *testing.T) {
		tm := &team.Team{Name: "foundation", Members: []team.Member{
			{Identity: "foundation-ceo", Role: "ceo"},
			{Identity: "foundation-coo", Role: "coo"},
		}}
		_, err := rebindLeadershipSeats(tm, "claude", "claude")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "collides with the COO seat")
	})
}

func TestSetup_BundleFlag_Valid(t *testing.T) {
	home, repo := setupTestEnv(t)
	mkLeadershipBundle(t, home, "sample")

	cfgPath := filepath.Join(repo, "setup.yaml")
	writeSetupFile(t, cfgPath, `name: Bundle User
handle: bundle-user
`)

	_, _, err := execHandler(t, "setup", "--file", cfgPath, "--bundle", "sample")
	require.NoError(t, err)

	configData, err := os.ReadFile(filepath.Join(repo, ".punt-labs", "ethos.yaml"))
	require.NoError(t, err)
	assert.Contains(t, string(configData), "active_bundle: sample")
}

func TestSetup_BundleFlag_Invalid(t *testing.T) {
	home, repo := setupTestEnv(t)

	cfgPath := filepath.Join(repo, "setup.yaml")
	writeSetupFile(t, cfgPath, `name: Bad Bundle
handle: bad-bundle
`)

	_, _, err := execHandler(t, "setup", "--file", cfgPath, "--bundle", "nonexistent")
	require.Error(t, err)
	assert.Contains(t, err.Error(), `bundle "nonexistent" not found`)

	// The refusal came before any write: no identity, no repo config.
	assert.NoFileExists(t, filepath.Join(home, ".punt-labs", "ethos", "identities", "bad-bundle.yaml"))
	assert.NoFileExists(t, filepath.Join(home, ".punt-labs", "ethos", "identities", "claude.yaml"))
	assert.NoFileExists(t, filepath.Join(repo, ".punt-labs", "ethos.yaml"))
}

// A bundle named in the --file is checked before any write too.
func TestSetup_FileBundle_Invalid(t *testing.T) {
	home, repo := setupTestEnv(t)
	// An earlier test's --bundle leaves the flag marked changed on the shared command.
	setupCmd.Flags().Lookup("bundle").Changed = false

	cfgPath := filepath.Join(repo, "setup.yaml")
	writeSetupFile(t, cfgPath, "name: File Bundle\nhandle: file-bundle\nbundle: nonexistent\n")

	_, _, err := execHandler(t, "setup", "--file", cfgPath)
	require.Error(t, err)
	assert.Contains(t, err.Error(), `bundle "nonexistent" not found`)
	assert.NoFileExists(t, filepath.Join(home, ".punt-labs", "ethos", "identities", "file-bundle.yaml"))
	assert.NoFileExists(t, filepath.Join(repo, ".punt-labs", "ethos.yaml"))
}

// With no bundle installed, setup refuses before any write — even when both
// identities already exist, so no identity save would catch the missing seed
// and the repo config would otherwise be written first.
func TestSetup_NoBundlesRefusesBeforeAnyWrite(t *testing.T) {
	for _, named := range []bool{false, true} {
		t.Run(map[bool]string{false: "default bundle", true: "named bundle"}[named], func(t *testing.T) {
			home, repo := setupTestEnvNoSeed(t)
			setupCmd.Flags().Lookup("bundle").Changed = false
			ids := filepath.Join(home, ".punt-labs", "ethos", "identities")
			require.NoError(t, os.MkdirAll(ids, 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(ids, "seeded-user.yaml"),
				[]byte("name: Seeded User\nhandle: seeded-user\nkind: human\nemail: s@example.com\n"), 0o644))
			require.NoError(t, os.WriteFile(filepath.Join(ids, "claude.yaml"),
				[]byte("name: Claude\nhandle: claude\nkind: agent\n"), 0o644))

			cfgPath := filepath.Join(t.TempDir(), "setup.yaml")
			writeSetupFile(t, cfgPath, "name: Seeded User\nhandle: seeded-user\nemail: s@example.com\n")
			args := []string{"setup", "--file", cfgPath}
			if named {
				args = append(args, "--bundle", "foundation")
			}
			_, _, err := execHandler(t, args...)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "no bundles installed")
			assert.NoDirExists(t, filepath.Join(repo, ".punt-labs"))
			assert.NoFileExists(t, filepath.Join(repo, ".gitignore"))
			assert.NoDirExists(t, filepath.Join(repo, ".claude"))
		})
	}
}

func TestSetup_Idempotent(t *testing.T) {
	_, repo := setupTestEnv(t)

	cfgPath := filepath.Join(repo, "setup.yaml")
	writeSetupFile(t, cfgPath, `
name: Repeat User
handle: repeat-user
`)

	// First run.
	_, _, err := execHandler(t, "setup", "--file", cfgPath)
	require.NoError(t, err)

	// Second run -- should succeed with skips.
	_, stderr, err := execHandler(t, "setup", "--file", cfgPath)
	require.NoError(t, err)
	assert.Contains(t, stderr, `skipped: identity "repeat-user" already exists`)
	assert.Contains(t, stderr, `skipped: identity "claude" already exists`)
	assert.Contains(t, stderr, `skipped: bundle "foundation" already active`)
}

func TestSetup_Idempotent_JSON(t *testing.T) {
	_, repo := setupTestEnv(t)

	cfgPath := filepath.Join(repo, "setup.yaml")
	writeSetupFile(t, cfgPath, `
name: Repeat JSON
handle: repeat-json
`)

	// First run.
	_, _, err := execHandler(t, "setup", "--file", cfgPath)
	require.NoError(t, err)

	// Second run with --json.
	stdout, _, err := execHandler(t, "setup", "--file", cfgPath, "--json")
	require.NoError(t, err)

	var result setupResult
	require.NoError(t, json.Unmarshal([]byte(stdout), &result))
	assert.Contains(t, result.Skipped, "human_identity")
	assert.Contains(t, result.Skipped, "agent_identity")
}

func TestSetup_NoTTY_NoFile(t *testing.T) {
	if ethosBinary == "" {
		t.Skip("ethos binary not available; TestMain build failed")
	}

	home, repo := setupTestEnv(t)

	// Run the binary with stdin from /dev/null (not a TTY).
	cmd := exec.Command(ethosBinary, "setup")
	cmd.Dir = repo
	cmd.Env = testhelpers.CoverEnv([]string{
		"HOME=" + home,
		"USER=test-user",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_SYSTEM=/dev/null",
		"PATH=" + os.Getenv("PATH"),
	})
	cmd.Stdin = strings.NewReader("")
	out, err := cmd.CombinedOutput()
	require.Error(t, err, "expected non-zero exit")
	exitErr, ok := err.(*exec.ExitError)
	require.True(t, ok, "expected *exec.ExitError, got %T", err)
	assert.Equal(t, 2, exitErr.ExitCode(), "no-TTY should exit 2; output: %s", out)
	assert.Contains(t, string(out), "setup requires a terminal")
}

func TestSetup_NotInGitRepo(t *testing.T) {
	// TestMain sets Git's ceiling at TMPDIR. Keep fixtures there rather than
	// under /tmp, whose enclosing .git state is not owned by this test.
	noRepo := t.TempDir()
	home := t.TempDir()

	// Reset flag state.
	setupBundle = "foundation"
	setupSolo = false
	setupFile = ""
	t.Cleanup(func() {
		setupBundle = "foundation"
		setupSolo = false
		setupFile = ""
	})

	t.Setenv("HOME", home)
	t.Setenv("USER", "test-user")
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_SYSTEM", "/dev/null")
	t.Chdir(noRepo)

	// Seed so identities can be created.
	globalRoot := filepath.Join(home, ".punt-labs", "ethos")
	skillsRoot := filepath.Join(home, ".claude", "skills")
	_, seedErr := seed.Seed(globalRoot, skillsRoot, false)
	require.NoError(t, seedErr)

	cfgPath := filepath.Join(noRepo, "setup.yaml")
	writeSetupFile(t, cfgPath, `
name: No Repo User
handle: no-repo
email: no-repo@example.com
`)

	_, stderr, runErr := execHandler(t, "setup", "--file", cfgPath)
	require.NoError(t, runErr, "setup outside git repo should succeed for identities")
	assert.Contains(t, stderr, "not in a git repository")

	// Identities created.
	assert.FileExists(t, filepath.Join(home, ".punt-labs", "ethos", "identities", "no-repo.yaml"))
	assert.FileExists(t, filepath.Join(home, ".punt-labs", "ethos", "identities", "claude.yaml"))

	// No repo config.
	_, statErr := os.Stat(filepath.Join(noRepo, ".punt-labs", "ethos.yaml"))
	assert.True(t, os.IsNotExist(statErr))
}

// A .git git refuses (an empty gitfile) fails setup with the cause; it is not "no
// repo" and must not skip the repo config silently.
func TestSetup_UnexaminableGitFails(t *testing.T) {
	noRepo := t.TempDir()
	home := t.TempDir()
	dot := filepath.Join(noRepo, ".git")
	require.NoError(t, os.WriteFile(dot, nil, 0o644))

	setupBundle = "foundation"
	setupSolo = false
	setupFile = ""
	t.Cleanup(func() {
		setupBundle = "foundation"
		setupSolo = false
		setupFile = ""
	})
	t.Setenv("HOME", home)
	t.Setenv("USER", "test-user")
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_SYSTEM", "/dev/null")
	t.Chdir(noRepo)
	_, seedErr := seed.Seed(filepath.Join(home, ".punt-labs", "ethos"), filepath.Join(home, ".claude", "skills"), false)
	require.NoError(t, seedErr)

	cfgPath := filepath.Join(noRepo, "setup.yaml")
	writeSetupFile(t, cfgPath, "\nname: Bad Dot\nhandle: bad-dot\nemail: bad-dot@example.com\n")

	_, _, runErr := execHandler(t, "setup", "--file", cfgPath)
	require.Error(t, runErr)
	assert.Contains(t, runErr.Error(), dot)
	assert.NoFileExists(t, filepath.Join(home, ".punt-labs", "ethos", "identities", "bad-dot.yaml"),
		"a refusal must precede every write")
}

// An override naming a directory with no .punt-labs/ethos store is refused by
// the store lookup; setup must say so before it saves any identity.
func TestSetup_RefusedStoreWritesNoIdentity(t *testing.T) {
	home, repo := setupTestEnv(t)
	bare := t.TempDir()
	t.Setenv("ETHOS_REPO_ROOT", bare)

	cfgPath := filepath.Join(repo, "setup.yaml")
	writeSetupFile(t, cfgPath, `
name: Refused Store
handle: refused-store
email: refused-store@example.com
`)

	_, _, err := execHandler(t, "setup", "--file", cfgPath)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ETHOS_REPO_ROOT")
	assert.NoFileExists(t, filepath.Join(home, ".punt-labs", "ethos", "identities", "refused-store.yaml"))
}

// setupTestEnvNoSeed is like setupTestEnv but does not run seed, so the
// conventional attributes are absent from the global layer.
func setupTestEnvNoSeed(t *testing.T) (home, repo string) {
	t.Helper()

	setupBundle = "foundation"
	setupSolo = false
	setupFile = ""
	t.Cleanup(func() {
		setupBundle = "foundation"
		setupSolo = false
		setupFile = ""
	})

	home = t.TempDir()
	repo = t.TempDir()
	gitInitDir(t, repo, home)

	t.Setenv("HOME", home)
	t.Setenv("USER", "test-user")
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_SYSTEM", "/dev/null")
	t.Chdir(repo)

	return home, repo
}

// TestSetup_HardValidation_UnseededFails proves setup fails hard with an
// actionable error when run before seed, and writes no dangling identity.
// After seeding, the same setup succeeds.
func TestSetup_HardValidation_UnseededFails(t *testing.T) {
	home, repo := setupTestEnvNoSeed(t)

	cfgPath := filepath.Join(repo, "setup.yaml")
	writeSetupFile(t, cfgPath, "name: Unseeded User\nhandle: unseeded-user\n")

	// In a repository the missing bundle is found first, before any write.
	_, _, err := execHandler(t, "setup", "--file", cfgPath)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no bundles installed")
	assert.NoFileExists(t, filepath.Join(repo, ".punt-labs", "ethos.yaml"))

	// Solo needs no bundle: the identity's unresolved personality names the
	// missing seed.
	_, _, err = execHandler(t, "setup", "--file", cfgPath, "--solo")
	setupSolo = false
	require.Error(t, err)
	assert.Contains(t, err.Error(), `references personality "principal-engineer"`)
	assert.Contains(t, err.Error(), "not installed")
	assert.Contains(t, err.Error(), "which is not installed")

	// Nothing dangling: the human identity file must not exist.
	assert.NoFileExists(t, filepath.Join(home, ".punt-labs", "ethos", "identities", "unseeded-user.yaml"))
	assert.NoFileExists(t, filepath.Join(home, ".punt-labs", "ethos", "identities", "claude.yaml"))

	// Seed, then retry — now it succeeds.
	globalRoot := filepath.Join(home, ".punt-labs", "ethos")
	skillsRoot := filepath.Join(home, ".claude", "skills")
	_, seedErr := seed.Seed(globalRoot, skillsRoot, false)
	require.NoError(t, seedErr)

	_, stderr, err := execHandler(t, "setup", "--file", cfgPath)
	require.NoError(t, err, "stderr: %s", stderr)
	assert.FileExists(t, filepath.Join(home, ".punt-labs", "ethos", "identities", "unseeded-user.yaml"))
}

// TestSetup_RepairsMissingTeamKey pins the S1 fix: an interrupted
// activation (or `ethos team bundle use`) can leave active_bundle set with
// no team key. A later setup that hits the "already active" skip branch
// must repair the team key rather than reporting success and leaving
// SessionStart with no team context.
func TestSetup_RepairsMissingTeamKey(t *testing.T) {
	_, repo := setupTestEnv(t)

	cfgPath := filepath.Join(repo, "setup.yaml")
	writeSetupFile(t, cfgPath, "name: Interrupted User\nhandle: interrupted-user\n")

	// First setup activates foundation fully.
	_, _, err := execHandler(t, "setup", "--file", cfgPath)
	require.NoError(t, err)

	// Simulate an interrupted activation: active_bundle written, team lost.
	writeRepoConfigFile(t, repo, "agent: claude\nactive_bundle: foundation\n")
	team, err := resolve.ResolveTeam(repo)
	require.NoError(t, err)
	require.Empty(t, team, "precondition: team key must be missing")

	// Re-run setup (no --bundle change → the skip branch). It must self-heal.
	_, stderr, err := execHandler(t, "setup", "--file", cfgPath)
	require.NoError(t, err, "stderr: %s", stderr)

	team, err = resolve.ResolveTeam(repo)
	require.NoError(t, err)
	assert.Equal(t, "foundation", team, "missing team key must be repaired on re-run")
}

// TestEnsureTeamKey pins the N1 ruling: an absent team key is repaired, but
// a team key that merely DIFFERS from the active bundle is a legitimate
// repo-local choice — warn, but never overwrite. (Driven at the unit level
// because a divergent team that names a non-existent team would fail the
// later agent-file generation, which is unrelated to this behavior.)
func TestEnsureTeamKey(t *testing.T) {
	t.Run("absent repairs", func(t *testing.T) {
		repo := t.TempDir()
		writeRepoConfigFile(t, repo, "agent: claude\nactive_bundle: foundation\n")
		var buf bytes.Buffer
		require.NoError(t, ensureTeamKey(&buf, repo, "foundation", "", false))
		assert.Contains(t, buf.String(), `repaired: team "foundation"`)
		team, err := resolve.ResolveTeam(repo)
		require.NoError(t, err)
		assert.Equal(t, "foundation", team)
	})

	t.Run("custom-team mismatch: single-direction warning, untouched", func(t *testing.T) {
		repo := t.TempDir()
		writeRepoConfigFile(t, repo, "agent: claude\nactive_bundle: foundation\nteam: custom-team\n")
		var buf bytes.Buffer
		// team is not a known bundle → offer only the align-to-active remedy.
		require.NoError(t, ensureTeamKey(&buf, repo, "foundation", "custom-team", false))
		assert.Contains(t, buf.String(), "warning:")
		assert.Contains(t, buf.String(), `team "custom-team"`)
		assert.Contains(t, buf.String(), `active bundle "foundation"`)
		assert.Contains(t, buf.String(), `ethos team activate foundation`)
		assert.NotContains(t, buf.String(), "complete a switch",
			"a custom team is not a half-switch — no second direction")
		team, err := resolve.ResolveTeam(repo)
		require.NoError(t, err)
		assert.Equal(t, "custom-team", team, "a divergent team key must not be overwritten")
	})

	t.Run("known-bundle mismatch: two-direction warning, untouched", func(t *testing.T) {
		repo := t.TempDir()
		writeRepoConfigFile(t, repo, "agent: claude\nactive_bundle: foundation\nteam: sample\n")
		var buf bytes.Buffer
		// team names a known bundle → may be a half-finished switch; offer both.
		require.NoError(t, ensureTeamKey(&buf, repo, "foundation", "sample", true))
		out := buf.String()
		assert.Contains(t, out, "warning:")
		assert.Contains(t, out, `ethos team activate foundation`, "align-to-active remedy")
		assert.Contains(t, out, `ethos team activate sample`, "complete-the-switch remedy")
		assert.Contains(t, out, "complete a switch")
		team, err := resolve.ResolveTeam(repo)
		require.NoError(t, err)
		assert.Equal(t, "sample", team, "a divergent team key must not be overwritten")
	})

	t.Run("match is a no-op", func(t *testing.T) {
		repo := t.TempDir()
		writeRepoConfigFile(t, repo, "agent: claude\nactive_bundle: foundation\nteam: foundation\n")
		var buf bytes.Buffer
		require.NoError(t, ensureTeamKey(&buf, repo, "foundation", "foundation", false))
		assert.Empty(t, buf.String(), "a matching team key produces no output")
	})
}

// TestSetup_HardValidation_BadStyle proves a writing_style slug that is
// not installed fails hard rather than writing a dangling reference.
func TestSetup_HardValidation_BadStyle(t *testing.T) {
	home, repo := setupTestEnv(t)

	cfgPath := filepath.Join(repo, "setup.yaml")
	writeSetupFile(t, cfgPath, "name: Typo User\nhandle: typo-user\nwriting_style: not-a-real-style\n")

	_, _, err := execHandler(t, "setup", "--file", cfgPath)
	require.Error(t, err)
	assert.Contains(t, err.Error(), `references writing style "not-a-real-style"`)
	assert.Contains(t, err.Error(), "which is not installed")

	assert.NoFileExists(t, filepath.Join(home, ".punt-labs", "ethos", "identities", "typo-user.yaml"))
}

// TestSetup_ValidateCallIsLive proves setup's structural validation runs
// through identity.Validate at Save time. A malformed handle is caught by
// human.Validate() — the error carries the "creating human identity"
// context only that branch produces, and no identity file is written. If
// the Validate() call were dropped, the bad handle would fall through to
// Store.Save (which validates refs, not structure) and a file named for
// the bad handle would be written, failing this test.
func TestSetup_ValidateCallIsLive(t *testing.T) {
	home, repo := setupTestEnv(t)

	cfgPath := filepath.Join(repo, "setup.yaml")
	writeSetupFile(t, cfgPath, "name: Bad Handle User\nhandle: Bad Handle\n")

	_, _, err := execHandler(t, "setup", "--file", cfgPath)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "creating human identity",
		"a malformed handle must be rejected by human.Validate(), not an inline check")
	assert.Contains(t, err.Error(), "must be lowercase alphanumeric")

	// Nothing dangling: no identity file for the malformed handle.
	entries, readErr := os.ReadDir(filepath.Join(home, ".punt-labs", "ethos", "identities"))
	if readErr == nil {
		for _, e := range entries {
			assert.NotContains(t, e.Name(), "Bad Handle",
				"no identity file should be written for a rejected handle")
		}
	}
}

// TestSetup_EmailGitHubRoundTrip proves an explicit email and github in the
// --file are persisted on the human identity.
func TestSetup_EmailGitHubRoundTrip(t *testing.T) {
	home, repo := setupTestEnv(t)

	cfgPath := filepath.Join(repo, "setup.yaml")
	writeSetupFile(t, cfgPath, "name: Alice Bind\nhandle: alice-bind\nemail: alice@corp.example\ngithub: alice-gh\n")

	_, stderr, err := execHandler(t, "setup", "--file", cfgPath)
	require.NoError(t, err, "stderr: %s", stderr)

	store := identity.NewStore(filepath.Join(home, ".punt-labs", "ethos"))
	human, err := store.Load("alice-bind", identity.Reference(true))
	require.NoError(t, err)
	assert.Equal(t, "alice@corp.example", human.Email)
	assert.Equal(t, "alice-gh", human.GitHub)
}

// TestSetup_EmailDefaultsFromGit proves that when --file omits email, setup
// defaults it to git user.email, and the created identity is then resolvable
// by that email through resolve.Resolve — the core fresh-machine fix.
func TestSetup_EmailDefaultsFromGit(t *testing.T) {
	home, repo := setupTestEnv(t) // gitInitDir set user.email = test-user@example.com

	cfgPath := filepath.Join(repo, "setup.yaml")
	writeSetupFile(t, cfgPath, "name: Git Default\nhandle: git-default\n")

	_, stderr, err := execHandler(t, "setup", "--file", cfgPath)
	require.NoError(t, err, "stderr: %s", stderr)

	globalRoot := filepath.Join(home, ".punt-labs", "ethos")
	store := identity.NewStore(globalRoot)
	human, err := store.Load("git-default", identity.Reference(true))
	require.NoError(t, err)
	assert.Equal(t, "test-user@example.com", human.Email, "email must default to git user.email")

	// The identity resolves by git email: no session, git user.name unset,
	// so resolve falls to the email step (resolve.Resolve step 3).
	handle, err := resolve.Resolve(store, session.NewStore(globalRoot), repo)
	require.NoError(t, err)
	assert.Equal(t, "git-default", handle, "created identity must resolve by git email")
}

// TestSetup_WhitespaceEmailFallsToGitDefault proves a whitespace-only email
// in --file is not treated as a supplied value: it is trimmed to empty and
// falls to the git user.email default, never persisted blank.
func TestSetup_WhitespaceEmailFallsToGitDefault(t *testing.T) {
	home, repo := setupTestEnv(t) // gitInitDir set user.email = test-user@example.com

	cfgPath := filepath.Join(repo, "setup.yaml")
	writeSetupFile(t, cfgPath, "name: Blank Email\nhandle: blank-email\nemail: \"   \"\n")

	_, stderr, err := execHandler(t, "setup", "--file", cfgPath)
	require.NoError(t, err, "stderr: %s", stderr)

	store := identity.NewStore(filepath.Join(home, ".punt-labs", "ethos"))
	human, err := store.Load("blank-email", identity.Reference(true))
	require.NoError(t, err)
	assert.Equal(t, "test-user@example.com", human.Email, "whitespace email must fall to git default, not persist blank")
}

// TestSetup_MalformedEmailRejected proves a syntactically invalid email in
// --file is rejected by identity.Validate with the value named, and nothing
// is written.
func TestSetup_MalformedEmailRejected(t *testing.T) {
	home, repo := setupTestEnv(t)

	cfgPath := filepath.Join(repo, "setup.yaml")
	writeSetupFile(t, cfgPath, "name: Bad Email\nhandle: bad-email\nemail: not-an-email\n")

	_, _, err := execHandler(t, "setup", "--file", cfgPath)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "is not a valid address")
	assert.Contains(t, err.Error(), "not-an-email", "error must name the bad value")

	assert.NoFileExists(t, filepath.Join(home, ".punt-labs", "ethos", "identities", "bad-email.yaml"))
	assert.NoFileExists(t, filepath.Join(home, ".punt-labs", "ethos", "identities", "claude.yaml"))
}

// TestSetup_HardFailNoEmail proves setup fails hard with an actionable remedy
// when no email is given and git user.email is unset, and writes nothing.
func TestSetup_HardFailNoEmail(t *testing.T) {
	home, repo := setupTestEnv(t)

	// Remove the repo-local email so neither the file nor git supplies one.
	unset := testhelpers.GitCommand("-C", repo, "config", "--unset", "user.email")
	unset.Env = []string{
		"HOME=" + home,
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_SYSTEM=/dev/null",
		"PATH=" + os.Getenv("PATH"),
	}
	out, err := unset.CombinedOutput()
	require.NoError(t, err, "git config --unset: %s", out)

	cfgPath := filepath.Join(repo, "setup.yaml")
	writeSetupFile(t, cfgPath, "name: No Email\nhandle: no-email\n")

	_, _, err = execHandler(t, "setup", "--file", cfgPath)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no email")
	assert.Contains(t, err.Error(), "set git user.email")

	// Nothing dangling: neither identity file is written.
	assert.NoFileExists(t, filepath.Join(home, ".punt-labs", "ethos", "identities", "no-email.yaml"))
	assert.NoFileExists(t, filepath.Join(home, ".punt-labs", "ethos", "identities", "claude.yaml"))
}

func TestSetup_NameRequired(t *testing.T) {
	_, repo := setupTestEnv(t)

	cfgPath := filepath.Join(repo, "setup.yaml")
	writeSetupFile(t, cfgPath, `handle: no-name`)

	_, _, err := execHandler(t, "setup", "--file", cfgPath)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "name is required")
}

func TestSetup_HandleValidation(t *testing.T) {
	cases := []struct {
		name   string
		handle string
	}{
		{"uppercase and spaces", "BAD HANDLE"},
		{"trailing hyphen", "abc-"},
		{"leading hyphen", "-abc"},
		{"double hyphen only", "--"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, repo := setupTestEnv(t)

			cfgPath := filepath.Join(repo, "setup.yaml")
			writeSetupFile(t, cfgPath, "name: Bad Handle\nhandle: "+tc.handle+"\n")

			_, _, err := execHandler(t, "setup", "--file", cfgPath)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "must be lowercase alphanumeric")
		})
	}
}

func TestSetup_DefaultHandle(t *testing.T) {
	home, repo := setupTestEnv(t)

	cfgPath := filepath.Join(repo, "setup.yaml")
	writeSetupFile(t, cfgPath, `name: Priya Chandran`)

	_, _, err := execHandler(t, "setup", "--file", cfgPath)
	require.NoError(t, err)

	// Should slugify the name to "priya-chandran".
	assert.FileExists(t, filepath.Join(home, ".punt-labs", "ethos", "identities", "priya-chandran.yaml"))
}

func TestSetup_MergeExistingConfig(t *testing.T) {
	_, repo := setupTestEnv(t)

	// Pre-create a repo config with a custom agent.
	writeRepoConfigFile(t, repo, "agent: custom-agent\n")

	cfgPath := filepath.Join(repo, "setup.yaml")
	writeSetupFile(t, cfgPath, `name: Merge User
handle: merge-user
`)

	_, _, err := execHandler(t, "setup", "--file", cfgPath)
	require.NoError(t, err)

	// Original agent key preserved.
	configData, err := os.ReadFile(filepath.Join(repo, ".punt-labs", "ethos.yaml"))
	require.NoError(t, err)
	assert.Contains(t, string(configData), "agent: custom-agent")
	// New keys added.
	assert.Contains(t, string(configData), "active_bundle: foundation")
}

// writeGitmodulesLegacy writes a .gitmodules at repo root with a single
// legacy entry pointing .punt-labs/ethos at url.
func writeGitmodulesLegacy(t *testing.T, repo, url string) {
	t.Helper()
	body := "[submodule \".punt-labs/ethos\"]\n\tpath = .punt-labs/ethos\n\turl = " + url + "\n"
	require.NoError(t, os.WriteFile(filepath.Join(repo, ".gitmodules"), []byte(body), 0o644))
}

func TestSetup_LegacySubmoduleDetected(t *testing.T) {
	_, repo := setupTestEnv(t)

	// Create a fake legacy submodule.
	legacyDir := filepath.Join(repo, ".punt-labs", "ethos")
	require.NoError(t, os.MkdirAll(legacyDir, 0o755))
	writeGitmodulesLegacy(t, repo, "git@github.com:punt-labs/team.git")

	cfgPath := filepath.Join(repo, "setup.yaml")
	writeSetupFile(t, cfgPath, `name: Legacy User
handle: legacy-user
`)

	_, stderr, err := execHandler(t, "setup", "--file", cfgPath)
	require.NoError(t, err)
	assert.Contains(t, stderr, "legacy submodule detected")
	assert.Contains(t, stderr, "No action needed")
}

// TestWritingStyleMenu_SurfacesWarnings pins the S4 fix: the wizard's
// style step surfaces per-entry List warnings instead of silently
// dropping corrupt entries from the menu.
func TestWritingStyleMenu_SurfacesWarnings(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	stylesDir := filepath.Join(home, ".punt-labs", "ethos", "writing-styles")
	require.NoError(t, os.MkdirAll(stylesDir, 0o755))
	// A valid entry and a malformed-slug entry (List warns on the latter).
	require.NoError(t, os.WriteFile(filepath.Join(stylesDir, "good.md"), []byte("# Good\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(stylesDir, "Bad Style.md"), []byte("# Bad\n"), 0o644))

	var errw bytes.Buffer
	styles := writingStyleMenu(&errw)

	assert.Contains(t, errw.String(), "ethos: warning:", "corrupt entry must surface a warning")
	assert.Contains(t, errw.String(), "Bad Style", "warning must name the offending entry")
	var slugs []string
	for _, a := range styles {
		slugs = append(slugs, a.Slug)
	}
	assert.Contains(t, slugs, "good", "valid entries still returned")
}

// TestSetup_RejectsMalformedAgentKey pins the S6 fix: a present-but-
// non-string agent key in the repo config is surfaced as an error, not
// silently clobbered.
func TestSetup_RejectsMalformedAgentKey(t *testing.T) {
	_, repo := setupTestEnv(t)

	// Pre-existing config with a malformed (list-valued) agent key.
	writeRepoConfigFile(t, repo, "agent:\n  - one\n  - two\n")

	cfgPath := filepath.Join(repo, "setup.yaml")
	writeSetupFile(t, cfgPath, "name: Malformed User\nhandle: malformed-user\n")

	_, _, err := execHandler(t, "setup", "--file", cfgPath)
	require.Error(t, err)
	// setup refuses at locate time: the config is part of the store, and a
	// store ethos cannot read is not written to.
	assert.Contains(t, err.Error(), "parsing repo config")

	// The malformed key is not clobbered.
	body := readRepoConfigFile(t, repo)
	assert.Contains(t, body, "- one", "malformed agent key must be left intact for the user to fix")
}

func TestSetup_ResolveStyleChoice(t *testing.T) {
	attrs := []*attribute.Attribute{
		{Slug: "concise-quantified"},
		{Slug: "narrative"},
		{Slug: "conversational"},
	}
	tests := []struct {
		choice string
		want   string
	}{
		{"1", "concise-quantified"},
		{"2", "narrative"},
		{"3", "conversational"},
		{"narrative", "narrative"},
		{"custom-slug", "custom-slug"},
	}
	for _, tt := range tests {
		t.Run(tt.choice, func(t *testing.T) {
			assert.Equal(t, tt.want, resolveStyleChoice(tt.choice, attrs))
		})
	}
}

func TestSetup_AgentWritingStyleDefault(t *testing.T) {
	home, repo := setupTestEnv(t)

	// No writing style specified -- agent should get concise-quantified.
	cfgPath := filepath.Join(repo, "setup.yaml")
	writeSetupFile(t, cfgPath, `name: No Style
handle: no-style
`)

	_, _, err := execHandler(t, "setup", "--file", cfgPath)
	require.NoError(t, err)

	store := identity.NewStore(filepath.Join(home, ".punt-labs", "ethos"))
	agent, err := store.Load("claude", identity.Reference(true))
	require.NoError(t, err)
	assert.Equal(t, "concise-quantified", agent.WritingStyle)
}

func TestSetup_HumanNoWritingStyle(t *testing.T) {
	home, repo := setupTestEnv(t)

	cfgPath := filepath.Join(repo, "setup.yaml")
	writeSetupFile(t, cfgPath, `name: Plain Jane
handle: plain-jane
`)

	_, _, err := execHandler(t, "setup", "--file", cfgPath)
	require.NoError(t, err)

	store := identity.NewStore(filepath.Join(home, ".punt-labs", "ethos"))
	human, err := store.Load("plain-jane", identity.Reference(true))
	require.NoError(t, err)
	assert.Empty(t, human.WritingStyle)
}

// TestSetup_FromWorktreeWritesConfigToStoreAgentsToCheckout pins the Bugbot
// HIGH on PR #370: setup is a config WRITER + agent generator. Its config /
// bundle / team writes must land in the shared store (where team activate and
// sessions read them), while the generated .claude/agents go to the checkout.
// From a linked worktree a single root wrote config into the checkout, where
// the store-rooted readers never look.
func TestSetup_FromWorktreeWritesConfigToStoreAgentsToCheckout(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	setupBundle = "foundation"
	setupSolo = false
	setupFile = ""
	t.Cleanup(func() { setupBundle = "foundation"; setupSolo = false; setupFile = "" })

	home := t.TempDir()
	base := t.TempDir()
	main := filepath.Join(base, "main")
	require.NoError(t, os.MkdirAll(main, 0o755))

	t.Setenv("HOME", home)
	t.Setenv("USER", "test-user")
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_SYSTEM", "/dev/null")

	git := func(dir string, args ...string) {
		t.Helper()
		cmd := testhelpers.GitCommand(append([]string{"-C", dir}, args...)...)
		cmd.Env = []string{
			"HOME=" + home,
			"GIT_CONFIG_GLOBAL=/dev/null",
			"GIT_CONFIG_SYSTEM=/dev/null",
			"PATH=" + os.Getenv("PATH"),
		}
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "git %v: %s", args, out)
	}
	git(main, "init")
	git(main, "config", "user.email", "t@example.com")
	git(main, "config", "user.name", "t")
	git(main, "commit", "--allow-empty", "-m", "init")

	// Seed global bundles (foundation) so bundle activation resolves.
	globalRoot := filepath.Join(home, ".punt-labs", "ethos")
	skillsRoot := filepath.Join(home, ".claude", "skills")
	_, err := seed.Seed(globalRoot, skillsRoot, false)
	require.NoError(t, err, "seed failed")

	// Run setup from a linked worktree.
	wt := filepath.Join(base, "wt")
	git(main, "worktree", "add", wt)
	t.Chdir(wt)

	cfgPath := filepath.Join(wt, "setup.yaml")
	writeSetupFile(t, cfgPath, `
name: Priya Chandran
handle: priya-chandran
writing_style: concise-quantified
`)

	stdout, stderr, err := execHandler(t, "setup", "--file", cfgPath)
	require.NoError(t, err, "stderr: %s\nstdout: %s", stderr, stdout)

	// Config written to the MAIN store — the tree team activate + sessions read.
	mainCfg := filepath.Join(main, ".punt-labs", "ethos.yaml")
	require.FileExists(t, mainCfg)
	data, err := os.ReadFile(mainCfg)
	require.NoError(t, err)
	assert.Contains(t, string(data), "agent: claude")
	assert.Contains(t, string(data), "active_bundle: foundation")

	// Config must NOT be written into the worktree.
	_, statErr := os.Stat(filepath.Join(wt, ".punt-labs", "ethos.yaml"))
	assert.True(t, os.IsNotExist(statErr),
		"repo config must go to the store, not the worktree checkout")

	// Agents generated into the WORKTREE checkout (where its Claude reads them).
	entries, err := os.ReadDir(filepath.Join(wt, ".claude", "agents"))
	require.NoError(t, err)
	assert.NotEmpty(t, entries, "agents must be generated into the worktree checkout")

	// Agents must NOT be generated into the store/main tree.
	_, statErr = os.Stat(filepath.Join(main, ".claude", "agents"))
	assert.True(t, os.IsNotExist(statErr),
		"agents must not be generated into the store tree")
}

// TestSetup_BadOverrideFailsLoudNotSilentSkip pins the Bugbot HIGH F-A on PR
// #370: a set-but-refused ETHOS_REPO_ROOT (nonexistent) makes CheckoutRootIfAny
// return "" even though the cwd IS a real repo. setup must fail loud, not
// silently create identities, skip repo config/bundle/team, and report success.
func TestSetup_BadOverrideFailsLoudNotSilentSkip(t *testing.T) {
	_, repo := setupTestEnv(t) // chdirs into a real git repo
	t.Setenv("ETHOS_REPO_ROOT", filepath.Join(repo, "does-not-exist"))

	cfgPath := filepath.Join(repo, "setup.yaml")
	writeSetupFile(t, cfgPath, `
name: Priya Chandran
handle: priya-chandran
writing_style: concise-quantified
`)

	_, stderr, err := execHandler(t, "setup", "--file", cfgPath)
	require.Error(t, err,
		"a refused override must fail loud, not succeed with repo config skipped; stderr: %s", stderr)
	assert.Contains(t, err.Error(), "ETHOS_REPO_ROOT",
		"the error must name the refused override")
}

// setup with no email in --file and an unreadable git config names the read
// error, not "no email": the address may be in the file it could not read.
func TestSetup_UnreadableGitConfigNamesTheReadError(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores permissions")
	}
	_, repo := setupTestEnv(t)
	gitCmd(t, repo, "config", "--unset", "user.email")
	cfg := filepath.Join(t.TempDir(), "gitconfig")
	require.NoError(t, os.WriteFile(cfg, []byte("[user]\n\temail = hidden@example.com\n"), 0o644))
	require.NoError(t, os.Chmod(cfg, 0o000))
	t.Cleanup(func() { _ = os.Chmod(cfg, 0o644) })
	t.Setenv("GIT_CONFIG_GLOBAL", cfg)

	setupPath := filepath.Join(repo, "setup.yaml")
	writeSetupFile(t, setupPath, "name: No Email\nhandle: no-email\nsolo: true\n")
	_, _, err := execHandler(t, "setup", "--file", setupPath)
	require.Error(t, err)
	assert.Contains(t, err.Error(), cfg)
	assert.Contains(t, err.Error(), "reading git user.email failed")
	assert.NotContains(t, err.Error(), "no email — set git user.email")
}

// TestSetup_RefusesSecondOwnerOfEmailOrGitHub: resolution matches a caller by
// email and GitHub handle, so a second identity carrying either one makes
// every later whoami ambiguous. Setup refuses before writing anything.
func TestSetup_RefusesSecondOwnerOfEmailOrGitHub(t *testing.T) {
	for _, tc := range []struct{ name, second, want string }{
		{"email", "email: jane@example.com\ngithub: pat-gh\n", `email "jane@example.com"`},
		{"github", "email: pat@example.com\ngithub: jane-gh\n", `GitHub handle "jane-gh"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home, repo := setupTestEnv(t)
			first := filepath.Join(repo, "first.yaml")
			writeSetupFile(t, first, "name: Jane Doe\nhandle: jane\nemail: jane@example.com\ngithub: jane-gh\n")
			_, stderr, err := execHandler(t, "setup", "--file", first, "--solo")
			require.NoError(t, err, "stderr: %s", stderr)

			other := t.TempDir()
			gitInitDir(t, other, home)
			t.Chdir(other)
			stampFixture(t, home, other)
			second := filepath.Join(other, "second.yaml")
			writeSetupFile(t, second, "name: Pat\nhandle: pat\n"+tc.second)

			_, _, err = execHandler(t, "setup", "--file", second, "--solo")
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
			assert.Contains(t, err.Error(), `identity "jane"`)
			for _, root := range []string{home, other} {
				assert.NoFileExists(t, filepath.Join(root, ".punt-labs", "ethos", "identities", "pat.yaml"))
			}
			assert.NoFileExists(t, filepath.Join(other, ".punt-labs", "ethos.yaml"))
		})
	}
}
