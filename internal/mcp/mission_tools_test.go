package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/punt-labs/ethos/v4/internal/attribute"
	"github.com/punt-labs/ethos/v4/internal/identity"
	"github.com/punt-labs/ethos/v4/internal/mission"
	"github.com/punt-labs/ethos/v4/internal/resolve"
	"github.com/punt-labs/ethos/v4/internal/role"
	"github.com/punt-labs/ethos/v4/internal/session"
	"github.com/punt-labs/ethos/v4/internal/team"
	"github.com/punt-labs/ethos/v4/internal/testhelpers"

	mcplib "github.com/mark3labs/mcp-go/mcp"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// captureStderr runs fn with os.Stderr redirected to a pipe and returns
// the captured output. Delegates to internal/testhelpers: see that
// package's doc comment for why the pipe/cleanup contract is a
// canonical, shared implementation rather than a copy of its own.
var captureStderr = testhelpers.CaptureStderr

// validContractYAML is a minimal valid contract body the MCP create
// handler accepts. It omits server-controlled fields (mission_id,
// status, timestamps) which the handler fills in.
const validContractYAML = `leader: claude
worker: bwk
evaluator:
  handle: djb
inputs:
  bead: ethos-07m.5
write_set:
  - internal/mission/
success_criteria:
  - make check passes
budget:
  rounds: 3
  reflection_after_each: true
`

// contractYAMLWithWriteSet returns a valid contract body with a custom
// write_set entry. Tests that create more than one mission in the same
// store must use disjoint write_sets to bypass the Phase 3.2
// cross-mission conflict check.
func contractYAMLWithWriteSet(path string) string {
	return `leader: claude
worker: bwk
evaluator:
  handle: djb
inputs:
  bead: ethos-07m.5
write_set:
  - ` + path + `
success_criteria:
  - make check passes
budget:
  rounds: 3
  reflection_after_each: true
`
}

func testRepoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	return root
}

func testHandlerWithMissions(t *testing.T) *Handler {
	t.Helper()
	dir := t.TempDir()
	s := identity.NewStore(dir)
	root := s.Root()
	// Deliberately single-tree: mission.NewStore(root), no repoRoot.
	// Most tests in this file poke the on-disk layout directly
	// (h.missionStore.Root(), h.missionStore.ContractPath(id)) and
	// assume the legacy flat <root>/missions/<id>.{yaml,jsonl} shape;
	// wiring a repoRoot here would flip Store.Create onto the DES-054
	// two-tree layout (<repoRoot>/.punt-labs/ethos/missions/<id>/...)
	// and break every one of those.
	//
	// The Abandon tests that need the delegations/ gate active (which
	// requires a non-empty repoRoot — see the comment on that check in
	// internal/mission/store.go) wire one directly on h.missionStore,
	// scoped to just the Abandon call, and reset it to "" immediately
	// after. Wiring repoRoot for the whole fixture — even via
	// NewStore(root).WithRepoRoot(x), which leaves the two-tree layout
	// inactive — makes every Create call through this fixture reach
	// Store.withCreateLock's repoCreateLockPath with a non-empty
	// repoRoot but an empty repoMissionsDir(), so it joins onto a bare
	// ".create.lock" that resolves against the test binary's CWD
	// instead of any temp dir (ethos-qs0v: leaked
	// internal/mcp/.create.lock into the source tree on every `go
	// test` run).
	ms := mission.NewStore(root)

	// Phase 3.3 (DES-033) requires the evaluator handle to resolve to
	// real identity content at create time so the contract's evaluator
	// hash is non-empty. Seed the canonical `djb` identity that every
	// test contract names as evaluator. The personality and writing
	// style files exist with placeholder content; the hash function
	// only requires that resolution succeed.
	personalities := attribute.NewStore(root, attribute.Personalities)
	require.NoError(t, personalities.Save(&attribute.Attribute{
		Slug:    "bernstein",
		Content: "# Bernstein\n\nFrozen-evaluator placeholder.\n",
	}))
	writingStyles := attribute.NewStore(root, attribute.WritingStyles)
	require.NoError(t, writingStyles.Save(&attribute.Attribute{
		Slug:    "bernstein-prose",
		Content: "# Bernstein Prose\n\nPlaceholder.\n",
	}))
	talents := attribute.NewStore(root, attribute.Talents)
	require.NoError(t, talents.Save(&attribute.Attribute{
		Slug:    "security",
		Content: "# Security\n",
	}))
	require.NoError(t, s.Save(&identity.Identity{
		Name:         "Dan B",
		Handle:       "djb",
		Kind:         "agent",
		Personality:  "bernstein",
		WritingStyle: "bernstein-prose",
		Talents:      []string{"security"},
	}))

	// Role and team stores are wired even though no team binds djb to
	// a role in these fixtures — the MCP handler's mission create path
	// calls NewLiveHashSources which rejects nil role/team stores. A
	// handler built without the full set cannot create missions. This
	// is the Phase 3.3 parity invariant: MCP and CLI must produce
	// identical hashes for the same evaluator, which requires both
	// sides to wire the same stores.
	rs := role.NewLayeredStore("", root)
	ts := team.NewLayeredStore("", root)

	return NewHandlerWithOptions(s,
		talents,
		personalities,
		writingStyles,
		WithRoleStore(rs),
		WithTeamStore(ts),
		WithMissionStore(ms),
	)
}

// testHandlerWithSessions is testHandlerWithMissions plus a session
// store. The sidecar cleanup on close is a no-op without one, so the
// tests that exercise it need the wiring `ethos serve` does.
//
// Rooted at the CURRENT $HOME (os.UserHomeDir()), not an unrelated
// t.TempDir() -- matching cmd/ethos/serve.go's real wiring
// (mcp.WithSessionStore(sessionStore()), where sessionStore() also
// roots at $HOME/.punt-labs/ethos) and every test's own globalRoot
// computation (filepath.Join(home, ".punt-labs", "ethos") after
// t.Setenv("HOME", home)). Before this fix the session store and
// globalRoot pointed at two UNRELATED directories -- invisible only
// because nothing on the create path ever consulted the session
// store's own roster, the exact "papering over the mismatch" shape
// review finding J5 (DES-076) already named once for the sibling
// hook-package test fixture. hook.RefuseIfSessionGone (PR #509 tail)
// now reads h.sessionStore.Load(sessionID) before every mission
// sidecar write, which requires this store to see the SAME roster the
// test itself wrote via seedSessionRoster below.
func testHandlerWithSessions(t *testing.T) *Handler {
	t.Helper()
	h := testHandlerWithMissions(t)
	home, err := os.UserHomeDir()
	require.NoError(t, err)
	WithSessionStore(session.NewStore(filepath.Join(home, ".punt-labs", "ethos")))(h)
	return h
}

// seedSessionRoster creates a minimal roster for sessionID in ss so
// hook.RefuseIfSessionGone's existence check (PR #509 tail) finds a
// live session rather than refusing every mission-sidecar write as
// if the session had already ended. Mirrors cmd/ethos/mission_test.go's
// seedRosterForSession.
func seedSessionRoster(t *testing.T, ss *session.Store, sessionID string) {
	t.Helper()
	require.NoError(t, ss.Create(sessionID,
		session.Participant{AgentID: "jim", Persona: "jim"},
		session.Participant{AgentID: "claude", Persona: "claude", Parent: "jim"},
		"", "",
	))
}

func TestHandleMission_NoStoreConfigured(t *testing.T) {
	dir := t.TempDir()
	s := identity.NewStore(dir)
	root := s.Root()
	h := NewHandlerWithOptions(s,
		attribute.NewStore(root, attribute.Talents),
		attribute.NewStore(root, attribute.Personalities),
		attribute.NewStore(root, attribute.WritingStyles),
	)
	result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method": "list",
	}))
	require.NoError(t, err)
	assert.True(t, result.IsError)
	assert.Contains(t, resultText(t, result), "mission store not configured")
}

func TestHandleMission_Create(t *testing.T) {
	h := testHandlerWithMissions(t)

	result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":   "create",
		"contract": validContractYAML,
	}))
	require.NoError(t, err)
	assert.False(t, result.IsError)

	var c mission.Contract
	require.NoError(t, json.Unmarshal([]byte(resultText(t, result)), &c))
	assert.NotEmpty(t, c.MissionID)
	assert.Equal(t, mission.StatusOpen, c.Status)
	assert.Equal(t, "claude", c.Leader)
	assert.Equal(t, "bwk", c.Worker)
	assert.Equal(t, "djb", c.Evaluator.Handle)
}

// TestHandleMission_CreateWarnsOnBead proves ethos-c0yp for the MCP
// surface: a contract submitted with the deprecated inputs.bead field
// still emits the DES-049 deprecation warning on stderr.
func TestHandleMission_CreateWarnsOnBead(t *testing.T) {
	h := testHandlerWithMissions(t)

	out := captureStderr(t, func() {
		result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
			"method":   "create",
			"contract": validContractYAML, // uses inputs.bead: ethos-07m.5
		}))
		require.NoError(t, err)
		require.False(t, result.IsError, "create must succeed: %s", resultText(t, result))
	})
	assert.Contains(t, out, "deprecation warning")
	assert.Contains(t, out, "inputs.bead")
	assert.Contains(t, out, "ethos-07m.5")
}

// TestHandleMission_CreateBindsActiveMission asserts ethos-5jsf: the
// MCP create surface rebinds the session's active-mission sidecar the
// instant a fresh mission is minted, mirroring the CLI's
// bindDispatchedMission (cmd/ethos/mission.go:2023). Before this fix
// handleCreateMission ended at Store.Create with no sidecar write, so
// a resumed Agent() spawn in the same session still wrote its
// delegation under whatever mission the sidecar happened to name a
// moment ago — d-040's exact pattern, reachable through the MCP
// surface even after facet 2's dispatchTierB status re-check ships
// (docs/design-delegation-lifecycle.md, "ethos-5jsf — same root-cause
// family, and a real dependency").
func TestHandleMission_CreateBindsActiveMission(t *testing.T) {
	const sess = "sess-mcp-create-bind"
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ETHOS_SESSION", sess)

	h := testHandlerWithSessions(t)
	seedSessionRoster(t, h.sessionStore, sess)
	globalRoot := filepath.Join(home, ".punt-labs", "ethos")

	result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":   "create",
		"contract": validContractYAML,
	}))
	require.NoError(t, err)
	require.False(t, result.IsError, "create must succeed: %s", resultText(t, result))

	var c mission.Contract
	require.NoError(t, json.Unmarshal([]byte(resultText(t, result)), &c))
	require.NotEmpty(t, c.MissionID)

	// DES-076 round 3: create writes a per-mission pending-dispatch
	// entry, not the shared active-mission slot -- the create-time
	// binding must never turn on commit trailers (unaffected by round
	// 3: a pending dispatch was never eligible for trailers even before
	// this change), and must not collide with a DIFFERENT mission's own
	// pending dispatch.
	pending, _, err := mission.ReadDispatchPending(globalRoot, sess)
	require.NoError(t, err)
	require.Len(t, pending, 1, "handleCreateMission must write a pending-dispatch entry just like the CLI does")
	assert.Equal(t, c.MissionID, pending[0].MissionID)
	assert.Equal(t, c.Worker, pending[0].Worker)

	claimed, err := mission.ReadActiveMission(globalRoot, sess)
	require.NoError(t, err)
	assert.Empty(t, claimed, "create must never touch the claim slot")
}

// TestHandleMission_CreateFreshBindNamesWorker is review finding F1 on
// m-2026-09-08-003: before this fix, the MCP create surface emitted no
// warning at all on a fresh (non-rebind) bind, unlike the CLI's
// bindDispatchedMission, which prints the binding unconditionally and
// names the worker it is scoped to (ethos-7tqd triage suggestion #3).
// An MCP-driven leader had no way to learn the binding existed, let
// alone that DES-076 scopes it to one specific worker's next spawn.
func TestHandleMission_CreateFreshBindNamesWorker(t *testing.T) {
	const sess = "sess-mcp-create-fresh-bind"
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ETHOS_SESSION", sess)

	h := testHandlerWithSessions(t)
	seedSessionRoster(t, h.sessionStore, sess)

	result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":   "create",
		"contract": validContractYAML, // worker: bwk
	}))
	require.NoError(t, err)
	require.False(t, result.IsError, "create must succeed: %s", resultText(t, result))

	var payload map[string]any
	require.NoError(t, json.Unmarshal([]byte(resultText(t, result)), &payload))
	missionID, _ := payload["mission_id"].(string)
	require.NotEmpty(t, missionID)

	warnings, ok := payload["warnings"].([]any)
	require.True(t, ok, "a fresh bind must be reported too, not only a rebind; got %#v", payload["warnings"])
	require.Len(t, warnings, 1)
	assert.Contains(t, warnings[0], missionID)
	assert.Contains(t, warnings[0], "bwk", "the fresh-bind line must name the worker the binding is scoped to")
}

// TestHandleMission_CreateRefusesSessionRosterGone pins the leader's PR
// #509 tail-round finding on the MCP surface: bindDispatchedMission
// writes through the same mission.WithDispatchPendingLock +
// hook.RefuseIfSessionGone sequence as the CLI, so a session whose
// roster does not exist -- the shape a resumed session's write resumes
// into once internal/session/store.go's deleteFiles has already
// removed the roster and released the dispatch-pending lock -- must be
// refused, not silently written into.
//
// Unlike the CLI's claim/dispatch paths (cmd/ethos/iam.go's
// resolveHardSession re-verifies an ETHOS_SESSION-sourced ID against
// the session store before the caller ever reaches the lock),
// resolve.SessionID on the MCP surface never does that -- it is a bare
// os.Getenv("ETHOS_SESSION") read, no store lookup at all -- so
// hook.RefuseIfSessionGone inside bindDispatchedMission is the ONLY
// existence gate here. A session with no roster reaches it directly, no
// lock-hold choreography needed to reproduce what the CLI tests model
// with a concurrent goroutine.
//
// Confirmed failing against the pre-fix code (no existence check inside
// the locked closure): create wrote a pending-dispatch entry and
// reported the ordinary "will attribute worker's next matching spawn"
// warning even though the session had no roster anywhere on disk.
func TestHandleMission_CreateRefusesSessionRosterGone(t *testing.T) {
	const sess = "sess-mcp-roster-gone"
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ETHOS_SESSION", sess)

	h := testHandlerWithSessions(t)
	// Deliberately no seedSessionRoster call: sess has no roster
	// anywhere on disk.
	globalRoot := filepath.Join(home, ".punt-labs", "ethos")

	result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":   "create",
		"contract": validContractYAML,
	}))
	require.NoError(t, err)
	require.False(t, result.IsError, "the mission contract itself must still be created")

	var payload map[string]any
	require.NoError(t, json.Unmarshal([]byte(resultText(t, result)), &payload))
	missionID, _ := payload["mission_id"].(string)
	require.NotEmpty(t, missionID)

	warnings, ok := payload["warnings"].([]any)
	require.True(t, ok, "a refused binding must still warn; got %#v", payload["warnings"])
	require.Len(t, warnings, 1)
	warning, _ := warnings[0].(string)
	assert.Contains(t, warning, "no longer exists")

	pending, _, err := mission.ReadDispatchPending(globalRoot, sess)
	require.NoError(t, err)
	assert.Empty(t, pending, "no pending-dispatch entry must be written for a session with no roster")
}

// TestHandleMission_CreateBindsPastCorruptRoster is review finding G1
// (PR #509 tail round 7): hook.RefuseIfSessionGone must refuse only
// when the roster is genuinely absent, not on every error Store.Load
// can return. A roster that exists but fails to PARSE is exactly the
// shape List()/Purge() would still discover on disk -- it is not the
// undiscoverable-sidecar hazard the check exists to prevent, so
// refusing on it blocks a live session's legitimate write on unproven
// evidence.
//
// Confirmed failing against the pre-fix code (RefuseIfSessionGone
// refused on ANY Store.Load error): create's pending-dispatch write
// was refused, no entry landed in globalRoot's pending-dispatch dir,
// and the sole warning read "no longer exists" for a roster that was
// on disk the entire time -- just not valid YAML.
func TestHandleMission_CreateBindsPastCorruptRoster(t *testing.T) {
	const sess = "sess-mcp-roster-corrupt"
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ETHOS_SESSION", sess)

	h := testHandlerWithSessions(t)
	seedSessionRoster(t, h.sessionStore, sess)
	globalRoot := filepath.Join(home, ".punt-labs", "ethos")

	// Corrupt the roster in place -- present on disk, but not valid
	// YAML, so Store.Load fails on Unmarshal rather than on ReadFile.
	rosterPath := filepath.Join(globalRoot, "sessions", sess+".yaml")
	require.NoError(t, os.WriteFile(rosterPath, []byte("not: valid: yaml: [["), 0o600))

	result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":   "create",
		"contract": validContractYAML,
	}))
	require.NoError(t, err)
	require.False(t, result.IsError, "the mission contract itself must still be created")

	var payload map[string]any
	require.NoError(t, json.Unmarshal([]byte(resultText(t, result)), &payload))
	missionID, _ := payload["mission_id"].(string)
	require.NotEmpty(t, missionID)

	warnings, ok := payload["warnings"].([]any)
	require.True(t, ok, "a fresh bind must still be reported; got %#v", payload["warnings"])
	require.Len(t, warnings, 1)
	warning, _ := warnings[0].(string)
	assert.NotContains(t, warning, "no longer exists",
		"a corrupt-but-present roster must not be treated as a torn-down session")
	assert.Contains(t, warning, missionID)
	assert.Contains(t, warning, "bwk", "the fresh-bind line must name the worker the binding is scoped to")

	pending, _, err := mission.ReadDispatchPending(globalRoot, sess)
	require.NoError(t, err)
	require.Len(t, pending, 1, "the pending-dispatch entry must still be written past an unparseable roster")
	assert.Equal(t, missionID, pending[0].MissionID)
}

// TestHandleMission_CreateNoSessionWarns asserts the advisory
// contract: an MCP call with no session store wired must not fail the
// create — mirrors the CLI's bindDispatchedMission, which proceeds
// silently past errNoSession. But "advisory" governs whether create
// fails, not whether the caller is told anything: a warning must
// still say the sidecar rebind was skipped, so an MCP client cannot
// mistake "no session store wired" for "rebind happened" (round-2
// re-review finding #1 — the prior no-warning behavior was the exact
// silent-failure shape ethos-5jsf exists to close, one layer removed).
func TestHandleMission_CreateNoSessionWarns(t *testing.T) {
	h := testHandlerWithMissions(t) // no WithSessionStore

	result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":   "create",
		"contract": validContractYAML,
	}))
	require.NoError(t, err)
	require.False(t, result.IsError, "create must succeed: %s", resultText(t, result))

	var payload map[string]any
	require.NoError(t, json.Unmarshal([]byte(resultText(t, result)), &payload))
	warnings, ok := payload["warnings"].([]any)
	require.True(t, ok, "no session store wired must still warn; got %#v", payload["warnings"])
	require.Len(t, warnings, 1)
	assert.Contains(t, warnings[0], "no session store wired")
	assert.Contains(t, warnings[0], "not written")
}

// TestHandleMission_CreateNoSessionInContextWarns is the sibling of
// TestHandleMission_CreateNoSessionWarns: a session store is wired,
// but resolve.SessionID finds nothing to key off of (no session in
// context). Same silent-no-op shape, same fix — round-2 re-review
// finding #1.
func TestHandleMission_CreateNoSessionInContextWarns(t *testing.T) {
	// Explicit empty ETHOS_SESSION, not just "unset" -- this process may
	// itself be running inside a Claude Code session that already has
	// ETHOS_SESSION set in its real environment, and t.Setenv("", "")
	// scopes the override to this test only.
	t.Setenv("ETHOS_SESSION", "")
	h := testHandlerWithSessions(t)

	result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":   "create",
		"contract": validContractYAML,
	}))
	require.NoError(t, err)
	require.False(t, result.IsError, "create must succeed: %s", resultText(t, result))

	var payload map[string]any
	require.NoError(t, json.Unmarshal([]byte(resultText(t, result)), &payload))
	warnings, ok := payload["warnings"].([]any)
	require.True(t, ok, "no session in context must still warn; got %#v", payload["warnings"])
	require.Len(t, warnings, 1)
	assert.Contains(t, warnings[0], "no session in context")
	assert.Contains(t, warnings[0], "not written")
}

// TestHandleMission_SecondCreateToSameWorkerNamesQueuePosition pins
// review finding K8 (full-branch review, m-2026-09-08-004 round 3) on
// the MCP surface: bindDispatchedMission's advisory line claimed
// unconditionally that worker's NEXT matching Agent() spawn goes to the
// mission just created — false the moment an OLDER pending dispatch for
// the same worker is already queued. Two back-to-back mission creates
// (both worker "bwk", disjoint write_sets) must have the SECOND
// message name the first mission as ahead of it in queue.
func TestHandleMission_SecondCreateToSameWorkerNamesQueuePosition(t *testing.T) {
	const sess = "sess-mcp-queue-position"
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ETHOS_SESSION", sess)
	h := testHandlerWithSessions(t)
	seedSessionRoster(t, h.sessionStore, sess)

	first, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":   "create",
		"contract": contractYAMLWithWriteSet("internal/alpha/store.go"),
	}))
	require.NoError(t, err)
	require.False(t, first.IsError, "first create must succeed: %s", resultText(t, first))
	var firstContract mission.Contract
	require.NoError(t, json.Unmarshal([]byte(resultText(t, first)), &firstContract))

	second, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":   "create",
		"contract": contractYAMLWithWriteSet("internal/beta/store.go"),
	}))
	require.NoError(t, err)
	require.False(t, second.IsError, "second create must succeed: %s", resultText(t, second))
	var secondContract mission.Contract
	require.NoError(t, json.Unmarshal([]byte(resultText(t, second)), &secondContract))

	var payload map[string]any
	require.NoError(t, json.Unmarshal([]byte(resultText(t, second)), &payload))
	warnings, ok := payload["warnings"].([]any)
	require.True(t, ok, "the second create must carry a binding warning; got %#v", payload["warnings"])
	require.Len(t, warnings, 1)
	warning, _ := warnings[0].(string)

	assert.Contains(t, warning, firstContract.MissionID,
		"the second create's message must name the OLDER pending dispatch ahead of it")
	assert.Contains(t, warning, secondContract.MissionID)
	assert.NotContains(t, warning, "will attribute worker",
		"the second create is not first in queue, so it must not claim the next matching spawn for itself")
}

// TestBindDispatchedMission_ReportsRealCauseUnderClaudeCode pins mission
// 005 finding A at this site: a session that WAS expected (running under
// Claude Code) but could not be resolved — e.g. a corrupt pointer file —
// must not be reported with the same generic "no session in context"
// text as the ordinary case (not under Claude Code at all). The two
// were collapsed before this fix, so a real problem read identically to
// nothing being wrong.
func TestBindDispatchedMission_ReportsRealCauseUnderClaudeCode(t *testing.T) {
	t.Setenv("ETHOS_SESSION", "")
	old := resolve.UnderClaudeCode
	resolve.UnderClaudeCode = func() bool { return true }
	t.Cleanup(func() { resolve.UnderClaudeCode = old })
	h := testHandlerWithSessions(t)

	warnings := h.bindDispatchedMission(callTool(map[string]any{}), "m-test-001", "bwk")
	require.Len(t, warnings, 1)
	assert.Contains(t, warnings[0], "resolving session")
	assert.NotContains(t, warnings[0], "no session in context",
		"a session that was expected but unresolvable must not read identically to the ordinary absent case")
}

// TestClearClosedMissionBindings_ReportsRealCauseUnderClaudeCode is
// TestBindDispatchedMission_ReportsRealCauseUnderClaudeCode's sibling for
// clearClosedMissionBindings: before this fix, an unresolvable session
// under Claude Code returned nil warnings — completely silent — so a
// closed mission's sidecar could be left in place, still stamping
// trailers, with no signal to the caller at all.
func TestClearClosedMissionBindings_ReportsRealCauseUnderClaudeCode(t *testing.T) {
	t.Setenv("ETHOS_SESSION", "")
	old := resolve.UnderClaudeCode
	resolve.UnderClaudeCode = func() bool { return true }
	t.Cleanup(func() { resolve.UnderClaudeCode = old })
	h := testHandlerWithSessions(t)

	warnings := h.clearClosedMissionBindings(callTool(map[string]any{}), "m-test-001")
	require.Len(t, warnings, 1, "an unresolvable session must not silently skip with no signal")
	assert.Contains(t, warnings[0], "resolving session")
}

// TestHandleMission_CreateCoexistsWithExistingClaim is the MCP-surface
// sibling of the CLI's TestMissionDispatch_CoexistsWithExistingClaim.
// DES-076 round 3 (review finding C1, m-2026-09-08-004 round 2)
// replaced the old single-slot "rebind" with a per-mission
// pending-dispatch store: creating a mission while the session already
// holds an unrelated claim no longer disturbs that claim at all -- the
// two coexist on independent storage.
func TestHandleMission_CreateCoexistsWithExistingClaim(t *testing.T) {
	const sess = "sess-mcp-create-coexist"
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ETHOS_SESSION", sess)

	h := testHandlerWithSessions(t)
	seedSessionRoster(t, h.sessionStore, sess)
	globalRoot := filepath.Join(home, ".punt-labs", "ethos")

	const claimed = "m-2026-07-30-501"
	require.NoError(t, mission.WriteActiveMission(globalRoot, sess, claimed))

	result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":   "create",
		"contract": validContractYAML,
	}))
	require.NoError(t, err)
	require.False(t, result.IsError, "create must succeed: %s", resultText(t, result))

	var payload map[string]any
	require.NoError(t, json.Unmarshal([]byte(resultText(t, result)), &payload))
	missionID, _ := payload["mission_id"].(string)
	require.NotEmpty(t, missionID)

	warnings, ok := payload["warnings"].([]any)
	require.True(t, ok, "warnings must be a top-level array; got %#v", payload["warnings"])
	require.Len(t, warnings, 1, "there is no rebind case anymore -- dispatching never displaces a different mission's own pending entry")
	assert.Contains(t, warnings[0], missionID)
	assert.Contains(t, warnings[0], "bwk", "the fresh-bind line must name the worker the binding is scoped to")

	stillClaimed, err := mission.ReadActiveMission(globalRoot, sess)
	require.NoError(t, err)
	assert.Equal(t, claimed, stillClaimed, "an existing claim must survive an unrelated create")

	pending, _, err := mission.ReadDispatchPending(globalRoot, sess)
	require.NoError(t, err)
	require.Len(t, pending, 1)
	assert.Equal(t, missionID, pending[0].MissionID)
}

func TestHandleMission_CreateMissingContract(t *testing.T) {
	h := testHandlerWithMissions(t)
	result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method": "create",
	}))
	require.NoError(t, err)
	assert.True(t, result.IsError)
	assert.Contains(t, resultText(t, result), "contract YAML body is required")
}

func TestHandleMission_CreateMalformedYAML(t *testing.T) {
	h := testHandlerWithMissions(t)
	result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":   "create",
		"contract": "leader: [unterminated",
	}))
	require.NoError(t, err)
	assert.True(t, result.IsError)
	assert.Contains(t, resultText(t, result), "invalid contract")
}

func TestHandleMission_CreateRejectsUnknownField(t *testing.T) {
	// KnownFields(true) must reject typo'd or smuggled keys.
	h := testHandlerWithMissions(t)
	body := validContractYAML + "\nunknown_field: gotcha\n"
	result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":   "create",
		"contract": body,
	}))
	require.NoError(t, err)
	assert.True(t, result.IsError)
	assert.Contains(t, resultText(t, result), "invalid contract")
}

func TestHandleMission_CreateRejectsBadWriteSet(t *testing.T) {
	h := testHandlerWithMissions(t)
	body := `leader: claude
worker: bwk
evaluator:
  handle: djb
write_set:
  - "../etc/passwd"
success_criteria:
  - make check passes
budget:
  rounds: 3
`
	result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":   "create",
		"contract": body,
	}))
	require.NoError(t, err)
	assert.True(t, result.IsError)
	assert.Contains(t, resultText(t, result), "path traversal")
}

func TestHandleMission_Show(t *testing.T) {
	h := testHandlerWithMissions(t)

	createResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":   "create",
		"contract": validContractYAML,
	}))
	require.NoError(t, err)
	require.False(t, createResult.IsError)

	var created mission.Contract
	require.NoError(t, json.Unmarshal([]byte(resultText(t, createResult)), &created))

	showResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "show",
		"mission_id": created.MissionID,
	}))
	require.NoError(t, err)
	assert.False(t, showResult.IsError)

	var loaded mission.Contract
	require.NoError(t, json.Unmarshal([]byte(resultText(t, showResult)), &loaded))
	assert.Equal(t, created.MissionID, loaded.MissionID)
	assert.Equal(t, mission.StatusOpen, loaded.Status)
}

func TestHandleMission_ShowByPrefix(t *testing.T) {
	h := testHandlerWithMissions(t)

	createResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":   "create",
		"contract": validContractYAML,
	}))
	require.NoError(t, err)

	var created mission.Contract
	require.NoError(t, json.Unmarshal([]byte(resultText(t, createResult)), &created))

	prefix := created.MissionID[:8]
	showResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "show",
		"mission_id": prefix,
	}))
	require.NoError(t, err)
	assert.False(t, showResult.IsError)
}

func TestHandleMission_ShowMissingID(t *testing.T) {
	h := testHandlerWithMissions(t)
	result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method": "show",
	}))
	require.NoError(t, err)
	assert.True(t, result.IsError)
	assert.Contains(t, resultText(t, result), "mission_id is required")
}

func TestHandleMission_ShowNotFound(t *testing.T) {
	h := testHandlerWithMissions(t)
	result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "show",
		"mission_id": "m-9999-12-31-001",
	}))
	require.NoError(t, err)
	assert.True(t, result.IsError)
}

func TestHandleMission_List(t *testing.T) {
	h := testHandlerWithMissions(t)

	// Create three missions back to back; counter rolls 001 → 003.
	// Each gets a disjoint write_set so Phase 3.2's conflict check
	// does not collapse them.
	for i := 0; i < 3; i++ {
		_, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
			"method":   "create",
			"contract": contractYAMLWithWriteSet(fmt.Sprintf("tests/list-%d/", i)),
		}))
		require.NoError(t, err)
	}

	result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method": "list",
	}))
	require.NoError(t, err)
	assert.False(t, result.IsError)

	var entries []map[string]any
	require.NoError(t, json.Unmarshal([]byte(resultText(t, result)), &entries))
	assert.Len(t, entries, 3)
}

func TestHandleMission_ListEmptyReturnsArray(t *testing.T) {
	h := testHandlerWithMissions(t)
	result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method": "list",
	}))
	require.NoError(t, err)
	assert.False(t, result.IsError)
	assert.Equal(t, "[]", resultText(t, result))
}

func TestHandleMission_ListFilterStatus(t *testing.T) {
	h := testHandlerWithMissions(t)

	// Disjoint write_sets so Phase 3.2's cross-mission conflict check
	// does not collapse the second create.
	for i := 0; i < 2; i++ {
		_, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
			"method":   "create",
			"contract": contractYAMLWithWriteSet(fmt.Sprintf("tests/list-filter-%d/", i)),
		}))
		require.NoError(t, err)
	}

	listResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method": "list",
	}))
	require.NoError(t, err)
	var openEntries []map[string]any
	require.NoError(t, json.Unmarshal([]byte(resultText(t, listResult)), &openEntries))
	require.Len(t, openEntries, 2)

	// Close one. The close gate requires a result first.
	firstID, _ := openEntries[0]["mission_id"].(string)
	require.NotEmpty(t, firstID)
	submitResultForMCP(t, h, firstID)
	_, err = h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "close",
		"mission_id": firstID,
	}))
	require.NoError(t, err)

	// Status=open returns one.
	listResult, err = h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method": "list",
		"status": "open",
	}))
	require.NoError(t, err)
	var afterClose []map[string]any
	require.NoError(t, json.Unmarshal([]byte(resultText(t, listResult)), &afterClose))
	assert.Len(t, afterClose, 1)

	// Status=all returns both.
	listResult, err = h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method": "list",
		"status": "all",
	}))
	require.NoError(t, err)
	var all []map[string]any
	require.NoError(t, json.Unmarshal([]byte(resultText(t, listResult)), &all))
	assert.Len(t, all, 2)
}

// TestHandleMission_ListRejectsUnknownStatus asserts that an invalid
// status filter produces a structured tool error rather than silently
// returning an empty list. The MCP schema also constrains the enum,
// but the handler defends at the boundary in case a caller bypasses it.
func TestHandleMission_ListRejectsUnknownStatus(t *testing.T) {
	h := testHandlerWithMissions(t)

	result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method": "list",
		"status": "bogus",
	}))
	require.NoError(t, err)
	require.True(t, result.IsError, "expected tool error result")
	assert.Contains(t, resultText(t, result), `invalid status filter "bogus"`)
}

// validResultYAMLFor returns a minimal valid result body for the given
// mission, matching the contract's default write_set. Tests use it
// to drive Close through the Phase 3.6 gate.
func validResultYAMLFor(missionID string) string {
	return fmt.Sprintf(`mission: %s
round: 1
author: bwk
verdict: pass
confidence: 0.9
evidence:
  - name: make check
    status: pass
`, missionID)
}

// submitResultForMCP is a helper that submits a valid result for the
// mission's current round via the MCP result method. It keeps each
// close-gate test to the operation under test, not the scaffolding.
func submitResultForMCP(t *testing.T, h *Handler, missionID string) {
	t.Helper()
	result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "result",
		"mission_id": missionID,
		"result":     validResultYAMLFor(missionID),
	}))
	require.NoError(t, err)
	require.False(t, result.IsError, "result submission must succeed: %s", resultText(t, result))
}

func TestHandleMission_Close(t *testing.T) {
	h := testHandlerWithMissions(t)

	createResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":   "create",
		"contract": validContractYAML,
	}))
	require.NoError(t, err)

	var created mission.Contract
	require.NoError(t, json.Unmarshal([]byte(resultText(t, createResult)), &created))
	submitResultForMCP(t, h, created.MissionID)

	closeResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "close",
		"mission_id": created.MissionID,
	}))
	require.NoError(t, err)
	assert.False(t, closeResult.IsError)

	// Verify close response includes round and verdict from the
	// satisfying result (ethos-w42).
	var closePayload map[string]any
	require.NoError(t, json.Unmarshal([]byte(resultText(t, closeResult)), &closePayload))
	assert.Equal(t, float64(1), closePayload["round"])
	assert.Equal(t, "pass", closePayload["verdict"])
	assert.Equal(t, "closed", closePayload["status"])

	// Verify via show.
	showResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "show",
		"mission_id": created.MissionID,
	}))
	require.NoError(t, err)
	var loaded mission.Contract
	require.NoError(t, json.Unmarshal([]byte(resultText(t, showResult)), &loaded))
	assert.Equal(t, mission.StatusClosed, loaded.Status)
}

// TestHandleMission_CloseClearsActiveMission asserts the MCP close path
// clears the active-mission sidecar, matching the CLI. Closing via MCP
// used to skip the cleanup entirely, so the commit-msg hook kept tagging
// later missionless commits with the closed mission (ethos-jawp) — the
// friction the CLI fix removed, still live on the other surface.
//
// It drives the whole close method with the sidecar already on disk, so
// the assertion covers the wiring in handleCloseMission, not the helper
// in isolation.
func TestHandleMission_CloseClearsActiveMission(t *testing.T) {
	const sess = "sess-mcp-close"
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ETHOS_SESSION", sess)

	h := testHandlerWithSessions(t)
	seedSessionRoster(t, h.sessionStore, sess)
	globalRoot := filepath.Join(home, ".punt-labs", "ethos")

	createResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":   "create",
		"contract": validContractYAML,
	}))
	require.NoError(t, err)
	var created mission.Contract
	require.NoError(t, json.Unmarshal([]byte(resultText(t, createResult)), &created))
	submitResultForMCP(t, h, created.MissionID)
	require.NoError(t, mission.WriteActiveMission(globalRoot, sess, created.MissionID))

	closeResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "close",
		"mission_id": created.MissionID,
	}))
	require.NoError(t, err)
	require.False(t, closeResult.IsError)

	var payload map[string]any
	require.NoError(t, json.Unmarshal([]byte(resultText(t, closeResult)), &payload))
	assert.NotContains(t, payload, "warnings", "a clean clear must not warn")

	_, statErr := os.Stat(mission.ActiveMissionPath(globalRoot, sess))
	assert.True(t, os.IsNotExist(statErr),
		"the MCP close method must clear the sidecar; got %v", statErr)
}

// TestHandleMission_CloseLeavesOtherMissionActive asserts the MCP clear
// is scoped the same way the CLI's is: a sidecar naming a different,
// still-open mission survives the close.
//
// The `holding` binding is written AFTER creating and submitting a
// result for the mission under test, not before — create's own rebind
// (ethos-5jsf, TestHandleMission_CreateBindsActiveMission) would
// otherwise immediately overwrite it, which is the correct create-time
// behavior but not what this test wants to exercise. This models the
// operator moving on to a different (claimed) mission between
// submitting the result and closing the first one.
func TestHandleMission_CloseLeavesOtherMissionActive(t *testing.T) {
	const sess = "sess-mcp-other"
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ETHOS_SESSION", sess)

	h := testHandlerWithSessions(t)
	seedSessionRoster(t, h.sessionStore, sess)
	globalRoot := filepath.Join(home, ".punt-labs", "ethos")

	createResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":   "create",
		"contract": validContractYAML,
	}))
	require.NoError(t, err)
	var created mission.Contract
	require.NoError(t, json.Unmarshal([]byte(resultText(t, createResult)), &created))
	submitResultForMCP(t, h, created.MissionID)

	const holding = "m-2026-07-30-999"
	require.NoError(t, mission.WriteActiveMission(globalRoot, sess, holding))

	closeResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "close",
		"mission_id": created.MissionID,
	}))
	require.NoError(t, err)
	require.False(t, closeResult.IsError, "close must succeed: %s", resultText(t, closeResult))

	data, err := os.ReadFile(mission.ActiveMissionPath(globalRoot, sess))
	require.NoError(t, err, "closing one mission must not clear a claim on another")
	assert.Equal(t, holding+"\n", string(data))
}

// TestHandleMission_CloseErrorsOnUnreadableSidecar asserts a genuine read
// failure reaches the caller as an error result, not a warning inside a
// successful one: the close is on disk and stands, but a sidecar left behind
// keeps stamping the closed mission on later commits, and a warning in a
// success is what a caller does not read. The result names the mission, its
// status, and the cause.
func TestHandleMission_CloseErrorsOnUnreadableSidecar(t *testing.T) {
	const sess = "sess-mcp-warn"
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ETHOS_SESSION", sess)

	h := testHandlerWithSessions(t)
	seedSessionRoster(t, h.sessionStore, sess)
	globalRoot := filepath.Join(home, ".punt-labs", "ethos")

	createResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":   "create",
		"contract": validContractYAML,
	}))
	require.NoError(t, err)
	var created mission.Contract
	require.NoError(t, json.Unmarshal([]byte(resultText(t, createResult)), &created))
	submitResultForMCP(t, h, created.MissionID)

	// create's own rebind (ethos-5jsf) already wrote the sidecar as a
	// plain file — remove it before corrupting the path into a
	// directory, or MkdirAll fails outright ("not a directory") instead
	// of modeling a sidecar that turned unreadable sometime after
	// creation. A directory where the sidecar belongs makes
	// os.ReadFile fail with EISDIR — a real error, portably distinct
	// from "no sidecar".
	require.NoError(t, os.RemoveAll(mission.ActiveMissionPath(globalRoot, sess)))
	require.NoError(t, os.MkdirAll(mission.ActiveMissionPath(globalRoot, sess), 0o700))

	closeResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "close",
		"mission_id": created.MissionID,
	}))
	require.NoError(t, err)
	require.True(t, closeResult.IsError, "a binding that was not cleared is an error: %s", resultText(t, closeResult))
	text := resultText(t, closeResult)
	assert.Contains(t, text, created.MissionID)
	assert.Contains(t, text, "is "+mission.StatusClosed)
	assert.Contains(t, text, "not cleared")
	assert.Contains(t, text, "reading active mission")

	loaded, err := h.missionStore.Load(created.MissionID)
	require.NoError(t, err)
	assert.Equal(t, mission.StatusClosed, loaded.Status, "the close itself stands")
}

// TestHandleMission_CloseErrorNamesEveryCause asserts every failure is in the
// error. Both sidecars are independent, so both can fail at once.
func TestHandleMission_CloseErrorNamesEveryCause(t *testing.T) {
	const sess = "sess-mcp-two-warns"
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ETHOS_SESSION", sess)

	h := testHandlerWithSessions(t)
	seedSessionRoster(t, h.sessionStore, sess)
	globalRoot := filepath.Join(home, ".punt-labs", "ethos")

	createResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":   "create",
		"contract": validContractYAML,
	}))
	require.NoError(t, err)
	var created mission.Contract
	require.NoError(t, json.Unmarshal([]byte(resultText(t, createResult)), &created))
	submitResultForMCP(t, h, created.MissionID)

	// create's own rebind (ethos-5jsf) already wrote the active-mission
	// sidecar as a plain file — remove it first so the directory
	// corruption below models a sidecar that turned unreadable, not a
	// mkdir failing outright over an existing file.
	require.NoError(t, os.RemoveAll(mission.ActiveMissionPath(globalRoot, sess)))
	require.NoError(t, os.MkdirAll(mission.ActiveMissionPath(globalRoot, sess), 0o700))
	require.NoError(t, os.MkdirAll(mission.DelegationBindingPath(globalRoot, sess), 0o700))

	closeResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "close",
		"mission_id": created.MissionID,
	}))
	require.NoError(t, err)
	require.True(t, closeResult.IsError)
	text := resultText(t, closeResult)
	assert.Equal(t, 2, strings.Count(text, "clearing mission bindings:"), "one entry per cause: %s", text)
	assert.Contains(t, text, "reading active mission")
	assert.Contains(t, text, "reading delegation binding")
}

// Abandon is the same case: the abandon stands, the failure to clear is an
// error result.
func TestHandleMission_AbandonErrorsWhenBindingsNotCleared(t *testing.T) {
	const sess = "sess-mcp-abandon-warn"
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ETHOS_SESSION", sess)

	h := testHandlerWithSessions(t)
	seedSessionRoster(t, h.sessionStore, sess)
	globalRoot := filepath.Join(home, ".punt-labs", "ethos")
	h.missionStore = h.missionStore.WithRepoRoot(testRepoRoot(t))
	t.Cleanup(func() { h.missionStore = h.missionStore.WithRepoRoot("") })

	createResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":   "create",
		"contract": validContractYAML,
	}))
	require.NoError(t, err)
	var created mission.Contract
	require.NoError(t, json.Unmarshal([]byte(resultText(t, createResult)), &created))
	require.NoError(t, os.RemoveAll(mission.ActiveMissionPath(globalRoot, sess)))
	require.NoError(t, os.MkdirAll(mission.ActiveMissionPath(globalRoot, sess), 0o700))

	result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "abandon",
		"mission_id": created.MissionID,
		"reason":     "never dispatched",
	}))
	require.NoError(t, err)
	require.True(t, result.IsError, resultText(t, result))
	text := resultText(t, result)
	assert.Contains(t, text, created.MissionID)
	assert.Contains(t, text, "is "+mission.StatusAbandoned)
	assert.Contains(t, text, "reading active mission")

	loaded, err := h.missionStore.Load(created.MissionID)
	require.NoError(t, err)
	assert.Equal(t, mission.StatusAbandoned, loaded.Status, "the abandon itself stands")
}

func TestHandleMission_CloseFailedAndEscalated(t *testing.T) {
	for _, st := range []string{mission.StatusFailed, mission.StatusEscalated} {
		t.Run(st, func(t *testing.T) {
			h := testHandlerWithMissions(t)

			createResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
				"method":   "create",
				"contract": validContractYAML,
			}))
			require.NoError(t, err)
			var c mission.Contract
			require.NoError(t, json.Unmarshal([]byte(resultText(t, createResult)), &c))
			submitResultForMCP(t, h, c.MissionID)

			closeResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
				"method":     "close",
				"mission_id": c.MissionID,
				"status":     st,
			}))
			require.NoError(t, err)
			assert.False(t, closeResult.IsError)

			showResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
				"method":     "show",
				"mission_id": c.MissionID,
			}))
			require.NoError(t, err)
			var loaded mission.Contract
			require.NoError(t, json.Unmarshal([]byte(resultText(t, showResult)), &loaded))
			assert.Equal(t, st, loaded.Status)
		})
	}
}

func TestHandleMission_CloseMissingID(t *testing.T) {
	h := testHandlerWithMissions(t)
	result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method": "close",
	}))
	require.NoError(t, err)
	assert.True(t, result.IsError)
	assert.Contains(t, resultText(t, result), "mission_id is required")
}

// TestHandleMission_Abandon asserts the happy path: a mission that was
// created but never dispatched (no delegations, no results) abandons
// cleanly and its write_set becomes available to a new, overlapping
// Create.
//
// Store.Abandon's delegations/ gate refuses outright when repoRoot is
// empty (it cannot tell "no delegations" from "didn't check" — see the
// comment on that check in internal/mission/store.go), so this test
// wires a repoRoot on h.missionStore for the abandon call only, then
// clears it before the second Create. testHandlerWithMissions leaves
// repoRoot unset by default: setting it for the whole fixture would
// make every Create call reach Store.withCreateLock's
// repoCreateLockPath with a non-empty repoRoot but no two-tree layout,
// which resolves the create-lock file relative to the test binary's
// CWD instead of a temp dir (ethos-qs0v).
func TestHandleMission_Abandon(t *testing.T) {
	h := testHandlerWithMissions(t)

	createResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":   "create",
		"contract": validContractYAML,
	}))
	require.NoError(t, err)
	var created mission.Contract
	require.NoError(t, json.Unmarshal([]byte(resultText(t, createResult)), &created))

	h.missionStore = h.missionStore.WithRepoRoot(testRepoRoot(t))
	t.Cleanup(func() { h.missionStore = h.missionStore.WithRepoRoot("") })
	abandonResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "abandon",
		"mission_id": created.MissionID,
		"reason":     "never dispatched, blocking a real mission",
	}))
	require.NoError(t, err)
	require.False(t, abandonResult.IsError, "abandon must succeed: %s", resultText(t, abandonResult))

	var payload map[string]any
	require.NoError(t, json.Unmarshal([]byte(resultText(t, abandonResult)), &payload))
	assert.Equal(t, mission.StatusAbandoned, payload["status"])
	assert.Equal(t, "never dispatched, blocking a real mission", payload["reason"])

	showResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "show",
		"mission_id": created.MissionID,
	}))
	require.NoError(t, err)
	var loaded mission.Contract
	require.NoError(t, json.Unmarshal([]byte(resultText(t, showResult)), &loaded))
	assert.Equal(t, mission.StatusAbandoned, loaded.Status)

	// The actual bug fix, end to end: an overlapping Create now
	// succeeds because the write_set-conflict scan only considers
	// StatusOpen missions.
	secondResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":   "create",
		"contract": validContractYAML,
	}))
	require.NoError(t, err)
	require.False(t, secondResult.IsError, "abandoning the dead mission must free its write_set: %s", resultText(t, secondResult))
}

// TestHandleMission_AbandonMissingID mirrors
// TestHandleMission_CloseMissingID: abandon requires mission_id.
func TestHandleMission_AbandonMissingID(t *testing.T) {
	h := testHandlerWithMissions(t)
	result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method": "abandon",
		"reason": "doesn't matter, no id",
	}))
	require.NoError(t, err)
	assert.True(t, result.IsError)
	assert.Contains(t, resultText(t, result), "mission_id is required")
}

// TestHandleMission_AbandonMissingReason asserts the audit-trail
// requirement is enforced at the MCP boundary, not only in the CLI:
// abandon without a reason is refused before the store is touched.
func TestHandleMission_AbandonMissingReason(t *testing.T) {
	h := testHandlerWithMissions(t)

	createResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":   "create",
		"contract": validContractYAML,
	}))
	require.NoError(t, err)
	var created mission.Contract
	require.NoError(t, json.Unmarshal([]byte(resultText(t, createResult)), &created))

	result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "abandon",
		"mission_id": created.MissionID,
	}))
	require.NoError(t, err)
	assert.True(t, result.IsError)
	assert.Contains(t, resultText(t, result), "reason is required")

	showResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "show",
		"mission_id": created.MissionID,
	}))
	require.NoError(t, err)
	var loaded mission.Contract
	require.NoError(t, json.Unmarshal([]byte(resultText(t, showResult)), &loaded))
	assert.Equal(t, mission.StatusOpen, loaded.Status, "a refused abandon must not mutate the mission")
}

// TestHandleMission_AbandonRefusesWithResult proves the MCP surface
// carries the same "any sign of work" refusal the store test does: a
// submitted result means abandon must refuse in favor of close.
//
// The result-artifact gate is Gate 2 in Store.Abandon, evaluated only
// after Gate 1's repoRoot check passes — so this test wires a repoRoot
// on h.missionStore for the abandon call, same as TestHandleMission_Abandon
// and for the same reason (ethos-qs0v).
func TestHandleMission_AbandonRefusesWithResult(t *testing.T) {
	h := testHandlerWithMissions(t)

	createResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":   "create",
		"contract": validContractYAML,
	}))
	require.NoError(t, err)
	var created mission.Contract
	require.NoError(t, json.Unmarshal([]byte(resultText(t, createResult)), &created))
	submitResultForMCP(t, h, created.MissionID)

	h.missionStore = h.missionStore.WithRepoRoot(testRepoRoot(t))
	t.Cleanup(func() { h.missionStore = h.missionStore.WithRepoRoot("") })
	result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "abandon",
		"mission_id": created.MissionID,
		"reason":     "ignoring the submitted result",
	}))
	require.NoError(t, err)
	assert.True(t, result.IsError)
	assert.Contains(t, resultText(t, result), "result artifact")
}

// TestHandleMission_AbandonDisclaim pins DES-076 round 2's MCP-surface
// parity: a mission whose only delegation was a dispatch-sidecar
// capture (BoundVia matches the contract's own Worker, "bwk") is
// disclaimed and abandoned in one call, and the response echoes the
// disclaimed delegation ID.
func TestHandleMission_AbandonDisclaim(t *testing.T) {
	h := testHandlerWithMissions(t)

	createResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":   "create",
		"contract": validContractYAML,
	}))
	require.NoError(t, err)
	var created mission.Contract
	require.NoError(t, json.Unmarshal([]byte(resultText(t, createResult)), &created))

	repoRoot := testRepoRoot(t)
	h.missionStore = h.missionStore.WithRepoRoot(repoRoot)
	t.Cleanup(func() { h.missionStore = h.missionStore.WithRepoRoot("") })

	delegationID := "d-2026-09-08-950"
	_, err = mission.WriteDelegationSkeleton(repoRoot, created.MissionID, delegationID, mission.DelegationSkeleton{
		Tier: mission.TierB, AgentType: "bwk", BoundVia: mission.BoundViaSidecarDispatch,
	})
	require.NoError(t, err)
	// Pass, not aborted: verdict=aborted is excluded from Abandon's
	// blocking gate unconditionally (DES-076 round 3, C7), which would
	// let the "still refuses pre-disclaim" call below succeed outright
	// instead of exercising the disclaim path this test targets.
	require.NoError(t, mission.CloseDelegationSkeleton(repoRoot, created.MissionID, delegationID,
		mission.DelegationVerdictPass, time.Now().UTC().Format(time.RFC3339)))

	// Before disclaiming: abandon still refuses.
	preResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "abandon",
		"mission_id": created.MissionID,
		"reason":     "should still refuse pre-disclaim",
	}))
	require.NoError(t, err)
	assert.True(t, preResult.IsError)

	abandonResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "abandon",
		"mission_id": created.MissionID,
		"reason":     "captured by the dispatch sidecar bug",
		"disclaim":   []interface{}{delegationID},
	}))
	require.NoError(t, err)
	require.False(t, abandonResult.IsError, "abandon must succeed once the capture is disclaimed: %s", resultText(t, abandonResult))

	var payload map[string]any
	require.NoError(t, json.Unmarshal([]byte(resultText(t, abandonResult)), &payload))
	assert.Equal(t, mission.StatusAbandoned, payload["status"])
	disclaimed, _ := payload["disclaimed"].([]any)
	require.Len(t, disclaimed, 1)
	assert.Equal(t, delegationID, disclaimed[0])
}

// TestHandleMission_AbandonDisclaimRefusesWrongProvenance pins the
// refusal path: a delegation bound via explicit MISSION_ID env cannot
// be disclaimed through the MCP surface either, and the mission stays
// open.
func TestHandleMission_AbandonDisclaimRefusesWrongProvenance(t *testing.T) {
	h := testHandlerWithMissions(t)

	createResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":   "create",
		"contract": validContractYAML,
	}))
	require.NoError(t, err)
	var created mission.Contract
	require.NoError(t, json.Unmarshal([]byte(resultText(t, createResult)), &created))

	repoRoot := testRepoRoot(t)
	h.missionStore = h.missionStore.WithRepoRoot(repoRoot)
	t.Cleanup(func() { h.missionStore = h.missionStore.WithRepoRoot("") })

	delegationID := "d-2026-09-08-951"
	_, err = mission.WriteDelegationSkeleton(repoRoot, created.MissionID, delegationID, mission.DelegationSkeleton{
		Tier: mission.TierB, AgentType: "bwk", BoundVia: mission.BoundViaMissionIDEnv,
	})
	require.NoError(t, err)
	require.NoError(t, mission.CloseDelegationSkeleton(repoRoot, created.MissionID, delegationID,
		mission.DelegationVerdictPass, time.Now().UTC().Format(time.RFC3339)))

	result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "abandon",
		"mission_id": created.MissionID,
		"reason":     "trying to disclaim genuine work",
		"disclaim":   []interface{}{delegationID},
	}))
	require.NoError(t, err)
	assert.True(t, result.IsError)
	assert.Contains(t, resultText(t, result), delegationID)
	assert.Contains(t, resultText(t, result), "disclaimable")

	showResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "show",
		"mission_id": created.MissionID,
	}))
	require.NoError(t, err)
	var loaded mission.Contract
	require.NoError(t, json.Unmarshal([]byte(resultText(t, showResult)), &loaded))
	assert.Equal(t, mission.StatusOpen, loaded.Status, "a failed disclaim must never reach Abandon")
}

// TestHandleMission_AbandonDisclaimPartialFailureNamesCommitted pins
// review finding M3 (full-branch review, m-2026-09-08-004 round 3) on
// the MCP surface: a disclaim list naming two delegations where the
// SECOND fails must name the FIRST as already committed and
// irreversible, not just report the failing one.
//
// Confirmed failing against the pre-fix code: the error text named only
// the failing delegation.
func TestHandleMission_AbandonDisclaimPartialFailureNamesCommitted(t *testing.T) {
	h := testHandlerWithMissions(t)

	createResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":   "create",
		"contract": validContractYAML,
	}))
	require.NoError(t, err)
	var created mission.Contract
	require.NoError(t, json.Unmarshal([]byte(resultText(t, createResult)), &created))

	repoRoot := testRepoRoot(t)
	h.missionStore = h.missionStore.WithRepoRoot(repoRoot)
	t.Cleanup(func() { h.missionStore = h.missionStore.WithRepoRoot("") })

	disclaimable := "d-2026-09-08-952"
	_, err = mission.WriteDelegationSkeleton(repoRoot, created.MissionID, disclaimable, mission.DelegationSkeleton{
		Tier: mission.TierB, AgentType: "bwk", BoundVia: mission.BoundViaSidecarDispatch,
	})
	require.NoError(t, err)
	require.NoError(t, mission.CloseDelegationSkeleton(repoRoot, created.MissionID, disclaimable,
		mission.DelegationVerdictPass, time.Now().UTC().Format(time.RFC3339)))

	notDisclaimable := "d-2026-09-08-953"
	_, err = mission.WriteDelegationSkeleton(repoRoot, created.MissionID, notDisclaimable, mission.DelegationSkeleton{
		Tier: mission.TierB, AgentType: "bwk", BoundVia: mission.BoundViaMissionIDEnv,
	})
	require.NoError(t, err)
	require.NoError(t, mission.CloseDelegationSkeleton(repoRoot, created.MissionID, notDisclaimable,
		mission.DelegationVerdictPass, time.Now().UTC().Format(time.RFC3339)))

	result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "abandon",
		"mission_id": created.MissionID,
		"reason":     "one real, one not",
		"disclaim":   []interface{}{disclaimable, notDisclaimable},
	}))
	require.NoError(t, err)
	assert.True(t, result.IsError)
	text := resultText(t, result)
	assert.Contains(t, text, notDisclaimable, "names the delegation that failed")
	assert.Contains(t, text, disclaimable, "names the delegation that already committed")
	assert.Contains(t, text, "cannot be undone")
}

// TestHandleMission_AbandonDisclaimSucceedsButAbandonFailsNamesCommitted
// is M3's other half on the MCP surface: every requested disclaim
// commits, but Abandon itself then fails (Gate 2: a result artifact
// still exists). The error must still name the delegations that are now
// permanently disclaimed.
//
// Confirmed failing against the pre-fix code: the error named only the
// Gate 2 failure, with no mention of the committed disclaim.
func TestHandleMission_AbandonDisclaimSucceedsButAbandonFailsNamesCommitted(t *testing.T) {
	h := testHandlerWithMissions(t)

	createResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":   "create",
		"contract": validContractYAML,
	}))
	require.NoError(t, err)
	var created mission.Contract
	require.NoError(t, json.Unmarshal([]byte(resultText(t, createResult)), &created))

	repoRoot := testRepoRoot(t)
	h.missionStore = h.missionStore.WithRepoRoot(repoRoot)
	t.Cleanup(func() { h.missionStore = h.missionStore.WithRepoRoot("") })

	disclaimable := "d-2026-09-08-954"
	_, err = mission.WriteDelegationSkeleton(repoRoot, created.MissionID, disclaimable, mission.DelegationSkeleton{
		Tier: mission.TierB, AgentType: "bwk", BoundVia: mission.BoundViaSidecarDispatch,
	})
	require.NoError(t, err)
	require.NoError(t, mission.CloseDelegationSkeleton(repoRoot, created.MissionID, disclaimable,
		mission.DelegationVerdictPass, time.Now().UTC().Format(time.RFC3339)))

	submitResultForMCP(t, h, created.MissionID)

	result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "abandon",
		"mission_id": created.MissionID,
		"reason":     "disclaim then fail on Gate 2",
		"disclaim":   []interface{}{disclaimable},
	}))
	require.NoError(t, err)
	assert.True(t, result.IsError)
	text := resultText(t, result)
	assert.Contains(t, text, "result artifact")
	assert.Contains(t, text, disclaimable)
	assert.Contains(t, text, "cannot be undone")

	showResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "show",
		"mission_id": created.MissionID,
	}))
	require.NoError(t, err)
	var loaded mission.Contract
	require.NoError(t, json.Unmarshal([]byte(resultText(t, showResult)), &loaded))
	assert.Equal(t, mission.StatusOpen, loaded.Status, "the failed abandon must not have transitioned the mission")
}

func TestHandleMission_UnknownMethod(t *testing.T) {
	h := testHandlerWithMissions(t)
	result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method": "bogus",
	}))
	require.NoError(t, err)
	assert.True(t, result.IsError)
	assert.Contains(t, resultText(t, result), "unknown method")
}

// TestHandleMission_CreateRejectsCrossMissionConflict asserts that
// the MCP create handler surfaces the Phase 3.2 conflict error as a
// structured tool error. The first create succeeds; the second create
// with an overlapping write_set must fail with content matching the
// existing mission's ID, the worker handle, and the overlapping path.
func TestHandleMission_CreateRejectsCrossMissionConflict(t *testing.T) {
	h := testHandlerWithMissions(t)

	first, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":   "create",
		"contract": contractYAMLWithWriteSet("internal/foo/"),
	}))
	require.NoError(t, err)
	require.False(t, first.IsError)

	var created mission.Contract
	require.NoError(t, json.Unmarshal([]byte(resultText(t, first)), &created))

	second, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":   "create",
		"contract": contractYAMLWithWriteSet("internal/foo/bar.go"),
	}))
	require.NoError(t, err)
	require.True(t, second.IsError, "overlapping create must produce a tool error")

	msg := resultText(t, second)
	assert.Contains(t, msg, "failed to create mission:")
	assert.Contains(t, msg, "write_set conflict with mission")
	assert.Contains(t, msg, created.MissionID)
	assert.Contains(t, msg, "worker: bwk")
	assert.Contains(t, msg, "internal/foo/bar.go")
}

// --- 3.4: reflect, reflections, advance ---

// validReflectionYAML is a minimal continue-recommendation reflection
// the MCP reflect handler accepts. Tests parameterize it via
// reflectionYAMLForRound when they need other rounds or
// recommendations.
func validReflectionYAML(missionID string) string {
	return fmt.Sprintf(`mission: %s
round: 1
author: claude
converging: true
signals:
  - tests passing
recommendation: continue
reason: round 1 went well
`, missionID)
}

func reflectionYAMLForRound(missionID string, round int, rec, reason string) string {
	return fmt.Sprintf(`mission: %s
round: %d
author: claude
converging: true
signals:
  - tests passing
recommendation: %s
reason: %q
`, missionID, round, rec, reason)
}

func TestHandleMission_Reflect_RoundTrip(t *testing.T) {
	h := testHandlerWithMissions(t)

	createResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":   "create",
		"contract": validContractYAML,
	}))
	require.NoError(t, err)
	var created mission.Contract
	require.NoError(t, json.Unmarshal([]byte(resultText(t, createResult)), &created))

	reflectResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "reflect",
		"mission_id": created.MissionID,
		"reflection": validReflectionYAML(created.MissionID),
	}))
	require.NoError(t, err)
	require.False(t, reflectResult.IsError, "reflect must succeed: %s", resultText(t, reflectResult))

	var got map[string]any
	require.NoError(t, json.Unmarshal([]byte(resultText(t, reflectResult)), &got))
	assert.Equal(t, created.MissionID, got["mission_id"])
	assert.Equal(t, float64(1), got["round"])
	assert.Equal(t, "continue", got["recommendation"])
}

func TestHandleMission_Reflect_RequiresMissionID(t *testing.T) {
	h := testHandlerWithMissions(t)
	result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "reflect",
		"reflection": validReflectionYAML("m-2026-04-08-001"),
	}))
	require.NoError(t, err)
	assert.True(t, result.IsError)
	assert.Contains(t, resultText(t, result), "mission_id is required")
}

func TestHandleMission_Reflect_RequiresBody(t *testing.T) {
	h := testHandlerWithMissions(t)
	result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "reflect",
		"mission_id": "m-2026-04-08-001",
	}))
	require.NoError(t, err)
	assert.True(t, result.IsError)
	assert.Contains(t, resultText(t, result), "reflection YAML body is required")
}

func TestHandleMission_Reflect_RejectsUnknownField(t *testing.T) {
	h := testHandlerWithMissions(t)
	createResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":   "create",
		"contract": validContractYAML,
	}))
	require.NoError(t, err)
	var created mission.Contract
	require.NoError(t, json.Unmarshal([]byte(resultText(t, createResult)), &created))

	body := validReflectionYAML(created.MissionID) + "bogus: smuggled\n"
	result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "reflect",
		"mission_id": created.MissionID,
		"reflection": body,
	}))
	require.NoError(t, err)
	require.True(t, result.IsError)
	assert.Contains(t, resultText(t, result), "field bogus not found")
}

func TestHandleMission_Reflections_EmptyReturnsArray(t *testing.T) {
	h := testHandlerWithMissions(t)
	createResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":   "create",
		"contract": validContractYAML,
	}))
	require.NoError(t, err)
	require.False(t, createResult.IsError)
	var created mission.Contract
	require.NoError(t, json.Unmarshal([]byte(resultText(t, createResult)), &created))
	// This standalone fixture omits authority; it is not initialized v1
	// authority with an empty decision list. Missing detail stays unknown.
	require.Nil(t, created.RoundDecisions)

	result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "reflections",
		"mission_id": created.MissionID,
	}))
	require.NoError(t, err)
	require.False(t, result.IsError)
	var states []mission.ReflectionRead
	require.NoError(t, json.Unmarshal([]byte(resultText(t, result)), &states))
	require.Len(t, states, 1)
	assert.Equal(t, 1, states[0].Round)
	assert.Equal(t, "legacy_unknown", states[0].DecisionState)
	assert.Equal(t, "absent", states[0].DetailState)
	assert.Nil(t, states[0].Decision)
	assert.Nil(t, states[0].Reflection)
}

func TestHandleMission_Reflections_ReturnsAfterReflect(t *testing.T) {
	h := testHandlerWithMissions(t)
	createResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":   "create",
		"contract": validContractYAML,
	}))
	require.NoError(t, err)
	var created mission.Contract
	require.NoError(t, json.Unmarshal([]byte(resultText(t, createResult)), &created))

	_, err = h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "reflect",
		"mission_id": created.MissionID,
		"reflection": validReflectionYAML(created.MissionID),
	}))
	require.NoError(t, err)

	result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "reflections",
		"mission_id": created.MissionID,
	}))
	require.NoError(t, err)
	var rs []mission.ReflectionRead
	require.NoError(t, json.Unmarshal([]byte(resultText(t, result)), &rs))
	require.Len(t, rs, 1)
	assert.Equal(t, 1, rs[0].Round)
	require.NotNil(t, rs[0].Reflection)
	assert.Equal(t, "continue", rs[0].Reflection.Recommendation)
}

func TestHandleMission_Advance_RequiresReflection(t *testing.T) {
	h := testHandlerWithMissions(t)
	createResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":   "create",
		"contract": validContractYAML,
	}))
	require.NoError(t, err)
	var created mission.Contract
	require.NoError(t, json.Unmarshal([]byte(resultText(t, createResult)), &created))

	result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "advance",
		"mission_id": created.MissionID,
	}))
	require.NoError(t, err)
	require.True(t, result.IsError, "advance without reflection must fail")
	msg := resultText(t, result)
	assert.Contains(t, msg, "no reflection for round 1")
	assert.Contains(t, msg, created.MissionID)
}

func TestHandleMission_Advance_HappyPath(t *testing.T) {
	h := testHandlerWithMissions(t)
	createResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":   "create",
		"contract": validContractYAML,
	}))
	require.NoError(t, err)
	var created mission.Contract
	require.NoError(t, json.Unmarshal([]byte(resultText(t, createResult)), &created))

	_, err = h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "reflect",
		"mission_id": created.MissionID,
		"reflection": validReflectionYAML(created.MissionID),
	}))
	require.NoError(t, err)

	result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "advance",
		"mission_id": created.MissionID,
	}))
	require.NoError(t, err)
	require.False(t, result.IsError, "advance must succeed: %s", resultText(t, result))

	var got map[string]any
	require.NoError(t, json.Unmarshal([]byte(resultText(t, result)), &got))
	assert.Equal(t, created.MissionID, got["mission_id"])
	assert.Equal(t, float64(2), got["current_round"])
}

func TestHandleMission_Advance_StopBlocks(t *testing.T) {
	h := testHandlerWithMissions(t)
	createResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":   "create",
		"contract": validContractYAML,
	}))
	require.NoError(t, err)
	var created mission.Contract
	require.NoError(t, json.Unmarshal([]byte(resultText(t, createResult)), &created))

	stopBody := reflectionYAMLForRound(created.MissionID, 1, "stop", "fixture is broken; close")
	_, err = h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "reflect",
		"mission_id": created.MissionID,
		"reflection": stopBody,
	}))
	require.NoError(t, err)

	result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "advance",
		"mission_id": created.MissionID,
	}))
	require.NoError(t, err)
	require.True(t, result.IsError)
	msg := resultText(t, result)
	assert.Contains(t, msg, `recommends "stop"`)
	assert.Contains(t, msg, "fixture is broken")
}

// TestHandleMission_CreateMatchesCLIHashWithRoles is the round 4
// Bugbot regression test. It proves the Phase 3.3 parity invariant:
// the MCP create path and the CLI create path produce identical
// evaluator hashes for the same evaluator content, including
// team-based role assignments.
//
// Before round 4's fix, the MCP handler's NewLiveHashSources call
// could silently receive nil role/team stores (the options are
// individually optional), producing a hash that omitted role content.
// The CLI and verifier hook always wire both stores, so the CLI-
// computed hash would include roles. Divergent hashes permanently
// block every verifier spawn for missions created via the broken MCP
// handler.
//
// The fix makes NewLiveHashSources reject nil stores at construction
// and makes the test fixture wire both. This test proves the parity
// holds under the richest possible content — a team that binds the
// evaluator to a role whose content participates in the hash.
func TestHandleMission_CreateMatchesCLIHashWithRoles(t *testing.T) {
	dir := t.TempDir()
	s := identity.NewStore(dir)
	root := s.Root()
	ms := mission.NewStore(root)

	// Seed djb with personality and writing style so the test path
	// exercises every hash input, not just the role section.
	personalities := attribute.NewStore(root, attribute.Personalities)
	require.NoError(t, personalities.Save(&attribute.Attribute{
		Slug:    "bernstein",
		Content: "# Bernstein\n",
	}))
	writingStyles := attribute.NewStore(root, attribute.WritingStyles)
	require.NoError(t, writingStyles.Save(&attribute.Attribute{
		Slug:    "bernstein-prose",
		Content: "# Bernstein Prose\n",
	}))
	talents := attribute.NewStore(root, attribute.Talents)
	require.NoError(t, s.Save(&identity.Identity{
		Name:         "Dan B",
		Handle:       "djb",
		Kind:         "agent",
		Personality:  "bernstein",
		WritingStyle: "bernstein-prose",
	}))

	// Seed a role and bind djb to it via a team. Without this the
	// test would silently pass because the hash would have no role
	// section to disagree on — defeating the purpose of the
	// regression.
	rs := role.NewLayeredStore("", root)
	require.NoError(t, rs.Save(&role.Role{
		Name:             "verifier",
		Responsibilities: []string{"review changes"},
	}))
	ts := team.NewLayeredStore("", root)
	identityExists := func(h string) bool { return h == "djb" }
	roleExists := func(n string) bool { return rs.Exists(n) }
	require.NoError(t, ts.Save(&team.Team{
		Name: "frozen-verifier",
		Members: []team.Member{
			{Identity: "djb", Role: "verifier"},
		},
	}, identityExists, roleExists))

	h := NewHandlerWithOptions(s,
		talents,
		personalities,
		writingStyles,
		WithRoleStore(rs),
		WithTeamStore(ts),
		WithMissionStore(ms),
	)

	// Create the mission via the MCP handler.
	result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":   "create",
		"contract": validContractYAML,
	}))
	require.NoError(t, err)
	require.False(t, result.IsError, "MCP create must succeed: %s", resultText(t, result))

	var created mission.Contract
	require.NoError(t, json.Unmarshal([]byte(resultText(t, result)), &created))
	require.NotEmpty(t, created.Evaluator.Hash, "MCP create must populate the hash")

	// Simulate the CLI path by building a fresh HashSources against
	// the same stores and computing the hash the same way CLI and the
	// verifier hook do. A byte-mismatch here is exactly the Bugbot
	// finding this test exists to catch.
	cliSources, err := mission.NewLiveHashSources(s, rs, ts)
	require.NoError(t, err)
	cliHash, err := mission.ComputeEvaluatorHash("djb", cliSources)
	require.NoError(t, err)
	assert.Equal(t, created.Evaluator.Hash, cliHash,
		"MCP-pinned hash must equal the hash CLI would compute for the same evaluator content")

	// And a belt-and-braces parity check: create a "parallel" mission
	// via the same ApplyServerFields entry point the CLI uses, and
	// assert the two pinned hashes match byte-for-byte. The mission
	// IDs and timestamps will differ (counter advances, write_set
	// must be disjoint to bypass Phase 3.2 conflict detection), but
	// the evaluator hash is independent of both.
	parallel := mission.Contract{
		Leader:          "claude",
		Worker:          "bwk",
		Evaluator:       mission.Evaluator{Handle: "djb"},
		Inputs:          mission.Inputs{Ticket: "ethos-07m.5"},
		WriteSet:        []string{"tests/parity-cli/"},
		SuccessCriteria: []string{"make check passes"},
		Budget:          mission.Budget{Rounds: 3, ReflectionAfterEach: true},
	}
	require.NoError(t, ms.ApplyServerFields(&parallel, time.Now(), cliSources))
	assert.Equal(t, created.Evaluator.Hash, parallel.Evaluator.Hash,
		"MCP-created and CLI-created missions with identical evaluator content must have identical pinned hashes")
}

// --- 3.6: result submission, close gate, CLI+MCP parity ---

// TestHandleMission_Result_RoundTrip asserts success criterion 1 via
// MCP: a well-formed result body persists and comes back through the
// results method.
func TestHandleMission_Result_RoundTrip(t *testing.T) {
	h := testHandlerWithMissions(t)
	createResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":   "create",
		"contract": validContractYAML,
	}))
	require.NoError(t, err)
	var created mission.Contract
	require.NoError(t, json.Unmarshal([]byte(resultText(t, createResult)), &created))

	result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "result",
		"mission_id": created.MissionID,
		"result":     validResultYAMLFor(created.MissionID),
	}))
	require.NoError(t, err)
	require.False(t, result.IsError, "result submission must succeed: %s", resultText(t, result))

	var got map[string]any
	require.NoError(t, json.Unmarshal([]byte(resultText(t, result)), &got))
	assert.Equal(t, created.MissionID, got["mission_id"])
	assert.Equal(t, float64(1), got["round"])
	assert.Equal(t, "pass", got["verdict"])
}

func TestHandleMission_Result_RequiresMissionID(t *testing.T) {
	h := testHandlerWithMissions(t)
	result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method": "result",
		"result": validResultYAMLFor("m-2026-04-08-001"),
	}))
	require.NoError(t, err)
	assert.True(t, result.IsError)
	assert.Contains(t, resultText(t, result), "mission_id is required")
}

func TestHandleMission_Result_RequiresBody(t *testing.T) {
	h := testHandlerWithMissions(t)
	result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "result",
		"mission_id": "m-2026-04-08-001",
	}))
	require.NoError(t, err)
	assert.True(t, result.IsError)
	assert.Contains(t, resultText(t, result), "result YAML body is required")
}

func TestHandleMission_Result_RejectsUnknownField(t *testing.T) {
	h := testHandlerWithMissions(t)
	createResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":   "create",
		"contract": validContractYAML,
	}))
	require.NoError(t, err)
	var created mission.Contract
	require.NoError(t, json.Unmarshal([]byte(resultText(t, createResult)), &created))

	body := validResultYAMLFor(created.MissionID) + "bogus: smuggled\n"
	result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "result",
		"mission_id": created.MissionID,
		"result":     body,
	}))
	require.NoError(t, err)
	require.True(t, result.IsError)
	assert.Contains(t, resultText(t, result), "field bogus not found")
}

// TestHandleMission_Result_AppendOnlyViaMCP asserts success
// criterion 3 through the MCP surface: a duplicate submission via
// MCP for the same round fails with the append-only error. The
// companion test in store_test.go covers the direct store surface;
// this one closes the MCP-specific regression surface.
func TestHandleMission_Result_AppendOnlyViaMCP(t *testing.T) {
	h := testHandlerWithMissions(t)
	createResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":   "create",
		"contract": validContractYAML,
	}))
	require.NoError(t, err)
	var created mission.Contract
	require.NoError(t, json.Unmarshal([]byte(resultText(t, createResult)), &created))

	first, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "result",
		"mission_id": created.MissionID,
		"result":     validResultYAMLFor(created.MissionID),
	}))
	require.NoError(t, err)
	require.False(t, first.IsError)

	second, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "result",
		"mission_id": created.MissionID,
		"result":     validResultYAMLFor(created.MissionID),
	}))
	require.NoError(t, err)
	require.True(t, second.IsError, "duplicate result submission via MCP must fail")
	msg := resultText(t, second)
	assert.Contains(t, msg, "append-only")
	assert.Contains(t, msg, "round 1")
}

// TestHandleMission_Result_RejectsOutOfWriteSet asserts success
// criterion 4 through MCP: a result with a path outside the
// contract's write_set is refused with a clear operator-facing
// error.
func TestHandleMission_Result_RejectsOutOfWriteSet(t *testing.T) {
	h := testHandlerWithMissions(t)
	createResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":   "create",
		"contract": validContractYAML,
	}))
	require.NoError(t, err)
	var created mission.Contract
	require.NoError(t, json.Unmarshal([]byte(resultText(t, createResult)), &created))

	body := fmt.Sprintf(`mission: %s
round: 1
author: bwk
verdict: pass
confidence: 0.9
files_changed:
  - path: /etc/passwd
    added: 1
    removed: 0
evidence:
  - name: make check
    status: pass
`, created.MissionID)
	result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "result",
		"mission_id": created.MissionID,
		"result":     body,
	}))
	require.NoError(t, err)
	require.True(t, result.IsError)
	// The per-entry validator rejects absolute paths before the
	// containment check runs — either message is acceptable, but
	// both cleanly identify the reason.
	msg := resultText(t, result)
	assert.True(t,
		strings.Contains(msg, "relative path") || strings.Contains(msg, "outside mission"),
		"expected path rejection, got: %s", msg)
}

// TestHandleMission_Results_EmptyReturnsArray asserts that the
// results method returns empty results/corrections arrays (never
// null) for a mission with no results or corrections yet, symmetric
// with the reflections path. DES-072 wraps the bare array in
// {results, corrections} so a caller sees the corrections filed
// against a mission's results without a second round trip.
func TestHandleMission_Results_EmptyReturnsArray(t *testing.T) {
	h := testHandlerWithMissions(t)
	createResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":   "create",
		"contract": validContractYAML,
	}))
	require.NoError(t, err)
	var created mission.Contract
	require.NoError(t, json.Unmarshal([]byte(resultText(t, createResult)), &created))

	result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "results",
		"mission_id": created.MissionID,
	}))
	require.NoError(t, err)
	require.False(t, result.IsError)
	var payload missionResultsResponse
	require.NoError(t, json.Unmarshal([]byte(resultText(t, result)), &payload))
	assert.Empty(t, payload.Results)
	assert.Empty(t, payload.Corrections)
}

// TestHandleMission_Results_ReturnsAfterResult asserts that a
// submitted result comes back via the results method with the same
// fields that went in.
func TestHandleMission_Results_ReturnsAfterResult(t *testing.T) {
	h := testHandlerWithMissions(t)
	createResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":   "create",
		"contract": validContractYAML,
	}))
	require.NoError(t, err)
	var created mission.Contract
	require.NoError(t, json.Unmarshal([]byte(resultText(t, createResult)), &created))

	submitResultForMCP(t, h, created.MissionID)

	result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "results",
		"mission_id": created.MissionID,
	}))
	require.NoError(t, err)
	var payload missionResultsResponse
	require.NoError(t, json.Unmarshal([]byte(resultText(t, result)), &payload))
	rs := payload.Results
	require.Len(t, rs, 1)
	assert.Equal(t, 1, rs[0].Round)
	assert.Equal(t, mission.VerdictPass, rs[0].Verdict)
	assert.Equal(t, created.MissionID, rs[0].Mission)
}

// closeMissionForMCP creates a mission, submits a passing result, and
// closes it, returning the mission ID. Test helper for the `correct`
// method, which needs a closed mission on file.
func closeMissionForMCP(t *testing.T, h *Handler) string {
	t.Helper()
	createResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":   "create",
		"contract": validContractYAML,
	}))
	require.NoError(t, err)
	var created mission.Contract
	require.NoError(t, json.Unmarshal([]byte(resultText(t, createResult)), &created))
	submitResultForMCP(t, h, created.MissionID)

	closeResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "close",
		"mission_id": created.MissionID,
	}))
	require.NoError(t, err)
	require.False(t, closeResult.IsError, "close must succeed: %s", resultText(t, closeResult))
	return created.MissionID
}

// TestHandleMission_Correct_Succeeds asserts the happy path: a
// well-formed correction against a closed mission is accepted,
// appears in LoadCorrections, and is echoed back in the response.
func TestHandleMission_Correct_Succeeds(t *testing.T) {
	h := testHandlerWithMissions(t)
	id := closeMissionForMCP(t, h)

	body := fmt.Sprintf(`mission: %s
round: 0
kind: fabrication
author: djb
claim: "make check (full suite): fail — pre-existing, unrelated"
corrected: "make check failed because of a stale worktree base"
`, id)
	result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "correct",
		"mission_id": id,
		"correction": body,
	}))
	require.NoError(t, err)
	require.False(t, result.IsError, "correct must succeed: %s", resultText(t, result))

	var payload map[string]any
	require.NoError(t, json.Unmarshal([]byte(resultText(t, result)), &payload))
	assert.Equal(t, "fabrication", payload["kind"])
	assert.Equal(t, "djb", payload["author"])

	corrections, warnings, err := h.missionStore.LoadCorrections(id)
	require.NoError(t, err)
	assert.Empty(t, warnings)
	require.Len(t, corrections, 1)
	assert.Equal(t, mission.CorrectionFabrication, corrections[0].Kind)
}

// TestHandleMission_Correct_RefusesOnOpenMission proves the MCP
// surface honors Store.Correct's inverted guard.
func TestHandleMission_Correct_RefusesOnOpenMission(t *testing.T) {
	h := testHandlerWithMissions(t)
	createResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":   "create",
		"contract": validContractYAML,
	}))
	require.NoError(t, err)
	var created mission.Contract
	require.NoError(t, json.Unmarshal([]byte(resultText(t, createResult)), &created))

	body := fmt.Sprintf(`mission: %s
kind: factual
author: djb
claim: x
corrected: y
`, created.MissionID)
	result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "correct",
		"mission_id": created.MissionID,
		"correction": body,
	}))
	require.NoError(t, err)
	require.True(t, result.IsError)
	assert.Contains(t, resultText(t, result), "corrections apply only to closed missions")
}

// TestHandleMission_Correct_UnresolvableAuthorRefused asserts author
// resolution runs before Store.Correct, matching the CLI.
func TestHandleMission_Correct_UnresolvableAuthorRefused(t *testing.T) {
	h := testHandlerWithMissions(t)
	id := closeMissionForMCP(t, h)

	body := fmt.Sprintf(`mission: %s
kind: factual
author: ghost
claim: x
corrected: y
`, id)
	result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "correct",
		"mission_id": id,
		"correction": body,
	}))
	require.NoError(t, err)
	require.True(t, result.IsError)
	assert.Contains(t, resultText(t, result), "does not resolve to a valid identity")
}

// TestHandleMission_Correct_RequiresCorrectionBody asserts the
// missing-body error, symmetric with handleResultMission's.
func TestHandleMission_Correct_RequiresCorrectionBody(t *testing.T) {
	h := testHandlerWithMissions(t)
	id := closeMissionForMCP(t, h)

	result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "correct",
		"mission_id": id,
	}))
	require.NoError(t, err)
	require.True(t, result.IsError)
	assert.Contains(t, resultText(t, result), "correction YAML body is required")
}

// TestHandleMission_Show_IncludesCorrections and
// TestHandleMission_Results_IncludesCorrections assert the DES-072
// rendering requirement on the MCP surface: show and results both
// carry a corrections array once one is filed.
func TestHandleMission_Show_IncludesCorrections(t *testing.T) {
	h := testHandlerWithMissions(t)
	id := closeMissionForMCP(t, h)

	body := fmt.Sprintf(`mission: %s
kind: decision
author: djb
corrected: "leader ruling: re-scope"
`, id)
	correctResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "correct",
		"mission_id": id,
		"correction": body,
	}))
	require.NoError(t, err)
	require.False(t, correctResult.IsError)

	showResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "show",
		"mission_id": id,
	}))
	require.NoError(t, err)
	var showPayload missionShowResponse
	require.NoError(t, json.Unmarshal([]byte(resultText(t, showResult)), &showPayload))
	require.Len(t, showPayload.Corrections, 1)
	assert.Equal(t, mission.CorrectionDecision, showPayload.Corrections[0].Kind)

	resultsResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "results",
		"mission_id": id,
	}))
	require.NoError(t, err)
	var resultsPayload missionResultsResponse
	require.NoError(t, json.Unmarshal([]byte(resultText(t, resultsResult)), &resultsPayload))
	require.Len(t, resultsPayload.Corrections, 1)
}

// TestHandleMission_CloseGate_RefusesViaMCP covers success criterion
// 7 (the load-bearing CLI+MCP parity test): the close method via
// MCP fires the same Phase 3.6 gate as the CLI close path. Without
// this test, a regression that wired the gate into only one surface
// would ship silently.
func TestHandleMission_CloseGate_RefusesViaMCP(t *testing.T) {
	for _, status := range []string{mission.StatusClosed, mission.StatusFailed, mission.StatusEscalated} {
		t.Run(status, func(t *testing.T) {
			h := testHandlerWithMissions(t)
			createResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
				"method":   "create",
				"contract": validContractYAML,
			}))
			require.NoError(t, err)
			var created mission.Contract
			require.NoError(t, json.Unmarshal([]byte(resultText(t, createResult)), &created))

			closeResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
				"method":     "close",
				"mission_id": created.MissionID,
				"status":     status,
			}))
			require.NoError(t, err)
			require.True(t, closeResult.IsError,
				"MCP close must refuse without a result for status %q", status)
			msg := resultText(t, closeResult)
			assert.Contains(t, msg, created.MissionID)
			assert.Contains(t, msg, "no result artifact for round 1")
			assert.Contains(t, msg, "ethos mission result")

			// Mission must still be open.
			showResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
				"method":     "show",
				"mission_id": created.MissionID,
			}))
			require.NoError(t, err)
			var loaded mission.Contract
			require.NoError(t, json.Unmarshal([]byte(resultText(t, showResult)), &loaded))
			assert.Equal(t, mission.StatusOpen, loaded.Status)
		})
	}
}

// TestHandleMission_CloseGate_AcceptsViaMCP asserts the positive
// branch of the MCP close gate: submitting a result via MCP and
// then closing via MCP succeeds. Together with
// TestHandleMission_CloseGate_RefusesViaMCP, this proves the MCP
// close path fires the gate with the same semantics as the direct
// store path.
func TestHandleMission_CloseGate_AcceptsViaMCP(t *testing.T) {
	cases := map[string]string{
		mission.StatusClosed:    mission.VerdictPass,
		mission.StatusFailed:    mission.VerdictFail,
		mission.StatusEscalated: mission.VerdictEscalate,
	}
	for status, verdict := range cases {
		t.Run(status, func(t *testing.T) {
			h := testHandlerWithMissions(t)
			createResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
				"method":   "create",
				"contract": validContractYAML,
			}))
			require.NoError(t, err)
			var created mission.Contract
			require.NoError(t, json.Unmarshal([]byte(resultText(t, createResult)), &created))

			body := fmt.Sprintf(`mission: %s
round: 1
author: bwk
verdict: %s
confidence: 0.8
evidence:
  - name: make check
    status: pass
`, created.MissionID, verdict)
			resultRes, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
				"method":     "result",
				"mission_id": created.MissionID,
				"result":     body,
			}))
			require.NoError(t, err)
			require.False(t, resultRes.IsError, "result must succeed: %s", resultText(t, resultRes))

			closeResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
				"method":     "close",
				"mission_id": created.MissionID,
				"status":     status,
			}))
			require.NoError(t, err)
			require.False(t, closeResult.IsError,
				"MCP close with a valid result must succeed: %s", resultText(t, closeResult))

			// Verify the mission is in the requested terminal state.
			showResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
				"method":     "show",
				"mission_id": created.MissionID,
			}))
			require.NoError(t, err)
			var loaded mission.Contract
			require.NoError(t, json.Unmarshal([]byte(resultText(t, showResult)), &loaded))
			assert.Equal(t, status, loaded.Status)
		})
	}
}

// TestHandleMission_Show_IncludesResults asserts the H2 MCP parity
// fix: the show method's payload carries the round-by-round result
// log as a top-level `results` array. Without this, a leader
// reading `mission show` via MCP has the same invisible-verdict
// gap mdm flagged at the CLI.
//
// Round 2 of Phase 3.6 added the results field to
// handleShowMission.
func TestHandleMission_Show_IncludesResults(t *testing.T) {
	h := testHandlerWithMissions(t)
	createResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":   "create",
		"contract": validContractYAML,
	}))
	require.NoError(t, err)
	var created mission.Contract
	require.NoError(t, json.Unmarshal([]byte(resultText(t, createResult)), &created))

	// Submit a result so show has something to render.
	submitResultForMCP(t, h, created.MissionID)

	showResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "show",
		"mission_id": created.MissionID,
	}))
	require.NoError(t, err)
	require.False(t, showResult.IsError)

	var payload map[string]any
	require.NoError(t, json.Unmarshal([]byte(resultText(t, showResult)), &payload))
	results, ok := payload["results"].([]any)
	require.True(t, ok, "show payload must carry a top-level results array")
	require.Len(t, results, 1)
	first, _ := results[0].(map[string]any)
	assert.Equal(t, "pass", first["verdict"])
	assert.Equal(t, float64(1), first["round"])
	assert.Equal(t, created.MissionID, first["mission"])
}

// TestHandleMission_Show_EmptyResultsReturnsArray asserts the
// empty-state of the H2 fix: a mission with no submitted result
// shows with `results: []`, never `null`. MCP clients can always
// decode the field without a nil guard.
func TestHandleMission_Show_EmptyResultsReturnsArray(t *testing.T) {
	h := testHandlerWithMissions(t)
	createResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":   "create",
		"contract": validContractYAML,
	}))
	require.NoError(t, err)
	var created mission.Contract
	require.NoError(t, json.Unmarshal([]byte(resultText(t, createResult)), &created))

	showResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "show",
		"mission_id": created.MissionID,
	}))
	require.NoError(t, err)
	require.False(t, showResult.IsError)

	// The JSON encoder emits an empty slice as `[]`, never `null`.
	// The formatter uses json.MarshalIndent (pretty output) so the
	// value appears as `"results": []`.
	msg := resultText(t, showResult)
	assert.Contains(t, msg, `"results": []`,
		"empty results must render as [], not null; got: %s", msg)
}

// TestHandleMission_Show_JSONIncludesSessionAndRepo asserts the
// C1 round-3 MCP parity fix: the show payload round-trips the
// Contract's session and repo fields. Round 2 dropped them from
// the hand-rolled payload map on both the CLI and the MCP paths;
// round 3 replaced both with a ShowPayload struct that embeds
// *Contract, so every Contract field auto-propagates to both
// surfaces.
func TestHandleMission_Show_JSONIncludesSessionAndRepo(t *testing.T) {
	h := testHandlerWithMissions(t)
	createResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":   "create",
		"contract": validContractYAML,
	}))
	require.NoError(t, err)
	var created mission.Contract
	require.NoError(t, json.Unmarshal([]byte(resultText(t, createResult)), &created))

	// The test harness' handler shares a mission store with the
	// NewLiveHashSources path; mutate session and repo directly on
	// the persisted contract via the store's Update method.
	c, err := h.missionStore.Load(created.MissionID)
	require.NoError(t, err)
	c.Session = "mcp-session-xyz"
	c.Repo = "punt-labs/test"
	require.NoError(t, h.missionStore.Update(c))

	showResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "show",
		"mission_id": created.MissionID,
	}))
	require.NoError(t, err)
	require.False(t, showResult.IsError)

	var payload map[string]any
	require.NoError(t, json.Unmarshal([]byte(resultText(t, showResult)), &payload))
	assert.Equal(t, "mcp-session-xyz", payload["session"],
		"MCP show payload must round-trip session, got: %v", payload["session"])
	assert.Equal(t, "punt-labs/test", payload["repo"],
		"MCP show payload must round-trip repo, got: %v", payload["repo"])
}

// TestHandleMission_Show_JSONOmitsEmptyOptionalFields asserts the
// C1 round-3 MCP parity fix preserves Contract json-tag omitempty
// semantics. The struct-embedding payload must NOT emit closed_at,
// context, or tools on an open minimal mission — round 2's
// hand-rolled map emitted every field unconditionally.
func TestHandleMission_Show_JSONOmitsEmptyOptionalFields(t *testing.T) {
	h := testHandlerWithMissions(t)
	createResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":   "create",
		"contract": validContractYAML,
	}))
	require.NoError(t, err)
	var created mission.Contract
	require.NoError(t, json.Unmarshal([]byte(resultText(t, createResult)), &created))

	showResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "show",
		"mission_id": created.MissionID,
	}))
	require.NoError(t, err)
	require.False(t, showResult.IsError)

	msg := resultText(t, showResult)
	assert.NotContains(t, msg, `"closed_at"`,
		"open mission must not emit closed_at, got: %s", msg)
	assert.NotContains(t, msg, `"tools"`,
		"missing tools must be omitted, got: %s", msg)
}

// TestHandleMission_Show_SurfacesCorruptResultsAsWarnings asserts
// the D1 round-3 fix: when LoadResults returns an error from a
// corrupt sibling file, handleShowMission emits a top-level
// `warnings` array so the MCP caller has a signal that the results
// file is broken. Without this, the corrupt file was
// indistinguishable from "no result submitted" — the inline
// comment promised the corruption would "surface in a future
// mission results call" but gave the caller no reason to make it.
func TestHandleMission_Show_SurfacesCorruptResultsAsWarnings(t *testing.T) {
	h := testHandlerWithMissions(t)
	createResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":   "create",
		"contract": validContractYAML,
	}))
	require.NoError(t, err)
	var created mission.Contract
	require.NoError(t, json.Unmarshal([]byte(resultText(t, createResult)), &created))

	// Corrupt the sibling results file directly on disk.
	resultsFile := fmt.Sprintf("%s/missions/%s.results.yaml",
		h.missionStore.Root(), created.MissionID)
	require.NoError(t, os.WriteFile(resultsFile, []byte("not: : valid: yaml\n  [}\n"), 0o600))

	showResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "show",
		"mission_id": created.MissionID,
	}))
	require.NoError(t, err)
	require.False(t, showResult.IsError,
		"corrupt sibling file must not fail the show; got: %s", resultText(t, showResult))

	var payload map[string]any
	require.NoError(t, json.Unmarshal([]byte(resultText(t, showResult)), &payload))

	results, ok := payload["results"].([]any)
	require.True(t, ok, "results must still be an array, got: %v", payload["results"])
	assert.Equal(t, 0, len(results), "corrupt load must yield empty results slice")

	warnings, ok := payload["warnings"].([]any)
	require.True(t, ok, "warnings must be a top-level array, got: %v", payload["warnings"])
	require.NotEmpty(t, warnings)
	firstWarning, _ := warnings[0].(string)
	assert.Contains(t, firstWarning, "loading results",
		"warning must name the load failure, got: %s", firstWarning)
}

// TestHandleMission_Result_UnknownIDReturnsError asserts that
// submitting a result for a mission that does not exist produces
// a structured tool error rather than silently creating one.
func TestHandleMission_Result_UnknownIDReturnsError(t *testing.T) {
	h := testHandlerWithMissions(t)
	result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "result",
		"mission_id": "m-9999-12-31-001",
		"result":     validResultYAMLFor("m-9999-12-31-001"),
	}))
	require.NoError(t, err)
	assert.True(t, result.IsError)
}

// --- Phase 3.7: mission log (classes 24-26) ---
//
// seedLogMission creates a mission via MCP, submits a result, and
// closes it — so the on-disk JSONL log carries create + result +
// close events. Helper so every log test stays focused on the
// method under test.
func seedLogMission(t *testing.T, h *Handler) string {
	t.Helper()
	createResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":   "create",
		"contract": validContractYAML,
	}))
	require.NoError(t, err)
	require.False(t, createResult.IsError, "create must succeed: %s", resultText(t, createResult))
	var created mission.Contract
	require.NoError(t, json.Unmarshal([]byte(resultText(t, createResult)), &created))

	submitResultForMCP(t, h, created.MissionID)

	closeResult, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "close",
		"mission_id": created.MissionID,
	}))
	require.NoError(t, err)
	require.False(t, closeResult.IsError, "close must succeed: %s", resultText(t, closeResult))
	return created.MissionID
}

// TestHandleMission_Log_MissingID covers class 24: a log call with
// no mission_id returns a structured error with an actionable
// message, not a panic or empty payload.
func TestHandleMission_Log_MissingID(t *testing.T) {
	h := testHandlerWithMissions(t)
	result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method": "log",
	}))
	require.NoError(t, err)
	assert.True(t, result.IsError)
	assert.Contains(t, resultText(t, result), "mission_id is required for log")
}

// TestHandleMission_Log_CleanRoundTrip covers the happy path: a
// mission with a clean log returns every event, no warnings. Both
// this and the filter tests seed the same three-event log so the
// class 25 test below can AND-compose filters against a known shape.
func TestHandleMission_Log_CleanRoundTrip(t *testing.T) {
	h := testHandlerWithMissions(t)
	id := seedLogMission(t, h)

	result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "log",
		"mission_id": id,
	}))
	require.NoError(t, err)
	require.False(t, result.IsError, "log must succeed: %s", resultText(t, result))

	var payload mission.LogPayload
	require.NoError(t, json.Unmarshal([]byte(resultText(t, result)), &payload))
	require.Len(t, payload.Events, 3)
	assert.Equal(t, "create", payload.Events[0].Event)
	assert.Equal(t, "result", payload.Events[1].Event)
	assert.Equal(t, "close", payload.Events[2].Event)
	assert.Empty(t, payload.Warnings)
}

// TestHandleMission_Log_AllFilters covers class 25: the log
// method accepts both filters and AND-composes them, parallel to
// the CLI path. Submitting one of each event type and filtering
// for `result` since epoch returns exactly the result row.
func TestHandleMission_Log_AllFilters(t *testing.T) {
	h := testHandlerWithMissions(t)
	id := seedLogMission(t, h)

	result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "log",
		"mission_id": id,
		"event":      "result",
		"since":      "2020-01-01T00:00:00Z",
	}))
	require.NoError(t, err)
	require.False(t, result.IsError)
	var payload mission.LogPayload
	require.NoError(t, json.Unmarshal([]byte(resultText(t, result)), &payload))
	require.Len(t, payload.Events, 1)
	assert.Equal(t, "result", payload.Events[0].Event)
}

// TestHandleMission_Log_UnparseableLinesCarryWarnings covers
// class 26: corrupting the on-disk log mid-file must surface as a
// warnings entry in the payload, and events must still contain
// every parseable line before and after the corruption. Load
// errors stay non-fatal — the reader is a post-mortem tool, not
// a strict validator.
func TestHandleMission_Log_UnparseableLinesCarryWarnings(t *testing.T) {
	h := testHandlerWithMissions(t)
	id := seedLogMission(t, h)

	// Plant a garbage line in the middle of the on-disk log. The
	// handler's missionStore is the one testHandlerWithMissions
	// wired; find its logPath via the store helper.
	logPath, err := h.missionStore.ContractPath(id)
	require.NoError(t, err)
	// ContractPath returns <root>/missions/<id>.yaml — the log
	// is a sibling at <root>/missions/<id>.jsonl. Swap the suffix.
	logPath = strings.TrimSuffix(logPath, ".yaml") + ".jsonl"
	raw, err := os.ReadFile(logPath)
	require.NoError(t, err)
	lines := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
	require.GreaterOrEqual(t, len(lines), 3)
	corrupted := []string{lines[0], "{garbage", lines[1], lines[2]}
	require.NoError(t, os.WriteFile(logPath, []byte(strings.Join(corrupted, "\n")+"\n"), 0o600))

	result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "log",
		"mission_id": id,
	}))
	require.NoError(t, err)
	require.False(t, result.IsError, "partial damage must not fail the call")

	var payload mission.LogPayload
	require.NoError(t, json.Unmarshal([]byte(resultText(t, result)), &payload))
	assert.Len(t, payload.Events, 3, "three good lines must still decode")
	require.Len(t, payload.Warnings, 1)
	assert.Contains(t, payload.Warnings[0], "line 2")
}

// TestHandleMission_Log_InvalidSince returns a structured error
// naming the bad timestamp so the caller can fix and retry.
func TestHandleMission_Log_InvalidSince(t *testing.T) {
	h := testHandlerWithMissions(t)
	id := seedLogMission(t, h)

	result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "log",
		"mission_id": id,
		"since":      "not-a-timestamp",
	}))
	require.NoError(t, err)
	assert.True(t, result.IsError)
	assert.Contains(t, resultText(t, result), "since")
	assert.Contains(t, resultText(t, result), "not-a-timestamp")
}

// TestHandleMission_Log_UnknownMissionID_Errors asserts that the
// log method reports a resolution failure on an unknown ID with
// the same MatchByPrefix error the other methods surface.
func TestHandleMission_Log_UnknownMissionID_Errors(t *testing.T) {
	h := testHandlerWithMissions(t)
	result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "log",
		"mission_id": "m-9999-12-31-777",
	}))
	require.NoError(t, err)
	assert.True(t, result.IsError)
	assert.Contains(t, resultText(t, result), "no mission matching prefix")
}

// TestHandleMission_Log_EmptyFilteredIsArrayNotNull asserts the
// A2-style regression guard for the log surface: filtering to
// zero rows must still emit `"events": []`, not `"events": null`.
func TestHandleMission_Log_EmptyFilteredIsArrayNotNull(t *testing.T) {
	h := testHandlerWithMissions(t)
	id := seedLogMission(t, h)

	result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "log",
		"mission_id": id,
		"event":      "no-such-event",
	}))
	require.NoError(t, err)
	require.False(t, result.IsError)
	text := resultText(t, result)
	assert.Contains(t, text, `"events": []`)
	assert.NotContains(t, text, `"events": null`)
}

// TestHandleMission_Log_WarningsNoRawControlBytes covers H2 on the
// MCP surface: a planted JSON line whose decode error would
// otherwise forward attacker-controlled control bytes to the MCP
// client must not surface ANY raw control bytes in the warnings
// payload. Parallel to the CLI test in
// internal/mission/log_test.go — the mission package sanitizes
// at source, so the MCP surface is tested for pipeline integrity.
func TestHandleMission_Log_WarningsNoRawControlBytes(t *testing.T) {
	h := testHandlerWithMissions(t)
	id := seedLogMission(t, h)

	// Plant a line whose unknown field name is an ESC sequence
	// (hidden via \u001b so the JSON is strict-valid).
	cpath, cpErr := h.missionStore.ContractPath(id)
	require.NoError(t, cpErr)
	logPath := strings.TrimSuffix(cpath, ".yaml") + ".jsonl"
	raw, err := os.ReadFile(logPath)
	require.NoError(t, err)
	lines := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
	require.GreaterOrEqual(t, len(lines), 3)
	attack := `{"ts":"2026-04-08T00:00:00Z","event":"create","actor":"x","\u001b[31m\u0007FAKE":1}`
	corrupted := []string{lines[0], attack, lines[1], lines[2]}
	require.NoError(t, os.WriteFile(logPath, []byte(strings.Join(corrupted, "\n")+"\n"), 0o600))

	result, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":     "log",
		"mission_id": id,
	}))
	require.NoError(t, err)
	require.False(t, result.IsError)

	text := resultText(t, result)
	// The JSON payload must not carry any raw bytes below 0x20
	// (except tab, LF, CR which the json encoder uses for
	// whitespace) or in [0x7f, 0x9f]. Walk the bytes directly.
	for i := 0; i < len(text); i++ {
		b := text[i]
		if b == '\t' || b == '\n' || b == '\r' || b == ' ' {
			continue
		}
		assert.False(t,
			b < 0x20 || (b >= 0x7f && b <= 0x9f),
			"MCP log payload must not carry raw control byte 0x%02x at offset %d", b, i)
	}
}

// Close through MCP runs the same git stage check as the command line.
func TestHandleMission_CloseAGitStage(t *testing.T) {
	h := testHandlerWithMissions(t)
	repo := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := testhelpers.GitCommand(append([]string{"-C", repo}, args...)...)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "git %v: %s", args, out)
	}
	git("init", "-q", "-b", "main")
	git("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-q", "--allow-empty", "-m", "base")
	h.missionStore.WithCheckoutRoot(repo)

	created, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
		"method":   "create",
		"contract": validContractYAML + "type: git\npipeline: gs-1\n",
	}))
	require.NoError(t, err)
	require.False(t, created.IsError, resultText(t, created))
	ids, err := h.missionStore.List()
	require.NoError(t, err)
	require.Len(t, ids, 1)
	runs := filepath.Join(h.missionStore.Root(), "runs")
	require.NoError(t, os.MkdirAll(runs, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(runs, "gs-1.yaml"), []byte("run: gs-1\npipeline: gs\n"+
		"template_hash: h\ncreated_at: 2026-01-01T00:00:00Z\nleader: claude\nstages:\n"+
		"  - name: open\n    missions: ["+ids[0]+"]\n"), 0o600))
	submitResultForMCP(t, h, ids[0])

	closeStage := func() *mcplib.CallToolResult {
		res, err := h.handleMission(context.Background(), callTool(map[string]interface{}{
			"method": "close", "mission_id": ids[0],
		}))
		require.NoError(t, err)
		return res
	}
	refused := closeStage()
	require.True(t, refused.IsError)
	assert.Contains(t, resultText(t, refused), "main, the default branch")
	git("switch", "-q", "-c", "feat/x")
	passed := closeStage()
	require.False(t, passed.IsError, resultText(t, passed))
	assert.Contains(t, resultText(t, passed), "recorded branch feat/x")
}
