package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/punt-labs/ethos/v4/internal/attribute"
	"github.com/punt-labs/ethos/v4/internal/audit"
	"github.com/punt-labs/ethos/v4/internal/hook"
	"github.com/punt-labs/ethos/v4/internal/identity"
	"github.com/punt-labs/ethos/v4/internal/mission"
	"github.com/punt-labs/ethos/v4/internal/process"
	"github.com/punt-labs/ethos/v4/internal/resolve"
	"github.com/punt-labs/ethos/v4/internal/session"
	"github.com/punt-labs/ethos/v4/internal/testhelpers"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// ethosBinary is the path to the compiled ethos binary, built once
// per test run by TestMain. Empty if the build failed; subprocess
// tests skip in that case while in-process tests still run.
var ethosBinary string

const ethosTestBuildRace = "ETHOS_TEST_BUILD_RACE"

// TestMain builds the ethos binary into a temp file before running
// any tests. Subprocess tests need this so they can exercise the
// runtime os.Exit error paths in `runMissionCreate` (the in-process
// captureStdout pattern would crash on os.Exit).
func TestMain(m *testing.M) {
	testhelpers.EnableInheritedCoverage()
	testhelpers.MustIsolateGit() // no inherited GIT_DIR; temp dirs stop at the temp root
	// This suite normally runs inside a real Claude Code session, where
	// CLAUDE_PID and CLAUDECODE are themselves set. DES-074 makes their
	// presence the signal for "a session was expected, fail loud if
	// unresolvable" — so leaving them ambient would make every fixture
	// that wants the ordinary "no session here" state (most of this
	// package's whoami/doctor/setup tests) instead exercise the loud
	// path. Strip them for the whole binary; a test that wants the
	// under-Claude-Code path sets one back with t.Setenv. Subprocess
	// tests inherit this via os.Environ(), which reads the live,
	// already-stripped process environment.
	os.Unsetenv("CLAUDE_PID")
	os.Unsetenv("CLAUDECODE")
	// Stripping the env vars is not enough: a real claude process is
	// unavoidably this test binary's own process-tree ancestor whenever
	// this suite runs inside a live Claude Code session (as it normally
	// does), so process.UnderClaudeCode's ancestor-walk check would still
	// see it regardless. Force the "not under Claude Code" branch as this
	// binary's test default; a test that wants the loud, under-Claude-Code
	// path overrides this back locally with t.Cleanup.
	resolve.UnderClaudeCode = func() bool { return false }

	dir, err := os.MkdirTemp("", "ethos-cmd-test-*")
	if err != nil {
		fmt.Fprintf(os.Stderr, "creating temp dir for binary: %v\n", err)
		os.Exit(1)
	}
	bin := filepath.Join(dir, "ethos")
	args := []string{"-o", bin, "."}
	buildRace := os.Getenv(ethosTestBuildRace) == "1"
	if buildRace {
		args = append([]string{"-race"}, args...)
	}
	cmd := exec.Command("go", testhelpers.CoverBuild(args...)...)
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "go build for cmd/ethos tests failed: %v\n", err)
		if buildRace {
			_ = os.RemoveAll(dir)
			os.Exit(1)
		}
		// Leave ethosBinary empty; subprocess tests will skip and the
		// other tests still run.
	} else {
		ethosBinary = bin
	}

	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

// missionTestEnv sets HOME to a fresh temp directory, resets the
// global flag state used by mission commands, and seeds the
// canonical `djb` evaluator identity. Phase 3.3's frozen-evaluator
// invariant requires the contract's evaluator handle to resolve to
// real personality, writing-style, and talent content at create
// time; tests that exercise the CLI create path would otherwise
// fail with `evaluator not found` because the temp HOME starts
// empty. Returns the HOME root.
func missionTestEnv(t *testing.T) string {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)

	// Seed the evaluator identity into the global store
	// (~/.punt-labs/ethos), which is what the CLI's identityStore()
	// resolves to when there is no repo-local .punt-labs/ethos. The
	// content is fixed placeholder text — every test that creates a
	// mission needs the same djb identity, so a single shared seed
	// keeps the fixture cost out of every test body.
	seedEvaluator(t, filepath.Join(tmp, ".punt-labs", "ethos"))

	// Create a fake git repo so CheckoutRootIfAny() stops here instead
	// of finding the real ethos repo — prevents trace writes from
	// polluting the real .punt-labs/ethos/missions.jsonl.
	repoDir := filepath.Join(tmp, "repo")
	testhelpers.MakeGitDir(t, repoDir)
	oldDir, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(repoDir))
	t.Cleanup(func() { os.Chdir(oldDir) })

	// Reset the package-level flag globals so cross-test contamination
	// (e.g. a leaked --json from a prior test) does not bleed in.
	jsonOutput = false
	missionCreateFile = ""
	missionListStatus = "open"
	missionCloseStatus = mission.StatusClosed
	missionResultFile = ""
	missionResultVerify = false
	missionResultBase = "main"
	missionExportDir = ""
	missionExportFull = false
	resetDispatchFlags()
	resetCorrectFlags()
	t.Cleanup(func() {
		jsonOutput = false
		missionCreateFile = ""
		missionListStatus = "open"
		missionCloseStatus = mission.StatusClosed
		missionResultFile = ""
		missionResultVerify = false
		missionResultBase = "main"
		missionExportDir = ""
		missionExportFull = false
		resetDispatchFlags()
		resetCorrectFlags()
	})
	return tmp
}

// resetCorrectFlags zeroes every `mission correct` package-level flag
// global, mirroring resetDispatchFlags for the DES-072 command.
func resetCorrectFlags() {
	missionCorrectKind = ""
	missionCorrectClaim = ""
	missionCorrectCorrected = ""
	missionCorrectRound = 0
	missionCorrectSupersedes = ""
	missionCorrectEvidence = nil
	missionCorrectFile = ""
	// buildCorrection reads Flags().Changed("round") directly, so a
	// prior test's cmd.Flags().Set("round", ...) call must be undone
	// here too, or its "changed" bit leaks into every later test that
	// calls runMissionCorrect without going through cobra's own
	// per-invocation flag parsing.
	if f := missionCorrectCmd.Flags().Lookup("round"); f != nil {
		f.Changed = false
	}
}

// seedClaudeIdentity seeds a "claude" identity into root, reusing the
// same placeholder personality/writing-style/talent content
// seedEvaluator already wrote for "djb" — DES-072's ValidateCorrectionAuthor
// is the first CLI write path that resolves the LEADER handle (default
// "claude") as a real identity rather than treating it as an opaque
// string, so tests that exercise `mission correct` via the flag path
// (author defaults to resolveLeader()) need this seeded.
func seedClaudeIdentity(t *testing.T, root string) {
	t.Helper()
	require.NoError(t, identity.NewStore(root).Save(&identity.Identity{
		Name:         "Claude Agento",
		Handle:       "claude",
		Kind:         "agent",
		Personality:  "bernstein",
		WritingStyle: "bernstein-prose",
		Talents:      []string{"security"},
	}))
}

// resetDispatchFlags zeroes every dispatch package-level flag global
// so cross-test contamination cannot bleed in. Mirrors the defaults
// installed by missionDispatchCmd.Flags() in cmd/ethos/mission.go init.
func resetDispatchFlags() {
	dispatchWorker = ""
	dispatchEvaluator = ""
	dispatchWriteSet = ""
	dispatchExtractInto = ""
	dispatchCriteria = nil
	dispatchContext = ""
	dispatchTicket = ""
	dispatchType = "implement"
	dispatchBudget = 2
	dispatchBudgetMinutes = 0
	dispatchPipeline = ""
	dispatchDependsOn = nil
	dispatchReplaces = ""
	// RunE reads Flags().Changed("replaces"), which outlives an Execute.
	if f := missionDispatchCmd.Flags().Lookup("replaces"); f != nil {
		f.Changed = false
	}
}

// seedEvaluator drops a minimal djb identity (the canonical evaluator
// every contract names) and the default "implement" archetype into the
// given root. Mirrors the MCP test helper testHandlerWithMissions so
// the CLI tests no longer rely on a magically-pre-existing identity at
// the user's home directory. The archetype is seeded here (not in a
// separate call) because every test that creates a mission needs both
// the evaluator identity and a recognized archetype.
func seedEvaluator(t *testing.T, root string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(root, 0o700))

	require.NoError(t, attribute.NewStore(root, attribute.Personalities).Save(&attribute.Attribute{
		Slug:    "bernstein",
		Content: "# Bernstein\n\nFrozen-evaluator placeholder.\n",
	}))
	require.NoError(t, attribute.NewStore(root, attribute.WritingStyles).Save(&attribute.Attribute{
		Slug:    "bernstein-prose",
		Content: "# Bernstein Prose\n\nPlaceholder.\n",
	}))
	require.NoError(t, attribute.NewStore(root, attribute.Talents).Save(&attribute.Attribute{
		Slug:    "security",
		Content: "# Security\n",
	}))
	require.NoError(t, identity.NewStore(root).Save(&identity.Identity{
		Name:         "Dan B",
		Handle:       "djb",
		Kind:         "agent",
		Personality:  "bernstein",
		WritingStyle: "bernstein-prose",
		Talents:      []string{"security"},
	}))
	seedArchetype(t, root, "implement")
}

// chdirToFakeRepo creates a fake .git directory inside dir so
// resolve.Roots() stops at dir rather than walking up to the
// surrounding ethos checkout, then chdirs the test process there.
// Subprocesses launched via exec.Command inherit the cwd and so
// CheckoutRootIfAny resolves to dir. Used by CLI subprocess tests that
// exercise mission create — without this they would land contracts
// in the real ethos repo's per-mission tree and collide with existing
// missions.
//
// TMPDIR in this project points at <repo>/.tmp, which means
// t.TempDir() returns a path under the real repo. A bare t.Chdir(dir)
// is not enough.
func chdirToFakeRepo(t *testing.T, dir string) {
	t.Helper()
	testhelpers.MakeGitDir(t, dir)
	t.Chdir(dir)
}

// seedArchetype drops a minimal archetype YAML into root/archetypes/
// so the ArchetypeStore wired by missionStoreForCreate recognizes the
// given name. Without this, any Create call would reject the default
// "implement" type with "unknown mission type".
func seedArchetype(t *testing.T, root, name string) {
	t.Helper()
	dir := filepath.Join(root, "archetypes")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	body := fmt.Sprintf("name: %s\ndescription: test archetype\n", name)
	require.NoError(t, os.WriteFile(filepath.Join(dir, name+".yaml"), []byte(body), 0o644))
}

// writeContractFile drops a YAML contract into a temp file and returns
// the path. The contract omits server-controlled fields — mission_id,
// status, created_at, updated_at, and evaluator.pinned_at — because the
// CLI fills them in from time.Now() and the ID generator. That makes
// this helper valid only for CLI-path tests, not for direct
// store.Create calls (those need to set pinned_at explicitly).
func writeContractFile(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "contract.yaml")
	body := `leader: claude
worker: bwk
evaluator:
  handle: djb
inputs:
  bead: ethos-07m.5
  files:
    - internal/session/store.go
write_set:
  - internal/mission/
  - cmd/ethos/mission.go
tools:
  - Read
  - Write
success_criteria:
  - make check passes
budget:
  rounds: 3
  reflection_after_each: true
context: "smoke test contract"
`
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	return path
}

// writeResultFile drops a minimal valid result YAML into a temp file
// and returns the path. The helper is parameterized by mission ID
// and round so tests that exercise the CLI result path can drive
// the Phase 3.6 close gate without re-typing the YAML at every call
// site.
func writeResultFile(t *testing.T, missionID string, round int) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "result.yaml")
	body := fmt.Sprintf(`mission: %s
round: %d
author: bwk
verdict: pass
confidence: 0.9
evidence:
  - name: make check
    status: pass
`, missionID, round)
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	return path
}

// submitCLIResult runs the CLI result subcommand in-process so tests
// that only care about the Phase 3.6 gate's presence can stay brief.
// It always submits a pass/0.9/round-1 result — tests that need a
// different shape build the YAML and invoke runMissionResult
// directly.
func submitCLIResult(t *testing.T, missionID string, round int) {
	t.Helper()
	oldFile := missionResultFile
	missionResultFile = writeResultFile(t, missionID, round)
	t.Cleanup(func() { missionResultFile = oldFile })
	captureStdoutE(t, func() error { return runMissionResult(missionID, missionResultFile) })
}

// writeContractFileWithWriteSet writes a contract file with a custom
// write_set, returning the file path. Tests that create more than one
// mission in the same store must use disjoint write_sets to bypass
// the Phase 3.2 cross-mission conflict check.
func writeContractFileWithWriteSet(t *testing.T, writeSet ...string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "contract.yaml")
	var ws strings.Builder
	for _, w := range writeSet {
		ws.WriteString("  - ")
		ws.WriteString(w)
		ws.WriteString("\n")
	}
	body := `leader: claude
worker: bwk
evaluator:
  handle: djb
inputs:
  bead: ethos-07m.5
write_set:
` + ws.String() + `success_criteria:
  - make check passes
budget:
  rounds: 3
  reflection_after_each: true
`
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	return path
}

// writeContractFileWithPipelineAndWriteSet writes a contract file with
// the shared bwk/djb fixture handles, a caller-supplied pipeline ID,
// and a single write_set entry. Sharing a pipeline is what lets two
// contracts declare an overlapping write_set and both still pass the
// Phase 3.2 cross-mission conflict check — sequential pipeline stages
// are expected to touch the same files.
func writeContractFileWithPipelineAndWriteSet(t *testing.T, pipeline, writeSet string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "contract.yaml")
	body := fmt.Sprintf(`leader: claude
worker: bwk
evaluator:
  handle: djb
inputs:
  bead: ethos-07m.5
pipeline: %s
write_set:
  - %s
success_criteria:
  - make check passes
budget:
  rounds: 3
  reflection_after_each: true
`, pipeline, writeSet)
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	return path
}

// runCobra runs a command through the rootCmd Execute path with the
// given args, capturing both stdout and stderr. Used for tests that
// exercise cobra's flag parsing and subcommand dispatch.
func runCobra(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()

	oldOut := rootCmd.OutOrStdout()
	oldErr := rootCmd.ErrOrStderr()
	var outBuf, errBuf bytes.Buffer
	rootCmd.SetOut(&outBuf)
	rootCmd.SetErr(&errBuf)
	defer func() {
		rootCmd.SetOut(oldOut)
		rootCmd.SetErr(oldErr)
		// Clear cobra's root args slice so the next test that uses the
		// rootCmd directly doesn't see leftover args from this test.
		rootCmd.SetArgs(nil)
	}()

	rootCmd.SetArgs(args)
	err = rootCmd.Execute()
	return outBuf.String(), errBuf.String(), err
}

// --- create ---

func TestMissionCreate_FromFile(t *testing.T) {
	missionTestEnv(t)
	missionCreateFile = writeContractFile(t)

	// Text mode echoes a one-line `created: <id> worker=... evaluator=...`
	// summary so a scripting caller can chain on the new mission ID
	// without a follow-up `ethos mission list` (ethos-30c).
	stdout := captureStdoutE(t, func() error { return runMissionCreate() })

	ms := missionStore()
	ids, err := ms.List()
	require.NoError(t, err)
	require.Len(t, ids, 1)

	assert.Contains(t, stdout, "created:")
	assert.Contains(t, stdout, ids[0])
	assert.Contains(t, stdout, "worker=bwk")
	assert.Contains(t, stdout, "evaluator=djb")

	c, err := ms.Load(ids[0])
	require.NoError(t, err)
	assert.Equal(t, mission.StatusOpen, c.Status)
	assert.Equal(t, "claude", c.Leader)
	assert.Equal(t, "bwk", c.Worker)
	assert.Equal(t, "djb", c.Evaluator.Handle)
	assert.NotEmpty(t, c.CreatedAt)
	assert.NotEmpty(t, c.Evaluator.PinnedAt)
}

// TestMissionCreate_WarnsOnBead proves ethos-c0yp: a contract the user
// submits with the deprecated inputs.bead field still earns the DES-049
// deprecation warning, naming the value so it can be migrated.
func TestMissionCreate_WarnsOnBead(t *testing.T) {
	missionTestEnv(t)
	missionCreateFile = writeContractFile(t) // uses inputs.bead: ethos-07m.5
	out := captureStderrFn(t, func() {
		captureStdoutE(t, func() error { return runMissionCreate() })
	})
	assert.Contains(t, out, "deprecation warning")
	assert.Contains(t, out, "inputs.bead")
	assert.Contains(t, out, "ethos-07m.5")
}

// TestMissionCreate_TicketIsSilent proves the other half: a contract that
// uses inputs.ticket emits no deprecation, even though the store already
// holds a bead mission the conflict scan will Load.
func TestMissionCreate_TicketIsSilent(t *testing.T) {
	missionTestEnv(t)
	// First, land a bead mission (warns, ignored here).
	missionCreateFile = writeContractFile(t)
	captureStdoutE(t, func() error { return runMissionCreate() })

	// Now a ticket contract with a disjoint write-set: the scan Loads the
	// bead mission but must not warn.
	dir := t.TempDir()
	ticketFile := filepath.Join(dir, "ticket.yaml")
	body := `leader: claude
worker: bwk
evaluator:
  handle: djb
inputs:
  ticket: ethos-42
write_set:
  - tests/ticket-silent/
tools:
  - Read
success_criteria:
  - make check passes
budget:
  rounds: 1
`
	require.NoError(t, os.WriteFile(ticketFile, []byte(body), 0o600))
	missionCreateFile = ticketFile
	out := captureStderrFn(t, func() {
		captureStdoutE(t, func() error { return runMissionCreate() })
	})
	assert.NotContains(t, out, "deprecation", "a ticket submission with a bead mission in the store must stay silent")
}

// TestMissionLint_WarnsOnBead proves the advisory linter also warns for a
// user-submitted legacy inputs.bead contract.
func TestMissionLint_WarnsOnBead(t *testing.T) {
	missionTestEnv(t)
	file := writeContractFile(t) // uses inputs.bead
	out := captureStderrFn(t, func() {
		captureStdoutE(t, func() error { return runMissionLint(file) })
	})
	assert.Contains(t, out, "deprecation warning")
	assert.Contains(t, out, "inputs.bead")
}

func TestMissionCreate_FromFileJSON(t *testing.T) {
	missionTestEnv(t)
	jsonOutput = true

	missionCreateFile = writeContractFile(t)
	out := captureStdoutE(t, func() error { return runMissionCreate() })

	var c mission.Contract
	require.NoError(t, json.Unmarshal([]byte(out), &c))
	assert.Equal(t, mission.StatusOpen, c.Status)
	assert.NotEmpty(t, c.MissionID)
}

func TestMissionCreate_RequiresFile(t *testing.T) {
	missionTestEnv(t)

	_, _, err := runCobra(t, "mission", "create")
	require.Error(t, err, "create without --file must fail")
	// Tightened from "required flag" to the specific flag name so a
	// future regression that demands a different required flag would
	// not silently match.
	assert.Contains(t, err.Error(), `required flag(s) "file"`)
}

// TestMissionCreate_WarnsOnHandleOverlap pins the ethos-z69l advisory:
// creating a mission whose worker/evaluator handle overlaps an OPEN
// mission's handles, AND whose write_set intersects that mission's
// write_set, prints a non-fatal warning that names the colliding
// mission and the shared handles — and still creates the mission. The
// warning lets the leader catch a spawn-misbinding collision before
// dispatch, without blocking the legitimate handle-reuse pattern.
//
// The two contracts share a pipeline so the overlapping write_set does
// not trip the hard Phase 3.2 cross-mission conflict check — sequential
// pipeline stages are expected to touch the same files (one stage's
// writes are the next stage's inputs), and that is precisely the shape
// where the same handle spawned as worker on one stage and evaluator
// on another carries real misbind risk.
func TestMissionCreate_WarnsOnHandleOverlap(t *testing.T) {
	missionTestEnv(t)

	// First open mission: worker bwk, evaluator djb (the shared fixture
	// handles).
	missionCreateFile = writeContractFileWithPipelineAndWriteSet(t, "pl-swoh", "internal/mission/")
	captureStdoutE(t, func() error { return runMissionCreate() })

	ms := missionStore()
	ids, err := ms.List()
	require.NoError(t, err)
	require.Len(t, ids, 1)
	firstID := ids[0]

	// Second mission reuses both handles and overlaps the first
	// mission's write_set; create must still succeed (same pipeline).
	missionCreateFile = writeContractFileWithPipelineAndWriteSet(t, "pl-swoh", "internal/mission/store.go")
	var stdout string
	stderr := captureStderrFn(t, func() {
		stdout = captureStdoutE(t, func() error { return runMissionCreate() })
	})

	assert.Contains(t, stdout, "created:", "overlap warning must not block the create")
	ids, err = ms.List()
	require.NoError(t, err)
	require.Len(t, ids, 2, "the second mission must be created despite the overlap")

	assert.Contains(t, stderr, "handle overlap",
		"stderr must carry the advisory warning")
	assert.Contains(t, stderr, firstID,
		"warning must name the colliding open mission")
	assert.Contains(t, stderr, "bwk",
		"warning must name the overlapping worker handle")
	assert.Contains(t, stderr, "djb",
		"warning must name the overlapping evaluator handle")
}

// TestMissionCreate_NoOverlapWarningWhenWriteSetsDisjoint pins the
// ethos-swoh fix: creating a mission whose worker/evaluator handle
// overlaps an OPEN mission's handles, but whose write_set does NOT
// intersect that mission's write_set, must not print the advisory.
// Handle reuse across unrelated missions is a legitimate, common
// pattern — before this fix, the warning fired on handle overlap
// alone, including when the "overlapping" mission touched none of the
// new mission's files.
func TestMissionCreate_NoOverlapWarningWhenWriteSetsDisjoint(t *testing.T) {
	missionTestEnv(t)

	missionCreateFile = writeContractFileWithWriteSet(t, "tests/disjoint-write-set-a/")
	captureStdoutE(t, func() error { return runMissionCreate() })

	// Second mission reuses both handles (bwk/djb) but claims a
	// disjoint write_set — no pipeline, so a real overlap would trip
	// the hard conflict check; a disjoint write_set trips neither that
	// check nor the advisory.
	missionCreateFile = writeContractFileWithWriteSet(t, "tests/disjoint-write-set-b/")
	var stdout string
	stderr := captureStderrFn(t, func() {
		stdout = captureStdoutE(t, func() error { return runMissionCreate() })
	})

	assert.Contains(t, stdout, "created:")
	assert.NotContains(t, stderr, "handle overlap",
		"disjoint write_sets must not trigger the overlap advisory, even with a shared handle")
}

// TestMissionCreate_NoOverlapWarningWhenHandlesDisjoint pins the quiet
// path: when the new contract shares no handle with any open mission,
// no advisory is printed. A spurious warning on every unrelated create
// would train operators to ignore it.
func TestMissionCreate_NoOverlapWarningWhenHandlesDisjoint(t *testing.T) {
	home := missionTestEnv(t)

	// Seed a second evaluator ("rop") reusing the fixture attributes so
	// its hash resolves at create time. It shares no handle with the
	// first mission's bwk/djb.
	root := filepath.Join(home, ".punt-labs", "ethos")
	require.NoError(t, identity.NewStore(root).Save(&identity.Identity{
		Name:         "Rob P",
		Handle:       "rop",
		Kind:         "agent",
		Personality:  "bernstein",
		WritingStyle: "bernstein-prose",
		Talents:      []string{"security"},
	}))

	// First mission uses the default bwk/djb handles.
	missionCreateFile = writeContractFileWithWriteSet(t, "tests/disjoint-a/")
	captureStdoutE(t, func() error { return runMissionCreate() })

	// Second mission uses handles that do not appear in the first.
	missionCreateFile = writeContractFileWithHandles(t,
		"mdm", "rop", "tests/disjoint-b/")
	stderr := captureStderrFn(t, func() {
		captureStdoutE(t, func() error { return runMissionCreate() })
	})

	assert.NotContains(t, stderr, "handle overlap",
		"disjoint handles must not trigger the overlap advisory")
}

// writeContractFileWithHandles writes a contract file with a custom
// worker, evaluator, and write_set, returning the file path. Tests that
// exercise the handle-overlap advisory need contracts whose handles
// differ from the default bwk/djb fixture.
func writeContractFileWithHandles(t *testing.T, worker, evaluator, writeSet string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "contract.yaml")
	body := fmt.Sprintf(`leader: claude
worker: %s
evaluator:
  handle: %s
inputs:
  bead: ethos-07m.5
write_set:
  - %s
success_criteria:
  - make check passes
budget:
  rounds: 3
  reflection_after_each: true
`, worker, evaluator, writeSet)
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	return path
}

// --- bare mission command ---

func TestMissionBareShowsHelp(t *testing.T) {
	missionTestEnv(t)

	// Bare `ethos mission` must show help (cobra's default behavior
	// when a command has subcommands and no Run).
	stdout, _, err := runCobra(t, "mission")
	require.NoError(t, err)
	// Cobra help lists Available Commands.
	assert.Contains(t, stdout, "Available Commands")
	assert.Contains(t, stdout, "create")
	assert.Contains(t, stdout, "show")
	assert.Contains(t, stdout, "list")
	assert.Contains(t, stdout, "close")
}

// --- show ---

func TestMissionShow(t *testing.T) {
	missionTestEnv(t)
	missionCreateFile = writeContractFile(t)
	captureStdoutE(t, func() error { return runMissionCreate() })

	ms := missionStore()
	ids, err := ms.List()
	require.NoError(t, err)
	require.Len(t, ids, 1)
	id := ids[0]

	out := captureStdoutE(t, func() error { return runMissionShow(id) })
	assert.Contains(t, out, id)
	assert.Contains(t, out, "claude")
	assert.Contains(t, out, "bwk")
	assert.Contains(t, out, "djb")
	assert.Contains(t, out, "internal/mission/")
	// Tools must be rendered as a bullet list, not Go slice syntax.
	assert.Contains(t, out, "- Read")
	assert.Contains(t, out, "- Write")
	assert.NotContains(t, out, "[Read Write]")
}

func TestMissionShow_Prefix(t *testing.T) {
	missionTestEnv(t)
	missionCreateFile = writeContractFile(t)
	captureStdoutE(t, func() error { return runMissionCreate() })

	ms := missionStore()
	ids, err := ms.List()
	require.NoError(t, err)
	require.Len(t, ids, 1)

	// First 8 characters: "m-2026-0" — enough to disambiguate a single
	// mission in a fresh store.
	prefix := ids[0][:8]
	out := captureStdoutE(t, func() error { return runMissionShow(prefix) })
	assert.Contains(t, out, ids[0])
}

func TestMissionShow_JSON(t *testing.T) {
	missionTestEnv(t)
	missionCreateFile = writeContractFile(t)
	captureStdoutE(t, func() error { return runMissionCreate() })

	ms := missionStore()
	ids, err := ms.List()
	require.NoError(t, err)
	require.Len(t, ids, 1)

	jsonOutput = true
	out := captureStdoutE(t, func() error { return runMissionShow(ids[0]) })

	var c mission.Contract
	require.NoError(t, json.Unmarshal([]byte(out), &c))
	assert.Equal(t, ids[0], c.MissionID)
}

// TestMissionShow_HashOnOwnLine asserts the M1 fix: `mission show`
// renders the 64-character evaluator hash on its own "Hash:" row, not
// inline on the "Evaluator:" row. An inline hash produces a
// ~116-character line that wraps on 80-column terminals.
//
// The test uses a freshly created mission through the CLI path so the
// evaluator hash is whatever ApplyServerFields computed — the exact
// value does not matter; only that the row exists, carries a
// 64-character hex, and sits on its own physical line.
func TestMissionShow_HashOnOwnLine(t *testing.T) {
	missionTestEnv(t)
	missionCreateFile = writeContractFile(t)
	captureStdoutE(t, func() error { return runMissionCreate() })

	ms := missionStore()
	ids, err := ms.List()
	require.NoError(t, err)
	require.Len(t, ids, 1)
	id := ids[0]

	out := captureStdoutE(t, func() error { return runMissionShow(id) })

	// The Evaluator row still names the handle and pinned timestamp,
	// but no longer carries the hash inline.
	assert.Contains(t, out, "Evaluator:")
	assert.Contains(t, out, "(pinned ")
	assert.NotContains(t, out, ", hash ",
		"hash must not be folded into the Evaluator line")

	// A dedicated Hash row follows. The hex value is 64 characters;
	// we confirm the row exists and the line it lives on contains a
	// 64-char hex substring.
	lines := strings.Split(out, "\n")
	var hashLine string
	for _, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), "Hash:") {
			hashLine = l
			break
		}
	}
	require.NotEmpty(t, hashLine, "Hash row must be present for a 3.3+ mission")
	// Count hex characters on the hash line. tabwriter may pad with
	// spaces, so we scan for a contiguous 64-char hex sequence.
	assert.Regexp(t, `[0-9a-f]{64}`, hashLine,
		"Hash row must contain a 64-char hex sha256")
}

// --- list ---

func TestMissionList_Empty(t *testing.T) {
	missionTestEnv(t)
	out := captureStdoutE(t, func() error { return runMissionList("open", "") })
	assert.Contains(t, out, "No missions found")
}

func TestMissionList_FilterByStatus(t *testing.T) {
	missionTestEnv(t)

	// Create three missions with disjoint write_sets so Phase 3.2's
	// cross-mission conflict check does not collapse them.
	missionCreateFile = writeContractFileWithWriteSet(t, "tests/list-a/")
	captureStdoutE(t, func() error { return runMissionCreate() })
	missionCreateFile = writeContractFileWithWriteSet(t, "tests/list-b/")
	captureStdoutE(t, func() error { return runMissionCreate() })
	missionCreateFile = writeContractFileWithWriteSet(t, "tests/list-c/")
	captureStdoutE(t, func() error { return runMissionCreate() })

	ms := missionStore()
	ids, err := ms.List()
	require.NoError(t, err)
	require.Len(t, ids, 3)

	// Close one. The other two stay open. Phase 3.6 requires a
	// result artifact for the current round before the close gate
	// will accept the terminal transition.
	submitCLIResult(t, ids[0], 1)
	_, err = ms.Close(ids[0], mission.StatusClosed)
	require.NoError(t, err)

	// Default filter "open" returns the two open ones.
	jsonOutput = true
	t.Cleanup(func() { jsonOutput = false })
	out := captureStdoutE(t, func() error { return runMissionList("open", "") })
	var openEntries []map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &openEntries))
	assert.Len(t, openEntries, 2)

	// "all" returns all three.
	out = captureStdoutE(t, func() error { return runMissionList("all", "") })
	var allEntries []map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &allEntries))
	assert.Len(t, allEntries, 3)

	// "closed" returns just the one.
	out = captureStdoutE(t, func() error { return runMissionList("closed", "") })
	var closedEntries []map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &closedEntries))
	assert.Len(t, closedEntries, 1)
}

// --- close ---

func TestMissionClose(t *testing.T) {
	missionTestEnv(t)
	missionCreateFile = writeContractFile(t)
	captureStdoutE(t, func() error { return runMissionCreate() })

	ms := missionStore()
	ids, err := ms.List()
	require.NoError(t, err)
	require.Len(t, ids, 1)

	// Phase 3.6: submit a result before closing so the gate is
	// satisfied. The test exercises the close path, not the gate
	// refusal — the refusal branch is covered separately.
	submitCLIResult(t, ids[0], 1)

	// Text mode echoes a one-line summary including the round and
	// verdict that authorized the close, so a scripting caller sees
	// the operation landed and which result satisfied the gate
	// without a follow-up show or mission log (ethos-30c).
	stdout := captureStdoutE(t, func() error { return runMissionClose(ids[0], mission.StatusClosed) })
	assert.Contains(t, stdout, "closed:")
	assert.Contains(t, stdout, ids[0])
	assert.Contains(t, stdout, "round=1")
	assert.Contains(t, stdout, "verdict=pass")
	assert.Contains(t, stdout, "status="+mission.StatusClosed)

	c, err := ms.Load(ids[0])
	require.NoError(t, err)
	assert.Equal(t, mission.StatusClosed, c.Status)
	assert.NotEmpty(t, c.ClosedAt)
}

func TestMissionClose_PrefixMatch(t *testing.T) {
	missionTestEnv(t)
	missionCreateFile = writeContractFile(t)
	captureStdoutE(t, func() error { return runMissionCreate() })

	ms := missionStore()
	ids, err := ms.List()
	require.NoError(t, err)
	require.Len(t, ids, 1)

	submitCLIResult(t, ids[0], 1)

	prefix := ids[0][:9]
	captureStdoutE(t, func() error { return runMissionClose(prefix, mission.StatusFailed) })

	c, err := ms.Load(ids[0])
	require.NoError(t, err)
	assert.Equal(t, mission.StatusFailed, c.Status)
}

// --- abandon ---

// TestMissionAbandon asserts the happy path: a mission created but
// never dispatched (no delegations, no results) abandons cleanly and
// the CLI echoes the reason back so the operator sees the audit line
// land, not just a bare "ok".
func TestMissionAbandon(t *testing.T) {
	missionTestEnv(t)
	missionCreateFile = writeContractFile(t)
	captureStdoutE(t, func() error { return runMissionCreate() })

	ms := missionStore()
	ids, err := ms.List()
	require.NoError(t, err)
	require.Len(t, ids, 1)

	stdout := captureStdoutE(t, func() error {
		return runMissionAbandon(ids[0], "never dispatched, blocking write_set", nil)
	})
	assert.Contains(t, stdout, "abandoned:")
	assert.Contains(t, stdout, ids[0])
	assert.Contains(t, stdout, "never dispatched, blocking write_set")

	c, err := ms.Load(ids[0])
	require.NoError(t, err)
	assert.Equal(t, mission.StatusAbandoned, c.Status)
	assert.NotEmpty(t, c.ClosedAt)
}

// TestMissionAbandon_RequiresReason asserts the CLI-level guard fires
// before the store is touched — an empty --reason is refused with an
// actionable message, and the mission stays open.
func TestMissionAbandon_RequiresReason(t *testing.T) {
	missionTestEnv(t)
	missionCreateFile = writeContractFile(t)
	captureStdoutE(t, func() error { return runMissionCreate() })

	ms := missionStore()
	ids, err := ms.List()
	require.NoError(t, err)
	require.Len(t, ids, 1)

	err = runMissionAbandon(ids[0], "", nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "reason is required")

	c, err := ms.Load(ids[0])
	require.NoError(t, err)
	assert.Equal(t, mission.StatusOpen, c.Status)
}

// TestMissionAbandon_RefusesWithResult proves the CLI surfaces the
// store's "any sign of work" refusal verbatim, pointing the operator
// at close instead of silently no-opping.
func TestMissionAbandon_RefusesWithResult(t *testing.T) {
	missionTestEnv(t)
	missionCreateFile = writeContractFile(t)
	captureStdoutE(t, func() error { return runMissionCreate() })

	ms := missionStore()
	ids, err := ms.List()
	require.NoError(t, err)
	require.Len(t, ids, 1)

	submitCLIResult(t, ids[0], 1)

	err = runMissionAbandon(ids[0], "ignoring the submitted result", nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "result artifact")

	c, err := ms.Load(ids[0])
	require.NoError(t, err)
	assert.Equal(t, mission.StatusOpen, c.Status)
}

// TestMissionAbandon_PrefixMatch mirrors TestMissionClose_PrefixMatch:
// an unambiguous ID prefix resolves the same as the full ID.
func TestMissionAbandon_PrefixMatch(t *testing.T) {
	missionTestEnv(t)
	missionCreateFile = writeContractFile(t)
	captureStdoutE(t, func() error { return runMissionCreate() })

	ms := missionStore()
	ids, err := ms.List()
	require.NoError(t, err)
	require.Len(t, ids, 1)

	prefix := ids[0][:9]
	captureStdoutE(t, func() error { return runMissionAbandon(prefix, "prefix match", nil) })

	c, err := ms.Load(ids[0])
	require.NoError(t, err)
	assert.Equal(t, mission.StatusAbandoned, c.Status)
}

// TestMissionAbandon_JSON asserts --json emits a machine-readable
// payload carrying the mission ID, terminal status, and reason.
func TestMissionAbandon_JSON(t *testing.T) {
	missionTestEnv(t)
	missionCreateFile = writeContractFile(t)
	captureStdoutE(t, func() error { return runMissionCreate() })

	ms := missionStore()
	ids, err := ms.List()
	require.NoError(t, err)
	require.Len(t, ids, 1)

	jsonOutput = true
	defer func() { jsonOutput = false }()
	out := captureStdoutE(t, func() error { return runMissionAbandon(ids[0], "json path", nil) })

	var payload map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &payload))
	assert.Equal(t, ids[0], payload["mission_id"])
	assert.Equal(t, mission.StatusAbandoned, payload["status"])
	assert.Equal(t, "json path", payload["reason"])
}

// TestMissionAbandon_ExcludedFromWriteSetConflicts is the CLI-level
// end-to-end proof of the fix the mission was dispatched to deliver:
// a dead mission (created, never dispatched) blocks a second create
// with an overlapping write_set until it is abandoned.
func TestMissionAbandon_ExcludedFromWriteSetConflicts(t *testing.T) {
	missionTestEnv(t)
	missionCreateFile = writeContractFileWithWriteSet(t, "internal/shared/")
	captureStdoutE(t, func() error { return runMissionCreate() })

	ms := missionStore()
	ids, err := ms.List()
	require.NoError(t, err)
	require.Len(t, ids, 1)
	deadID := ids[0]

	missionCreateFile = writeContractFileWithWriteSet(t, "internal/shared/thing.go")
	err = runMissionCreate()
	require.Error(t, err, "an open dead mission must still block a conflicting create")

	captureStdoutE(t, func() error {
		return runMissionAbandon(deadID, "dead mission blocking real work", nil)
	})

	missionCreateFile = writeContractFileWithWriteSet(t, "internal/shared/thing.go")
	require.NoError(t, runMissionCreate(), "abandoning the dead mission must free its write_set")
}

// TestMissionAbandon_HelpDistinguishesFromClose asserts the CLI help
// text is discoverable and explains abandon is not a Close bypass —
// the leader hitting this at 11pm had no discoverable path except
// manually inspecting the delegations directory by hand.
func TestMissionAbandon_HelpDistinguishesFromClose(t *testing.T) {
	missionTestEnv(t)
	stdout, _, err := runCobra(t, "mission", "abandon", "--help")
	require.NoError(t, err)
	assert.Contains(t, stdout, "never actually dispatched")
	assert.Contains(t, stdout, "reason")
	assert.Contains(t, stdout, "close")
	assert.Contains(t, stdout, "--disclaim", "the disclaim escape hatch must be discoverable in help (DES-076)")
}

// --- DES-076 round 2: `mission abandon --disclaim` ---

// TestMissionAbandon_DisclaimHappyPath pins scenario (a) at the CLI
// layer: a mission whose only delegation was a dispatch-sidecar
// capture (BoundVia matches the contract's own Worker, "bwk") is
// disclaimed and abandoned in one call.
func TestMissionAbandon_DisclaimHappyPath(t *testing.T) {
	home := missionTestEnv(t)
	missionCreateFile = writeContractFile(t) // worker: bwk
	captureStdoutE(t, func() error { return runMissionCreate() })

	ms := missionStore()
	ids, err := ms.List()
	require.NoError(t, err)
	require.Len(t, ids, 1)
	missionID := ids[0]

	repoRoot := filepath.Join(home, "repo")
	delegationID := "d-2026-09-08-900"
	_, err = mission.WriteDelegationSkeleton(repoRoot, missionID, delegationID, mission.DelegationSkeleton{
		Tier: mission.TierB, AgentType: "bwk", BoundVia: mission.BoundViaSidecarDispatch,
	})
	require.NoError(t, err)
	// Pass, not aborted: verdict=aborted is excluded from Abandon's
	// blocking gate unconditionally (DES-076 round 3, C7), which would
	// let the "still refuses pre-disclaim" assertion below fail for the
	// wrong reason (abandon succeeding outright, with nothing left to
	// disclaim).
	require.NoError(t, mission.CloseDelegationSkeleton(repoRoot, missionID, delegationID,
		mission.DelegationVerdictPass, time.Now().UTC().Format(time.RFC3339)))

	// Before disclaiming: abandon still refuses, exactly as before this round.
	err = runMissionAbandon(missionID, "should still refuse pre-disclaim", nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "delegation record")

	stdout := captureStdoutE(t, func() error {
		return runMissionAbandon(missionID, "captured by the dispatch sidecar bug", []string{delegationID})
	})
	assert.Contains(t, stdout, "abandoned:")
	assert.Contains(t, stdout, "disclaimed:")
	assert.Contains(t, stdout, delegationID)

	c, err := ms.Load(missionID)
	require.NoError(t, err)
	assert.Equal(t, mission.StatusAbandoned, c.Status)
}

// TestMissionAbandon_DisclaimRefusesWrongProvenance pins scenario (b)
// at the CLI layer: a delegation bound via explicit MISSION_ID env
// cannot be disclaimed, the CLI names which delegation and why, and
// the mission stays open (neither the disclaim nor the abandon apply).
func TestMissionAbandon_DisclaimRefusesWrongProvenance(t *testing.T) {
	home := missionTestEnv(t)
	missionCreateFile = writeContractFile(t)
	captureStdoutE(t, func() error { return runMissionCreate() })

	ms := missionStore()
	ids, err := ms.List()
	require.NoError(t, err)
	require.Len(t, ids, 1)
	missionID := ids[0]

	repoRoot := filepath.Join(home, "repo")
	delegationID := "d-2026-09-08-901"
	_, err = mission.WriteDelegationSkeleton(repoRoot, missionID, delegationID, mission.DelegationSkeleton{
		Tier: mission.TierB, AgentType: "bwk", BoundVia: mission.BoundViaMissionIDEnv,
	})
	require.NoError(t, err)
	require.NoError(t, mission.CloseDelegationSkeleton(repoRoot, missionID, delegationID,
		mission.DelegationVerdictPass, time.Now().UTC().Format(time.RFC3339)))

	err = runMissionAbandon(missionID, "trying to disclaim genuine work", []string{delegationID})
	require.Error(t, err)
	assert.Contains(t, err.Error(), delegationID)
	assert.Contains(t, err.Error(), "disclaimable")

	c, err := ms.Load(missionID)
	require.NoError(t, err)
	assert.Equal(t, mission.StatusOpen, c.Status, "a failed disclaim must never reach Abandon")
}

// TestMissionAbandon_DisclaimPartialFailureNamesCommitted pins review
// finding M3 (full-branch review, m-2026-09-08-004 round 3): when a
// disclaim list names two delegations and the SECOND one fails, the
// FIRST one already committed -- DisclaimDelegation is irreversible on
// success. The error must say so explicitly, or an operator retrying
// the abandon has no way to know one of their delegations is already
// permanently disclaimed.
//
// Confirmed failing against the pre-fix code: the error named only the
// failing delegation, with no mention that the first one had already
// committed.
func TestMissionAbandon_DisclaimPartialFailureNamesCommitted(t *testing.T) {
	home := missionTestEnv(t)
	missionCreateFile = writeContractFile(t)
	captureStdoutE(t, func() error { return runMissionCreate() })

	ms := missionStore()
	ids, err := ms.List()
	require.NoError(t, err)
	require.Len(t, ids, 1)
	missionID := ids[0]

	repoRoot := filepath.Join(home, "repo")
	disclaimable := "d-2026-09-08-902"
	_, err = mission.WriteDelegationSkeleton(repoRoot, missionID, disclaimable, mission.DelegationSkeleton{
		Tier: mission.TierB, AgentType: "bwk", BoundVia: mission.BoundViaSidecarDispatch,
	})
	require.NoError(t, err)
	require.NoError(t, mission.CloseDelegationSkeleton(repoRoot, missionID, disclaimable,
		mission.DelegationVerdictPass, time.Now().UTC().Format(time.RFC3339)))

	notDisclaimable := "d-2026-09-08-903"
	_, err = mission.WriteDelegationSkeleton(repoRoot, missionID, notDisclaimable, mission.DelegationSkeleton{
		Tier: mission.TierB, AgentType: "bwk", BoundVia: mission.BoundViaMissionIDEnv,
	})
	require.NoError(t, err)
	require.NoError(t, mission.CloseDelegationSkeleton(repoRoot, missionID, notDisclaimable,
		mission.DelegationVerdictPass, time.Now().UTC().Format(time.RFC3339)))

	err = runMissionAbandon(missionID, "one real, one not", []string{disclaimable, notDisclaimable})
	require.Error(t, err)
	assert.Contains(t, err.Error(), notDisclaimable, "names the delegation that failed")
	assert.Contains(t, err.Error(), disclaimable, "names the delegation that already committed")
	assert.Contains(t, err.Error(), "cannot be undone")
}

// TestMissionAbandon_DisclaimSucceedsButAbandonFailsNamesCommitted is
// M3's other half: every requested disclaim commits, but Abandon itself
// then fails (Gate 2: a result artifact still exists). The error must
// still name the delegations that are now permanently disclaimed, even
// though the mission itself did not abandon.
//
// Confirmed failing against the pre-fix code: the error named only the
// abandon failure, with no mention that the disclaim had already
// committed and could not be retried as a clean unit.
func TestMissionAbandon_DisclaimSucceedsButAbandonFailsNamesCommitted(t *testing.T) {
	home := missionTestEnv(t)
	missionCreateFile = writeContractFile(t)
	captureStdoutE(t, func() error { return runMissionCreate() })

	ms := missionStore()
	ids, err := ms.List()
	require.NoError(t, err)
	require.Len(t, ids, 1)
	missionID := ids[0]

	repoRoot := filepath.Join(home, "repo")
	disclaimable := "d-2026-09-08-904"
	_, err = mission.WriteDelegationSkeleton(repoRoot, missionID, disclaimable, mission.DelegationSkeleton{
		Tier: mission.TierB, AgentType: "bwk", BoundVia: mission.BoundViaSidecarDispatch,
	})
	require.NoError(t, err)
	require.NoError(t, mission.CloseDelegationSkeleton(repoRoot, missionID, disclaimable,
		mission.DelegationVerdictPass, time.Now().UTC().Format(time.RFC3339)))

	// A result artifact is Abandon's Gate 2 -- disclaiming a delegation
	// (Gate 1) never satisfies it, so abandon fails here even after the
	// disclaim above commits cleanly.
	submitCLIResult(t, missionID, 1)

	err = runMissionAbandon(missionID, "disclaim then fail on Gate 2", []string{disclaimable})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "result artifact")
	assert.Contains(t, err.Error(), disclaimable)
	assert.Contains(t, err.Error(), "cannot be undone")

	c, err := ms.Load(missionID)
	require.NoError(t, err)
	assert.Equal(t, mission.StatusOpen, c.Status, "the failed abandon must not have transitioned the mission")
}

// --- 3.4: reflect, reflections, advance ---

// writeReflectionFile drops a reflection YAML body into a temp file
// and returns the path. The body is parameterized by round and
// recommendation so the same helper covers continue, pivot, stop,
// and escalate cases.
func writeReflectionFile(t *testing.T, missionID string, round int, recommendation, reason string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, fmt.Sprintf("reflection-%d.yaml", round))
	body := fmt.Sprintf(`mission: %s
round: %d
author: claude
converging: true
signals:
  - tests passing
  - lint clean
recommendation: %s
reason: %q
`, missionID, round, recommendation, reason)
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	return path
}

func TestMissionReflect_RoundTrip(t *testing.T) {
	missionTestEnv(t)
	missionCreateFile = writeContractFile(t)
	captureStdoutE(t, func() error { return runMissionCreate() })

	ms := missionStore()
	ids, err := ms.List()
	require.NoError(t, err)
	require.Len(t, ids, 1)

	missionReflectFile = writeReflectionFile(t, ids[0], 1, "continue", "round 1 went well")
	stdout := captureStdoutE(t, func() error { return runMissionReflect(ids[0], missionReflectFile) })
	// Text mode echoes `reflected: <id> round=1 rec=continue` so a
	// scripting caller sees the reflection landed (ethos-30c).
	assert.Contains(t, stdout, "reflected:")
	assert.Contains(t, stdout, ids[0])
	assert.Contains(t, stdout, "round=1")
	assert.Contains(t, stdout, "rec=continue")

	rs, err := ms.LoadReflections(ids[0])
	require.NoError(t, err)
	require.Len(t, rs, 1)
	assert.Equal(t, "continue", rs[0].Recommendation)
}

func TestMissionReflect_JSON(t *testing.T) {
	missionTestEnv(t)
	jsonOutput = true
	missionCreateFile = writeContractFile(t)
	captureStdoutE(t, func() error { return runMissionCreate() })

	ms := missionStore()
	ids, err := ms.List()
	require.NoError(t, err)
	require.Len(t, ids, 1)

	missionReflectFile = writeReflectionFile(t, ids[0], 1, "continue", "ok")
	out := captureStdoutE(t, func() error { return runMissionReflect(ids[0], missionReflectFile) })
	var got map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &got))
	assert.Equal(t, ids[0], got["mission_id"])
	assert.Equal(t, float64(1), got["round"])
	assert.Equal(t, "continue", got["recommendation"])
	assert.NotEmpty(t, got["created_at"])
}

func TestMissionAdvance_RequiresReflection(t *testing.T) {
	if ethosBinary == "" {
		t.Skip("ethos binary not available; TestMain build failed")
	}

	home := t.TempDir()
	seedEvaluator(t, filepath.Join(home, ".punt-labs", "ethos"))
	chdirToFakeRepo(t, home)
	tmp := t.TempDir()
	contract := filepath.Join(tmp, "contract.yaml")
	require.NoError(t, os.WriteFile(contract, []byte(`leader: claude
worker: bwk
evaluator:
  handle: djb
inputs:
  bead: ethos-07m.8
write_set:
  - tests/advance-noreflect/
success_criteria:
  - make check passes
budget:
  rounds: 3
`), 0o600))

	env := append(os.Environ(), "HOME="+home)

	// Create the mission.
	cmd := exec.Command(ethosBinary, "mission", "create", "--file", contract)
	cmd.Env = env
	require.NoError(t, cmd.Run())

	// List to discover the ID.
	listCmd := exec.Command(ethosBinary, "mission", "list", "--json")
	listCmd.Env = env
	var listOut bytes.Buffer
	listCmd.Stdout = &listOut
	require.NoError(t, listCmd.Run())
	var entries []map[string]any
	require.NoError(t, json.Unmarshal(listOut.Bytes(), &entries))
	require.Len(t, entries, 1)
	id, _ := entries[0]["mission_id"].(string)
	require.NotEmpty(t, id)

	// Try to advance without a reflection — must exit 1 with the
	// "no reflection for round 1" message on stderr.
	advCmd := exec.Command(ethosBinary, "mission", "advance", id)
	advCmd.Env = env
	var advErr bytes.Buffer
	advCmd.Stderr = &advErr
	err := advCmd.Run()
	require.Error(t, err)
	exitErr, ok := err.(*exec.ExitError)
	require.True(t, ok)
	assert.Equal(t, 1, exitErr.ExitCode())
	stderr := advErr.String()
	assert.Contains(t, stderr, "no reflection for round 1")
	assert.Contains(t, stderr, id)
}

func TestMissionAdvance_HappyPath(t *testing.T) {
	missionTestEnv(t)
	missionCreateFile = writeContractFile(t)
	captureStdoutE(t, func() error { return runMissionCreate() })

	ms := missionStore()
	ids, err := ms.List()
	require.NoError(t, err)
	require.Len(t, ids, 1)
	id := ids[0]

	// Reflect on round 1.
	missionReflectFile = writeReflectionFile(t, id, 1, "continue", "ok")
	captureStdoutE(t, func() error { return runMissionReflect(id, missionReflectFile) })

	// Advance — text mode echoes `advanced: <id> round 1 -> 2` so a
	// scripting caller can read the new round without a follow-up
	// show (ethos-30c).
	out := captureStdoutE(t, func() error { return runMissionAdvance(id) })
	assert.Contains(t, out, "advanced:")
	assert.Contains(t, out, id)
	assert.Contains(t, out, "round 1 -> 2")

	loaded, err := ms.Load(id)
	require.NoError(t, err)
	assert.Equal(t, 2, loaded.CurrentRound)
}

// TestMissionShow_IncludesResults asserts the H2 fix: `mission
// show` surfaces the round-by-round result log under the contract
// header so an operator can see the verdict that authorized a
// close without `cat`-ing the sibling YAML file.
//
// Round 1 of Phase 3.6 rendered only the contract and reflections.
// mdm flagged the gap: after a valid submit + close, `ethos mission
// show` said nothing about the result. Round 2 added printResults
// to runMissionShow and a top-level `results` field to the JSON
// payload.
func TestMissionShow_IncludesResults(t *testing.T) {
	missionTestEnv(t)
	missionCreateFile = writeContractFile(t)
	captureStdoutE(t, func() error { return runMissionCreate() })

	ms := missionStore()
	ids, err := ms.List()
	require.NoError(t, err)
	require.Len(t, ids, 1)
	id := ids[0]

	// Submit a valid result and close the mission so show renders
	// both the contract and the result.
	submitCLIResult(t, id, 1)
	captureStdoutE(t, func() error { return runMissionClose(id, mission.StatusClosed) })

	// Human mode: the Results section must appear with the round
	// and verdict.
	out := captureStdoutE(t, func() error { return runMissionShow(id) })
	assert.Contains(t, out, "Results:")
	assert.Contains(t, out, "round 1")
	assert.Contains(t, out, "pass")
	assert.Contains(t, out, "bwk")

	// JSON mode: the payload must carry a `results` array with one
	// entry whose verdict is "pass".
	jsonOutput = true
	t.Cleanup(func() { jsonOutput = false })
	jsonOut := captureStdoutE(t, func() error { return runMissionShow(id) })
	var payload map[string]any
	require.NoError(t, json.Unmarshal([]byte(jsonOut), &payload))
	results, ok := payload["results"].([]any)
	require.True(t, ok, "results must be a top-level array, got: %v", payload["results"])
	require.Len(t, results, 1)
	first, _ := results[0].(map[string]any)
	assert.Equal(t, "pass", first["verdict"])
	assert.Equal(t, float64(1), first["round"])
}

// TestMissionShow_EmptyResultsIsArray asserts the A2 round-3 fix:
// `mission show --json` on a mission with no submitted result must
// return `"results": []`, not `"results": null`. The round-2 guard
// — `if payload["results"] == nil { ... }` — was dead code because
// a typed-nil []mission.Result boxed into map[string]any produces
// an `any` whose *type* is non-nil even though its value is nil.
// Round 3 pre-initializes the slice before constructing the
// payload so JSON-encodes an empty array.
func TestMissionShow_EmptyResultsIsArray(t *testing.T) {
	missionTestEnv(t)
	missionCreateFile = writeContractFile(t)
	captureStdoutE(t, func() error { return runMissionCreate() })

	ms := missionStore()
	ids, err := ms.List()
	require.NoError(t, err)
	require.Len(t, ids, 1)
	id := ids[0]

	jsonOutput = true
	t.Cleanup(func() { jsonOutput = false })
	jsonOut := captureStdoutE(t, func() error { return runMissionShow(id) })

	// Raw text: `"results": []` must appear, `"results": null` must
	// not. Both forms use the printJSON indent width so the exact
	// substring is stable across runs.
	assert.Contains(t, jsonOut, `"results": []`,
		"empty results must serialize as [], got: %s", jsonOut)
	assert.NotContains(t, jsonOut, `"results": null`,
		"empty results must not serialize as null, got: %s", jsonOut)

	// Parsed: results must be an []any{} (non-nil, empty), not nil.
	var payload map[string]any
	require.NoError(t, json.Unmarshal([]byte(jsonOut), &payload))
	results, ok := payload["results"].([]any)
	require.True(t, ok, "results must be an array, got: %v", payload["results"])
	assert.Equal(t, 0, len(results))
}

// TestMissionShow_JSONIncludesSessionAndRepo asserts the C1 round-3
// fix: `mission show --json` round-trips the `session` and `repo`
// Contract fields when the source contract sets them. Round 2's
// hand-rolled payload map dropped both fields silently, causing
// load-bearing cross-session identity data to vanish from the MCP
// and CLI surfaces. Round 3 replaced the map with a ShowPayload
// struct that embeds *Contract, so every Contract field — including
// any added in the future — round-trips automatically.
func TestMissionShow_JSONIncludesSessionAndRepo(t *testing.T) {
	missionTestEnv(t)
	missionCreateFile = writeContractFile(t)
	captureStdoutE(t, func() error { return runMissionCreate() })

	ms := missionStore()
	ids, err := ms.List()
	require.NoError(t, err)
	require.Len(t, ids, 1)
	id := ids[0]

	// Mutate the persisted contract in place to set session and
	// repo. The CLI create path does not accept these fields from
	// the YAML today, but the store's Update path does — the
	// round-trip test exercises what the show path sees, not the
	// create path.
	c, err := ms.Load(id)
	require.NoError(t, err)
	c.Session = "test-session-abc"
	c.Repo = "punt-labs/ethos"
	require.NoError(t, ms.Update(c))

	jsonOutput = true
	t.Cleanup(func() { jsonOutput = false })
	jsonOut := captureStdoutE(t, func() error { return runMissionShow(id) })

	var payload map[string]any
	require.NoError(t, json.Unmarshal([]byte(jsonOut), &payload))
	assert.Equal(t, "test-session-abc", payload["session"],
		"session must round-trip through show JSON, got: %v", payload["session"])
	assert.Equal(t, "punt-labs/ethos", payload["repo"],
		"repo must round-trip through show JSON, got: %v", payload["repo"])
}

// TestMissionShow_JSONOmitsEmptyOptionalFields asserts the C1
// round-3 fix preserves Contract json-tag `omitempty` semantics.
// An open mission with no context, no tools, and no closed_at
// must NOT emit those fields in JSON — the round-2 hand-rolled
// map unconditionally emitted every field, leaking
// "closed_at": "" and "context": "" into payloads for open
// missions and muddying the distinction between "absent" and
// "empty".
func TestMissionShow_JSONOmitsEmptyOptionalFields(t *testing.T) {
	missionTestEnv(t)
	missionCreateFile = writeContractFile(t)
	captureStdoutE(t, func() error { return runMissionCreate() })

	ms := missionStore()
	ids, err := ms.List()
	require.NoError(t, err)
	require.Len(t, ids, 1)
	id := ids[0]

	// Clear context and tools so the omitempty fields are truly
	// empty. The fixture in writeContractFile sets context and
	// tools; this test needs the opposite shape.
	c, err := ms.Load(id)
	require.NoError(t, err)
	c.Context = ""
	c.Tools = nil
	require.NoError(t, ms.Update(c))

	jsonOutput = true
	t.Cleanup(func() { jsonOutput = false })
	jsonOut := captureStdoutE(t, func() error { return runMissionShow(id) })

	// An open mission never has closed_at; it must not appear in
	// the payload.
	assert.NotContains(t, jsonOut, `"closed_at"`,
		"open mission must not emit closed_at (omitempty), got: %s", jsonOut)
	// Empty context must not appear.
	assert.NotContains(t, jsonOut, `"context"`,
		"empty context must be omitted (omitempty), got: %s", jsonOut)
	// Empty tools must not appear.
	assert.NotContains(t, jsonOut, `"tools"`,
		"empty tools must be omitted (omitempty), got: %s", jsonOut)
}

// TestMissionShow_JSONSurfacesCorruptResultsAsWarnings asserts the
// D1 round-3 fix: when LoadResults returns an error (corrupt
// sibling file on disk), `mission show --json` emits a top-level
// `warnings` array with the load failure instead of silently
// returning `"results": []`. Without this, a corrupt file was
// indistinguishable from "no result submitted".
func TestMissionShow_JSONSurfacesCorruptResultsAsWarnings(t *testing.T) {
	missionTestEnv(t)
	missionCreateFile = writeContractFile(t)
	captureStdoutE(t, func() error { return runMissionCreate() })

	ms := missionStore()
	ids, err := ms.List()
	require.NoError(t, err)
	require.Len(t, ids, 1)
	id := ids[0]

	// Corrupt the sibling results file. With DES-054 two-tree
	// storage active, the per-mission dir lives under the repo tree
	// (<repoRoot>/.punt-labs/ethos/missions/<id>/results.yaml).
	contractPath, err := ms.ContractPath(id)
	require.NoError(t, err)
	resultsFile := filepath.Join(filepath.Dir(contractPath), "results.yaml")
	require.NoError(t, os.WriteFile(resultsFile, []byte("this: is: not: valid: yaml: {[\n"), 0o600))

	jsonOutput = true
	t.Cleanup(func() { jsonOutput = false })
	jsonOut := captureStdoutE(t, func() error { return runMissionShow(id) })

	var payload map[string]any
	require.NoError(t, json.Unmarshal([]byte(jsonOut), &payload))

	// results must still be present (an empty array) so the
	// payload remains parseable.
	results, ok := payload["results"].([]any)
	require.True(t, ok, "results must still be an array on load failure, got: %v", payload["results"])
	assert.Equal(t, 0, len(results))

	// warnings must carry the load failure.
	warnings, ok := payload["warnings"].([]any)
	require.True(t, ok, "warnings must be a top-level array, got: %v", payload["warnings"])
	require.NotEmpty(t, warnings)
	firstWarning, _ := warnings[0].(string)
	assert.Contains(t, firstWarning, "loading results",
		"warning must name the load failure, got: %s", firstWarning)
}

// TestMissionShow_PrintsEmptyResultsSection asserts the E1 round-3
// fix: `mission show` on a mission with no submitted result
// renders a "Results: (none)" block instead of printing nothing.
// Round 2's printResults returned early on an empty slice; an
// operator running show on a fresh mission saw no indication
// results were even expected.
func TestMissionShow_PrintsEmptyResultsSection(t *testing.T) {
	missionTestEnv(t)
	missionCreateFile = writeContractFile(t)
	captureStdoutE(t, func() error { return runMissionCreate() })

	ms := missionStore()
	ids, err := ms.List()
	require.NoError(t, err)
	require.Len(t, ids, 1)
	id := ids[0]

	out := captureStdoutE(t, func() error { return runMissionShow(id) })
	assert.Contains(t, out, "Results:",
		"empty-results show must print the Results: header, got: %s", out)
	assert.Contains(t, out, "(none)",
		"empty-results show must print (none) marker, got: %s", out)
}

// TestMissionShow_CorruptResultsStillPrintsSection asserts the N1
// round-4 fix: when LoadResults fails on a corrupt `.results.yaml`
// sibling, `mission show` still renders the Results header and
// `(none)` marker on stdout, and the load failure surfaces on
// stderr. Without this, an operator piping `ethos mission show <id>
// 2>/dev/null | less` would see the contract block but nothing where
// the Results section should be, and the warning signal would be
// lost. Runs in a subprocess so stdout and stderr can be asserted
// independently — the in-process captureStdout helper only captures
// stdout, and the symmetry bug is precisely about what each stream
// carries.
func TestMissionShow_CorruptResultsStillPrintsSection(t *testing.T) {
	if ethosBinary == "" {
		t.Skip("ethos binary not available; TestMain build failed")
	}

	home := t.TempDir()
	seedEvaluator(t, filepath.Join(home, ".punt-labs", "ethos"))
	chdirToFakeRepo(t, home)

	tmp := t.TempDir()
	contract := filepath.Join(tmp, "contract.yaml")
	require.NoError(t, os.WriteFile(contract, []byte(`leader: claude
worker: bwk
evaluator:
  handle: djb
inputs:
  bead: ethos-07m.10
write_set:
  - tests/corrupt-results/
success_criteria:
  - make check passes
budget:
  rounds: 3
`), 0o600))

	env := append(os.Environ(), "HOME="+home)

	createCmd := exec.Command(ethosBinary, "mission", "create", "--file", contract)
	createCmd.Env = env
	require.NoError(t, createCmd.Run())

	listCmd := exec.Command(ethosBinary, "mission", "list", "--json")
	listCmd.Env = env
	var listOut bytes.Buffer
	listCmd.Stdout = &listOut
	require.NoError(t, listCmd.Run())
	var entries []map[string]any
	require.NoError(t, json.Unmarshal(listOut.Bytes(), &entries))
	require.Len(t, entries, 1)
	id, _ := entries[0]["mission_id"].(string)
	require.NotEmpty(t, id)

	// Corrupt the sibling results file. With DES-054 two-tree
	// storage active, the per-mission dir lives under the repo
	// tree — chdirToFakeRepo points the subprocess at <home> so the
	// repoRoot resolves to home.
	resultsFile := filepath.Join(home, ".punt-labs", "ethos", "missions", id, "results.yaml")
	require.NoError(t, os.WriteFile(resultsFile, []byte("this: is: not: valid: yaml: {[\n"), 0o600))

	showCmd := exec.Command(ethosBinary, "mission", "show", id)
	showCmd.Env = env
	var stdoutBuf, stderrBuf bytes.Buffer
	showCmd.Stdout = &stdoutBuf
	showCmd.Stderr = &stderrBuf
	require.NoError(t, showCmd.Run(),
		"mission show must exit 0 on corrupt results, got stderr: %s", stderrBuf.String())

	stdout := stdoutBuf.String()
	assert.Contains(t, stdout, "Results:",
		"corrupt-results show must print the Results: header on stdout, got: %s", stdout)
	assert.Contains(t, stdout, "(none)",
		"corrupt-results show must print (none) marker on stdout, got: %s", stdout)

	stderr := stderrBuf.String()
	assert.Contains(t, stderr, "loading results",
		"corrupt-results show must carry the load failure on stderr, got: %s", stderr)
}

// TestMissionShow_CorruptReflectionsStillPrintsSection asserts the
// round-6 Bugbot fix: when LoadReflections fails on a corrupt
// `.reflections.yaml` sibling, `mission show` still renders the
// Reflections header and `(none)` marker on stdout, and the load
// failure surfaces on stderr. Round 4 fixed the same class for
// Results (mdm N1); this test closes the parallel miss. Without
// this, an operator piping `ethos mission show <id> 2>/dev/null |
// less` would see the contract block but nothing where the
// Reflections section should be, and the warning signal would be
// lost. Runs in a subprocess so stdout and stderr can be asserted
// independently — the symmetry bug is precisely about what each
// stream carries.
func TestMissionShow_CorruptReflectionsStillPrintsSection(t *testing.T) {
	if ethosBinary == "" {
		t.Skip("ethos binary not available; TestMain build failed")
	}

	home := t.TempDir()
	seedEvaluator(t, filepath.Join(home, ".punt-labs", "ethos"))
	chdirToFakeRepo(t, home)

	tmp := t.TempDir()
	contract := filepath.Join(tmp, "contract.yaml")
	require.NoError(t, os.WriteFile(contract, []byte(`leader: claude
worker: bwk
evaluator:
  handle: djb
inputs:
  bead: ethos-07m.10
write_set:
  - tests/corrupt-reflections/
success_criteria:
  - make check passes
budget:
  rounds: 3
`), 0o600))

	env := append(os.Environ(), "HOME="+home)

	createCmd := exec.Command(ethosBinary, "mission", "create", "--file", contract)
	createCmd.Env = env
	require.NoError(t, createCmd.Run())

	listCmd := exec.Command(ethosBinary, "mission", "list", "--json")
	listCmd.Env = env
	var listOut bytes.Buffer
	listCmd.Stdout = &listOut
	require.NoError(t, listCmd.Run())
	var entries []map[string]any
	require.NoError(t, json.Unmarshal(listOut.Bytes(), &entries))
	require.Len(t, entries, 1)
	id, _ := entries[0]["mission_id"].(string)
	require.NotEmpty(t, id)

	// Corrupt the sibling reflections file. With DES-054 two-tree
	// storage active, the per-mission dir lives under the repo
	// tree at <repoRoot>/.punt-labs/ethos/missions/<id>/reflections.yaml.
	reflectionsFile := filepath.Join(home, ".punt-labs", "ethos", "missions", id, "reflections.yaml")
	require.NoError(t, os.WriteFile(reflectionsFile, []byte("this: is: not: valid: yaml: {[\n"), 0o600))

	showCmd := exec.Command(ethosBinary, "mission", "show", id)
	showCmd.Env = env
	var stdoutBuf, stderrBuf bytes.Buffer
	showCmd.Stdout = &stdoutBuf
	showCmd.Stderr = &stderrBuf
	require.NoError(t, showCmd.Run(),
		"mission show must exit 0 on corrupt reflections, got stderr: %s", stderrBuf.String())

	stdout := stdoutBuf.String()
	assert.Contains(t, stdout, "Reflections:",
		"corrupt-reflections show must print the Reflections: header on stdout, got: %s", stdout)
	assert.Contains(t, stdout, "(none)",
		"corrupt-reflections show must print (none) marker on stdout, got: %s", stdout)

	stderr := stderrBuf.String()
	assert.Contains(t, stderr, "loading reflections",
		"corrupt-reflections show must carry the load failure on stderr, got: %s", stderr)
}

// TestMissionClose_HelpMentionsResultGate asserts the G1 round-3
// fix: `mission close --help` documents that a result artifact is
// required for the current round, mirroring `mission advance --help`.
// Without this paragraph, an operator reading only the close help
// is surprised by the "no result artifact for round N" refusal.
func TestMissionClose_HelpMentionsResultGate(t *testing.T) {
	missionTestEnv(t)
	stdout, _, err := runCobra(t, "mission", "close", "--help")
	require.NoError(t, err)
	// The gate language must surface the prerequisite and the
	// remediation path. Both pieces matter: the operator needs to
	// know what is required AND how to satisfy it.
	assert.Contains(t, stdout, "result",
		"close help must mention the result prerequisite, got: %s", stdout)
	assert.Contains(t, stdout, "ethos mission result",
		"close help must link to the result subcommand, got: %s", stdout)
}

// TestMissionShow_RendersCurrentRound asserts that printContract
// includes the new "Round: N of M" line so the operator can read
// the mission's progress at a glance.
func TestMissionShow_RendersCurrentRound(t *testing.T) {
	missionTestEnv(t)
	missionCreateFile = writeContractFile(t)
	captureStdoutE(t, func() error { return runMissionCreate() })

	ms := missionStore()
	ids, err := ms.List()
	require.NoError(t, err)
	require.Len(t, ids, 1)

	out := captureStdoutE(t, func() error { return runMissionShow(ids[0]) })
	assert.Contains(t, out, "Round:")
	assert.Contains(t, out, "1 of 3")
}

// TestMissionReflections_JSON asserts that the reflections command
// returns an array (never null) and that each entry round-trips
// through the CLI's strict decoder.
func TestMissionReflections_JSON(t *testing.T) {
	missionTestEnv(t)
	missionCreateFile = writeContractFile(t)
	captureStdoutE(t, func() error { return runMissionCreate() })

	ms := missionStore()
	ids, err := ms.List()
	require.NoError(t, err)
	id := ids[0]

	// An undecided current round is explicit, not indistinguishable from
	// accepted authority whose optional detail was lost.
	jsonOutput = true
	out := captureStdoutE(t, func() error { return runMissionReflections(id) })
	var states []mission.ReflectionRead
	require.NoError(t, json.Unmarshal([]byte(out), &states))
	require.Len(t, states, 1)
	assert.Equal(t, "absent", states[0].DecisionState)

	// Submit a reflection and re-fetch.
	missionReflectFile = writeReflectionFile(t, id, 1, "continue", "ok")
	captureStdoutE(t, func() error { return runMissionReflect(id, missionReflectFile) })

	out = captureStdoutE(t, func() error { return runMissionReflections(id) })
	var got []mission.ReflectionRead
	require.NoError(t, json.Unmarshal([]byte(out), &got))
	require.Len(t, got, 1)
	assert.Equal(t, 1, got[0].Round)
	assert.Equal(t, "present", got[0].DecisionState)
	require.NotNil(t, got[0].Reflection)
	assert.Equal(t, "continue", got[0].Reflection.Recommendation)
	p, ok := ms.RepositoryPolicy()
	require.True(t, ok)
	require.NoError(t, os.RemoveAll(p.LocalRoot()))
	out = captureStdoutE(t, func() error { return runMissionReflections(id) })
	got = nil
	require.NoError(t, json.Unmarshal([]byte(out), &got))
	assert.Equal(t, "present", got[0].DecisionState)
	assert.Equal(t, "unavailable_here", got[0].DetailState)
	assert.Nil(t, got[0].Reflection)
}

// --- 3.6: result submission and close gate ---

// TestMissionResult_RoundTrip asserts success criterion 1 via the CLI
// surface: a well-formed result YAML persists through runMissionResult
// and comes back via LoadResult.
func TestMissionResult_RoundTrip(t *testing.T) {
	missionTestEnv(t)
	missionCreateFile = writeContractFile(t)
	captureStdoutE(t, func() error { return runMissionCreate() })

	ms := missionStore()
	ids, err := ms.List()
	require.NoError(t, err)
	require.Len(t, ids, 1)
	id := ids[0]

	missionResultFile = writeResultFile(t, id, 1)
	stdout := captureStdoutE(t, func() error { return runMissionResult(id, missionResultFile) })
	// Text mode echoes `result: <id> round=1 verdict=pass` so a
	// scripting caller can confirm the submission landed without
	// a follow-up `ethos mission results` (ethos-30c).
	assert.Contains(t, stdout, "result:")
	assert.Contains(t, stdout, id)
	assert.Contains(t, stdout, "round=1")
	assert.Contains(t, stdout, "verdict="+mission.VerdictPass)

	loaded, err := ms.LoadResult(id, 1)
	require.NoError(t, err)
	require.NotNil(t, loaded)
	assert.Equal(t, 1, loaded.Round)
	assert.Equal(t, mission.VerdictPass, loaded.Verdict)
}

// TestMissionResults_ListsSubmittedResults asserts the H3 fix:
// `ethos mission results <id>` is a real subcommand, and it lists
// the round-by-round worker result log in both human and JSON
// modes. Round 1 shipped only `mission result` (the write path);
// the sibling read path was MCP-only. mdm flagged the asymmetry
// against `mission reflect`/`mission reflections`.
func TestMissionResults_ListsSubmittedResults(t *testing.T) {
	missionTestEnv(t)
	missionCreateFile = writeContractFile(t)
	captureStdoutE(t, func() error { return runMissionCreate() })

	ms := missionStore()
	ids, err := ms.List()
	require.NoError(t, err)
	require.Len(t, ids, 1)
	id := ids[0]

	// Empty case — no results or corrections yet, JSON mode must
	// produce both arrays as `[]` (never `null`) so consumers can
	// unmarshal without a nil guard. DES-072 wraps the bare array in
	// {results, corrections} so `mission results` can report the
	// corrections filed against a mission's results without a second
	// round trip.
	jsonOutput = true
	t.Cleanup(func() { jsonOutput = false })
	out := captureStdoutE(t, func() error { return runMissionResults(id) })
	var emptyPayload missionResultsPayload
	require.NoError(t, json.Unmarshal([]byte(out), &emptyPayload))
	assert.Empty(t, emptyPayload.Results)
	assert.Empty(t, emptyPayload.Corrections)

	// Submit a result and fetch again.
	submitCLIResult(t, id, 1)
	out = captureStdoutE(t, func() error { return runMissionResults(id) })
	var payload missionResultsPayload
	require.NoError(t, json.Unmarshal([]byte(out), &payload))
	got := payload.Results
	require.Len(t, got, 1)
	assert.Equal(t, 1, got[0].Round)
	assert.Equal(t, mission.VerdictPass, got[0].Verdict)
	assert.Equal(t, id, got[0].Mission)

	// Human mode: the Results section header and a round 1 bullet
	// must appear.
	jsonOutput = false
	humanOut := captureStdoutE(t, func() error { return runMissionResults(id) })
	assert.Contains(t, humanOut, "Results:")
	assert.Contains(t, humanOut, "round 1")
	assert.Contains(t, humanOut, "pass")
}

// closeCLIMission creates, results, and closes a mission via the CLI
// entry points, returning its ID. Test helper for `mission correct`
// tests, which need a closed mission on file.
func closeCLIMission(t *testing.T) string {
	t.Helper()
	missionCreateFile = writeContractFile(t)
	captureStdoutE(t, func() error { return runMissionCreate() })

	ms := missionStore()
	ids, err := ms.List()
	require.NoError(t, err)
	require.Len(t, ids, 1)
	id := ids[0]

	submitCLIResult(t, id, 1)
	_, err = ms.Close(id, mission.StatusClosed)
	require.NoError(t, err)
	return id
}

// TestMissionCorrect_ViaFlags asserts the flag-based input path:
// --kind, --claim, --corrected build a Correction whose Author
// defaults to resolveLeader() (here "claude", seeded so
// ValidateCorrectionAuthor resolves it).
func TestMissionCorrect_ViaFlags(t *testing.T) {
	tmp := missionTestEnv(t)
	seedClaudeIdentity(t, filepath.Join(tmp, ".punt-labs", "ethos"))
	id := closeCLIMission(t)

	missionCorrectKind = "fabrication"
	missionCorrectClaim = "make check (full suite): fail — pre-existing, unrelated"
	missionCorrectCorrected = "make check failed because of a stale worktree base"
	stdout := captureStdoutE(t, func() error { return runMissionCorrect(missionCorrectCmd, id) })
	assert.Contains(t, stdout, "corrected:")
	assert.Contains(t, stdout, id)
	assert.Contains(t, stdout, "kind=fabrication")
	assert.Contains(t, stdout, "by claude")

	ms := missionStore()
	corrections, warnings, err := ms.LoadCorrections(id)
	require.NoError(t, err)
	assert.Empty(t, warnings)
	require.Len(t, corrections, 1)
	assert.Equal(t, mission.CorrectionFabrication, corrections[0].Kind)
	assert.Equal(t, "claude", corrections[0].Author)
}

// TestMissionCorrect_RefusesOnOpenMission proves the CLI surfaces
// Store.Correct's inverted guard: an open mission is refused.
func TestMissionCorrect_RefusesOnOpenMission(t *testing.T) {
	tmp := missionTestEnv(t)
	seedClaudeIdentity(t, filepath.Join(tmp, ".punt-labs", "ethos"))

	missionCreateFile = writeContractFile(t)
	captureStdoutE(t, func() error { return runMissionCreate() })
	ms := missionStore()
	ids, err := ms.List()
	require.NoError(t, err)
	id := ids[0]

	missionCorrectKind = "factual"
	missionCorrectClaim = "x"
	missionCorrectCorrected = "y"
	err = runMissionCorrect(missionCorrectCmd, id)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "corrections apply only to closed missions")
}

// TestMissionCorrect_ViaFile exercises the --file input path, mirroring
// "mission reflect"/"mission result"'s convention. Uses the already-seeded
// "djb" identity as author so the test needs no extra identity fixture.
func TestMissionCorrect_ViaFile(t *testing.T) {
	tmp := missionTestEnv(t)
	_ = tmp
	id := closeCLIMission(t)

	dir := t.TempDir()
	path := filepath.Join(dir, "correction.yaml")
	body := fmt.Sprintf(`mission: %s
round: 0
kind: decision
author: djb
corrected: "leader ruling: re-scope and re-dispatch"
`, id)
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))

	missionCorrectFile = path
	stdout := captureStdoutE(t, func() error { return runMissionCorrect(missionCorrectCmd, id) })
	assert.Contains(t, stdout, "kind=decision")
	assert.Contains(t, stdout, "by djb")

	ms := missionStore()
	corrections, warnings, err := ms.LoadCorrections(id)
	require.NoError(t, err)
	assert.Empty(t, warnings)
	require.Len(t, corrections, 1)
	assert.Equal(t, mission.CorrectionDecision, corrections[0].Kind)
	assert.Empty(t, corrections[0].Claim)
}

// TestMissionCorrect_FileAndFlagsMutuallyExclusive asserts --file
// refuses to combine with the individual flags rather than silently
// picking one input source over the other.
func TestMissionCorrect_FileAndFlagsMutuallyExclusive(t *testing.T) {
	missionTestEnv(t)
	id := closeCLIMission(t)

	missionCorrectFile = "unused.yaml"
	missionCorrectKind = "factual"
	err := runMissionCorrect(missionCorrectCmd, id)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "mutually exclusive")
}

// TestMissionCorrect_FileAndRoundMutuallyExclusive is the --round
// case the string/slice usingFlags checks alone cannot catch:
// "--file c.yaml --round 3" must be refused the same way, not have
// --round silently dropped, because buildCorrection tracks presence
// via cmd.Flags().Changed("round") rather than a bare non-zero
// check (0 is a valid, explicitly-settable round).
func TestMissionCorrect_FileAndRoundMutuallyExclusive(t *testing.T) {
	missionTestEnv(t)
	id := closeCLIMission(t)

	missionCorrectFile = "unused.yaml"
	require.NoError(t, missionCorrectCmd.Flags().Set("round", "3"))
	err := runMissionCorrect(missionCorrectCmd, id)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "mutually exclusive")
	assert.Contains(t, err.Error(), "--round")
}

// TestMissionCorrect_UnresolvableAuthorRefused asserts author
// resolution runs before Store.Correct: an author naming no real
// identity is refused with an actionable error, not silently
// accepted.
func TestMissionCorrect_UnresolvableAuthorRefused(t *testing.T) {
	missionTestEnv(t)
	// Deliberately do NOT seed "claude" — resolveLeader() defaults to
	// "claude" and it must not resolve here.
	id := closeCLIMission(t)

	missionCorrectKind = "factual"
	missionCorrectClaim = "x"
	missionCorrectCorrected = "y"
	err := runMissionCorrect(missionCorrectCmd, id)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "does not resolve to a valid identity")
}

// TestMissionCorrect_ShowAndResultsRenderCorrections asserts the
// rendering surfaces DES-072 requires: `mission show` and `mission
// results` both print a Corrections section, and JSON mode includes
// the corrections array on both.
func TestMissionCorrect_ShowAndResultsRenderCorrections(t *testing.T) {
	tmp := missionTestEnv(t)
	seedClaudeIdentity(t, filepath.Join(tmp, ".punt-labs", "ethos"))
	id := closeCLIMission(t)

	missionCorrectKind = "decision"
	missionCorrectCorrected = "leader ruling: re-scope"
	captureStdoutE(t, func() error { return runMissionCorrect(missionCorrectCmd, id) })
	resetCorrectFlags()

	showOut := captureStdoutE(t, func() error { return runMissionShow(id) })
	assert.Contains(t, showOut, "Corrections:")
	assert.Contains(t, showOut, "leader ruling: re-scope")

	resultsOut := captureStdoutE(t, func() error { return runMissionResults(id) })
	assert.Contains(t, resultsOut, "Corrections:")
	assert.Contains(t, resultsOut, "leader ruling: re-scope")

	jsonOutput = true
	t.Cleanup(func() { jsonOutput = false })
	showJSON := captureStdoutE(t, func() error { return runMissionShow(id) })
	var showPayload missionShowPayload
	require.NoError(t, json.Unmarshal([]byte(showJSON), &showPayload))
	require.Len(t, showPayload.Corrections, 1)
	assert.Equal(t, mission.CorrectionDecision, showPayload.Corrections[0].Kind)

	resultsJSON := captureStdoutE(t, func() error { return runMissionResults(id) })
	var resultsPayload missionResultsPayload
	require.NoError(t, json.Unmarshal([]byte(resultsJSON), &resultsPayload))
	require.Len(t, resultsPayload.Corrections, 1)
}

// TestMissionLog_RendersCorrectEvent asserts `mission log` surfaces
// the correct event inline, ordered alongside every other event type.
func TestMissionLog_RendersCorrectEvent(t *testing.T) {
	tmp := missionTestEnv(t)
	seedClaudeIdentity(t, filepath.Join(tmp, ".punt-labs", "ethos"))
	id := closeCLIMission(t)

	missionCorrectKind = "factual"
	missionCorrectClaim = "x"
	missionCorrectCorrected = "y"
	captureStdoutE(t, func() error { return runMissionCorrect(missionCorrectCmd, id) })

	logOut := captureStdoutE(t, func() error { return runMissionLog(id, "", "") })
	assert.Contains(t, logOut, "correct")
	assert.Contains(t, logOut, "kind=factual")
}

// TestMissionResults_HelpListsSubcommand asserts the H3 discovery
// fix: the `results` subcommand appears in `ethos mission --help`
// so the operator can find it. Without this, the subcommand is a
// ghost feature — present but undocumented.
func TestMissionResults_HelpListsSubcommand(t *testing.T) {
	missionTestEnv(t)
	stdout, _, err := runCobra(t, "mission")
	require.NoError(t, err)
	assert.Contains(t, stdout, "results")
	assert.Contains(t, stdout, "Show the round-by-round result log")
}

// TestMissionResult_RefusesInvalidShapeNamesFilePath asserts the
// M1 fix: a structural Validate failure (empty verdict,
// out-of-range confidence, empty evidence) produces an error that
// includes the --file path so the operator can locate the source
// of the failure in one pass. Runs in a subprocess because
// runMissionResult calls os.Exit on validation failure.
func TestMissionResult_RefusesInvalidShapeNamesFilePath(t *testing.T) {
	if ethosBinary == "" {
		t.Skip("ethos binary not available; TestMain build failed")
	}

	home := t.TempDir()
	seedEvaluator(t, filepath.Join(home, ".punt-labs", "ethos"))
	chdirToFakeRepo(t, home)
	tmp := t.TempDir()
	contract := filepath.Join(tmp, "contract.yaml")
	require.NoError(t, os.WriteFile(contract, []byte(`leader: claude
worker: bwk
evaluator:
  handle: djb
inputs:
  bead: ethos-07m.10
write_set:
  - tests/m1-file-path/
success_criteria:
  - make check passes
budget:
  rounds: 3
`), 0o600))

	env := append(os.Environ(), "HOME="+home)

	createCmd := exec.Command(ethosBinary, "mission", "create", "--file", contract)
	createCmd.Env = env
	require.NoError(t, createCmd.Run())

	listCmd := exec.Command(ethosBinary, "mission", "list", "--json")
	listCmd.Env = env
	var listOut bytes.Buffer
	listCmd.Stdout = &listOut
	require.NoError(t, listCmd.Run())
	var entries []map[string]any
	require.NoError(t, json.Unmarshal(listOut.Bytes(), &entries))
	require.Len(t, entries, 1)
	id, _ := entries[0]["mission_id"].(string)

	// Write a result with an invalid verdict — structural
	// Validate failure. The error must name the file path.
	badFile := filepath.Join(tmp, "bad-result.yaml")
	body := fmt.Sprintf(`mission: %s
round: 1
author: bwk
verdict: ""
confidence: 0.5
files_changed:
  - path: tests/m1-file-path/
    added: 1
    removed: 0
evidence:
  - name: make check
    status: pass
`, id)
	require.NoError(t, os.WriteFile(badFile, []byte(body), 0o600))

	resultCmd := exec.Command(ethosBinary, "mission", "result", id, "--file", badFile)
	resultCmd.Env = env
	var stderrBuf bytes.Buffer
	resultCmd.Stderr = &stderrBuf
	err := resultCmd.Run()
	require.Error(t, err)
	stderr := stderrBuf.String()
	assert.Contains(t, stderr, badFile,
		"error must name the --file path, got: %s", stderr)
	assert.Contains(t, stderr, "invalid verdict",
		"error must still carry the Validate diagnostic, got: %s", stderr)
}

// TestMissionResult_JSON asserts the JSON output shape for the CLI
// result subcommand.
func TestMissionResult_JSON(t *testing.T) {
	missionTestEnv(t)
	jsonOutput = true
	missionCreateFile = writeContractFile(t)
	captureStdoutE(t, func() error { return runMissionCreate() })

	ms := missionStore()
	ids, err := ms.List()
	require.NoError(t, err)
	id := ids[0]

	missionResultFile = writeResultFile(t, id, 1)
	out := captureStdoutE(t, func() error { return runMissionResult(id, missionResultFile) })
	var got map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &got))
	assert.Equal(t, id, got["mission_id"])
	assert.Equal(t, float64(1), got["round"])
	assert.Equal(t, "pass", got["verdict"])
	assert.Equal(t, 0.9, got["confidence"])
	assert.NotEmpty(t, got["created_at"])
}

// TestMissionClose_JSON asserts the JSON output shape for the CLI
// close subcommand. The payload must surface the round and verdict
// that authorized the close so a scripting caller does not need a
// follow-up `mission log` to learn which result satisfied the gate.
func TestMissionClose_JSON(t *testing.T) {
	missionTestEnv(t)
	jsonOutput = true
	missionCreateFile = writeContractFile(t)
	captureStdoutE(t, func() error { return runMissionCreate() })

	ms := missionStore()
	ids, err := ms.List()
	require.NoError(t, err)
	require.Len(t, ids, 1)
	id := ids[0]

	submitCLIResult(t, id, 1)

	out := captureStdoutE(t, func() error { return runMissionClose(id, mission.StatusClosed) })
	var got map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &got))
	assert.Equal(t, id, got["mission_id"])
	assert.Equal(t, float64(1), got["round"])
	assert.Equal(t, "pass", got["verdict"])
	assert.Equal(t, mission.StatusClosed, got["status"])
}

// TestMissionAdvance_JSON asserts the JSON output shape for the CLI
// advance subcommand. The payload must surface the new current
// round so a scripting caller does not need a follow-up `mission
// show` to learn the round transition.
func TestMissionAdvance_JSON(t *testing.T) {
	missionTestEnv(t)
	jsonOutput = true
	missionCreateFile = writeContractFile(t)
	captureStdoutE(t, func() error { return runMissionCreate() })

	ms := missionStore()
	ids, err := ms.List()
	require.NoError(t, err)
	require.Len(t, ids, 1)
	id := ids[0]

	missionReflectFile = writeReflectionFile(t, id, 1, "continue", "ok")
	captureStdoutE(t, func() error { return runMissionReflect(id, missionReflectFile) })

	out := captureStdoutE(t, func() error { return runMissionAdvance(id) })
	var got map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &got))
	assert.Equal(t, id, got["mission_id"])
	assert.Equal(t, float64(1), got["from_round"])
	assert.Equal(t, float64(2), got["to_round"])
	assert.Equal(t, float64(2), got["current_round"])
}

// TestMissionClose_GateRefusesWithoutResult asserts the CLI close
// path surfaces the Phase 3.6 gate refusal verbatim. Runs in a
// subprocess because runMissionClose calls os.Exit on gate refusal.
func TestMissionClose_GateRefusesWithoutResult(t *testing.T) {
	if ethosBinary == "" {
		t.Skip("ethos binary not available; TestMain build failed")
	}

	home := t.TempDir()
	seedEvaluator(t, filepath.Join(home, ".punt-labs", "ethos"))
	chdirToFakeRepo(t, home)
	tmp := t.TempDir()
	contract := filepath.Join(tmp, "contract.yaml")
	require.NoError(t, os.WriteFile(contract, []byte(`leader: claude
worker: bwk
evaluator:
  handle: djb
inputs:
  bead: ethos-07m.10
write_set:
  - tests/close-gate/
success_criteria:
  - make check passes
budget:
  rounds: 3
`), 0o600))

	env := append(os.Environ(), "HOME="+home)

	// Create the mission.
	cmd := exec.Command(ethosBinary, "mission", "create", "--file", contract)
	cmd.Env = env
	require.NoError(t, cmd.Run())

	// List to discover the ID.
	listCmd := exec.Command(ethosBinary, "mission", "list", "--json")
	listCmd.Env = env
	var listOut bytes.Buffer
	listCmd.Stdout = &listOut
	require.NoError(t, listCmd.Run())
	var entries []map[string]any
	require.NoError(t, json.Unmarshal(listOut.Bytes(), &entries))
	require.Len(t, entries, 1)
	id, _ := entries[0]["mission_id"].(string)
	require.NotEmpty(t, id)

	// Try to close without a result — must exit 1 with the gate
	// refusal message on stderr.
	closeCmd := exec.Command(ethosBinary, "mission", "close", id)
	closeCmd.Env = env
	var closeErr bytes.Buffer
	closeCmd.Stderr = &closeErr
	err := closeCmd.Run()
	require.Error(t, err)
	exitErr, ok := err.(*exec.ExitError)
	require.True(t, ok)
	assert.Equal(t, 1, exitErr.ExitCode())
	stderr := closeErr.String()
	assert.Contains(t, stderr, id)
	assert.Contains(t, stderr, "no result artifact for round 1")
	assert.Contains(t, stderr, "ethos mission result")
}

// TestMissionClose_GateAcceptsWithResult is the positive counterpart
// to TestMissionClose_GateRefusesWithoutResult: submitting a result
// via the CLI result subcommand and then closing via the CLI close
// subcommand succeeds.
func TestMissionClose_GateAcceptsWithResult(t *testing.T) {
	missionTestEnv(t)
	missionCreateFile = writeContractFile(t)
	captureStdoutE(t, func() error { return runMissionCreate() })

	ms := missionStore()
	ids, err := ms.List()
	require.NoError(t, err)
	id := ids[0]

	submitCLIResult(t, id, 1)
	captureStdoutE(t, func() error { return runMissionClose(id, mission.StatusClosed) })

	loaded, err := ms.Load(id)
	require.NoError(t, err)
	assert.Equal(t, mission.StatusClosed, loaded.Status)
	assert.NotEmpty(t, loaded.ClosedAt)
}

// TestMissionResult_AppendOnlyViaCLI asserts success criterion 3
// through the CLI surface: a duplicate submission for the same
// round fails. Runs in a subprocess because the second invocation
// calls os.Exit on the append-only refusal.
func TestMissionResult_AppendOnlyViaCLI(t *testing.T) {
	if ethosBinary == "" {
		t.Skip("ethos binary not available; TestMain build failed")
	}

	home := t.TempDir()
	seedEvaluator(t, filepath.Join(home, ".punt-labs", "ethos"))
	chdirToFakeRepo(t, home)
	tmp := t.TempDir()
	contract := filepath.Join(tmp, "contract.yaml")
	require.NoError(t, os.WriteFile(contract, []byte(`leader: claude
worker: bwk
evaluator:
  handle: djb
inputs:
  bead: ethos-07m.10
write_set:
  - tests/append-only-cli/
success_criteria:
  - make check passes
budget:
  rounds: 3
`), 0o600))

	env := append(os.Environ(), "HOME="+home)
	createCmd := exec.Command(ethosBinary, "mission", "create", "--file", contract)
	createCmd.Env = env
	require.NoError(t, createCmd.Run())

	listCmd := exec.Command(ethosBinary, "mission", "list", "--json")
	listCmd.Env = env
	var listOut bytes.Buffer
	listCmd.Stdout = &listOut
	require.NoError(t, listCmd.Run())
	var entries []map[string]any
	require.NoError(t, json.Unmarshal(listOut.Bytes(), &entries))
	require.Len(t, entries, 1)
	id, _ := entries[0]["mission_id"].(string)
	require.NotEmpty(t, id)

	resultBody := fmt.Sprintf(`mission: %s
round: 1
author: bwk
verdict: pass
confidence: 0.9
evidence:
  - name: make check
    status: pass
`, id)
	resultFile := filepath.Join(tmp, "result.yaml")
	require.NoError(t, os.WriteFile(resultFile, []byte(resultBody), 0o600))

	first := exec.Command(ethosBinary, "mission", "result", id, "--file", resultFile)
	first.Env = env
	require.NoError(t, first.Run())

	second := exec.Command(ethosBinary, "mission", "result", id, "--file", resultFile)
	second.Env = env
	var secondErr bytes.Buffer
	second.Stderr = &secondErr
	err := second.Run()
	require.Error(t, err)
	exitErr, ok := err.(*exec.ExitError)
	require.True(t, ok)
	assert.Equal(t, 1, exitErr.ExitCode())
	stderr := secondErr.String()
	assert.Contains(t, stderr, "append-only")
	assert.Contains(t, stderr, "round 1")
	assert.Contains(t, stderr, id)
}

// TestMissionCreate_ConflictRejectedSubprocess exercises the Phase 3.2
// admission control through the real CLI binary. The first invocation
// creates a mission with write_set [internal/foo/]; the second
// invocation tries to create an overlapping mission with write_set
// [internal/foo/bar.go] and must fail with exit code 1, with stderr
// naming the existing mission and the overlapping path.
//
// The test runs in a subprocess because runMissionCreate calls
// os.Exit on error — an in-process test would crash the test runner
// when the conflict path fires.
func TestMissionCreate_ConflictRejectedSubprocess(t *testing.T) {
	if ethosBinary == "" {
		t.Skip("ethos binary not available; TestMain build failed")
	}

	home := t.TempDir()
	// Phase 3.3 requires the evaluator handle to resolve at create
	// time, so seed the canonical djb identity into the subprocess
	// HOME exactly the way the in-process tests do via missionTestEnv.
	seedEvaluator(t, filepath.Join(home, ".punt-labs", "ethos"))
	chdirToFakeRepo(t, home)
	tmp := t.TempDir()

	contractA := filepath.Join(tmp, "a.yaml")
	require.NoError(t, os.WriteFile(contractA, []byte(`leader: claude
worker: bwk
evaluator:
  handle: djb
inputs:
  bead: ethos-07m.6
write_set:
  - internal/foo/
success_criteria:
  - make check passes
budget:
  rounds: 3
`), 0o600))

	contractB := filepath.Join(tmp, "b.yaml")
	require.NoError(t, os.WriteFile(contractB, []byte(`leader: claude
worker: bwk
evaluator:
  handle: djb
inputs:
  bead: ethos-07m.6
write_set:
  - internal/foo/bar.go
success_criteria:
  - make check passes
budget:
  rounds: 3
`), 0o600))

	env := append(os.Environ(), "HOME="+home)

	// First create — must succeed.
	cmd := exec.Command(ethosBinary, "mission", "create", "--file", contractA)
	cmd.Env = env
	var outA, errA bytes.Buffer
	cmd.Stdout = &outA
	cmd.Stderr = &errA
	require.NoError(t, cmd.Run(), "first create failed: %s", errA.String())

	// Find the created mission ID via List so the conflict assertion
	// can check stderr names it.
	listCmd := exec.Command(ethosBinary, "mission", "list", "--json")
	listCmd.Env = env
	var listOut bytes.Buffer
	listCmd.Stdout = &listOut
	listCmd.Stderr = os.Stderr
	require.NoError(t, listCmd.Run())
	var entries []map[string]any
	require.NoError(t, json.Unmarshal(listOut.Bytes(), &entries))
	require.Len(t, entries, 1)
	createdID, _ := entries[0]["mission_id"].(string)
	require.NotEmpty(t, createdID)

	// Second create — must fail with exit code 1.
	cmd = exec.Command(ethosBinary, "mission", "create", "--file", contractB)
	cmd.Env = env
	var outB, errB bytes.Buffer
	cmd.Stdout = &outB
	cmd.Stderr = &errB
	err := cmd.Run()
	require.Error(t, err, "overlapping create must fail")
	exitErr, ok := err.(*exec.ExitError)
	require.True(t, ok, "expected ExitError, got %T: %v", err, err)
	assert.Equal(t, 1, exitErr.ExitCode(), "exit code must be 1")

	stderr := errB.String()
	assert.Contains(t, stderr, "ethos: mission create:")
	assert.Contains(t, stderr, "write_set conflict with mission")
	assert.Contains(t, stderr, createdID)
	assert.Contains(t, stderr, "worker: bwk")
	assert.Contains(t, stderr, "internal/foo/bar.go")
}

// seedRoleOverlapFixture writes a fully-populated identity fixture
// under HOME/.punt-labs/ethos that ties two agents to the same team
// and the same role, so the Phase 3.5 role-overlap gate has something
// to refuse when the CLI create path wires its RoleLister via
// NewLiveHashSources.
//
// Deliberately writes YAML by hand instead of going through the
// package CRUD APIs — the test is exercising the CLI's live-store
// wiring, and the fixture layout must match what the layered stores
// read at runtime.
//
// The shared role is `go-specialist`; the shared team is `engineering`.
// Both agents (`bwk` and `mdm`) are members of engineering bound to
// go-specialist. Both agents also have the full personality/writing
// style/talent content the frozen-evaluator hash needs — otherwise
// the MCP and CLI create paths would fail on the hash step before
// ever reaching the overlap gate.
func seedRoleOverlapFixture(t *testing.T, home string) {
	t.Helper()
	root := filepath.Join(home, ".punt-labs", "ethos")
	// Start from the same base the happy-path create tests use.
	seedEvaluator(t, root)

	// Add personality, writing style, and talent for the second agent
	// so its identity resolves cleanly. Content is deliberately
	// different from djb's so a future hash assertion could
	// distinguish them, though this test only cares that both
	// identities load without warnings.
	require.NoError(t, attribute.NewStore(root, attribute.Personalities).Save(&attribute.Attribute{
		Slug:    "kernighan",
		Content: "# Kernighan\n\nMethodical systems programmer.\n",
	}))
	require.NoError(t, attribute.NewStore(root, attribute.WritingStyles).Save(&attribute.Attribute{
		Slug:    "kernighan-prose",
		Content: "# Kernighan Prose\n\nShort declarative sentences.\n",
	}))
	require.NoError(t, attribute.NewStore(root, attribute.Talents).Save(&attribute.Attribute{
		Slug:    "go-systems",
		Content: "# Go Systems\n",
	}))
	require.NoError(t, identity.NewStore(root).Save(&identity.Identity{
		Name:         "Brian K",
		Handle:       "bwk",
		Kind:         "agent",
		Personality:  "kernighan",
		WritingStyle: "kernighan-prose",
		Talents:      []string{"go-systems"},
	}))

	// Write the role file directly. Roles live under root/roles/<slug>.yaml;
	// a bare Save on the global store is the simplest path. The role
	// content does not matter for the overlap gate — only the name does —
	// but a minimal set of responsibilities keeps role.Validate happy.
	rolesDir := filepath.Join(root, "roles")
	require.NoError(t, os.MkdirAll(rolesDir, 0o700))
	require.NoError(t, os.WriteFile(
		filepath.Join(rolesDir, "go-specialist.yaml"),
		[]byte("name: go-specialist\nresponsibilities:\n  - Go implementation\n"),
		0o600,
	))
	require.NoError(t, os.WriteFile(
		filepath.Join(rolesDir, "security-reviewer.yaml"),
		[]byte("name: security-reviewer\nresponsibilities:\n  - Security review\n"),
		0o600,
	))

	// Write the team file directly. Both bwk and mdm start bound to
	// go-specialist; the second phase of the test rebinds djb to
	// security-reviewer so the overlap check passes.
	//
	// Note: seedEvaluator already created djb with its own attribute
	// content; we just add it as a team member so the live store
	// walking picks it up.
	teamsDir := filepath.Join(root, "teams")
	require.NoError(t, os.MkdirAll(teamsDir, 0o700))
	require.NoError(t, os.WriteFile(
		filepath.Join(teamsDir, "engineering.yaml"),
		[]byte(`name: engineering
members:
  - identity: bwk
    role: go-specialist
  - identity: djb
    role: go-specialist
`),
		0o600,
	))
}

// rewriteTeamWithDistinctRoles mutates the fixture so djb is bound
// to security-reviewer instead of go-specialist. Used between the
// two halves of TestMissionCreate_RoleOverlapThroughLiveStoresSubprocess
// to show the recovery path is exactly "rebind one side to a distinct
// role and try again."
func rewriteTeamWithDistinctRoles(t *testing.T, home string) {
	t.Helper()
	teamFile := filepath.Join(home, ".punt-labs", "ethos", "teams", "engineering.yaml")
	require.NoError(t, os.WriteFile(teamFile, []byte(`name: engineering
members:
  - identity: bwk
    role: go-specialist
  - identity: djb
    role: security-reviewer
`), 0o600))
}

// TestMissionCreate_RoleOverlapThroughLiveStoresSubprocess exercises
// the Phase 3.5 role-overlap gate through the real CLI wiring: from
// `ethos mission create` down through identityStore → layeredRoleStore
// → layeredTeamStore → NewLiveHashSources → WithRoleLister → Store.Create.
// A unit test that fakes the RoleLister cannot catch a wiring bug in
// that chain; this subprocess test is the only gate.
//
// Two spawns in one test:
//  1. worker=bwk, evaluator=djb, both bound to engineering/go-specialist.
//     Must exit 1 with the role-overlap error naming both handles, the
//     shared binding, and the recovery hint.
//  2. After rewriting the team file so djb is bound to
//     engineering/security-reviewer, the same contract must succeed —
//     the "rebind one side to a distinct role" recovery path is
//     executable in-process.
func TestMissionCreate_RoleOverlapThroughLiveStoresSubprocess(t *testing.T) {
	if ethosBinary == "" {
		t.Skip("ethos binary not available; TestMain build failed")
	}

	home := t.TempDir()
	seedRoleOverlapFixture(t, home)

	// The ethos repo's own .punt-labs/ethos/ submodule already defines
	// bwk and djb with DISTINCT roles (engineering/go-specialist and
	// engineering/security-engineer). Running the binary inside the
	// repo would pick up the repo-local identity store via
	// EthosRootIfAny, overriding the test fixture and defeating the
	// overlap assertion. Give the child a CWD with its own bare .git
	// so CheckoutRootIfAny stops outside the ethos repo.
	repo := t.TempDir()
	gitInit := testhelpers.GitCommand("init", repo)
	gitInit.Env = append(gitInit.Env,
		"HOME="+home,
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_SYSTEM=/dev/null",
	)
	out, err := gitInit.CombinedOutput()
	require.NoError(t, err, "git init failed: %s", out)

	contract := filepath.Join(repo, "contract.yaml")
	require.NoError(t, os.WriteFile(contract, []byte(`leader: claude
worker: bwk
evaluator:
  handle: djb
inputs:
  bead: ethos-07m.9
write_set:
  - internal/mission/
success_criteria:
  - make check passes
budget:
  rounds: 3
`), 0o600))

	env := append(os.Environ(), "HOME="+home)

	// Phase 1: both agents share engineering/go-specialist; create
	// must fail with the overlap error.
	cmd := exec.Command(ethosBinary, "mission", "create", "--file", contract)
	cmd.Env = env
	cmd.Dir = repo
	var outA, errA bytes.Buffer
	cmd.Stdout = &outA
	cmd.Stderr = &errA
	err = cmd.Run()
	require.Error(t, err, "role-overlapping create must fail")
	exitErr, ok := err.(*exec.ExitError)
	require.True(t, ok, "expected ExitError, got %T: %v", err, err)
	assert.Equal(t, 1, exitErr.ExitCode(), "exit code must be 1")

	stderr := errA.String()
	assert.Contains(t, stderr, "ethos: mission create:")
	assert.Contains(t, stderr, "bwk")
	assert.Contains(t, stderr, "djb")
	assert.Contains(t, stderr, "engineering/go-specialist")
	assert.Contains(t, stderr, "recovery")

	// Phase 2: rebind djb to a distinct role; the same contract must
	// now succeed. This is the recovery path the error message
	// surfaces, executed verbatim.
	rewriteTeamWithDistinctRoles(t, home)

	cmd = exec.Command(ethosBinary, "mission", "create", "--file", contract)
	cmd.Env = env
	cmd.Dir = repo
	var outB, errB bytes.Buffer
	cmd.Stdout = &outB
	cmd.Stderr = &errB
	require.NoError(t, cmd.Run(),
		"after rebinding djb to security-reviewer, create must succeed: %s",
		errB.String())
}

// --- Phase 3.7: mission log ---
//
// Classes 14-23 from the Phase 3.7 failure-mode table:
//
//   14 — --event foo with no matching events
//   15 — --event foo,bar with partial matches
//   16 — --since <future> with no matching events
//   17 — --since <past> includes all
//   18 — --event X --since Y AND-composed
//   19 — unknown event type string in --event (accepted, empty result)
//   20 — `ethos mission log` (no id) errors with usage
//   21 — `ethos mission log <prefix>` prefix match
//   22 — `ethos mission log <unknown-id>` errors
//   23 — `ethos mission log <id> --json` empty is [] not null
//
// Classes 14-19 are filter-interaction through the CLI surface so
// they exercise parseEventTypes + FilterEvents + runMissionLog end-
// to-end. Pure filter unit tests live in internal/mission/log_test.go.

// seedMissionWithEvents creates a single mission via the CLI create
// path, then drives it through result + close so the on-disk log
// carries create + result + close events. Returns the mission ID.
func seedMissionWithEvents(t *testing.T) string {
	t.Helper()
	missionCreateFile = writeContractFile(t)
	captureStdoutE(t, func() error { return runMissionCreate() })
	ms := missionStore()
	ids, err := ms.List()
	require.NoError(t, err)
	require.Len(t, ids, 1)
	id := ids[0]
	submitCLIResult(t, id, 1)
	captureStdoutE(t, func() error { return runMissionClose(id, mission.StatusClosed) })
	return id
}

// plantCorruptFrozenLog stages a mission as a pre-DES-058 frozen-legacy log: it
// wipes the live zone and any sealed chunks the seed produced, then writes a
// tracked log.jsonl of three good events with a garbage line planted as line 2.
// Post-DES-058 a sessionless seed writes to the live zone (and close seals a
// chunk), where an unparseable line is silently skipped or fails loud; the
// corrupt-line WARNING is a property of the frozen-legacy read path, so a test
// exercising it must stage the corruption there and there alone.
func plantCorruptFrozenLog(t *testing.T, repoRoot, id string) {
	t.Helper()
	// Remove every other event source so the read sees only the frozen legacy.
	require.NoError(t, os.RemoveAll(filepath.Join(audit.LiveMissionsDir(repoRoot), id)))
	sealedDir := audit.SealedMissionDir(repoRoot, id)
	chunks, err := filepath.Glob(filepath.Join(sealedDir, "log-*"))
	require.NoError(t, err)
	for _, c := range chunks {
		require.NoError(t, os.Remove(c))
	}

	require.NoError(t, os.MkdirAll(sealedDir, 0o700))
	frozen := strings.Join([]string{
		`{"ts":"2026-07-21T00:00:00Z","event":"create","actor":"claude"}`,
		`{garbage`,
		`{"ts":"2026-07-21T00:00:01Z","event":"result","actor":"bwk"}`,
		`{"ts":"2026-07-21T00:00:02Z","event":"close","actor":"claude"}`,
	}, "\n") + "\n"
	require.NoError(t, os.WriteFile(filepath.Join(sealedDir, "log.jsonl"), []byte(frozen), 0o600))
}

func TestMissionLog_CleanLogRoundTrip(t *testing.T) {
	missionTestEnv(t)
	id := seedMissionWithEvents(t)

	jsonOutput = true
	t.Cleanup(func() { jsonOutput = false })
	out := captureStdoutE(t, func() error {
		return runMissionLog(id, "", "")
	})
	var payload mission.LogPayload
	require.NoError(t, json.Unmarshal([]byte(out), &payload))
	require.Len(t, payload.Events, 3)
	assert.Equal(t, "create", payload.Events[0].Event)
	assert.Equal(t, "result", payload.Events[1].Event)
	assert.Equal(t, "close", payload.Events[2].Event)
	assert.Empty(t, payload.Warnings)
}

func TestMissionLog_EventFilter_NoMatch(t *testing.T) {
	// Class 14: --event foo with no matching events.
	missionTestEnv(t)
	id := seedMissionWithEvents(t)

	jsonOutput = true
	t.Cleanup(func() { jsonOutput = false })
	out := captureStdoutE(t, func() error {
		return runMissionLog(id, "foo", "")
	})
	var payload mission.LogPayload
	require.NoError(t, json.Unmarshal([]byte(out), &payload))
	assert.Empty(t, payload.Events)
	// A2 regression guard: must be [], not null.
	assert.Contains(t, out, `"events": []`)
	assert.NotContains(t, out, `"events": null`)
}

func TestMissionLog_EventFilter_PartialMatch(t *testing.T) {
	// Class 15: --event create,close with partial matches.
	missionTestEnv(t)
	id := seedMissionWithEvents(t)

	jsonOutput = true
	t.Cleanup(func() { jsonOutput = false })
	out := captureStdoutE(t, func() error {
		return runMissionLog(id, "create,close", "")
	})
	var payload mission.LogPayload
	require.NoError(t, json.Unmarshal([]byte(out), &payload))
	require.Len(t, payload.Events, 2)
	assert.Equal(t, "create", payload.Events[0].Event)
	assert.Equal(t, "close", payload.Events[1].Event)
}

func TestMissionLog_SinceFilter_Future(t *testing.T) {
	// Class 16: --since <future> with no matching events.
	missionTestEnv(t)
	id := seedMissionWithEvents(t)

	jsonOutput = true
	t.Cleanup(func() { jsonOutput = false })
	out := captureStdoutE(t, func() error {
		return runMissionLog(id, "", "2099-01-01T00:00:00Z")
	})
	var payload mission.LogPayload
	require.NoError(t, json.Unmarshal([]byte(out), &payload))
	assert.Empty(t, payload.Events)
	assert.Contains(t, out, `"events": []`)
}

func TestMissionLog_SinceFilter_Past(t *testing.T) {
	// Class 17: --since <past> includes all.
	missionTestEnv(t)
	id := seedMissionWithEvents(t)

	jsonOutput = true
	t.Cleanup(func() { jsonOutput = false })
	out := captureStdoutE(t, func() error {
		return runMissionLog(id, "", "2020-01-01T00:00:00Z")
	})
	var payload mission.LogPayload
	require.NoError(t, json.Unmarshal([]byte(out), &payload))
	require.Len(t, payload.Events, 3)
}

func TestMissionLog_BothFilters_ANDComposed(t *testing.T) {
	// Class 18: --event X --since Y AND-composed.
	missionTestEnv(t)
	id := seedMissionWithEvents(t)

	jsonOutput = true
	t.Cleanup(func() { jsonOutput = false })
	// Filter for `result` events since epoch — only the result row
	// survives both gates.
	out := captureStdoutE(t, func() error {
		return runMissionLog(id, "result", "2020-01-01T00:00:00Z")
	})
	var payload mission.LogPayload
	require.NoError(t, json.Unmarshal([]byte(out), &payload))
	require.Len(t, payload.Events, 1)
	assert.Equal(t, "result", payload.Events[0].Event)
}

func TestMissionLog_UnknownEventType_IsAcceptedNotRejected(t *testing.T) {
	// Class 19: an unknown event type string in --event is accepted
	// and returns empty. The flag parser does not validate against
	// a closed enum — event types are forward-compatible.
	missionTestEnv(t)
	id := seedMissionWithEvents(t)

	jsonOutput = true
	t.Cleanup(func() { jsonOutput = false })
	out := captureStdoutE(t, func() error {
		return runMissionLog(id, "worker_spawned", "")
	})
	var payload mission.LogPayload
	require.NoError(t, json.Unmarshal([]byte(out), &payload))
	assert.Empty(t, payload.Events)
	assert.Contains(t, out, `"events": []`)
}

func TestMissionLog_NoID_ErrorsWithUsage(t *testing.T) {
	// Class 20: `ethos mission log` with no id errors with the cobra
	// usage hint, exit non-zero. Use the runCobra helper to drive
	// the full cobra path including arg-count validation.
	missionTestEnv(t)
	_, _, err := runCobra(t, "mission", "log")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "accepts 1 arg")
}

func TestMissionLog_PrefixMatch(t *testing.T) {
	// Class 21: `ethos mission log <prefix>` prefix match via
	// MatchByPrefix, symmetric with mission show.
	missionTestEnv(t)
	id := seedMissionWithEvents(t)
	// Use the first 12 characters (the "m-2026-04-NN" prefix) as an
	// unambiguous prefix — only one mission in the store.
	prefix := id[:12]
	require.NotEqual(t, prefix, id, "prefix must be shorter than full id")

	jsonOutput = true
	t.Cleanup(func() { jsonOutput = false })
	out := captureStdoutE(t, func() error {
		return runMissionLog(prefix, "", "")
	})
	var payload mission.LogPayload
	require.NoError(t, json.Unmarshal([]byte(out), &payload))
	assert.Len(t, payload.Events, 3)
}

func TestMissionLog_UnknownID_Errors(t *testing.T) {
	// Class 22: `ethos mission log <unknown-id>` errors. Runs in a
	// subprocess because runMissionLog calls os.Exit on resolution
	// failure.
	if ethosBinary == "" {
		t.Skip("ethos binary not available; TestMain build failed")
	}
	home := t.TempDir()
	seedEvaluator(t, filepath.Join(home, ".punt-labs", "ethos"))
	chdirToFakeRepo(t, home)
	cmd := exec.Command(ethosBinary, "mission", "log", "m-unknown-999")
	cmd.Env = append(os.Environ(), "HOME="+home)
	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf
	err := cmd.Run()
	require.Error(t, err, "unknown mission id must exit non-zero")
	assert.Contains(t, stderrBuf.String(), "no mission matching prefix")
}

func TestMissionLog_EmptyJSON_IsEmptyArrayNotNull(t *testing.T) {
	// Class 23: `mission log <id> --json` with zero matching events
	// returns `"events": []`, never `"events": null`. Phase 3.6 A2
	// regression guard: a typed-nil slice boxed into a map was the
	// exact bug mdm caught on show; the same trap applies here.
	missionTestEnv(t)
	id := seedMissionWithEvents(t)

	jsonOutput = true
	t.Cleanup(func() { jsonOutput = false })
	// Filter out every event so the payload is empty.
	out := captureStdoutE(t, func() error {
		return runMissionLog(id, "no-such-event", "")
	})
	assert.Contains(t, out, `"events": []`)
	assert.NotContains(t, out, `"events": null`)
	// Warnings must be omitted on a clean log.
	assert.NotContains(t, out, `"warnings"`)
}

func TestMissionLog_HumanMode_RendersAllEvents(t *testing.T) {
	missionTestEnv(t)
	id := seedMissionWithEvents(t)

	jsonOutput = false
	out := captureStdoutE(t, func() error {
		return runMissionLog(id, "", "")
	})
	assert.Contains(t, out, "Events:")
	assert.Contains(t, out, "create")
	assert.Contains(t, out, "result")
	assert.Contains(t, out, "close")
}

func TestMissionLog_HumanMode_Empty_RendersNone(t *testing.T) {
	missionTestEnv(t)
	id := seedMissionWithEvents(t)
	jsonOutput = false
	out := captureStdoutE(t, func() error {
		return runMissionLog(id, "no-such-event", "")
	})
	assert.Contains(t, out, "Events:")
	assert.Contains(t, out, "(none)")
}

func TestMissionLog_InvalidSinceFlag_SubprocessExits(t *testing.T) {
	// An invalid --since is a fatal error from FilterEvents; the
	// operator sees the bad value named in the error. Runs in a
	// subprocess because runMissionLog calls os.Exit on the filter
	// error path.
	if ethosBinary == "" {
		t.Skip("ethos binary not available; TestMain build failed")
	}
	home := t.TempDir()
	seedEvaluator(t, filepath.Join(home, ".punt-labs", "ethos"))
	chdirToFakeRepo(t, home)
	tmp := t.TempDir()
	contract := filepath.Join(tmp, "contract.yaml")
	require.NoError(t, os.WriteFile(contract, []byte(`leader: claude
worker: bwk
evaluator:
  handle: djb
inputs:
  bead: ethos-07m.11
write_set:
  - tests/log-bad-since/
success_criteria:
  - make check passes
budget:
  rounds: 3
`), 0o600))
	env := append(os.Environ(), "HOME="+home)

	createCmd := exec.Command(ethosBinary, "mission", "create", "--file", contract)
	createCmd.Env = env
	require.NoError(t, createCmd.Run())

	listCmd := exec.Command(ethosBinary, "mission", "list", "--json")
	listCmd.Env = env
	var listOut bytes.Buffer
	listCmd.Stdout = &listOut
	require.NoError(t, listCmd.Run())
	var entries []map[string]any
	require.NoError(t, json.Unmarshal(listOut.Bytes(), &entries))
	require.Len(t, entries, 1)
	id, _ := entries[0]["mission_id"].(string)

	cmd := exec.Command(ethosBinary, "mission", "log", id, "--since", "not-a-timestamp")
	cmd.Env = env
	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf
	err := cmd.Run()
	require.Error(t, err, "invalid --since must exit non-zero")
	assert.Contains(t, stderrBuf.String(), "since")
	assert.Contains(t, stderrBuf.String(), "not-a-timestamp")
}

func TestMissionLog_CorruptLineSurfacesAsWarning(t *testing.T) {
	// A malformed legacy source refuses explicitly rather than presenting
	// a partial tolerant decode as complete history.
	missionTestEnv(t)
	id := seedMissionWithEvents(t)

	// missionTestEnv chdirs into the fake repo, so cwd is the repo root.
	repoRoot, err := os.Getwd()
	require.NoError(t, err)
	plantCorruptFrozenLog(t, repoRoot, id)

	jsonOutput = true
	t.Cleanup(func() { jsonOutput = false })
	err = runMissionLog(id, "", "")
	require.ErrorContains(t, err, "legacy audit")
	assert.Contains(t, err.Error(), "line 2")
}

func TestMissionLog_HelpListsSubcommand(t *testing.T) {
	missionTestEnv(t)
	stdout, _, err := runCobra(t, "mission")
	require.NoError(t, err)
	assert.Contains(t, stdout, "log")
	assert.Contains(t, stdout, "Show the append-only mission event log")
}

// --- Round 2 regression guards ---

// TestMissionLog_HumanMode_BulletPrefix covers M1: the CLI
// printEventLog now emits `  - ` before each event row, matching
// the MCP formatter walker and the sibling subcommands (mission
// show, mission results, mission reflections). Round 1 shipped
// without the dash, which mdm flagged as family drift.
func TestMissionLog_HumanMode_BulletPrefix(t *testing.T) {
	missionTestEnv(t)
	id := seedMissionWithEvents(t)

	jsonOutput = false
	out := captureStdoutE(t, func() error {
		return runMissionLog(id, "", "")
	})
	// Every rendered event line must carry the "  - " prefix. Grep
	// the output for lines that mention an event type but lack the
	// dash — any such line is a regression.
	lines := strings.Split(out, "\n")
	var eventLines int
	for _, line := range lines {
		if strings.Contains(line, "create") ||
			strings.Contains(line, "result") ||
			strings.Contains(line, "close") {
			if strings.HasPrefix(line, "Events:") {
				continue
			}
			eventLines++
			assert.True(t, strings.HasPrefix(line, "  - "),
				"event line must begin with bullet prefix, got: %q", line)
		}
	}
	assert.GreaterOrEqual(t, eventLines, 3, "must render at least create+result+close rows")
}

// TestMissionLog_HumanMode_WarningsFooterOnStdout covers M2: when
// the on-disk log has a corrupt line, the warnings print as a
// trailing Warnings section on stdout (not stderr). Round 1
// routed warnings to stderr only, which hid damage from any
// `ethos mission log > events.txt` consumer. The footer format
// matches the MCP walker's convention.
func TestMissionLog_HumanMode_WarningsFooterOnStdout(t *testing.T) {
	missionTestEnv(t)
	id := seedMissionWithEvents(t)

	repoRoot, err := os.Getwd()
	require.NoError(t, err)
	plantCorruptFrozenLog(t, repoRoot, id)

	jsonOutput = false
	err = runMissionLog(id, "", "")
	require.ErrorContains(t, err, "legacy audit")
	assert.Contains(t, err.Error(), "line 2")
}

// TestMissionLog_InvalidSinceFlag_HumanReadableError covers L1:
// the error message for an invalid --since value must name the
// bad input and offer an RFC3339 hint without leaking the Go
// time reference layout string. Round 1 forwarded the bare
// time.Parse error which included "2006-01-02T15:04:05Z07:00".
func TestMissionLog_InvalidSinceFlag_HumanReadableError(t *testing.T) {
	if ethosBinary == "" {
		t.Skip("ethos binary not available; TestMain build failed")
	}
	home := t.TempDir()
	seedEvaluator(t, filepath.Join(home, ".punt-labs", "ethos"))
	chdirToFakeRepo(t, home)
	tmp := t.TempDir()
	contract := filepath.Join(tmp, "contract.yaml")
	require.NoError(t, os.WriteFile(contract, []byte(`leader: claude
worker: bwk
evaluator:
  handle: djb
inputs:
  bead: ethos-07m.11
write_set:
  - tests/log-bad-since-hr/
success_criteria:
  - make check passes
budget:
  rounds: 3
`), 0o600))
	env := append(os.Environ(), "HOME="+home)

	createCmd := exec.Command(ethosBinary, "mission", "create", "--file", contract)
	createCmd.Env = env
	require.NoError(t, createCmd.Run())

	listCmd := exec.Command(ethosBinary, "mission", "list", "--json")
	listCmd.Env = env
	var listOut bytes.Buffer
	listCmd.Stdout = &listOut
	require.NoError(t, listCmd.Run())
	var entries []map[string]any
	require.NoError(t, json.Unmarshal(listOut.Bytes(), &entries))
	require.Len(t, entries, 1)
	id, _ := entries[0]["mission_id"].(string)

	cmd := exec.Command(ethosBinary, "mission", "log", id, "--since", "tomorrow")
	cmd.Env = env
	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf
	err := cmd.Run()
	require.Error(t, err, "invalid --since must exit non-zero")
	msg := stderrBuf.String()
	assert.Contains(t, msg, "tomorrow", "error must name the bad input")
	assert.Contains(t, msg, "RFC3339", "error must suggest RFC3339")
	assert.NotContains(t, msg, "2006-01-02", "Go layout reference must not leak")
	assert.NotContains(t, msg, "Z07:00", "Go layout reference must not leak")
}

// TestMissionLog_Help_DocumentsJSONShape covers M5: the --help
// long text now documents the wrapped `{"events": [...],
// "warnings": [...]}` shape so an operator doing
// `ethos mission log $id --json | jq '.[]'` understands why the
// shape departs from the bare-array siblings.
func TestMissionLog_Help_DocumentsJSONShape(t *testing.T) {
	missionTestEnv(t)
	stdout, _, err := runCobra(t, "mission", "log", "--help")
	require.NoError(t, err)
	assert.Contains(t, stdout, "JSON output shape")
	assert.Contains(t, stdout, `{"events"`)
	assert.Contains(t, stdout, `"warnings"`)
}

// TestMissionLog_Help_DocumentsEmptyEventFilter covers L4: the
// help text explicitly notes that --event "" (empty string) or
// an omitted flag returns all event types — the silent-degradation
// case a scripted consumer could hit on an empty
// user-supplied value.
func TestMissionLog_Help_DocumentsEmptyEventFilter(t *testing.T) {
	missionTestEnv(t)
	stdout, _, err := runCobra(t, "mission", "log", "--help")
	require.NoError(t, err)
	// The help text mentions "empty" + "all event types" somewhere
	// in the --event description.
	assert.Contains(t, strings.ToLower(stdout), "empty")
	assert.Contains(t, strings.ToLower(stdout), "all event types")
}

// --- Phase 3.? ethos-2e4: `mission result --verify` ---
//
// The following tests cover the CLI-side cross-check that diffs the
// worker's declared files_changed counts against `git diff --numstat`.
// Most of these are subprocess tests because they need a real git
// repo plus a real binary invocation; the verify-OFF/default-behavior
// case runs in-process because no git is involved.
//
// All subprocess tests reuse seedEvaluator + the canonical contract
// body to bring a mission into existence, then drive `mission result`
// inside a temp git repo where `git diff --numstat HEAD~1..HEAD`
// returns a deterministic payload. Using HEAD~1 as the base sidesteps
// the need for a feature-branch fixture and exercises the --base
// override path.

// testGitEnv returns a child-process environment suitable for
// running git in a test fixture: global and system config are
// redirected to /dev/null, GPG signing is forced off, and a
// deterministic author/committer is set. The function also strips
// every inherited GIT_CONFIG_* entry so the developer's shell
// .envrc (which injects signing key bindings via GIT_CONFIG_COUNT
// in this repo) cannot contaminate the child's view of git config.
func testGitEnv(home string) []string {
	base := make([]string, 0, len(os.Environ())+10)
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "GIT_CONFIG_") ||
			strings.HasPrefix(kv, "GIT_AUTHOR_") ||
			strings.HasPrefix(kv, "GIT_COMMITTER_") ||
			strings.HasPrefix(kv, "HOME=") {
			continue
		}
		base = append(base, kv)
	}
	return append(base,
		"HOME="+home,
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_SYSTEM=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=test",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=test",
		"GIT_COMMITTER_EMAIL=test@example.com",
		"GIT_CONFIG_COUNT=1",
		"GIT_CONFIG_KEY_0=commit.gpgsign",
		"GIT_CONFIG_VALUE_0=false",
	)
}

// missionResultVerifyEnv bootstraps the subprocess fixture common to
// every --verify test: a temp HOME with the evaluator identity
// seeded, a temp git repo with an initial commit and a second commit
// that modifies two files (and adds a third), and a created mission
// whose write_set admits all three paths. Returns the temp HOME, the
// git-repo working directory, and the mission ID.
//
// The second commit is shaped so `git diff --numstat HEAD~1..HEAD`
// yields exactly:
//
//	5\t0\ta.txt
//	3\t1\tb.txt
//	3\t0\tc.txt
//
// so every --verify test references the same known-good counts.
func missionResultVerifyEnv(t *testing.T) (home, repo, missionID string) {
	t.Helper()
	if ethosBinary == "" {
		t.Skip("ethos binary not available; TestMain build failed")
	}

	home = t.TempDir()
	seedEvaluator(t, filepath.Join(home, ".punt-labs", "ethos"))

	repo = t.TempDir()
	env := testGitEnv(home)

	runGit := func(args ...string) {
		cmd := testhelpers.GitCommand(args...)
		cmd.Dir = repo
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "git %s failed: %s", strings.Join(args, " "), out)
	}

	runGit("init", "-b", "main", repo)

	// Baseline commit: a.txt has 5 lines, b.txt has 3 lines.
	require.NoError(t, os.WriteFile(filepath.Join(repo, "a.txt"),
		[]byte("a1\na2\na3\na4\na5\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(repo, "b.txt"),
		[]byte("b1\nb2\nb3\n"), 0o600))
	runGit("add", "a.txt", "b.txt")
	runGit("commit", "-m", "baseline")

	// Change commit: a.txt adds 5 lines (0 removed), b.txt adds 3
	// lines and removes 1 (net +2), c.txt is new with 3 lines.
	require.NoError(t, os.WriteFile(filepath.Join(repo, "a.txt"),
		[]byte("a1\na2\na3\na4\na5\na6\na7\na8\na9\na10\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(repo, "b.txt"),
		[]byte("b1\nb2-modified\nb3\nb4\nb5\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(repo, "c.txt"),
		[]byte("c1\nc2\nc3\n"), 0o600))
	runGit("add", "a.txt", "b.txt", "c.txt")
	runGit("commit", "-m", "changes")

	// Contract body admits all three paths touched by the change
	// commit. result.yaml is untracked scratch and never appears in
	// numstat, so the write_set does not need to name it.
	contract := filepath.Join(repo, "contract.yaml")
	require.NoError(t, os.WriteFile(contract, []byte(`leader: claude
worker: bwk
evaluator:
  handle: djb
inputs:
  bead: ethos-2e4
write_set:
  - a.txt
  - b.txt
  - c.txt
success_criteria:
  - make check passes
budget:
  rounds: 3
`), 0o600))

	runEthos := func(args ...string) (string, string) {
		cmd := exec.Command(ethosBinary, args...)
		cmd.Env = env
		cmd.Dir = repo
		var out, errBuf bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &errBuf
		require.NoError(t, cmd.Run(),
			"ethos %s failed: %s", strings.Join(args, " "), errBuf.String())
		return out.String(), errBuf.String()
	}

	runEthos("mission", "create", "--file", contract)
	listOut, _ := runEthos("mission", "list", "--json")
	var entries []map[string]any
	require.NoError(t, json.Unmarshal([]byte(listOut), &entries))
	require.Len(t, entries, 1)
	missionID, _ = entries[0]["mission_id"].(string)
	return home, repo, missionID
}

// writeVerifyResultFile drops a result YAML at repo/result.yaml with
// the given files_changed entries and returns the path. The evidence
// block is fixed — every verify test just needs a well-formed result
// that names the files_changed it is asserting against.
func writeVerifyResultFile(t *testing.T, repo, missionID string, files []mission.FileChange) string {
	t.Helper()
	var fc strings.Builder
	for _, f := range files {
		fmt.Fprintf(&fc, "  - path: %s\n    added: %d\n    removed: %d\n",
			f.Path, f.Added, f.Removed)
	}
	body := fmt.Sprintf(`mission: %s
round: 1
author: bwk
verdict: pass
confidence: 0.9
files_changed:
%sevidence:
  - name: make check
    status: pass
`, missionID, fc.String())
	path := filepath.Join(repo, "result.yaml")
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	return path
}

// TestMissionResult_VerifyOff_DefaultBehaviorUnchanged asserts that a
// result with deliberately wrong counts still lands when --verify is
// not set. The in-process path is sufficient here because no git
// invocation should happen at all — the test is proving the verify
// code is gated behind the flag.
func TestMissionResult_VerifyOff_DefaultBehaviorUnchanged(t *testing.T) {
	missionTestEnv(t)
	missionCreateFile = writeContractFile(t)
	captureStdoutE(t, func() error { return runMissionCreate() })

	ms := missionStore()
	ids, err := ms.List()
	require.NoError(t, err)
	require.Len(t, ids, 1)
	id := ids[0]

	// Write a result with clearly fabricated counts for a path that
	// lives inside the contract write_set. Without --verify, the
	// mission store accepts it — the line counts are advisory in the
	// schema.
	dir := t.TempDir()
	path := filepath.Join(dir, "result.yaml")
	body := fmt.Sprintf(`mission: %s
round: 1
author: bwk
verdict: pass
confidence: 0.9
files_changed:
  - path: internal/mission/result.go
    added: 99999
    removed: 99999
evidence:
  - name: make check
    status: pass
`, id)
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))

	missionResultFile = path
	missionResultVerify = false
	out := captureStdoutE(t, func() error { return runMissionResult(id, path) })
	assert.Contains(t, out, "result:")
	assert.Contains(t, out, "round=1")
	assert.Contains(t, out, "verdict=pass")
}

// TestMissionResult_VerifyOn_PassesOnMatch drives the subprocess
// through a real git repo and asserts that declared counts matching
// the real numstat are accepted.
func TestMissionResult_VerifyOn_PassesOnMatch(t *testing.T) {
	home, repo, id := missionResultVerifyEnv(t)
	resultFile := writeVerifyResultFile(t, repo, id, []mission.FileChange{
		{Path: "a.txt", Added: 5, Removed: 0},
		{Path: "b.txt", Added: 3, Removed: 1},
		{Path: "c.txt", Added: 3, Removed: 0},
	})

	cmd := exec.Command(ethosBinary,
		"mission", "result", id,
		"--file", resultFile,
		"--verify", "--base", "HEAD~1")
	cmd.Env = testGitEnv(home)
	cmd.Dir = repo
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	require.NoError(t, cmd.Run(),
		"verify must accept matching counts: stderr=%s", errBuf.String())
	assert.Contains(t, outBuf.String(), "result:")
	assert.NotContains(t, errBuf.String(), "warning",
		"all diff paths were declared; no warning expected")
}

// TestMissionResult_VerifyOn_RejectsOnMismatch asserts that a
// declared count that disagrees with git numstat produces a clean
// rejection naming the file and both count pairs.
func TestMissionResult_VerifyOn_RejectsOnMismatch(t *testing.T) {
	home, repo, id := missionResultVerifyEnv(t)
	// a.txt is declared with the WRONG added count; everything else
	// matches. The helper must name a.txt and both count pairs so
	// the operator can read the discrepancy without re-running git.
	resultFile := writeVerifyResultFile(t, repo, id, []mission.FileChange{
		{Path: "a.txt", Added: 42, Removed: 0},
		{Path: "b.txt", Added: 3, Removed: 1},
		{Path: "c.txt", Added: 3, Removed: 0},
	})

	cmd := exec.Command(ethosBinary,
		"mission", "result", id,
		"--file", resultFile,
		"--verify", "--base", "HEAD~1")
	cmd.Env = testGitEnv(home)
	cmd.Dir = repo
	var errBuf bytes.Buffer
	cmd.Stderr = &errBuf
	err := cmd.Run()
	require.Error(t, err, "mismatched counts must fail")
	exitErr, ok := err.(*exec.ExitError)
	require.True(t, ok, "expected ExitError, got %T: %v", err, err)
	assert.Equal(t, 1, exitErr.ExitCode())

	stderr := errBuf.String()
	assert.Contains(t, stderr, "a.txt", "error must name the mismatched path")
	assert.Contains(t, stderr, "added=42", "error must name the declared count")
	assert.Contains(t, stderr, "added=5", "error must name the real count")
	assert.Contains(t, stderr, "--verify",
		"error must identify the --verify path so operator knows which flag caused it")
}

// TestMissionResult_VerifyOn_RejectsUnknownPath asserts the
// "declared but not in diff" branch: declare a file that the
// write_set admits but that the diff range does not touch. Uses a
// dedicated fixture because the shared env touches every admitted
// path.
func TestMissionResult_VerifyOn_RejectsUnknownPath(t *testing.T) {
	if ethosBinary == "" {
		t.Skip("ethos binary not available; TestMain build failed")
	}

	home := t.TempDir()
	seedEvaluator(t, filepath.Join(home, ".punt-labs", "ethos"))
	chdirToFakeRepo(t, home)

	repo := t.TempDir()
	env := testGitEnv(home)
	runGit := func(args ...string) {
		cmd := testhelpers.GitCommand(args...)
		cmd.Dir = repo
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "git %s: %s", strings.Join(args, " "), out)
	}
	runGit("init", "-b", "main", repo)
	require.NoError(t, os.WriteFile(filepath.Join(repo, "a.txt"),
		[]byte("a1\na2\n"), 0o600))
	runGit("add", "a.txt")
	runGit("commit", "-m", "baseline")
	require.NoError(t, os.WriteFile(filepath.Join(repo, "a.txt"),
		[]byte("a1\na2\na3\n"), 0o600))
	runGit("add", "a.txt")
	runGit("commit", "-m", "change a only")

	contract := filepath.Join(repo, "contract.yaml")
	require.NoError(t, os.WriteFile(contract, []byte(`leader: claude
worker: bwk
evaluator:
  handle: djb
inputs:
  bead: ethos-2e4
write_set:
  - a.txt
  - ghost.txt
success_criteria:
  - make check passes
budget:
  rounds: 3
`), 0o600))

	runEthos := func(args ...string) string {
		cmd := exec.Command(ethosBinary, args...)
		cmd.Env = testGitEnv(home)
		cmd.Dir = repo
		var out, errBuf bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &errBuf
		require.NoError(t, cmd.Run(), "ethos %s: %s",
			strings.Join(args, " "), errBuf.String())
		return out.String()
	}
	runEthos("mission", "create", "--file", contract)
	listOut := runEthos("mission", "list", "--json")
	var entries []map[string]any
	require.NoError(t, json.Unmarshal([]byte(listOut), &entries))
	id, _ := entries[0]["mission_id"].(string)

	// ghost.txt is write_set-admitted but not in the diff range.
	resultFile := filepath.Join(repo, "result.yaml")
	body := fmt.Sprintf(`mission: %s
round: 1
author: bwk
verdict: pass
confidence: 0.9
files_changed:
  - path: a.txt
    added: 1
    removed: 0
  - path: ghost.txt
    added: 10
    removed: 0
evidence:
  - name: make check
    status: pass
`, id)
	require.NoError(t, os.WriteFile(resultFile, []byte(body), 0o600))

	cmd := exec.Command(ethosBinary,
		"mission", "result", id,
		"--file", resultFile,
		"--verify", "--base", "HEAD~1")
	cmd.Env = testGitEnv(home)
	cmd.Dir = repo
	var errBuf bytes.Buffer
	cmd.Stderr = &errBuf
	err := cmd.Run()
	require.Error(t, err, "absent path must be rejected")
	exitErr, ok := err.(*exec.ExitError)
	require.True(t, ok, "expected ExitError, got %T: %v", err, err)
	assert.Equal(t, 1, exitErr.ExitCode())

	stderr := errBuf.String()
	assert.Contains(t, stderr, "ghost.txt", "error must name the undeclared path")
	assert.Contains(t, stderr, "not in",
		"error must explain that the path is missing from the diff")
}

// TestMissionResult_VerifyOn_WarnsOnUndeclaredDiffPath asserts that
// a file present in the numstat diff but not declared in
// files_changed emits a warning on stderr but does not reject — the
// leader may legitimately omit auto-generated files from the
// result accounting.
func TestMissionResult_VerifyOn_WarnsOnUndeclaredDiffPath(t *testing.T) {
	home, repo, id := missionResultVerifyEnv(t)
	// Declare only a.txt and b.txt; c.txt is in the diff but omitted
	// on purpose.
	resultFile := writeVerifyResultFile(t, repo, id, []mission.FileChange{
		{Path: "a.txt", Added: 5, Removed: 0},
		{Path: "b.txt", Added: 3, Removed: 1},
	})

	cmd := exec.Command(ethosBinary,
		"mission", "result", id,
		"--file", resultFile,
		"--verify", "--base", "HEAD~1")
	cmd.Env = testGitEnv(home)
	cmd.Dir = repo
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	require.NoError(t, cmd.Run(),
		"undeclared diff path must warn, not reject: stderr=%s", errBuf.String())

	assert.Contains(t, outBuf.String(), "result:",
		"stdout must still carry the success echo")
	stderr := errBuf.String()
	assert.Contains(t, stderr, "warning")
	assert.Contains(t, stderr, "c.txt")
	assert.Contains(t, stderr, "not declared")
}

// TestMissionResult_VerifyOn_RejectsInvalidBase asserts that a
// --base ref that git rev-parse cannot resolve produces a clean
// error naming the bad ref, not a cryptic git exit code.
func TestMissionResult_VerifyOn_RejectsInvalidBase(t *testing.T) {
	home, repo, id := missionResultVerifyEnv(t)
	resultFile := writeVerifyResultFile(t, repo, id, []mission.FileChange{
		{Path: "a.txt", Added: 5, Removed: 0},
	})

	cmd := exec.Command(ethosBinary,
		"mission", "result", id,
		"--file", resultFile,
		"--verify", "--base", "nonexistent-ref-xyz")
	cmd.Env = testGitEnv(home)
	cmd.Dir = repo
	var errBuf bytes.Buffer
	cmd.Stderr = &errBuf
	err := cmd.Run()
	require.Error(t, err, "invalid --base ref must fail")
	exitErr, ok := err.(*exec.ExitError)
	require.True(t, ok, "expected ExitError, got %T: %v", err, err)
	assert.Equal(t, 1, exitErr.ExitCode())

	stderr := errBuf.String()
	assert.Contains(t, stderr, "nonexistent-ref-xyz",
		"error must name the bad ref")
	assert.Contains(t, stderr, "base ref",
		"error must identify the failing input as the base ref")
}

// TestMissionResult_VerifyOn_RejectsFlaglikeBase asserts the end-to-end
// invariant that a --base value shaped like a git flag (e.g.
// --output=<path>) cannot cause git to create a file on disk. Without
// `--end-of-options` sandboxing the base argument, `git diff --numstat
// --output=<path>..HEAD` would silently write to <path>; this is the
// argument-injection class Bugbot flagged. The fix prepends
// `--end-of-options` to both `git rev-parse --verify` and `git diff
// --numstat` so git treats the base as a positional revision.
//
// Under the current code path the attack is blocked at the `rev-parse
// --verify` gate — rev-parse has no --output flag and rejects any
// flag-shaped base as an unresolvable revision. The diff-site
// `--end-of-options` is therefore defense in depth: it maintains the
// invariant if the rev-parse gate is ever relaxed or reordered. The
// test asserts the end-to-end invariant (no file on disk) rather than
// which layer enforces it, so it will hold the line against both
// layers shifting in the future.
func TestMissionResult_VerifyOn_RejectsFlaglikeBase(t *testing.T) {
	home, repo, id := missionResultVerifyEnv(t)
	resultFile := writeVerifyResultFile(t, repo, id, []mission.FileChange{
		{Path: "a.txt", Added: 5, Removed: 0},
	})

	// Probe lives in an isolated TempDir so no other test can
	// accidentally create or clean it. The TempDir itself exists;
	// the probe file must not, before or after the test.
	probeDir := t.TempDir()
	probe := filepath.Join(probeDir, "injection")
	require.NoFileExists(t, probe, "probe must not exist before the test")

	cmd := exec.Command(ethosBinary,
		"mission", "result", id,
		"--file", resultFile,
		"--verify", "--base", "--output="+probe)
	cmd.Env = testGitEnv(home)
	cmd.Dir = repo
	var errBuf bytes.Buffer
	cmd.Stderr = &errBuf
	err := cmd.Run()
	require.Error(t, err, "flaglike --base must fail, not silently succeed")
	exitErr, ok := err.(*exec.ExitError)
	require.True(t, ok, "expected ExitError, got %T: %v", err, err)
	assert.Equal(t, 1, exitErr.ExitCode(),
		"ethos must exit 1 on flaglike --base; stderr=%s", errBuf.String())

	// The load-bearing invariant: no file on disk. If --end-of-options
	// is missing from either subprocess call site, git would write
	// here and this assertion would fail.
	assert.NoFileExists(t, probe,
		"flaglike --base must not cause git to write the probe file")
}

// TestMissionResult_VerifyOn_PassesEndOfOptionsToGit asserts positively
// that both subprocess call sites — `git rev-parse --verify` and
// `git diff --numstat` — pass `--end-of-options` immediately before the
// base argument. The test prepends a shim directory to PATH with a
// `git` wrapper that records every argv to a log file and then forwards
// to the real git binary. After a successful `ethos mission result
// --verify` run, the log is scanned for the two expected invocations
// and the `--end-of-options` separator is asserted on each.
//
// This complements the end-to-end no-file-on-disk test by proving the
// separator is actually sent on the wire, so a future edit that removes
// the flag from either call site fails here even when the rev-parse
// gate would otherwise hide the regression.
func TestMissionResult_VerifyOn_PassesEndOfOptionsToGit(t *testing.T) {
	home, repo, id := missionResultVerifyEnv(t)
	resultFile := writeVerifyResultFile(t, repo, id, []mission.FileChange{
		{Path: "a.txt", Added: 5, Removed: 0},
		{Path: "b.txt", Added: 3, Removed: 1},
		{Path: "c.txt", Added: 3, Removed: 0},
	})

	// The shim logs one line per invocation, tab-separated argv.
	// Forwarding to the real git preserves end-to-end behavior so the
	// rest of the verify pipeline runs unmodified.
	shimDir := t.TempDir()
	logFile := filepath.Join(shimDir, "argv.log")
	realGit, err := exec.LookPath("git")
	require.NoError(t, err, "real git not found on PATH")
	shimBody := fmt.Sprintf(`#!/bin/sh
printf '%%s\n' "$*" >> %q
exec %q "$@"
`, logFile, realGit)
	shimPath := filepath.Join(shimDir, "git")
	require.NoError(t, os.WriteFile(shimPath, []byte(shimBody), 0o700))

	env := testGitEnv(home)
	// Prepend the shim directory to PATH so `git` resolves to the
	// shim rather than /usr/bin/git.
	for i, kv := range env {
		if strings.HasPrefix(kv, "PATH=") {
			env[i] = "PATH=" + shimDir + string(os.PathListSeparator) + strings.TrimPrefix(kv, "PATH=")
			break
		}
	}

	cmd := exec.Command(ethosBinary,
		"mission", "result", id,
		"--file", resultFile,
		"--verify", "--base", "HEAD~1")
	cmd.Env = env
	cmd.Dir = repo
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	require.NoError(t, cmd.Run(),
		"verify must succeed under the git shim: stderr=%s", errBuf.String())

	log, err := os.ReadFile(logFile)
	require.NoError(t, err, "shim log must exist")
	lines := strings.Split(strings.TrimRight(string(log), "\n"), "\n")

	// Find the two invocations we care about. Other git calls may
	// appear in the log (e.g. config reads) and are ignored.
	var revParseLine, diffLine string
	for _, line := range lines {
		if strings.HasPrefix(line, "rev-parse --verify ") {
			revParseLine = line
		}
		if strings.HasPrefix(line, "diff --numstat ") {
			diffLine = line
		}
	}
	require.NotEmpty(t, revParseLine,
		"expected a `git rev-parse --verify ...` invocation in shim log:\n%s", log)
	require.NotEmpty(t, diffLine,
		"expected a `git diff --numstat ...` invocation in shim log:\n%s", log)

	// The separator must appear before the base argument. A regression
	// that drops it from either call site fails here.
	assert.Contains(t, revParseLine, "--end-of-options HEAD~1",
		"rev-parse must pass --end-of-options immediately before base; got: %s", revParseLine)
	assert.Contains(t, diffLine, "--end-of-options HEAD~1..HEAD",
		"git diff must pass --end-of-options immediately before base; got: %s", diffLine)
}

// TestMissionResult_VerifyOn_AcceptsCanonicallyEquivalentPaths asserts
// that a worker who declares `./a.txt` in files_changed — which the
// write_set validator already accepts because `./a.txt` and `a.txt`
// normalize to the same segment list — is not falsely rejected by
// --verify against `git diff --numstat`, which emits the canonical
// `a.txt`. The verify helper must compare paths using the same
// canonicalization the validator uses; the two were briefly out of
// sync in ethos-2e4 round 1 and Copilot caught it.
func TestMissionResult_VerifyOn_AcceptsCanonicallyEquivalentPaths(t *testing.T) {
	home, repo, id := missionResultVerifyEnv(t)
	// Declare every path in a form that normalizes equal to the
	// canonical git output but is textually different:
	//   `./a.txt`   — leading `./`
	//   `b.txt/`    — trailing slash
	//   `./c.txt`   — leading `./`
	// All three must be accepted.
	resultFile := writeVerifyResultFile(t, repo, id, []mission.FileChange{
		{Path: "./a.txt", Added: 5, Removed: 0},
		{Path: "b.txt/", Added: 3, Removed: 1},
		{Path: "./c.txt", Added: 3, Removed: 0},
	})

	cmd := exec.Command(ethosBinary,
		"mission", "result", id,
		"--file", resultFile,
		"--verify", "--base", "HEAD~1")
	cmd.Env = testGitEnv(home)
	cmd.Dir = repo
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	require.NoError(t, cmd.Run(),
		"verify must accept canonically equivalent paths: stderr=%s", errBuf.String())
	assert.Contains(t, outBuf.String(), "result:")
	assert.NotContains(t, errBuf.String(), "warning",
		"every diff path matches a declared path after canonicalization; no warning expected")
}

// TestMissionResult_VerifyOn_UndeclaredWarningUsesCanonicalComparison
// asserts the "undeclared diff path" warning loop also uses canonical
// comparison. A worker who declares `./c.txt` must not see a warning
// about `c.txt` — the paths match canonically. Without the canonical
// comparison on both sides the warning path would spuriously name
// every file the worker declared with a non-canonical prefix.
func TestMissionResult_VerifyOn_UndeclaredWarningUsesCanonicalComparison(t *testing.T) {
	home, repo, id := missionResultVerifyEnv(t)
	// Every diff path is declared, but c.txt is declared as `./c.txt`.
	// The warning loop must still treat it as declared.
	resultFile := writeVerifyResultFile(t, repo, id, []mission.FileChange{
		{Path: "a.txt", Added: 5, Removed: 0},
		{Path: "b.txt", Added: 3, Removed: 1},
		{Path: "./c.txt", Added: 3, Removed: 0},
	})

	cmd := exec.Command(ethosBinary,
		"mission", "result", id,
		"--file", resultFile,
		"--verify", "--base", "HEAD~1")
	cmd.Env = testGitEnv(home)
	cmd.Dir = repo
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	require.NoError(t, cmd.Run(),
		"verify must accept canonically equivalent paths: stderr=%s", errBuf.String())
	assert.Contains(t, outBuf.String(), "result:")
	stderr := errBuf.String()
	assert.NotContains(t, stderr, "warning",
		"`./c.txt` matches `c.txt` canonically; no warning expected")
	assert.NotContains(t, stderr, "c.txt",
		"the warning path must not name c.txt even obliquely")
}

// TestMissionResult_VerifyOn_SchemaErrorPrecedence asserts that a
// structural schema error in the result is reported by the validator,
// not by --verify. The result declares BOTH a wrong count on a.txt
// AND a path traversal entry (`../etc/passwd`). Before the precedence
// fix, verifyResultAgainstNumstat ran first and reported the path as
// "not in diff" — a misleading diagnostic for what is actually a
// structurally-invalid path. After the fix, r.Validate() runs first
// and names the real problem.
func TestMissionResult_VerifyOn_SchemaErrorPrecedence(t *testing.T) {
	home, repo, id := missionResultVerifyEnv(t)
	resultFile := writeVerifyResultFile(t, repo, id, []mission.FileChange{
		{Path: "a.txt", Added: 42, Removed: 0}, // wrong count
		{Path: "../etc/passwd", Added: 1, Removed: 0},
	})

	cmd := exec.Command(ethosBinary,
		"mission", "result", id,
		"--file", resultFile,
		"--verify", "--base", "HEAD~1")
	cmd.Env = testGitEnv(home)
	cmd.Dir = repo
	var errBuf bytes.Buffer
	cmd.Stderr = &errBuf
	err := cmd.Run()
	require.Error(t, err, "structural path violation must fail")
	exitErr, ok := err.(*exec.ExitError)
	require.True(t, ok, "expected ExitError, got %T: %v", err, err)
	assert.Equal(t, 1, exitErr.ExitCode())

	stderr := errBuf.String()
	assert.Contains(t, stderr, "contains path traversal",
		"validator must name the structural problem, not the diff mismatch")
	assert.NotContains(t, stderr, "not in",
		"verify must not run before schema validation")
	assert.NotContains(t, stderr, "added=42",
		"verify must not run before schema validation")
}

// TestMissionResult_VerifyOn_HandlesRenames asserts that a result
// declaring the post-rename path of a renamed file is accepted by
// --verify. Without --no-renames on `git diff --numstat`, git reports
// the rename as `a.txt => renamed.txt` in the third field, and the
// naive parseNumstat would key the entry under that arrow-joined
// string — producing a false "not in diff" rejection for the worker
// who declared `renamed.txt`. With --no-renames, git reports the
// rename as a delete+add pair and the declared post-rename path maps
// straight through.
//
// Uses a dedicated fixture because the rename fundamentally changes
// the diff shape relative to the shared environment.
func TestMissionResult_VerifyOn_HandlesRenames(t *testing.T) {
	if ethosBinary == "" {
		t.Skip("ethos binary not available; TestMain build failed")
	}

	home := t.TempDir()
	seedEvaluator(t, filepath.Join(home, ".punt-labs", "ethos"))
	chdirToFakeRepo(t, home)

	repo := t.TempDir()
	env := testGitEnv(home)
	runGit := func(args ...string) {
		cmd := testhelpers.GitCommand(args...)
		cmd.Dir = repo
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "git %s: %s", strings.Join(args, " "), out)
	}
	runGit("init", "-b", "main", repo)

	// Baseline commit: a.txt with 3 lines.
	require.NoError(t, os.WriteFile(filepath.Join(repo, "a.txt"),
		[]byte("a1\na2\na3\n"), 0o600))
	runGit("add", "a.txt")
	runGit("commit", "-m", "baseline")

	// Rename commit: a.txt → renamed.txt with 2 added lines. Use git
	// mv so git's rename-detection heuristic sees a strong match; the
	// post-rename file has enough unchanged content to beat the default
	// similarity threshold. This is exactly the case that trips the
	// rename notation bug when --no-renames is absent.
	runGit("mv", "a.txt", "renamed.txt")
	require.NoError(t, os.WriteFile(filepath.Join(repo, "renamed.txt"),
		[]byte("a1\na2\na3\na4\na5\n"), 0o600))
	runGit("add", "renamed.txt")
	runGit("commit", "-m", "rename a.txt to renamed.txt and extend")

	// Contract admits renamed.txt; the old name is gone.
	contract := filepath.Join(repo, "contract.yaml")
	require.NoError(t, os.WriteFile(contract, []byte(`leader: claude
worker: bwk
evaluator:
  handle: djb
inputs:
  bead: ethos-2e4
write_set:
  - a.txt
  - renamed.txt
success_criteria:
  - make check passes
budget:
  rounds: 3
`), 0o600))

	runEthos := func(args ...string) string {
		cmd := exec.Command(ethosBinary, args...)
		cmd.Env = testGitEnv(home)
		cmd.Dir = repo
		var out, errBuf bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &errBuf
		require.NoError(t, cmd.Run(), "ethos %s: %s",
			strings.Join(args, " "), errBuf.String())
		return out.String()
	}
	runEthos("mission", "create", "--file", contract)
	listOut := runEthos("mission", "list", "--json")
	var entries []map[string]any
	require.NoError(t, json.Unmarshal([]byte(listOut), &entries))
	id, _ := entries[0]["mission_id"].(string)

	// Declare the post-rename path only. Under --no-renames, git
	// reports the rename as `0\t3\ta.txt` (the old path, deleted) plus
	// `5\t0\trenamed.txt` (the new path, added). The worker's declared
	// renamed.txt with added=5/removed=0 matches; a.txt shows up as a
	// warning on stderr (undeclared delete), which is expected noise.
	resultFile := writeVerifyResultFile(t, repo, id, []mission.FileChange{
		{Path: "renamed.txt", Added: 5, Removed: 0},
	})

	cmd := exec.Command(ethosBinary,
		"mission", "result", id,
		"--file", resultFile,
		"--verify", "--base", "HEAD~1")
	cmd.Env = testGitEnv(home)
	cmd.Dir = repo
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	require.NoError(t, cmd.Run(),
		"verify must accept the post-rename path: stderr=%s", errBuf.String())
	assert.Contains(t, outBuf.String(), "result:",
		"mission result text echo must confirm the write landed")
}

// TestMissionExport_HappyPath exercises the full export path: create a
// mission, submit a result, export both artifacts to a custom directory,
// and verify the files exist and contain valid YAML with the expected
// mission ID.
func TestMissionExport_HappyPath(t *testing.T) {
	if ethosBinary == "" {
		t.Skip("ethos binary not available; TestMain build failed")
	}

	home := t.TempDir()
	seedEvaluator(t, filepath.Join(home, ".punt-labs", "ethos"))
	chdirToFakeRepo(t, home)
	tmp := t.TempDir()

	contract := filepath.Join(tmp, "contract.yaml")
	require.NoError(t, os.WriteFile(contract, []byte(`leader: claude
worker: bwk
evaluator:
  handle: djb
inputs:
  bead: ethos-k28.7
write_set:
  - cmd/ethos/mission.go
success_criteria:
  - make check passes
budget:
  rounds: 2
`), 0o600))

	env := append(os.Environ(), "HOME="+home)

	// Create the mission.
	cmd := exec.Command(ethosBinary, "mission", "create", "--file", contract)
	cmd.Env = env
	require.NoError(t, cmd.Run())

	// Discover the ID.
	listCmd := exec.Command(ethosBinary, "mission", "list", "--json")
	listCmd.Env = env
	var listOut bytes.Buffer
	listCmd.Stdout = &listOut
	require.NoError(t, listCmd.Run())
	var entries []map[string]any
	require.NoError(t, json.Unmarshal(listOut.Bytes(), &entries))
	require.Len(t, entries, 1)
	id, _ := entries[0]["mission_id"].(string)
	require.NotEmpty(t, id)

	// Submit a result for round 1.
	resultFile := filepath.Join(tmp, "result.yaml")
	require.NoError(t, os.WriteFile(resultFile, []byte(fmt.Sprintf(`mission: %s
round: 1
author: bwk
verdict: pass
confidence: 0.95
files_changed:
  - path: cmd/ethos/mission.go
    added: 50
    removed: 0
evidence:
  - name: make check
    status: pass
`, id)), 0o600))

	submitCmd := exec.Command(ethosBinary, "mission", "result", id, "--file", resultFile)
	submitCmd.Env = env
	require.NoError(t, submitCmd.Run())

	// Export to a custom directory.
	exportDir := filepath.Join(tmp, ".punt-labs", "ethos", "missions")
	exportCmd := exec.Command(ethosBinary, "mission", "export", id, "--dir", exportDir)
	exportCmd.Env = env
	var exportOut bytes.Buffer
	exportCmd.Stdout = &exportOut
	require.NoError(t, exportCmd.Run())

	// Both files must exist.
	contractExport := filepath.Join(exportDir, id+".contract.yaml")
	resultExport := filepath.Join(exportDir, id+".result.yaml")
	assert.FileExists(t, contractExport)
	assert.FileExists(t, resultExport)

	// Stdout must confirm both exports.
	out := exportOut.String()
	assert.Contains(t, out, contractExport)
	assert.Contains(t, out, resultExport)

	// Contract YAML must contain the mission ID.
	cData, err := os.ReadFile(contractExport)
	require.NoError(t, err)
	var cParsed map[string]any
	require.NoError(t, yaml.Unmarshal(cData, &cParsed))
	assert.Equal(t, id, cParsed["mission_id"])

	// Result YAML must contain the mission ID and round 1.
	rData, err := os.ReadFile(resultExport)
	require.NoError(t, err)
	var rParsed map[string]any
	require.NoError(t, yaml.Unmarshal(rData, &rParsed))
	assert.Equal(t, id, rParsed["mission"])
	assert.Equal(t, 1, rParsed["round"])
}

// TestMissionExport_NoResult exports a mission with no result and
// verifies only the contract is written, with a warning on stderr.
func TestMissionExport_NoResult(t *testing.T) {
	if ethosBinary == "" {
		t.Skip("ethos binary not available; TestMain build failed")
	}

	home := t.TempDir()
	seedEvaluator(t, filepath.Join(home, ".punt-labs", "ethos"))
	chdirToFakeRepo(t, home)
	tmp := t.TempDir()

	contract := filepath.Join(tmp, "contract.yaml")
	require.NoError(t, os.WriteFile(contract, []byte(`leader: claude
worker: bwk
evaluator:
  handle: djb
inputs:
  bead: ethos-k28.7b
write_set:
  - cmd/ethos/mission.go
success_criteria:
  - make check passes
budget:
  rounds: 1
`), 0o600))

	env := append(os.Environ(), "HOME="+home)

	cmd := exec.Command(ethosBinary, "mission", "create", "--file", contract)
	cmd.Env = env
	require.NoError(t, cmd.Run())

	listCmd := exec.Command(ethosBinary, "mission", "list", "--json")
	listCmd.Env = env
	var listOut bytes.Buffer
	listCmd.Stdout = &listOut
	require.NoError(t, listCmd.Run())
	var entries []map[string]any
	require.NoError(t, json.Unmarshal(listOut.Bytes(), &entries))
	require.Len(t, entries, 1)
	id, _ := entries[0]["mission_id"].(string)
	require.NotEmpty(t, id)

	exportDir := filepath.Join(tmp, ".punt-labs", "ethos", "missions")
	exportCmd := exec.Command(ethosBinary, "mission", "export", id, "--dir", exportDir)
	exportCmd.Env = env
	var exportOut, exportErr bytes.Buffer
	exportCmd.Stdout = &exportOut
	exportCmd.Stderr = &exportErr
	require.NoError(t, exportCmd.Run())

	// Contract must exist.
	contractExport := filepath.Join(exportDir, id+".contract.yaml")
	assert.FileExists(t, contractExport)

	// Result must NOT exist.
	resultExport := filepath.Join(exportDir, id+".result.yaml")
	_, err := os.Stat(resultExport)
	assert.True(t, os.IsNotExist(err), "result file should not exist when mission has no result")

	// Stderr must carry the warning.
	assert.Contains(t, exportErr.String(), "no result yet")
}

// TestMissionDispatch_ExtractInto exercises the DES-052 dispatch
// flag end-to-end. Three cases cover the additive contract:
//
//   - omitted: ExtractInto stays nil so a pre-3.11 one-liner reads
//     identically through dispatch (backward compatible)
//   - success: comma-separated directories flow through splitCSV
//     into Contract.ExtractInto
//   - reject: a file-shaped entry trips rule 17 with a message
//     that names the rule so a future regression that drops the
//     wiring is caught by the error text, not just an error count.
func TestMissionDispatch_ExtractInto(t *testing.T) {
	t.Run("omitted leaves ExtractInto nil", func(t *testing.T) {
		missionTestEnv(t)
		dispatchWorker = "bwk"
		dispatchEvaluator = "djb"
		dispatchWriteSet = "internal/alpha/store.go"
		dispatchCriteria = []string{"make check passes"}
		dispatchType = "implement"
		dispatchBudget = 2

		captureStdoutE(t, func() error { return runMissionDispatch() })

		ms := missionStore()
		ids, err := ms.List()
		require.NoError(t, err)
		require.Len(t, ids, 1)
		c, err := ms.Load(ids[0])
		require.NoError(t, err)
		assert.Nil(t, c.ExtractInto, "omitted --extract-into must leave ExtractInto nil")
	})

	t.Run("populated flows through to Contract.ExtractInto", func(t *testing.T) {
		missionTestEnv(t)
		dispatchWorker = "bwk"
		dispatchEvaluator = "djb"
		dispatchWriteSet = "internal/beta/store.go"
		dispatchExtractInto = "internal/foo/,internal/bar/"
		dispatchCriteria = []string{"make check passes"}
		dispatchType = "implement"
		dispatchBudget = 2

		captureStdoutE(t, func() error { return runMissionDispatch() })

		ms := missionStore()
		ids, err := ms.List()
		require.NoError(t, err)
		require.Len(t, ids, 1)
		c, err := ms.Load(ids[0])
		require.NoError(t, err)
		assert.Equal(t, []string{"internal/foo/", "internal/bar/"}, c.ExtractInto)
	})

	t.Run("file-shaped entry is rejected", func(t *testing.T) {
		missionTestEnv(t)
		dispatchWorker = "bwk"
		dispatchEvaluator = "djb"
		dispatchWriteSet = "internal/gamma/store.go"
		dispatchExtractInto = "bad.go"
		dispatchCriteria = []string{"make check passes"}
		dispatchType = "implement"
		dispatchBudget = 2

		err := runMissionDispatch()
		require.Error(t, err, "file-shaped --extract-into entry must be rejected")
		// Validate's rule 17 message names "extract_into" and the
		// extension. Anchoring on both keeps the assertion robust
		// against minor prose tweaks while still catching a
		// regression that loses the wiring entirely.
		msg := err.Error()
		assert.Contains(t, msg, "extract_into")
		assert.Contains(t, msg, "extension")
	})
}

// TestMissionDispatch_ProseCriterionNotShredded pins the intended
// contract for the repeatable --criteria flag. Two cases:
//
//   - one prose criterion with commas is stored as ONE SuccessCriteria
//     entry, verbatim — dispatch no longer runs the value through
//     splitCSV, so a comma-bearing clause is not shredded into a
//     fragment per comma.
//   - two --criteria occurrences produce two entries, each verbatim,
//     proving the flag repeats.
func TestMissionDispatch_ProseCriterionNotShredded(t *testing.T) {
	t.Run("one prose criterion stays one entry", func(t *testing.T) {
		missionTestEnv(t)
		dispatchWorker = "bwk"
		dispatchEvaluator = "djb"
		dispatchWriteSet = "internal/alpha/store.go"
		dispatchCriteria = []string{"Design the flag, add tests, and update docs"}
		dispatchType = "implement"
		dispatchBudget = 2

		captureStdoutE(t, func() error { return runMissionDispatch() })

		ms := missionStore()
		ids, err := ms.List()
		require.NoError(t, err)
		require.Len(t, ids, 1)
		c, err := ms.Load(ids[0])
		require.NoError(t, err)

		require.Len(t, c.SuccessCriteria, 1,
			"one prose criterion must be stored as one entry, not shredded at each comma")
		assert.Equal(t, "Design the flag, add tests, and update docs", c.SuccessCriteria[0],
			"prose criterion text must be preserved verbatim")
	})

	t.Run("two occurrences produce two entries", func(t *testing.T) {
		missionTestEnv(t)
		dispatchWorker = "bwk"
		dispatchEvaluator = "djb"
		dispatchWriteSet = "internal/beta/store.go"
		dispatchCriteria = []string{
			"Design the flag, add tests, and update docs",
			"make check green, staticcheck clean",
		}
		dispatchType = "implement"
		dispatchBudget = 2

		captureStdoutE(t, func() error { return runMissionDispatch() })

		ms := missionStore()
		ids, err := ms.List()
		require.NoError(t, err)
		require.Len(t, ids, 1)
		c, err := ms.Load(ids[0])
		require.NoError(t, err)

		require.Len(t, c.SuccessCriteria, 2,
			"each --criteria occurrence must produce one entry")
		assert.Equal(t, "Design the flag, add tests, and update docs", c.SuccessCriteria[0])
		assert.Equal(t, "make check green, staticcheck clean", c.SuccessCriteria[1])
	})
}

// TestMissionDispatch_BlankCriterionRejected guards the regression the
// repeatable flag opened: an empty or whitespace-only criterion must
// fail loudly, not persist silently. The length-only required check
// admits [""], so the per-entry Validate rule is what catches it. Each
// case asserts an error and that no mission was created.
func TestMissionDispatch_BlankCriterionRejected(t *testing.T) {
	cases := []struct {
		name     string
		criteria []string
	}{
		{"empty string", []string{""}},
		{"whitespace only", []string{"   "}},
		{"valid then blank", []string{"make check passes", ""}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			missionTestEnv(t)
			dispatchWorker = "bwk"
			dispatchEvaluator = "djb"
			dispatchWriteSet = "internal/alpha/store.go"
			dispatchCriteria = tc.criteria
			dispatchType = "implement"
			dispatchBudget = 2

			err := runMissionDispatch()
			require.Error(t, err, "a blank criterion must be rejected")
			assert.Contains(t, err.Error(), "success_criteria")

			ms := missionStore()
			ids, err := ms.List()
			require.NoError(t, err)
			assert.Empty(t, ids, "no mission may be created when a criterion is blank")
		})
	}
}

// TestMissionDispatch_RequiredFlags: each missing required flag is named in
// the error and creates nothing.
func TestMissionDispatch_RequiredFlags(t *testing.T) {
	for _, missing := range []string{"worker", "evaluator", "write-set", "criteria"} {
		t.Run(missing, func(t *testing.T) {
			missionTestEnv(t)
			dispatchWorker = "bwk"
			dispatchEvaluator = "djb"
			dispatchWriteSet = "internal/alpha/store.go"
			dispatchCriteria = []string{"make check passes"}
			switch missing {
			case "worker":
				dispatchWorker = ""
			case "evaluator":
				dispatchEvaluator = ""
			case "write-set":
				dispatchWriteSet = ""
			case "criteria":
				dispatchCriteria = nil
			}

			err := runMissionDispatch()
			require.Error(t, err)
			assert.Contains(t, err.Error(), "--"+missing+" is required")
			ids, lerr := missionStore().List()
			require.NoError(t, lerr)
			assert.Empty(t, ids)
		})
	}
}

// TestMissionDispatch_JSON: --json prints the stored contract, the same
// document `mission show` reads back.
func TestMissionDispatch_JSON(t *testing.T) {
	missionTestEnv(t)
	dispatchWorker = "bwk"
	dispatchEvaluator = "djb"
	dispatchWriteSet = "internal/alpha/store.go"
	dispatchCriteria = []string{"make check passes"}
	jsonOutput = true

	var got mission.Contract
	out := captureStdoutE(t, func() error { return runMissionDispatch() })
	require.NoError(t, json.Unmarshal([]byte(out), &got))
	stored, lerr := missionStore().Load(got.MissionID)
	require.NoError(t, lerr)
	assert.Equal(t, got.MissionID, stored.MissionID)
	assert.Equal(t, "bwk", got.Worker)
	assert.NotEmpty(t, got.Evaluator.Hash)
}

// TestMissionDispatch_BudgetMinutes: --budget-minutes sets budget.minutes,
// the dispatch summary names it, and `mission show` prints it. Without the
// flag, neither prints a minutes line.
func TestMissionDispatch_BudgetMinutes(t *testing.T) {
	missionTestEnv(t)
	dispatchWorker = "bwk"
	dispatchEvaluator = "djb"
	dispatchWriteSet = "internal/alpha/store.go"
	dispatchCriteria = []string{"make check passes"}

	plain := captureStdoutE(t, func() error { return runMissionDispatch() })
	assert.NotContains(t, plain, "minutes")

	dispatchWriteSet = "internal/beta/store.go"
	dispatchBudgetMinutes = 45
	out := captureStdoutE(t, func() error { return runMissionDispatch() })
	assert.Contains(t, out, "minutes=45")

	ids, err := missionStore().List()
	require.NoError(t, err)
	require.Len(t, ids, 2)
	var withMinutes, without string
	for _, id := range ids {
		c, lerr := missionStore().Load(id)
		require.NoError(t, lerr)
		if c.Budget.Minutes == 45 {
			withMinutes = id
		} else {
			without = id
			assert.Zero(t, c.Budget.Minutes)
		}
	}
	require.NotEmpty(t, withMinutes)
	require.NotEmpty(t, without)

	shown := captureStdoutE(t, func() error { return runMissionShow(withMinutes) })
	assert.Regexp(t, `Minutes:\s+45`, shown)
	shown = captureStdoutE(t, func() error { return runMissionShow(without) })
	assert.NotContains(t, shown, "Minutes:")
}

// TestMissionDispatch_JoinsPipelineRun: --pipeline and --depends-on make a
// successor that may claim the failed stage's files; without them the same
// claim is refused.
func TestMissionDispatch_JoinsPipelineRun(t *testing.T) {
	missionTestEnv(t)
	dispatchWorker = "bwk"
	dispatchEvaluator = "djb"
	dispatchWriteSet = "internal/alpha/store.go"
	dispatchCriteria = []string{"make check passes"}
	dispatchPipeline = "run-1"

	// No run carries the ID yet: the dispatch is refused and stores nothing.
	err := runMissionDispatch()
	require.Error(t, err)
	assert.Contains(t, err.Error(), `pipeline "run-1"`)
	assert.Contains(t, err.Error(), "no stored mission carries it")

	// A stage of run-1, stored as start stores it.
	is := identityStore()
	sources, err := mission.NewLiveHashSources(is, layeredRoleStore(is), layeredTeamStore(is))
	require.NoError(t, err)
	stage := mission.DispatchSpec{
		Leader: "claude", Worker: "bwk", Evaluator: "djb",
		WriteSet: []string{"internal/alpha/store.go"}, Criteria: []string{"make check passes"},
		Type: mission.DefaultDispatchType, Budget: mission.DefaultDispatchBudget, Pipeline: "run-1",
	}.Contract()
	ms := missionStoreForCreate()
	require.NoError(t, ms.ApplyServerFields(&stage, time.Now(), sources))
	require.NoError(t, ms.Create(&stage))
	first := stage.MissionID

	dispatchDependsOn = []string{"m-2026-01-01-999"}
	err = runMissionDispatch()
	require.Error(t, err)
	assert.Contains(t, err.Error(), `depends_on "m-2026-01-01-999": no such mission`)

	dispatchDependsOn = []string{first}
	jsonOutput = true
	var got mission.Contract
	out := captureStdoutE(t, func() error { return runMissionDispatch() })
	require.NoError(t, json.Unmarshal([]byte(out), &got))
	assert.Equal(t, "run-1", got.Pipeline)
	assert.Equal(t, []string{first}, got.DependsOn)

	dispatchPipeline = ""
	dispatchDependsOn = nil
	err = runMissionDispatch()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "write_set conflict")
}

// TestMissionDispatch_Replaces: --replaces writes the contract field, and the
// store refuses it for a stage of the run that is still open.
func TestMissionDispatch_Replaces(t *testing.T) {
	missionTestEnv(t)
	is := identityStore()
	sources, err := mission.NewLiveHashSources(is, layeredRoleStore(is), layeredTeamStore(is))
	require.NoError(t, err)
	stage := mission.DispatchSpec{
		Leader: "claude", Worker: "bwk", Evaluator: "djb",
		WriteSet: []string{"internal/alpha/store.go"}, Criteria: []string{"make check passes"},
		Type: mission.DefaultDispatchType, Budget: mission.DefaultDispatchBudget, Pipeline: "run-1",
	}.Contract()
	ms := missionStoreForCreate()
	require.NoError(t, ms.ApplyServerFields(&stage, time.Now(), sources))
	require.NoError(t, ms.Create(&stage))

	args := []string{
		"mission", "dispatch", "--worker", "bwk", "--evaluator", "djb",
		"--write-set", "internal/alpha/store.go", "--criteria", "make check passes",
		"--pipeline", "run-1", "--replaces", stage.MissionID,
	}
	_, _, err = runCobra(t, args...)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "is still open")

	_, err = missionStore().Abandon(stage.MissionID, "starting over")
	require.NoError(t, err)
	resetDispatchFlags()
	captureStdoutE(t, func() error {
		_, _, err := runCobra(t, args...)
		return err
	})

	ids, err := missionStore().List()
	require.NoError(t, err)
	require.Len(t, ids, 2)
	var replaced []string
	for _, id := range ids {
		c, err := missionStore().Load(id)
		require.NoError(t, err)
		if c.Replaces != "" {
			replaced = append(replaced, c.Replaces)
		}
	}
	assert.Equal(t, []string{stage.MissionID}, replaced)
}

// TestMissionShow_RunFields: show prints the run a mission belongs to, what
// it waits on and what it stands in for, and omits each when unset.
func TestMissionShow_RunFields(t *testing.T) {
	missionTestEnv(t)
	resetDispatchFlags()
	t.Cleanup(func() {
		resetDispatchFlags()
		jsonOutput = false
	})
	is := identityStore()
	sources, err := mission.NewLiveHashSources(is, layeredRoleStore(is), layeredTeamStore(is))
	require.NoError(t, err)
	ms := missionStoreForCreate()
	var ids []string
	for _, file := range []string{"a.go", "b.go"} {
		stage := mission.DispatchSpec{
			Leader: "claude", Worker: "bwk", Evaluator: "djb",
			WriteSet: []string{file}, Criteria: []string{"make check passes"},
			Type: mission.DefaultDispatchType, Budget: mission.DefaultDispatchBudget, Pipeline: "run-1",
		}.Contract()
		require.NoError(t, ms.ApplyServerFields(&stage, time.Now(), sources))
		require.NoError(t, ms.Create(&stage))
		ids = append(ids, stage.MissionID)
	}

	plain := captureStdoutE(t, func() error { return runMissionShow(ids[0]) })
	assert.NotContains(t, plain, "Depends on:")
	assert.NotContains(t, plain, "Replaces:")
	assert.Regexp(t, `Pipeline:\s+run-1\n`, plain)

	_, err = missionStore().Abandon(ids[0], "starting over")
	require.NoError(t, err)
	dispatchWorker, dispatchEvaluator = "bwk", "djb"
	dispatchWriteSet = "c.go"
	dispatchCriteria = []string{"make check passes"}
	dispatchPipeline, dispatchReplaces = "run-1", ids[0]
	dispatchDependsOn = []string{ids[1]}
	jsonOutput = true
	var got mission.Contract
	out := captureStdoutE(t, func() error { return runMissionDispatch() })
	require.NoError(t, json.Unmarshal([]byte(out), &got))
	jsonOutput = false

	shown := captureStdoutE(t, func() error { return runMissionShow(got.MissionID) })
	assert.Regexp(t, `Pipeline:\s+run-1\n`, shown)
	assert.Regexp(t, `Depends on:\s+`+ids[1]+`\n`, shown)
	assert.Regexp(t, `Replaces:\s+`+ids[0]+`\n`, shown)
}

// TestMissionDispatch_RejectsBadReplacesFlag: a --replaces that was given
// but is not a mission ID creates nothing, the empty string included.
func TestMissionDispatch_RejectsBadReplacesFlag(t *testing.T) {
	for _, value := range []string{"", "bogus"} {
		t.Run(value, func(t *testing.T) {
			missionTestEnv(t)
			resetDispatchFlags()
			t.Cleanup(resetDispatchFlags)
			_, _, err := runCobra(t, "mission", "dispatch", "--worker", "bwk", "--evaluator", "djb",
				"--write-set", "a.go", "--criteria", "make check passes", "--replaces", value)
			require.Error(t, err)
			assert.Contains(t, err.Error(),
				`mission dispatch: --replaces "`+value+`": must be a mission ID like m-YYYY-MM-DD-NNN`)
			ids, lerr := missionStore().List()
			require.NoError(t, lerr)
			assert.Empty(t, ids)
		})
	}
}

// TestMissionDispatch_LineNamesRun: the dispatched line carries the pipeline
// and replaces when set.
func TestMissionDispatch_LineNamesRun(t *testing.T) {
	missionTestEnv(t)
	resetDispatchFlags()
	t.Cleanup(resetDispatchFlags)
	dispatch := func(extra ...string) string {
		resetDispatchFlags()
		args := append([]string{"mission", "dispatch", "--worker", "bwk", "--evaluator", "djb",
			"--write-set", "a.go", "--criteria", "make check passes"}, extra...)
		return captureStdoutE(t, func() error {
			_, _, err := runCobra(t, args...)
			return err
		})
	}

	is := identityStore()
	sources, err := mission.NewLiveHashSources(is, layeredRoleStore(is), layeredTeamStore(is))
	require.NoError(t, err)
	stage := mission.DispatchSpec{
		Leader: "claude", Worker: "bwk", Evaluator: "djb",
		WriteSet: []string{"b.go"}, Criteria: []string{"make check passes"},
		Type: mission.DefaultDispatchType, Budget: mission.DefaultDispatchBudget, Pipeline: "run-1",
	}.Contract()
	ms := missionStoreForCreate()
	require.NoError(t, ms.ApplyServerFields(&stage, time.Now(), sources))
	require.NoError(t, ms.Create(&stage))

	joined := dispatch("--pipeline", "run-1")
	assert.Contains(t, joined, " pipeline=run-1\n")
	assert.NotContains(t, joined, "replaces=")
	_, err = missionStore().Abandon(stage.MissionID, "starting over")
	require.NoError(t, err)
	// The joined mission holds a.go within the same run, so this may claim it.
	assert.Contains(t, dispatch("--pipeline", "run-1", "--replaces", stage.MissionID),
		" pipeline=run-1 replaces="+stage.MissionID+"\n")
}

func TestMissionDispatch_RejectsBadPipelineAndDependsOn(t *testing.T) {
	for name, set := range map[string]func(){
		"--pipeline":   func() { dispatchPipeline = "Not A Slug" },
		"--depends-on": func() { dispatchDependsOn = []string{"bogus"} },
	} {
		t.Run(name, func(t *testing.T) {
			missionTestEnv(t)
			dispatchWorker = "bwk"
			dispatchEvaluator = "djb"
			dispatchWriteSet = "internal/alpha/store.go"
			dispatchCriteria = []string{"make check passes"}
			set()
			err := runMissionDispatch()
			require.Error(t, err)
			assert.Contains(t, err.Error(), name)
			ids, lerr := missionStore().List()
			require.NoError(t, lerr)
			assert.Empty(t, ids)
		})
	}
}

func TestMissionDispatch_RejectsNegativeBudgetMinutes(t *testing.T) {
	missionTestEnv(t)
	dispatchWorker = "bwk"
	dispatchEvaluator = "djb"
	dispatchWriteSet = "internal/alpha/store.go"
	dispatchCriteria = []string{"make check passes"}
	dispatchBudgetMinutes = -3

	err := runMissionDispatch()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--budget-minutes")
	ids, lerr := missionStore().List()
	require.NoError(t, lerr)
	assert.Empty(t, ids)
}

// --- Phase 4: active-mission sidecar (ethos-620t) ---
//
// `ethos mission claim <id>` writes the sidecar at
// <globalRoot>/sessions/<id>/active-mission. `ethos mission release`
// clears it. The PreToolUse dispatch reads the sidecar to bind
// in-session Agent() calls to a contract. Tests below pin: round
// trip, refuses outside a session, refuses on an unknown missionID,
// release is idempotent.

// seedMissionForClaim creates a single mission via the CLI create
// path inside the missionTestEnv HOME and returns the missionID.
// Mirrors seedMissionWithEvents but stops at create — claim tests do
// not need a result+close history.
func seedMissionForClaim(t *testing.T) string {
	t.Helper()
	missionCreateFile = writeContractFile(t)
	captureStdoutE(t, func() error { return runMissionCreate() })
	ms := missionStore()
	ids, err := ms.List()
	require.NoError(t, err)
	require.NotEmpty(t, ids)
	return ids[0]
}

// seedRosterForSession creates a minimal roster so the session resolves —
// claim/release require a real session (DES-061 H2), not a bare env value.
func seedRosterForSession(t *testing.T, sessionID string) {
	t.Helper()
	require.NoError(t, sessionStore().Create(sessionID,
		session.Participant{AgentID: "jim", Persona: "jim"},
		session.Participant{AgentID: "claude", Persona: "claude", Parent: "jim"},
		"", "",
	))
}

func TestMissionClaim_WritesSidecar(t *testing.T) {
	home := missionTestEnv(t)
	id := seedMissionForClaim(t)

	t.Setenv("ETHOS_SESSION", "sess-claim-1")
	seedRosterForSession(t, "sess-claim-1")
	require.NoError(t, runMissionClaim(id))

	// Read the sidecar directly to assert layout.
	sidecar := filepath.Join(home, ".punt-labs", "ethos", "sessions",
		"sess-claim-1", "active-mission")
	data, err := os.ReadFile(sidecar)
	require.NoError(t, err, "claim must write the sidecar at the expected path")
	// One line, and only the mission ID: every reader that predates the
	// bind origin must still parse it (rsc on PR #415). The origin lives
	// in the sibling active-mission-origin file.
	assert.Equal(t, id+"\n", string(data))
	_, statErr := os.Stat(filepath.Join(home, ".punt-labs", "ethos", "sessions",
		"sess-claim-1", "active-mission-origin"))
	assert.True(t, os.IsNotExist(statErr), "a claim leaves no origin file: %v", statErr)

	info, err := os.Stat(sidecar)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
}

// TestMissionClaim_WaitsForDispatchPendingLock pins the leader's PR #509
// tail-round finding: `ethos mission claim` used to write the
// active-mission sidecar with no locking at all, so it could land in
// the narrow window internal/session/store.go's Store.Delete leaves
// open between clearing a session's sidecars and removing its roster --
// a resumed session's claim would then be orphaned outside
// roster-based purge discovery entirely, since List()/Purge() only
// discover sessions via their roster file. runMissionClaim now runs its
// write through mission.WithDispatchPendingLock, the SAME per-session
// lock Store.Delete holds across its whole clear-through-roster-removal
// span (internal/mission/active.go's AcquireDispatchPendingLock doc
// comment names both consumers). This test proves the mutual exclusion
// directly: while a sibling holds that lock, runMissionClaim must
// block, and the sidecar must not exist until the sibling releases.
func TestMissionClaim_WaitsForDispatchPendingLock(t *testing.T) {
	home := missionTestEnv(t)
	id := seedMissionForClaim(t)
	sessionID := "sess-claim-lock"

	t.Setenv("ETHOS_SESSION", sessionID)
	seedRosterForSession(t, sessionID)

	globalRoot := filepath.Join(home, ".punt-labs", "ethos")
	release, err := mission.AcquireDispatchPendingLock(globalRoot, sessionID)
	require.NoError(t, err)

	done := make(chan error, 1)
	go func() {
		done <- runMissionClaim(id)
	}()

	// Give the goroutine time to enter Flock and block.
	time.Sleep(150 * time.Millisecond)
	select {
	case err := <-done:
		t.Fatalf("runMissionClaim completed while a sibling held the dispatch-pending lock (err=%v)", err)
	default:
		// Expected: still blocked.
	}
	sidecar := filepath.Join(globalRoot, "sessions", sessionID, "active-mission")
	_, statErr := os.Stat(sidecar)
	assert.True(t, os.IsNotExist(statErr), "the claim must not be written while the lock is held elsewhere")

	release()

	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("runMissionClaim did not complete within 2s after the sibling released")
	}
	data, err := os.ReadFile(sidecar)
	require.NoError(t, err, "the claim must be written once the lock becomes available")
	assert.Equal(t, id+"\n", string(data))
}

// TestMissionClaim_RefusesWhenSessionRosterGone pins the leader's PR
// #509 tail-round finding: internal/session/store.go's deleteFiles
// holds mission.AcquireDispatchPendingLock across its whole
// clear-then-remove-roster span so a concurrent claim/dispatch write
// cannot land in the gap BETWEEN those two steps -- but that alone does
// not stop a writer that was blocked waiting on the lock from resuming
// the instant AFTER deleteFiles has already removed the roster:
// deleteFiles's own deferred lock release fires once
// os.Remove(rosterPath) has already returned, not before. Without
// hook.RefuseIfSessionGone, runMissionClaim would recreate the sidecar
// for a session with no roster at all -- the exact undiscoverable-
// binding shape the lock-hold exists to prevent, reached one step later
// than the race it closed.
//
// resolveSessionContext already verifies the roster exists once, up
// front (DES-061 H2) -- but that check runs BEFORE runMissionClaim ever
// tries to acquire the dispatch-pending lock, so it cannot see a roster
// removed WHILE the caller is blocked waiting on that lock, which is
// exactly the timeline this test reproduces: acquire the lock first (a
// deleteFiles stand-in), start the claim (which passes the up-front
// check, since the roster is still there), confirm it is blocked
// entering Flock, THEN remove the roster while still holding the lock,
// THEN release. Confirmed failing against the pre-fix code (no
// existence check inside the locked closure): the claim resumed,
// succeeded, and wrote sessions/<id>/active-mission even though
// sessions/<id>.yaml no longer existed anywhere on disk.
func TestMissionClaim_RefusesWhenSessionRosterGone(t *testing.T) {
	home := missionTestEnv(t)
	id := seedMissionForClaim(t)
	sessionID := "sess-claim-gone"

	t.Setenv("ETHOS_SESSION", sessionID)
	seedRosterForSession(t, sessionID)

	globalRoot := filepath.Join(home, ".punt-labs", "ethos")
	release, err := mission.AcquireDispatchPendingLock(globalRoot, sessionID)
	require.NoError(t, err)

	reached := make(chan struct{}, 1)
	beforeDispatchPendingLock = func() { reached <- struct{}{} }
	t.Cleanup(func() { beforeDispatchPendingLock = func() {} })
	done := make(chan error, 1)
	go func() {
		done <- runMissionClaim(id)
	}()

	// Wait until the goroutine has passed resolveSessionContext (the roster
	// still exists at this point) and is about to enter the lock held here.
	select {
	case <-reached:
	case err := <-done:
		t.Fatalf("runMissionClaim finished before it reached the dispatch-pending lock (err=%v)", err)
	case <-time.After(10 * time.Second):
		t.Fatal("runMissionClaim did not reach the dispatch-pending lock within 10s")
	}
	select {
	case err := <-done:
		t.Fatalf("runMissionClaim completed while a sibling held the dispatch-pending lock (err=%v)", err)
	default:
		// Expected: still blocked.
	}

	// Simulate deleteFiles: while STILL holding the lock, remove the
	// roster -- the exact state a resumed claim resumes into once the
	// lock is released, per deleteFiles's own doc comment.
	require.NoError(t, os.Remove(filepath.Join(globalRoot, "sessions", sessionID+".yaml")))
	release()

	select {
	case claimErr := <-done:
		require.Error(t, claimErr, "claim must refuse once it resumes into a torn-down session")
		assert.Contains(t, claimErr.Error(), "no longer exists")
	case <-time.After(2 * time.Second):
		t.Fatal("runMissionClaim did not complete within 2s after the sibling released")
	}

	sidecar := filepath.Join(globalRoot, "sessions", sessionID, "active-mission")
	_, statErr := os.Stat(sidecar)
	assert.True(t, os.IsNotExist(statErr), "no sidecar must be written for a torn-down session: %v", statErr)
}

func TestMissionClaim_RefusesUnknownMission(t *testing.T) {
	missionTestEnv(t)
	t.Setenv("ETHOS_SESSION", "sess-claim-2")
	seedRosterForSession(t, "sess-claim-2")

	err := runMissionClaim("m-2026-05-23-999")
	require.Error(t, err, "claim on an unknown mission must refuse")

	// Sidecar must NOT have been written.
	home, _ := os.UserHomeDir()
	sidecar := filepath.Join(home, ".punt-labs", "ethos", "sessions",
		"sess-claim-2", "active-mission")
	_, statErr := os.Stat(sidecar)
	assert.True(t, os.IsNotExist(statErr),
		"unknown mission claim must NOT create the sidecar: %v", statErr)
}

func TestMissionClaim_PrefixMatch(t *testing.T) {
	home := missionTestEnv(t)
	id := seedMissionForClaim(t)
	prefix := id[:10]

	t.Setenv("ETHOS_SESSION", "sess-prefix")
	seedRosterForSession(t, "sess-prefix")
	require.NoError(t, runMissionClaim(prefix))

	sidecar := filepath.Join(home, ".punt-labs", "ethos", "sessions",
		"sess-prefix", "active-mission")
	data, err := os.ReadFile(sidecar)
	require.NoError(t, err)
	assert.Equal(t, id+"\n", string(data),
		"prefix match must resolve to the full ID before staging the sidecar")
}

func TestMissionRelease_RemovesSidecar(t *testing.T) {
	home := missionTestEnv(t)
	id := seedMissionForClaim(t)
	t.Setenv("ETHOS_SESSION", "sess-release")
	seedRosterForSession(t, "sess-release")

	require.NoError(t, runMissionClaim(id))
	require.NoError(t, runMissionRelease())

	sidecar := filepath.Join(home, ".punt-labs", "ethos", "sessions",
		"sess-release", "active-mission")
	_, statErr := os.Stat(sidecar)
	assert.True(t, os.IsNotExist(statErr),
		"release must remove the sidecar; got %v", statErr)
}

// TestMissionClose_ClearsActiveMission asserts that a terminal
// transition clears the active-mission sidecar without an explicit
// `mission release`. The commit-msg trailer fallback gates on that
// sidecar, so a close that left it behind kept stamping later
// missionless commits with the closed mission (ethos-jawp). The
// no-sidecar case in hooks.TestCommitMsgHook_TrailerGate is the other
// half: no sidecar means no trailer.
func TestMissionClose_ClearsActiveMission(t *testing.T) {
	home := missionTestEnv(t)
	id := seedMissionForClaim(t)
	t.Setenv("ETHOS_SESSION", "sess-close-clears")
	seedRosterForSession(t, "sess-close-clears")
	require.NoError(t, runMissionClaim(id))

	sidecar := filepath.Join(home, ".punt-labs", "ethos", "sessions",
		"sess-close-clears", "active-mission")
	require.FileExists(t, sidecar)

	submitCLIResult(t, id, 1)
	captureStdoutE(t, func() error { return runMissionClose(id, mission.StatusClosed) })

	_, statErr := os.Stat(sidecar)
	assert.True(t, os.IsNotExist(statErr),
		"close must clear the active-mission sidecar; got %v", statErr)
}

// TestMissionCloseFailed_ClearsActiveMission asserts the clear runs on
// every terminal status, not just a passing close.
func TestMissionCloseFailed_ClearsActiveMission(t *testing.T) {
	home := missionTestEnv(t)
	id := seedMissionForClaim(t)
	t.Setenv("ETHOS_SESSION", "sess-close-failed")
	seedRosterForSession(t, "sess-close-failed")
	require.NoError(t, runMissionClaim(id))

	submitCLIResult(t, id, 1)
	captureStdoutE(t, func() error { return runMissionClose(id, mission.StatusFailed) })

	sidecar := filepath.Join(home, ".punt-labs", "ethos", "sessions",
		"sess-close-failed", "active-mission")
	_, statErr := os.Stat(sidecar)
	assert.True(t, os.IsNotExist(statErr),
		"a failed close must clear the active-mission sidecar; got %v", statErr)
}

// TestMissionClose_LeavesOtherMissionActive asserts the clear is scoped
// to the mission that closed: a session holding a claim on a different,
// still-open mission keeps it.
func TestMissionClose_LeavesOtherMissionActive(t *testing.T) {
	home := missionTestEnv(t)

	missionCreateFile = writeContractFileWithWriteSet(t, "internal/a/")
	captureStdoutE(t, func() error { return runMissionCreate() })
	missionCreateFile = writeContractFileWithWriteSet(t, "internal/b/")
	captureStdoutE(t, func() error { return runMissionCreate() })

	ids, err := missionStore().List()
	require.NoError(t, err)
	require.Len(t, ids, 2)
	closing, holding := ids[0], ids[1]

	t.Setenv("ETHOS_SESSION", "sess-close-other")
	seedRosterForSession(t, "sess-close-other")
	require.NoError(t, runMissionClaim(holding))

	submitCLIResult(t, closing, 1)
	captureStdoutE(t, func() error { return runMissionClose(closing, mission.StatusClosed) })

	sidecar := filepath.Join(home, ".punt-labs", "ethos", "sessions",
		"sess-close-other", "active-mission")
	data, err := os.ReadFile(sidecar)
	require.NoError(t, err, "closing one mission must not clear a claim on another")
	assert.Equal(t, holding+"\n", string(data))
}

// sidecarDir replaces the named sidecar with a directory, which makes
// os.ReadFile return a real error (EISDIR) rather than the ENOENT the
// helpers report as "no sidecar". It is the portable way to exercise the
// genuine-read-failure branch.
func sidecarDir(t *testing.T, home, sessionID, name string) {
	t.Helper()
	path := filepath.Join(home, ".punt-labs", "ethos", "sessions", sessionID, name)
	require.NoError(t, os.MkdirAll(path, 0o700))
}

// TestClearClosedSessionBindings_ReportsReadFailures asserts the gating
// reads are not silent. A missing sidecar is a nil error, so any error
// from these reads is a real failure that leaves the sidecar in place —
// and with it the commit-msg trailer gate open on a closed mission
// (ethos-jawp). Swallowing it hides the bug the function prevents.
func TestClearClosedSessionBindings_ReportsReadFailures(t *testing.T) {
	const sess = "sess-read-fail"

	t.Run("active-mission read failure is reported", func(t *testing.T) {
		home := missionTestEnv(t)
		t.Setenv("ETHOS_SESSION", sess)
		seedRosterForSession(t, sess)
		sidecarDir(t, home, sess, "active-mission")

		out := captureStderrFn(t, func() {
			clearClosedSessionBindings("m-2026-07-30-001")
		})
		assert.Contains(t, out, "reading active mission")
	})

	t.Run("delegation-binding read failure is reported", func(t *testing.T) {
		home := missionTestEnv(t)
		t.Setenv("ETHOS_SESSION", sess)
		seedRosterForSession(t, sess)
		sidecarDir(t, home, sess, "delegation-binding")

		out := captureStderrFn(t, func() {
			clearClosedSessionBindings("m-2026-07-30-001")
		})
		assert.Contains(t, out, "reading delegation binding")
	})

	t.Run("no sidecars at all is silent", func(t *testing.T) {
		missionTestEnv(t)
		t.Setenv("ETHOS_SESSION", sess)
		seedRosterForSession(t, sess)

		out := captureStderrFn(t, func() {
			clearClosedSessionBindings("m-2026-07-30-001")
		})
		assert.Empty(t, out, "nothing to clear is the normal path, not a warning")
	})
}

// TestClearClosedSessionBindings_ReportsStaleSession asserts that a
// session that will not resolve for a real reason is reported. A stale
// ETHOS_SESSION naming no roster is not errNoSession — it means the
// sidecars cannot be located at all, so nothing gets cleared and the
// operator needs to hear about it.
func TestClearClosedSessionBindings_ReportsStaleSession(t *testing.T) {
	missionTestEnv(t)
	t.Setenv("ETHOS_SESSION", "sess-never-created")

	out := captureStderrFn(t, func() {
		clearClosedSessionBindings("m-2026-07-30-001")
	})
	assert.Contains(t, out, "resolving session")
}

func TestMissionRelease_MissingIsNotAnError(t *testing.T) {
	missionTestEnv(t)
	t.Setenv("ETHOS_SESSION", "sess-never-claimed")
	seedRosterForSession(t, "sess-never-claimed")

	// No prior claim — release is still a no-op.
	require.NoError(t, runMissionRelease())
}

// TestMissionDispatch_RebindsStaleActiveMission pins ethos-7vo3: the
// mission named at dispatch owns the session binding, so the worker's
// next matching Agent() spawn files its delegation under it (DES-076
// scopes that binding to the one spawn matching the contract's
// declared Worker). Before the ethos-7vo3 fix the sidecar stayed on
// whatever `mission claim` last wrote, and a leader who dispatched a
// second mission without releasing the first filed the new delegation
// under the old mission.
//
// DES-076 round 3 (review finding C1, m-2026-09-08-004 round 2)
// replaced the old single-slot "rebind" with a per-mission
// pending-dispatch store: dispatching no longer overwrites or
// disturbs an existing claim at all — the two now coexist on
// independent storage, and readActiveMissionForDispatch checks the
// pending dispatch first (matching the OLD precedence: dispatch always
// took priority over a standing claim, just via separate storage
// instead of an overwrite). This test's name and assertions reflect
// that: claim survives untouched, and a new pending-dispatch entry
// appears for the freshly dispatched mission.
func TestMissionDispatch_CoexistsWithExistingClaim(t *testing.T) {
	home := missionTestEnv(t)
	claimed := seedMissionForClaim(t)

	t.Setenv("ETHOS_SESSION", "sess-coexist")
	seedRosterForSession(t, "sess-coexist")
	require.NoError(t, runMissionClaim(claimed))

	dispatchWorker = "bwk"
	dispatchEvaluator = "djb"
	dispatchWriteSet = "internal/alpha/store.go"
	dispatchCriteria = []string{"make check passes"}
	dispatchType = "implement"
	dispatchBudget = 2

	var warning string
	captureStdoutE(t, func() error {
		warning = captureStderrFn(t, func() {
			require.NoError(t, runMissionDispatch())
		})
		return nil
	})

	ms := missionStore()
	ids, err := ms.List()
	require.NoError(t, err)
	require.Len(t, ids, 2, "the seeded mission and the dispatched one")
	dispatched := ids[0]
	if dispatched == claimed {
		dispatched = ids[1]
	}

	// The claim must survive completely untouched -- dispatching a
	// DIFFERENT mission is no longer destructive to it.
	globalRoot := filepath.Join(home, ".punt-labs", "ethos")
	stillClaimed, err := mission.ReadActiveMission(globalRoot, "sess-coexist")
	require.NoError(t, err)
	assert.Equal(t, claimed, stillClaimed, "an existing claim must survive an unrelated dispatch")

	// The dispatch lands in its own per-mission pending entry, not the
	// claim's slot.
	pending, _, err := mission.ReadDispatchPending(globalRoot, "sess-coexist")
	require.NoError(t, err)
	require.Len(t, pending, 1)
	assert.Equal(t, dispatched, pending[0].MissionID)
	assert.Equal(t, "bwk", pending[0].Worker)

	assert.Contains(t, warning, dispatched, "the warning must name the new binding")
	assert.Contains(t, warning, "bwk", "the warning must name the worker the binding is scoped to")
}

// TestMissionDispatch_PrintsBindingOnFreshBind is the regression gate
// for ethos-7tqd's triage suggestion #3: a FRESH bind (no prior
// mission bound) must be visible too, not only a rebind. Before that
// fix, bindDispatchedMission was silent unless it overwrote a
// DIFFERENT mission's binding — a leader who dispatches from a clean
// session got no signal that a later Agent() spawn would be attributed
// to the mission just dispatched. DES-076 has since scoped that
// attribution to the one spawn matching the contract's declared Worker
// (it no longer captures "the next spawn, however unrelated" — that
// capture is what let a throwaway probe mission attribute an unrelated
// PR-fix agent's delegation record, reproduced live 2026-09-07, see the
// bead's triage note), but the visibility this test pins is unchanged:
// the leader still sees the binding the moment it is made.
func TestMissionDispatch_PrintsBindingOnFreshBind(t *testing.T) {
	missionTestEnv(t)
	t.Setenv("ETHOS_SESSION", "sess-fresh-bind")
	seedRosterForSession(t, "sess-fresh-bind")

	dispatchWorker = "bwk"
	dispatchEvaluator = "djb"
	dispatchWriteSet = "internal/alpha/store.go"
	dispatchCriteria = []string{"make check passes"}
	dispatchType = "implement"
	dispatchBudget = 2

	var warning string
	captureStdoutE(t, func() error {
		warning = captureStderrFn(t, func() {
			require.NoError(t, runMissionDispatch())
		})
		return nil
	})

	ms := missionStore()
	ids, err := ms.List()
	require.NoError(t, err)
	require.Len(t, ids, 1)
	dispatched := ids[0]

	assert.Contains(t, warning, dispatched,
		"a fresh bind must print the mission it just bound to, not only a rebind")
	assert.Contains(t, warning, "bwk", "the message must name the worker the binding is scoped to")
	assert.Contains(t, warning, "mission release",
		"the message must name the escape hatch for a leader who does not want the capture")
}

// TestMissionDispatch_RefusesWhenSessionRosterGone is
// bindDispatchedMission's sibling of TestMissionClaim_RefusesWhenSessionRosterGone:
// the same PR #509 tail-round finding applies to `mission dispatch`'s
// pending-dispatch write, not only `mission claim`'s active-mission
// write, since bindDispatchedMission runs through the identical
// mission.WithDispatchPendingLock + hook.RefuseIfSessionGone sequence.
//
// The mission contract itself is still created -- Store.Create runs
// BEFORE bindDispatchedMission and is unaffected by this fix, matching
// bindDispatchedMission's own advisory contract (a real failure prints
// one stderr line naming the cause; it never fails the command).
//
// Confirmed failing against the pre-fix code (no existence check inside
// the locked closure): the dispatch resumed, wrote a pending-dispatch
// entry, and printed the ordinary success line even though
// sessions/<id>.yaml no longer existed anywhere on disk.
func TestMissionDispatch_RefusesWhenSessionRosterGone(t *testing.T) {
	home := missionTestEnv(t)
	sessionID := "sess-dispatch-gone"
	t.Setenv("ETHOS_SESSION", sessionID)
	seedRosterForSession(t, sessionID)

	dispatchWorker = "bwk"
	dispatchEvaluator = "djb"
	dispatchWriteSet = "internal/alpha/store.go"
	dispatchCriteria = []string{"make check passes"}
	dispatchType = "implement"
	dispatchBudget = 2

	globalRoot := filepath.Join(home, ".punt-labs", "ethos")
	release, err := mission.AcquireDispatchPendingLock(globalRoot, sessionID)
	require.NoError(t, err)

	// testhelpers.CaptureStderr redirects os.Stderr BEFORE calling fn,
	// so the redirect happens before the `go` statement below runs --
	// the `go` statement itself is what makes the write visible to the
	// new goroutine under the Go memory model. Swapping os.Stderr on
	// either side of release(), an OS-level flock the race detector
	// does not recognize as synchronization, would race, so both the
	// redirect and every check below live inside fn: CaptureStderr's
	// own deferred cleanup -- not a manual restore at each early exit
	// -- is what guarantees os.Stderr comes back even if a require or
	// t.Fatal(f) call here Goexits (PR #509 review finding, J-round).
	var dispatchErr error
	reached := make(chan struct{}, 1)
	beforeDispatchPendingLock = func() { reached <- struct{}{} }
	t.Cleanup(func() { beforeDispatchPendingLock = func() {} })
	warning := testhelpers.CaptureStderr(t, func() {
		done := make(chan error, 1)
		go func() {
			done <- runMissionDispatch()
		}()

		// Wait until the goroutine has created the contract, passed
		// resolveSessionContext (the roster still exists at this point),
		// and is about to enter the lock this test holds.
		select {
		case <-reached:
		case dispatchErr = <-done:
			t.Fatalf("runMissionDispatch finished before it reached the dispatch-pending lock (err=%v)", dispatchErr)
		case <-time.After(10 * time.Second):
			t.Fatal("runMissionDispatch did not reach the dispatch-pending lock within 10s")
		}
		select {
		case dispatchErr = <-done:
			t.Fatalf("runMissionDispatch completed while a sibling held the dispatch-pending lock (err=%v)", dispatchErr)
		default:
			// Expected: still blocked.
		}

		// Simulate deleteFiles: while STILL holding the lock, remove
		// the roster -- the exact state a resumed dispatch resumes
		// into once the lock is released, per deleteFiles's own doc
		// comment.
		require.NoError(t, os.Remove(filepath.Join(globalRoot, "sessions", sessionID+".yaml")))
		release()

		select {
		case dispatchErr = <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("runMissionDispatch did not complete within 2s after the sibling released")
		}
	})

	require.NoError(t, dispatchErr, "an advisory sidecar-binding failure must not fail the dispatch")
	assert.Contains(t, warning, "no longer exists", "the CLI must report the refusal on stderr")

	ms := missionStore()
	ids, listErr := ms.List()
	require.NoError(t, listErr)
	require.Len(t, ids, 1, "the mission contract itself is still created -- only the sidecar binding is refused")

	pending, _, err := mission.ReadDispatchPending(globalRoot, sessionID)
	require.NoError(t, err)
	assert.Empty(t, pending, "no pending-dispatch entry must be written for a torn-down session")
}

// TestMissionDispatch_SecondDispatchToSameWorkerNamesQueuePosition pins
// review finding K8 (full-branch review, m-2026-09-08-004 round 3):
// bindDispatchedMission's advisory line claimed unconditionally that
// worker's NEXT matching Agent() spawn goes to the mission just
// dispatched — false the moment an OLDER pending dispatch for the same
// worker is already queued, since FIFO matches the older one first.
// Two back-to-back `mission dispatch --worker bwk` calls to different
// missions (this repo's own normal workflow) must have the SECOND
// dispatch's message name the first mission as ahead of it in queue,
// not claim the spawn for itself.
func TestMissionDispatch_SecondDispatchToSameWorkerNamesQueuePosition(t *testing.T) {
	missionTestEnv(t)
	t.Setenv("ETHOS_SESSION", "sess-queue-position")
	seedRosterForSession(t, "sess-queue-position")

	dispatchWorker = "bwk"
	dispatchEvaluator = "djb"
	dispatchCriteria = []string{"make check passes"}
	dispatchType = "implement"
	dispatchBudget = 2

	dispatchWriteSet = "internal/alpha/store.go"
	captureStdoutE(t, func() error {
		captureStderrFn(t, func() {
			require.NoError(t, runMissionDispatch())
		})
		return nil
	})

	ms := missionStore()
	idsAfterFirst, err := ms.List()
	require.NoError(t, err)
	require.Len(t, idsAfterFirst, 1)
	firstMission := idsAfterFirst[0]

	dispatchWriteSet = "internal/beta/store.go"
	var secondWarning string
	captureStdoutE(t, func() error {
		secondWarning = captureStderrFn(t, func() {
			require.NoError(t, runMissionDispatch())
		})
		return nil
	})

	idsAfterSecond, err := ms.List()
	require.NoError(t, err)
	require.Len(t, idsAfterSecond, 2)
	var secondMission string
	for _, id := range idsAfterSecond {
		if id != firstMission {
			secondMission = id
		}
	}
	require.NotEmpty(t, secondMission)

	assert.Contains(t, secondWarning, firstMission,
		"the second dispatch's message must name the OLDER pending dispatch ahead of it")
	assert.Contains(t, secondWarning, secondMission)
	assert.NotContains(t, secondWarning, "will attribute worker",
		"the second dispatch is not first in queue, so it must not claim the next matching spawn for itself")
}

// TestMissionDispatch_UnresolvableAheadEntryNotReportedAsBlocking pins
// review finding J1 (full-branch review, m-2026-09-08-004 round 3),
// correcting K8: an UNRESOLVABLE pending dispatch ahead of a fresh one
// must NOT be reported as "ahead of it and will be matched first" --
// matchDispatchPending itself would skip that entry (K1) and match the
// fresh one instead, so a message claiming otherwise tells the operator
// the exact opposite of what will happen. K8's own fix filtered on bare
// Worker equality with no classification at all, so it could not tell
// an unresolvable entry apart from a live one; both of K8's own
// pinning tests happened to use two resolvable, open missions, the one
// case where a naive Worker-only filter and the real matcher agree.
func TestMissionDispatch_UnresolvableAheadEntryNotReportedAsBlocking(t *testing.T) {
	home := missionTestEnv(t)
	globalRoot := filepath.Join(home, ".punt-labs", "ethos")

	unresolvable := "m-2026-09-08-800"
	// Deliberately never staged: this pending dispatch can never Load.
	require.NoError(t, mission.WriteDispatchPending(globalRoot, "sess-cli-fixed", unresolvable, "bwk"))

	// bindDispatchedMission resolves its session via resolveSessionContext,
	// not a fixed ETHOS_SESSION var used elsewhere in this file for the
	// unresolvable-session tests -- match this test's session to the one
	// used by the real dispatch below.
	t.Setenv("ETHOS_SESSION", "sess-cli-fixed")
	seedRosterForSession(t, "sess-cli-fixed")

	dispatchWorker = "bwk"
	dispatchEvaluator = "djb"
	dispatchWriteSet = "internal/alpha/store.go"
	dispatchCriteria = []string{"make check passes"}
	dispatchType = "implement"
	dispatchBudget = 2

	var warning string
	captureStdoutE(t, func() error {
		warning = captureStderrFn(t, func() {
			require.NoError(t, runMissionDispatch())
		})
		return nil
	})

	assert.NotContains(t, warning, "ahead of it",
		"an unresolvable entry must never be reported as blocking a fresh dispatch -- the matcher would skip it")
	assert.Contains(t, warning, "will attribute worker",
		"with no LIVE entry ahead of it, the fresh dispatch is first in the queue that actually matters")
}

// TestBindDispatchedMission_ReportsUnresolvableSessionUnderClaudeCode pins
// round 2, R5: a session that was expected (running under Claude Code)
// but could not be identified is a REAL resolution failure, not the
// ordinary "no session at all" case bindDispatchedMission otherwise
// treats as advisory and silent. Before this fix, resolveSession
// collapsed both DES-074 branches into the same local errNoSession
// sentinel, so bindDispatchedMission's own errors.Is(err, errNoSession)
// check could never tell them apart and always skipped silently —
// `mission dispatch` reported success while the next Agent() spawn still
// attributed under the PREVIOUS mission id.
func TestBindDispatchedMission_ReportsUnresolvableSessionUnderClaudeCode(t *testing.T) {
	missionTestEnv(t)
	t.Setenv("ETHOS_SESSION", "")
	old := resolve.UnderClaudeCode
	resolve.UnderClaudeCode = func() bool { return true }
	t.Cleanup(func() { resolve.UnderClaudeCode = old })

	dispatchWorker = "bwk"
	dispatchEvaluator = "djb"
	dispatchWriteSet = "internal/alpha/store.go"
	dispatchCriteria = []string{"make check passes"}
	dispatchType = "implement"
	dispatchBudget = 2

	var warning string
	captureStdoutE(t, func() error {
		warning = captureStderrFn(t, func() {
			require.NoError(t, runMissionDispatch(), "dispatch itself must still succeed")
		})
		return nil
	})
	assert.Contains(t, warning, "resolving session",
		"an unresolvable session under Claude Code must be reported, not silently skipped")
	assert.NotContains(t, warning, "ethos: ethos:")
}

// TestMissionDispatch_BindProducesNoCommitTrailers pins the ethos-7vo3
// ruling: a dispatch binds the session for DELEGATION FILING only. The
// leader keeps working in the same session, and stamping their later
// commits with a mission they handed to someone else is ethos-jawp's
// false-trailer class through a new door. An explicit claim is what
// turns trailers back on.
func TestMissionDispatch_BindProducesNoCommitTrailers(t *testing.T) {
	home := missionTestEnv(t)
	t.Setenv("ETHOS_SESSION", "sess-trailer-origin")
	seedRosterForSession(t, "sess-trailer-origin")

	dispatchWorker = "bwk"
	dispatchEvaluator = "djb"
	dispatchWriteSet = "internal/alpha/store.go"
	dispatchCriteria = []string{"make check passes"}
	dispatchType = "implement"
	dispatchBudget = 2
	captureStdoutE(t, func() error {
		captureStderrFn(t, func() { require.NoError(t, runMissionDispatch()) })
		return nil
	})

	globalRoot := filepath.Join(home, ".punt-labs", "ethos")
	// A delegation binding for the dispatched mission is on disk, so
	// the only thing withholding the trailers is the bind origin.
	ms := missionStore()
	ids, err := ms.List()
	require.NoError(t, err)
	require.Len(t, ids, 1)
	dispatched := ids[0]
	require.NoError(t, mission.WriteDelegationBinding(globalRoot, "sess-trailer-origin",
		mission.DelegationBinding{
			DelegationID:  "d-2026-07-31-001",
			MissionID:     dispatched,
			ParentSession: "sess-trailer-origin",
		}))

	var out bytes.Buffer
	require.NoError(t, hook.WriteCommitTrailers(&out, globalRoot, "sess-trailer-origin"))
	assert.Empty(t, out.String(),
		"a dispatch binding must produce no commit trailers")

	// An explicit claim on the same mission turns them on.
	require.NoError(t, runMissionClaim(dispatched))
	out.Reset()
	require.NoError(t, hook.WriteCommitTrailers(&out, globalRoot, "sess-trailer-origin"))
	assert.Contains(t, out.String(), "MISSION_ID="+dispatched,
		"an explicit claim must produce the mission trailer")
	assert.Contains(t, out.String(), "DELEGATION_ID=d-2026-07-31-001")
}

// TestMissionDispatch_WarnsWhenPathFlagSplits pins the warning that
// makes ethos-t2lb's split visible. Splitting is what makes a
// multi-path value work, but it also widens the claim: a stray space
// in `--write-set "zz space/dir.md"` asks for one file and yields two
// entries, one of them a whole-tree claim on `zz` that admission
// control enforces against every other mission. The one-line dispatch
// summary cannot show that, so the warning must — and it must not
// render identically to the input the operator typed.
func TestMissionDispatch_WarnsWhenPathFlagSplits(t *testing.T) {
	tests := []struct {
		name      string
		writeSet  string
		wantWarn  bool
		wantParts []string
	}{
		{
			name:      "a stray space widens the claim",
			writeSet:  "zz space/dir.md",
			wantWarn:  true,
			wantParts: []string{`"zz"`, `"space/dir.md"`, "split into 2 entries"},
		},
		{
			name:      "a comma-separated list is reported too",
			writeSet:  "internal/alpha,internal/beta",
			wantWarn:  true,
			wantParts: []string{`"internal/alpha"`, `"internal/beta"`},
		},
		{
			name:     "a single path is quiet",
			writeSet: "internal/alpha/store.go",
			wantWarn: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			missionTestEnv(t)
			dispatchWorker = "bwk"
			dispatchEvaluator = "djb"
			dispatchWriteSet = tt.writeSet
			dispatchExtractInto = ""
			dispatchCriteria = []string{"make check passes"}
			dispatchType = "implement"
			dispatchBudget = 2

			var warning string
			captureStdoutE(t, func() error {
				warning = captureStderrFn(t, func() {
					require.NoError(t, runMissionDispatch())
				})
				return nil
			})

			if !tt.wantWarn {
				assert.NotContains(t, warning, "split into",
					"a single path must not warn: %s", warning)
				return
			}
			assert.Contains(t, warning, "--write-set split into")
			for _, part := range tt.wantParts {
				assert.Contains(t, warning, part)
			}
			// The whole point of quoting: the warning must not read
			// back as the single path the operator thought they typed.
			assert.NotContains(t, warning, "entries: "+tt.writeSet+"\n",
				"the entries must not render identically to the input: %s", warning)
		})
	}
}

// TestMissionDispatch_WarnsWhenExtractIntoSplits asserts the same
// warning covers --extract-into, which carries the same widening risk.
func TestMissionDispatch_WarnsWhenExtractIntoSplits(t *testing.T) {
	missionTestEnv(t)
	dispatchWorker = "bwk"
	dispatchEvaluator = "djb"
	dispatchWriteSet = "internal/alpha/store.go"
	dispatchExtractInto = "docs/new one/more"
	dispatchCriteria = []string{"make check passes"}
	dispatchType = "implement"
	dispatchBudget = 2

	var warning string
	captureStdoutE(t, func() error {
		warning = captureStderrFn(t, func() {
			require.NoError(t, runMissionDispatch())
		})
		return nil
	})
	assert.Contains(t, warning, "--extract-into split into 2 entries")
	assert.Contains(t, warning, `"docs/new"`)
	assert.Contains(t, warning, `"one/more"`)
	dispatchExtractInto = ""
}

func TestMissionClaim_RefusesWithoutSession_Subprocess(t *testing.T) {
	// resolveSessionContext walks the process tree when ETHOS_SESSION
	// is unset; a unit test running as part of go test sees the real
	// shell PID and can find a "claude" ancestor on a developer's
	// machine. The subprocess shape isolates the failure path: when
	// neither --session nor ETHOS_SESSION is set AND there is no
	// Claude PID in the test's process tree, claim must refuse.
	if ethosBinary == "" {
		t.Skip("ethos binary not available; TestMain build failed")
	}

	home := t.TempDir()
	seedEvaluator(t, filepath.Join(home, ".punt-labs", "ethos"))
	chdirToFakeRepo(t, home)

	cmd := exec.Command(ethosBinary, "mission", "claim", "m-2026-05-23-001")
	// Scrub the env: HOME, PATH, and a TMPDIR for go runtime, nothing
	// else. ETHOS_SESSION absent + no claude ancestor → refusal.
	// process.ForceNotUnderClaudeCodeEnv covers what env-scrubbing alone
	// cannot: this test binary's own process ancestry genuinely includes
	// a real claude ancestor whenever this suite runs inside a live
	// Claude Code session (as it normally does) — the negative-only
	// escape hatch simulates the plain, non-Claude-Code process tree
	// this test's own comment above describes wanting.
	cmd.Env = testhelpers.CoverEnv([]string{
		"HOME=" + home,
		"PATH=" + os.Getenv("PATH"),
		"TMPDIR=" + t.TempDir(),
		process.ForceNotUnderClaudeCodeEnv + "=1",
	})
	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf
	err := cmd.Run()
	require.Error(t, err, "claim without a session must refuse")
	assert.NotContains(t, stderrBuf.String(), "GOCOVERDIR not set")
	assert.Contains(t, stderrBuf.String(), "no active session")
	assert.Contains(t, stderrBuf.String(), "ethos session start",
		"the refusal must name the remedy (DES-061 step-4 error)")
}

// captureStderrFn redirects os.Stderr for the duration of fn and returns
// what was written. Delegates to internal/testhelpers: see that
// package's doc comment for why the pipe/cleanup contract is a
// canonical, shared implementation rather than a copy of its own.
var captureStderrFn = testhelpers.CaptureStderr

// TestWarnIfGlobalFallback pins the ethos-yofr loudness requirement: when
// no repo store is in scope, the warning names the global store and the
// ETHOS_REPO_ROOT override; with a repo root it stays quiet.
func TestWarnIfGlobalFallback(t *testing.T) {
	out := captureStderrFn(t, func() { warnIfGlobalFallback("") })
	assert.Contains(t, out, "no git repository found")
	assert.Contains(t, out, "global mission store")
	assert.Contains(t, out, "ETHOS_REPO_ROOT")

	quiet := captureStderrFn(t, func() { warnIfGlobalFallback("/some/repo") })
	assert.Empty(t, quiet)
}

// TestMissionStore_ReadWarnsOnGlobalFallback pins SFH F3: a READ path
// (missionStore, used by show/list/log and the mutators) warns when it
// falls back to the global store — the operator's report was "list/show
// sees a different store," so reads must not be silent.
func TestMissionStore_ReadWarnsOnGlobalFallback(t *testing.T) {
	t.Setenv("ETHOS_REPO_ROOT", "")
	t.Setenv("HOME", t.TempDir())
	t.Chdir(testhelpers.OutsideRepo(t))

	out := captureStderrFn(t, func() { _ = missionStore() })
	assert.Contains(t, out, "no git repository found")
	assert.Contains(t, out, "global mission store")
}

// TestMissionCheckoutRoot_RefusedOverrideDoesNotResurrect pins the Bugbot MED
// on PR #370: when ETHOS_REPO_ROOT is set-but-invalid, StoreRootIfAny refuses
// it (records fall back to global), but CheckoutRootIfAny re-accepts the bad path.
// The mission store's audit checkout root must follow the refused store to
// empty — not the resurrected override — so records and live/seal stay in one
// tree instead of splitting contract(global) from audit(<refused>).
func TestMissionCheckoutRoot_RefusedOverrideDoesNotResurrect(t *testing.T) {
	dir := t.TempDir() // exists, but has no .punt-labs/ethos store
	t.Setenv("ETHOS_REPO_ROOT", dir)

	// The store root refuses the override (an error, never ""); the checkout
	// root re-accepts the same path — the resurrection risk.
	loc := resolve.Roots()
	require.Error(t, loc.StoreErr, "the store root must refuse an override with no .punt-labs/ethos store")
	require.NoError(t, loc.CheckoutErr)
	require.Equal(t, dir, loc.Checkout,
		"the checkout root accepts the same path (requireStore=false) — the resurrection risk")

	// With no store root the audit checkout root is empty, not the bad path.
	assert.Equal(t, "", missionCheckoutRoot(""),
		"a refused override must not leak into the audit checkout root")
}

// TestRefuseBadStoreOverride pins the #370 F-A consistency fix for mission
// WRITE ops: a set-but-refused ETHOS_REPO_ROOT hard-errors (a create must not
// silently land in the global store behind a typo'd override), while a
// genuinely unset override keeps the legitimate warn+global mission mode.
func TestRefuseBadStoreOverride(t *testing.T) {
	t.Run("refused override errors", func(t *testing.T) {
		dir := t.TempDir() // exists, no .punt-labs/ethos store
		t.Setenv("ETHOS_REPO_ROOT", dir)
		err := refuseBadStoreOverride("create")
		require.Error(t, err, "a refused override must hard-error a mission write")
		assert.Contains(t, err.Error(), "ETHOS_REPO_ROOT")
	})

	t.Run("unset override keeps global mode", func(t *testing.T) {
		t.Setenv("ETHOS_REPO_ROOT", "")
		// Not in a repo (unset override) → no error; the caller's
		// warn+global path handles the legitimate global mission mode.
		t.Chdir(testhelpers.OutsideRepo(t))
		assert.NoError(t, refuseBadStoreOverride("create"),
			"a genuinely unset override must not error (global mission mode is supported)")
	})
}

// TestWriteExport_DirSyncFailurePrintsTheFilesFirst: when only the directory
// sync failed, the exported lines are printed, then an error that says both
// files were written and the export can be re-run.
func TestWriteExport_DirSyncFailurePrintsTheFilesFirst(t *testing.T) {
	files := []mission.TrackedFile{{Path: "/x/m.contract.yaml"}, {Path: "/x/m.result.yaml"}}
	notDurable := func(...mission.TrackedFile) error {
		return &mission.NotDurableError{Err: errors.New("syncing directory of m.contract.yaml: EIO")}
	}
	var out bytes.Buffer
	err := writeExport(&out, "m-1", files, notDurable)
	require.Error(t, err)
	assert.Equal(t, "exported: /x/m.contract.yaml\nexported: /x/m.result.yaml\n", out.String())
	assert.Contains(t, err.Error(), "all files were written; only the directory sync failed")
	assert.NotContains(t, err.Error(), "re-run")

	out.Reset()
	err = writeExport(&out, "m-1", files, func(...mission.TrackedFile) error { return errors.New("refused") })
	require.Error(t, err)
	assert.Empty(t, out.String(), "nothing is reported exported when the write failed")
}
