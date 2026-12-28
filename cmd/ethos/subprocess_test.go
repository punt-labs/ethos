//go:build linux || darwin

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/punt-labs/ethos/v4/internal/process"
	"github.com/punt-labs/ethos/v4/internal/testhelpers"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// cliSubprocessEnv holds the filesystem layout and env vars for a
// subprocess test of ethos CLI commands.
type cliSubprocessEnv struct {
	home string   // fake HOME
	repo string   // fake repo root
	env  []string // child process environment
}

func markHookFixtureEnabled(t *testing.T, checkout string) {
	t.Helper()
	marker := filepath.Join(checkout, ".punt-labs", "ethos", "enabled")
	require.NoError(t, os.MkdirAll(filepath.Dir(marker), 0o755))
	require.NoError(t, os.WriteFile(marker, nil, 0o644))
}

// setupCLISubprocessEnv creates the minimal filesystem the ethos binary
// needs: a global identity store, a repo with config, and a real git init
// so CheckoutRootIfAny stops at the fake repo rather than the real one.
func setupCLISubprocessEnv(t *testing.T) *cliSubprocessEnv {
	t.Helper()

	home := t.TempDir()
	repo := t.TempDir()

	// Global identity store.
	globalEthos := filepath.Join(home, ".punt-labs", "ethos")
	globalIDs := filepath.Join(globalEthos, "identities")
	require.NoError(t, os.MkdirAll(globalIDs, 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(globalEthos, "sessions"), 0o700))

	idData, err := yaml.Marshal(map[string]interface{}{
		"name":   "Test Agent",
		"handle": "test-agent",
		"kind":   "agent",
	})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(globalIDs, "test-agent.yaml"), idData, 0o644))

	// Repo: git init so CheckoutRootIfAny stops here.
	repoEthos := filepath.Join(repo, ".punt-labs", "ethos")
	require.NoError(t, os.MkdirAll(filepath.Join(repoEthos, "identities"), 0o755))

	gitEnv := []string{
		"HOME=" + home,
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_SYSTEM=/dev/null",
		"PATH=" + os.Getenv("PATH"),
	}
	gitInit := testhelpers.GitCommand("init", repo)
	gitInit.Env = gitEnv
	initOut, initErr := gitInit.CombinedOutput()
	require.NoError(t, initErr, "git init failed: %s", initOut)
	markHookFixtureEnabled(t, repo)

	// Repo config pointing at test-agent.
	cfgData, err := yaml.Marshal(map[string]string{"agent": "test-agent"})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(repo, ".punt-labs", "ethos.yaml"), cfgData, 0o644))

	// A seal-invoking pre-commit hook, as install.sh would leave it, so the
	// doctor seal-hook check passes for a fully set-up repo. Guarded exactly
	// like hooks/pre-commit.sh: a repo that commits with no ethos on PATH
	// (CI) must pass through, not fail the commit. The `audit seal` call is on
	// an uncommented line so the doctor active-call check still sees it.
	require.NoError(t, os.WriteFile(filepath.Join(repo, ".git", "hooks", "pre-commit"),
		[]byte("#!/bin/sh\ncommand -v ethos >/dev/null 2>&1 || exit 0\nethos audit seal || exit 2\n"), 0o755))

	env := []string{
		"HOME=" + home,
		// USER matches the identity handle so resolve.Resolve step 4
		// ($USER → handle field) resolves whoami without a git config.
		"USER=test-agent",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_SYSTEM=/dev/null",
		"PATH=" + os.Getenv("PATH"),
	}

	stampFixture(t, home, repo)

	return &cliSubprocessEnv{home: home, repo: repo, env: testhelpers.CoverEnv(env)}
}

// withForcedNotUnderClaudeCode appends process.ForceNotUnderClaudeCodeEnv
// to env. This suite normally runs inside a real Claude Code session, so a
// spawned ethos binary's own process ancestry genuinely includes a claude
// process no matter which env vars a fixture's list omits (DES-074's
// ancestor-walk UnderClaudeCode signal cannot be defeated by env alone).
// Every runCLI invocation goes through this single choke point rather than
// requiring each of the many hand-rolled env lists across this package's
// test files to remember it individually. It is a no-op for a fixture that
// also sets ETHOS_SESSION: that path resolves before UnderClaudeCode is
// ever consulted (SessionID checks ETHOS_SESSION first), so the two never
// conflict — no test here exercises the "under Claude Code via CLAUDE_PID/
// CLAUDECODE, no explicit session" path through a spawned subprocess.
func withForcedNotUnderClaudeCode(env []string) []string {
	out := append(append([]string{}, env...), process.ForceNotUnderClaudeCodeEnv+"=1")
	return testhelpers.CoverEnv(withTempCeiling(out))
}

// withTempCeiling carries the test run's git ceiling into a child built from
// a fresh environment, unless the caller set its own: a child whose cwd is a
// temp dir under a TMPDIR inside a checkout must not take that checkout for
// its own (PL-2233).
func withTempCeiling(env []string) []string {
	for _, kv := range env {
		if strings.HasPrefix(kv, "GIT_CEILING_DIRECTORIES=") {
			return env
		}
	}
	if ceiling := os.Getenv("GIT_CEILING_DIRECTORIES"); ceiling != "" {
		return append(env, "GIT_CEILING_DIRECTORIES="+ceiling)
	}
	return env
}

// runCLI spawns ethosBinary with the given args, waits up to 5 seconds,
// and returns stdout, stderr, and the exit code. It does not call t.Fatal
// on non-zero exit — many tests assert the exit code directly.
func runCLI(t *testing.T, se *cliSubprocessEnv, args ...string) (stdout, stderr string, exitCode int) {
	t.Helper()

	cmd := exec.Command(ethosBinary, args...)
	if se != nil {
		cmd.Dir = se.repo
		if cmd.Dir == "" {
			// No repo named: run in an empty one, never in the repository
			// these tests live in, whose own store would leak into the result.
			cmd.Dir = isolatedRepo(t)
		}
		cmd.Env = withForcedNotUnderClaudeCode(se.env)
	}

	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf

	require.NoError(t, cmd.Start())

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	select {
	case waitErr := <-done:
		if waitErr != nil {
			if exitErr, ok := waitErr.(*exec.ExitError); ok {
				return outBuf.String(), errBuf.String(), exitErr.ExitCode()
			}
			t.Fatalf("ethos %v: unexpected error: %v", args, waitErr)
		}
		return outBuf.String(), errBuf.String(), 0
	case <-time.After(30 * time.Second):
		// Kill, then wait for cmd.Wait() to return before reading either
		// buffer. The os/exec output-copy goroutine writes into errBuf until
		// Wait completes; reading it while that goroutine is live is a data
		// race the -race gate catches. 30s (up from 5s) only ever elapses on
		// a genuine hang — a real-git-commit subprocess under full -race
		// package load can legitimately approach the old 5s bound.
		_ = cmd.Process.Kill()
		<-done
		t.Fatalf("ethos %v hung — did not exit within 30 seconds\nstderr: %s", args, errBuf.String())
		return "", "", -1
	}
}

func TestCLIProcessStatementCoverage(t *testing.T) {
	if os.Getenv(testhelpers.ProcessCoverDir) == "" {
		t.Skip("requires subprocess coverage selection")
	}
	require.NotEmpty(t, ethosBinary)
	t.Setenv(testhelpers.ProcessCoverDir, t.TempDir())
	stdout, stderr, code := runCLI(t, setupCLISubprocessEnv(t), "version", "--json")
	require.Zero(t, code, "stdout: %s, stderr: %s", stdout, stderr)
	matches, err := filepath.Glob(filepath.Join(os.Getenv(testhelpers.ProcessCoverDir), "covcounters.*"))
	require.NoError(t, err)
	require.NotEmpty(t, matches, "CLI subprocess wrote no statement coverage counters")
}

func TestCLI_Version(t *testing.T) {
	if ethosBinary == "" {
		t.Skip("ethos binary not built")
	}

	stdout, _, exitCode := runCLI(t, nil, "version")
	assert.Equal(t, 0, exitCode)
	assert.NotEmpty(t, stdout, "version output should be non-empty")
	// Output is "ethos <version>". TestMain builds this binary with a bare
	// `go build`, which skips the Makefile's -ldflags. On Go 1.24+, a build
	// run from inside a VCS checkout (this repo) still stamps a real module
	// version into runtime/debug.BuildInfo derived from `git describe` —
	// resolveVersion's fallback path (ethos-vqbk) surfaces exactly that,
	// with a "+dirty" suffix when the checkout has uncommitted changes. A
	// checkout with no VCS info (e.g. GOFLAGS=-buildvcs=false) instead
	// stamps "(devel)", which resolveVersion normalizes to "dev". Accept
	// any of: an optional "v" prefix, a semver-shaped number, an optional
	// "+dirty" suffix, or the "dev" fallback.
	assert.Regexp(t, `ethos v?(\d+\.\d+(\.\d+)?(\+dirty)?|dev)`, stdout)
}

func TestCLI_Whoami(t *testing.T) {
	if ethosBinary == "" {
		t.Skip("ethos binary not built")
	}

	se := setupCLISubprocessEnv(t)
	stdout, stderr, exitCode := runCLI(t, se, "whoami")
	t.Logf("stdout: %s", stdout)
	t.Logf("stderr: %s", stderr)

	assert.Equal(t, 0, exitCode)
	assert.Contains(t, stdout, "test-agent")
}

func TestCLI_WhoamiJSON(t *testing.T) {
	if ethosBinary == "" {
		t.Skip("ethos binary not built")
	}

	se := setupCLISubprocessEnv(t)
	stdout, stderr, exitCode := runCLI(t, se, "whoami", "--json")
	t.Logf("stdout: %s", stdout)
	t.Logf("stderr: %s", stderr)

	assert.Equal(t, 0, exitCode)
	require.NotEmpty(t, stdout, "stdout should contain JSON output")
	var result map[string]interface{}
	require.NoError(t, json.Unmarshal([]byte(stdout), &result), "stdout should be valid JSON")
	assert.Equal(t, "test-agent", result["handle"])
}

func TestCLI_List(t *testing.T) {
	if ethosBinary == "" {
		t.Skip("ethos binary not built")
	}

	se := setupCLISubprocessEnv(t)
	stdout, stderr, exitCode := runCLI(t, se, "identity", "list")
	t.Logf("stdout: %s", stdout)
	t.Logf("stderr: %s", stderr)

	assert.Equal(t, 0, exitCode)
	assert.Contains(t, stdout, "test-agent")
}

func TestCLI_Show(t *testing.T) {
	if ethosBinary == "" {
		t.Skip("ethos binary not built")
	}

	se := setupCLISubprocessEnv(t)
	stdout, stderr, exitCode := runCLI(t, se, "identity", "show", "test-agent")
	t.Logf("stdout: %s", stdout)
	t.Logf("stderr: %s", stderr)

	assert.Equal(t, 0, exitCode)
	assert.Contains(t, stdout, "test-agent")
}

func TestCLI_ShowJSON(t *testing.T) {
	if ethosBinary == "" {
		t.Skip("ethos binary not built")
	}

	se := setupCLISubprocessEnv(t)
	stdout, stderr, exitCode := runCLI(t, se, "identity", "show", "test-agent", "--json")
	t.Logf("stdout: %s", stdout)
	t.Logf("stderr: %s", stderr)

	assert.Equal(t, 0, exitCode)
	require.NotEmpty(t, stdout, "stdout should contain JSON output")
	var result map[string]interface{}
	require.NoError(t, json.Unmarshal([]byte(stdout), &result), "stdout should be valid JSON")
	assert.Equal(t, "test-agent", result["handle"])
}

// TestCLI_MissingActiveBundle verifies that a repo configured with an
// active_bundle that does not exist produces a fatal error on stderr
// rather than silently falling back to 2-layer resolution. Users with
// misconfigured bundles must see a diagnostic.
func TestCLI_MissingActiveBundle(t *testing.T) {
	if ethosBinary == "" {
		t.Skip("ethos binary not built")
	}

	se := setupCLISubprocessEnv(t)

	// Point active_bundle at a name that has no matching directory
	// in either repo or global scope.
	cfgData, err := yaml.Marshal(map[string]string{
		"agent":         "test-agent",
		"active_bundle": "does-not-exist",
	})
	require.NoError(t, err)
	cfgPath := filepath.Join(se.repo, ".punt-labs", "ethos.yaml")
	require.NoError(t, os.WriteFile(cfgPath, cfgData, 0o644))

	_, stderr, exitCode := runCLI(t, se, "identity", "list")
	assert.NotEqual(t, 0, exitCode, "CLI must fail when active_bundle is missing")
	assert.Contains(t, stderr, "bundle or policy configuration is unusable")
	assert.Contains(t, stderr, "does-not-exist")
}

// TestCLI_BundleFlow exercises the end-to-end user story for team
// bundles: seed foundation → list → activate → show active → show team →
// deactivate. It uses a fresh temp HOME and a git-init'd repo so the
// resolver stops at the test fixture rather than a real ancestor.
func TestCLI_BundleFlow(t *testing.T) {
	if ethosBinary == "" {
		t.Skip("ethos binary not built")
	}

	// setupCLISubprocessEnv pre-creates .punt-labs/ethos/ as a legacy
	// repo-local layer, which makes `team active` report "(legacy)"
	// before any bundle activation. The bundle flow test needs a clean
	// repo with no legacy directory, so set up inline.
	home := t.TempDir()
	repo := t.TempDir()

	gitInit := testhelpers.GitCommand("init", repo)
	gitInit.Env = []string{
		"HOME=" + home,
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_SYSTEM=/dev/null",
		"PATH=" + os.Getenv("PATH"),
	}
	initOut, initErr := gitInit.CombinedOutput()
	require.NoError(t, initErr, "git init: %s", initOut)

	env := []string{
		"HOME=" + home,
		"USER=test-user",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_SYSTEM=/dev/null",
		"PATH=" + os.Getenv("PATH"),
	}

	se := &cliSubprocessEnv{home: home, repo: repo, env: env}

	// 1. seed — deploys embedded foundation bundle to ~/.punt-labs/ethos/bundles/foundation.
	_, stderr, code := runCLI(t, se, "seed")
	assert.Equal(t, 0, code, "seed stderr: %s", stderr)
	bundlePath := filepath.Join(home, ".punt-labs", "ethos", "bundles", "foundation")
	info, err := os.Stat(bundlePath)
	require.NoError(t, err, "foundation bundle missing at %s", bundlePath)
	assert.True(t, info.IsDir())

	// 2. team available — foundation listed with source=global.
	stdout, stderr, code := runCLI(t, se, "team", "available")
	assert.Equal(t, 0, code, "available stderr: %s", stderr)
	assert.Contains(t, stdout, "foundation")
	assert.Contains(t, stdout, "global")

	// 3. team activate foundation.
	stdout, stderr, code = runCLI(t, se, "team", "activate", "foundation")
	assert.Equal(t, 0, code, "activate stderr: %s", stderr)
	assert.Contains(t, stdout, "activated: foundation")

	// 4. team active — reports foundation.
	stdout, stderr, code = runCLI(t, se, "team", "active")
	assert.Equal(t, 0, code, "active stderr: %s", stderr)
	assert.Contains(t, stdout, "foundation")

	// 5. team show foundation — lists team members.
	stdout, stderr, code = runCLI(t, se, "team", "show", "foundation")
	assert.Equal(t, 0, code, "show stderr: %s", stderr)
	assert.Contains(t, stdout, "foundation")
	assert.Contains(t, stdout, "foundation-product")
	assert.Contains(t, stdout, "foundation-designer")

	// 6. team deactivate.
	stdout, stderr, code = runCLI(t, se, "team", "deactivate")
	assert.Equal(t, 0, code, "deactivate stderr: %s", stderr)
	assert.Contains(t, stdout, "deactivated")

	// 7. team active → (none).
	stdout, _, code = runCLI(t, se, "team", "active")
	assert.Equal(t, 0, code)
	assert.Contains(t, stdout, "(none)")
}

// TestCLI_SeedShipsNoGstack proves gstack has left the product: seeding an
// empty HOME deposits no path naming it, and no gstack pipeline is listed,
// either by default or with any seeded bundle active.
func TestCLI_SeedShipsNoGstack(t *testing.T) {
	require.NotEmpty(t, ethosBinary)
	se := setupCLISubprocessEnv(t)

	_, stderr, code := runCLI(t, se, "seed")
	require.Zero(t, code, "seed stderr: %s", stderr)

	var deposited []string
	require.NoError(t, filepath.WalkDir(se.home, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !strings.Contains(d.Name(), "gstack") {
			return nil
		}
		rel, err := filepath.Rel(se.home, path)
		if err != nil {
			return err
		}
		deposited = append(deposited, rel)
		if d.IsDir() {
			return filepath.SkipDir
		}
		return nil
	}))
	assert.Empty(t, deposited, "seed deposited gstack paths")

	assertNoGstackPipeline := func(bundle string) {
		stdout, stderr, code := runCLI(t, se, "mission", "pipeline", "list")
		require.Zero(t, code, "pipeline list stderr: %s", stderr)
		assert.NotContains(t, stdout, "gstack-", "pipeline list with bundle %q", bundle)
	}
	assertNoGstackPipeline("")

	entries, err := os.ReadDir(filepath.Join(se.home, ".punt-labs", "ethos", "bundles"))
	require.NoError(t, err)
	require.NotEmpty(t, entries, "seed deployed no bundles")
	// A bundle cannot be activated over the fixture's legacy repo layer.
	require.NoError(t, os.RemoveAll(filepath.Join(se.repo, ".punt-labs", "ethos")))
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		_, stderr, code := runCLI(t, se, "team", "activate", e.Name())
		require.Zero(t, code, "activate %s stderr: %s", e.Name(), stderr)
		assertNoGstackPipeline(e.Name())
		_, stderr, code = runCLI(t, se, "team", "deactivate")
		require.Zero(t, code, "deactivate %s stderr: %s", e.Name(), stderr)
	}
}

// A repo whose config still names the removed gstack bundle, on a machine
// with no copy of it: seed cannot put it there, so it says so and names the
// remedy. It also reports each flat skill copy it removes.
func TestCLI_SeedWarnsWhenTheActiveBundleIsNotShipped(t *testing.T) {
	require.NotEmpty(t, ethosBinary)
	se := setupCLISubprocessEnv(t)
	require.NoError(t, os.WriteFile(filepath.Join(se.repo, ".punt-labs", "ethos.yaml"),
		[]byte("active_bundle: gstack\n"), 0o600))

	_, stderr, code := runCLI(t, se, "seed")
	require.Zero(t, code, "seed stderr: %s", stderr)
	assert.Contains(t, stderr, `active_bundle "gstack"`)
	assert.Contains(t, stderr, "ethos team activate foundation")

	require.NoError(t, os.WriteFile(filepath.Join(se.repo, ".punt-labs", "ethos.yaml"),
		[]byte("active_bundle: foundation\n"), 0o600))
	_, stderr, code = runCLI(t, se, "seed")
	require.Zero(t, code, "seed stderr: %s", stderr)
	assert.NotContains(t, stderr, "active_bundle", "a shipped bundle needs no warning")
}

func TestCLI_Doctor(t *testing.T) {
	if ethosBinary == "" {
		t.Skip("ethos binary not built")
	}

	se := setupCLISubprocessEnv(t)
	stdout, stderr, exitCode := runCLI(t, se, "doctor")
	t.Logf("stdout: %s", stdout)
	t.Logf("stderr: %s", stderr)

	// doctor exits 0 on all-pass, 1 on any failure — both are valid.
	// The assertion is that it ran without panicking, produced output,
	// and emitted nothing to stderr (no Go panic trace).
	assert.True(t, exitCode == 0 || exitCode == 1,
		"doctor should exit 0 or 1, got %d", exitCode)
	assert.NotEmpty(t, stdout, "doctor should print results to stdout")
	assert.NotContains(t, stderr, "goroutine", "doctor should not panic")
}
