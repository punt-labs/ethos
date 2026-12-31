package hook

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/punt-labs/ethos/v4/internal/attribute"
	"github.com/punt-labs/ethos/v4/internal/identity"
	"github.com/punt-labs/ethos/v4/internal/mission"
	"github.com/punt-labs/ethos/v4/internal/process"
	"github.com/punt-labs/ethos/v4/internal/role"
	"github.com/punt-labs/ethos/v4/internal/session"
	"github.com/punt-labs/ethos/v4/internal/team"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// captureSubagentStartOutput runs HandleSubagentStart and captures stdout.
// See captureStdout (capture_testhelpers_test.go) for the pipe/cleanup
// contract: it closes on every exit path, not just success.
func captureSubagentStartOutput(t *testing.T, input string, s identity.IdentityStore, ss *session.Store) string {
	t.Helper()
	out, err := captureStdout(t, func() error {
		return HandleSubagentStart(bytes.NewReader([]byte(input)), s, ss)
	})
	require.NoError(t, err)
	return out
}

func TestHandleSubagentStart_PersonaBlock(t *testing.T) {
	dir := t.TempDir()
	s := identity.NewStore(dir)
	ss := session.NewStore(dir)

	// Create a personality and writing style for the subagent identity.
	ps := attribute.NewStore(dir, attribute.Personalities)
	require.NoError(t, ps.Save(&attribute.Attribute{
		Slug:    "kernighan",
		Content: "# Kernighan\n\nA methodical systems programmer.\n\n- Simplicity first\n- Clarity over cleverness",
	}))
	ws := attribute.NewStore(dir, attribute.WritingStyles)
	require.NoError(t, ws.Save(&attribute.Attribute{
		Slug:    "kernighan-prose",
		Content: "# Kernighan Prose\n\nShort declarative sentences.\n\n- Under 25 words\n- Data over adjectives",
	}))
	ts := attribute.NewStore(dir, attribute.Talents)
	require.NoError(t, ts.Save(&attribute.Attribute{
		Slug:    "go-specialist",
		Content: "# Go Specialist",
	}))

	require.NoError(t, s.Save(&identity.Identity{
		Name:         "Brian K",
		Handle:       "bwk",
		Kind:         "agent",
		Personality:  "kernighan",
		WritingStyle: "kernighan-prose",
		Talents:      []string{"go-specialist"},
	}))

	// Create parent identity for the "reports to" line.
	require.NoError(t, s.Save(&identity.Identity{
		Name:   "Claude Agento",
		Handle: "claude",
		Kind:   "agent",
	}))

	// Create a session with a parent agent. Use FindClaudePID so
	// resolveParentLine can match the subagent's Parent field.
	claudePID := process.FindClaudePID()
	require.NoError(t, ss.Create("sub-test-1",
		session.Participant{AgentID: "user1", Persona: "jim"},
		session.Participant{AgentID: claudePID, Persona: "claude"},
		"", "",
	))

	payload := `{
		"agent_id": "sub-1",
		"agent_type": "bwk",
		"session_id": "sub-test-1"
	}`

	out := captureSubagentStartOutput(t, payload, s, ss)

	var result SubagentStartResult
	require.NoError(t, json.Unmarshal([]byte(out), &result))

	ctx := result.HookSpecificOutput.AdditionalContext
	assert.Contains(t, ctx, "You are Brian K (bwk)")
	assert.Contains(t, ctx, "A methodical systems programmer.")
	assert.Contains(t, ctx, "## Personality")
	assert.Contains(t, ctx, "Simplicity first")
	assert.Contains(t, ctx, "## Writing Style")
	assert.Contains(t, ctx, "Under 25 words")
	assert.Contains(t, ctx, "## Talents")
	assert.Contains(t, ctx, "go-specialist")
	assert.Contains(t, ctx, "You report to Claude Agento (claude).")
	assert.Equal(t, "SubagentStart", result.HookSpecificOutput.HookEventName)
}

// TestHandleSubagentStart_ParentLine_ToleratesLegacyKeyedPrimary pins the
// round 2 finding: a session created before DES-074 keys its primary
// participant on process.LegacyClaudePID (the walk-derived PID). A NEW
// subagent spawned against that in-flight session after the fix deploys
// sets its own Parent field from the current process.FindClaudePID
// (CLAUDE_PID, corroborated) — a DIFFERENT value — so resolveParentLine
// must also try the legacy key before giving up on "You report to ...".
func TestHandleSubagentStart_ParentLine_ToleratesLegacyKeyedPrimary(t *testing.T) {
	dir := t.TempDir()
	s := identity.NewStore(dir)
	ss := session.NewStore(dir)

	// BuildPersonaBlock (and so the "You report to ..." line it carries)
	// only fires when the identity has personality or writing-style
	// content — give bwk a minimal personality so this test reaches the
	// parent-line resolution it's actually about.
	ps := attribute.NewStore(dir, attribute.Personalities)
	require.NoError(t, ps.Save(&attribute.Attribute{
		Slug:    "kernighan",
		Content: "# Kernighan\n\nA methodical systems programmer.\n\n- Simplicity first",
	}))
	require.NoError(t, s.Save(&identity.Identity{
		Name: "Brian K", Handle: "bwk", Kind: "agent", Personality: "kernighan",
	}))
	require.NoError(t, s.Save(&identity.Identity{
		Name: "Claude Agento", Handle: "claude", Kind: "agent",
	}))

	// Force a live, corroborating CLAUDE_PID distinct from the walk
	// result: our GRANDPARENT, not our immediate parent, since in an
	// environment with no real "claude" ancestor (CI, a detached process)
	// the walk's own fallback is exactly os.Getppid() (see resolve.
	// TestResolve_ToleratesLegacyKeyedParticipant for the same trick).
	parentPID := os.Getppid()
	grandparentPID, err := process.ParentPID(parentPID)
	require.NoError(t, err, "need a real grandparent to run this test")
	t.Setenv("CLAUDE_PID", strconv.Itoa(grandparentPID))
	legacyPID := process.LegacyClaudePID()
	preferredPID := process.FindClaudePID()
	require.NotEqual(t, legacyPID, preferredPID,
		"test setup requires the legacy and preferred keys to differ")

	// The primary participant is keyed on the LEGACY PID, as a
	// pre-DES-074 SessionStart would have written it.
	require.NoError(t, ss.Create("sub-test-legacy",
		session.Participant{AgentID: "user1", Persona: "jim"},
		session.Participant{AgentID: legacyPID, Persona: "claude"},
		"", "",
	))

	payload := `{
		"agent_id": "sub-1",
		"agent_type": "bwk",
		"session_id": "sub-test-legacy"
	}`

	out := captureSubagentStartOutput(t, payload, s, ss)

	var result SubagentStartResult
	require.NoError(t, json.Unmarshal([]byte(out), &result))
	ctx := result.HookSpecificOutput.AdditionalContext
	assert.Contains(t, ctx, "You report to Claude Agento (claude).",
		"must resolve the parent line via the legacy-keyed primary participant")
}

// TestHandleSubagentStart_ParentLine_PreferredWinsOverEarlierLegacy pins
// the mission 005 finding B: resolveParentLine must scan ALL participants
// for the preferred key BEFORE ever falling back to the legacy key — a
// single loop testing both keys per participant, in roster order, would
// let a legacy-keyed participant appearing EARLIER in the roster win over
// a correct, preferred-keyed one appearing later. The predecessor test
// (ToleratesLegacyKeyedPrimary, above) builds a roster with NO
// preferred-keyed participant at all, so it cannot catch this: the
// fallback firing and the fallback WINNING when it should not both look
// identical to that test. This one puts a stale legacy-keyed record
// first and the correct, current, preferred-keyed record second, and
// requires the SECOND (correct) one to win.
func TestHandleSubagentStart_ParentLine_PreferredWinsOverEarlierLegacy(t *testing.T) {
	dir := t.TempDir()
	s := identity.NewStore(dir)
	ss := session.NewStore(dir)

	ps := attribute.NewStore(dir, attribute.Personalities)
	require.NoError(t, ps.Save(&attribute.Attribute{
		Slug:    "kernighan",
		Content: "# Kernighan\n\nA methodical systems programmer.\n\n- Simplicity first",
	}))
	require.NoError(t, s.Save(&identity.Identity{
		Name: "Brian K", Handle: "bwk", Kind: "agent", Personality: "kernighan",
	}))
	require.NoError(t, s.Save(&identity.Identity{
		Name: "Claude Agento", Handle: "claude", Kind: "agent",
	}))
	require.NoError(t, s.Save(&identity.Identity{
		Name: "Stale Ghost", Handle: "stale-ghost", Kind: "agent",
	}))

	parentPID := os.Getppid()
	grandparentPID, err := process.ParentPID(parentPID)
	require.NoError(t, err, "need a real grandparent to run this test")
	t.Setenv("CLAUDE_PID", strconv.Itoa(grandparentPID))
	legacyPID := process.LegacyClaudePID()
	preferredPID := process.FindClaudePID()
	require.NotEqual(t, legacyPID, preferredPID,
		"test setup requires the legacy and preferred keys to differ")

	// The STALE legacy-keyed record comes FIRST in participant order; the
	// CORRECT, current, preferred-keyed record comes second. A single-pass
	// loop testing both keys per participant would return "stale-ghost"
	// here, since it is encountered first and matches on its own pass.
	require.NoError(t, ss.Create("sub-test-order",
		session.Participant{AgentID: "user1", Persona: "jim"},
		session.Participant{AgentID: legacyPID, Persona: "stale-ghost"},
		"", "",
	))
	require.NoError(t, ss.Join("sub-test-order", session.Participant{
		AgentID: preferredPID, Persona: "claude",
	}))

	payload := `{
		"agent_id": "sub-1",
		"agent_type": "bwk",
		"session_id": "sub-test-order"
	}`

	out := captureSubagentStartOutput(t, payload, s, ss)

	var result SubagentStartResult
	require.NoError(t, json.Unmarshal([]byte(out), &result))
	ctx := result.HookSpecificOutput.AdditionalContext
	assert.Contains(t, ctx, "You report to Claude Agento (claude).",
		"the correct, preferred-keyed participant must win regardless of roster order")
	assert.NotContains(t, ctx, "Stale Ghost",
		"a stale legacy-keyed participant appearing earlier must never beat the correct preferred-keyed one")
}

func TestHandleSubagentStart_WithExtensions(t *testing.T) {
	dir := t.TempDir()
	s := identity.NewStore(dir)
	ss := session.NewStore(dir)

	ps := attribute.NewStore(dir, attribute.Personalities)
	require.NoError(t, ps.Save(&attribute.Attribute{
		Slug:    "kernighan",
		Content: "# Kernighan\n\nA methodical systems programmer.\n\n- Simplicity first",
	}))
	ws := attribute.NewStore(dir, attribute.WritingStyles)
	require.NoError(t, ws.Save(&attribute.Attribute{
		Slug:    "kernighan-prose",
		Content: "# Kernighan Prose\n\nShort declarative sentences.",
	}))

	require.NoError(t, s.Save(&identity.Identity{
		Name:         "Brian K",
		Handle:       "bwk",
		Kind:         "agent",
		Personality:  "kernighan",
		WritingStyle: "kernighan-prose",
	}))

	// Write extension with session_context.
	require.NoError(t, s.ExtSet("bwk", "quarry", "session_context", "memory instructions here"))

	claudePID := process.FindClaudePID()
	require.NoError(t, ss.Create("ext-test-1",
		session.Participant{AgentID: "user1", Persona: "jim"},
		session.Participant{AgentID: claudePID, Persona: ""},
		"", "",
	))

	payload := `{
		"agent_id": "sub-ext-1",
		"agent_type": "bwk",
		"session_id": "ext-test-1"
	}`

	out := captureSubagentStartOutput(t, payload, s, ss)

	var result SubagentStartResult
	require.NoError(t, json.Unmarshal([]byte(out), &result))

	ctx := result.HookSpecificOutput.AdditionalContext
	assert.Contains(t, ctx, "You are Brian K (bwk)")
	assert.Contains(t, ctx, "A methodical systems programmer.")
	assert.Contains(t, ctx, "memory instructions here")
}

func TestHandleSubagentStart_NoExtensions(t *testing.T) {
	dir := t.TempDir()
	s := identity.NewStore(dir)
	ss := session.NewStore(dir)

	ps := attribute.NewStore(dir, attribute.Personalities)
	require.NoError(t, ps.Save(&attribute.Attribute{
		Slug:    "kernighan",
		Content: "# Kernighan\n\nA methodical systems programmer.\n\n- Simplicity first",
	}))
	ws := attribute.NewStore(dir, attribute.WritingStyles)
	require.NoError(t, ws.Save(&attribute.Attribute{
		Slug:    "kernighan-prose",
		Content: "# Kernighan Prose\n\nShort declarative sentences.",
	}))

	require.NoError(t, s.Save(&identity.Identity{
		Name:         "Brian K",
		Handle:       "bwk",
		Kind:         "agent",
		Personality:  "kernighan",
		WritingStyle: "kernighan-prose",
	}))

	// No extensions written -- bwk.ext/ does not exist.

	claudePID := process.FindClaudePID()
	require.NoError(t, ss.Create("noext-test-1",
		session.Participant{AgentID: "user1", Persona: "jim"},
		session.Participant{AgentID: claudePID, Persona: ""},
		"", "",
	))

	payload := `{
		"agent_id": "sub-noext-1",
		"agent_type": "bwk",
		"session_id": "noext-test-1"
	}`

	out := captureSubagentStartOutput(t, payload, s, ss)

	var result SubagentStartResult
	require.NoError(t, json.Unmarshal([]byte(out), &result))

	ctx := result.HookSpecificOutput.AdditionalContext
	assert.Contains(t, ctx, "You are Brian K (bwk)")
	assert.Contains(t, ctx, "A methodical systems programmer.")
	assert.NotContains(t, ctx, "memory instructions")
}

func TestHandleSubagentStart_ExtensionWithoutSessionContext(t *testing.T) {
	dir := t.TempDir()
	s := identity.NewStore(dir)
	ss := session.NewStore(dir)

	ps := attribute.NewStore(dir, attribute.Personalities)
	require.NoError(t, ps.Save(&attribute.Attribute{
		Slug:    "kernighan",
		Content: "# Kernighan\n\nA methodical systems programmer.\n\n- Simplicity first",
	}))
	ws := attribute.NewStore(dir, attribute.WritingStyles)
	require.NoError(t, ws.Save(&attribute.Attribute{
		Slug:    "kernighan-prose",
		Content: "# Kernighan Prose\n\nShort declarative sentences.",
	}))

	require.NoError(t, s.Save(&identity.Identity{
		Name:         "Brian K",
		Handle:       "bwk",
		Kind:         "agent",
		Personality:  "kernighan",
		WritingStyle: "kernighan-prose",
	}))

	// Write extension with a key other than session_context.
	require.NoError(t, s.ExtSet("bwk", "quarry", "provider", "some-value"))

	claudePID := process.FindClaudePID()
	require.NoError(t, ss.Create("extnosc-test-1",
		session.Participant{AgentID: "user1", Persona: "jim"},
		session.Participant{AgentID: claudePID, Persona: ""},
		"", "",
	))

	payload := `{
		"agent_id": "sub-extnosc-1",
		"agent_type": "bwk",
		"session_id": "extnosc-test-1"
	}`

	out := captureSubagentStartOutput(t, payload, s, ss)

	var result SubagentStartResult
	require.NoError(t, json.Unmarshal([]byte(out), &result))

	ctx := result.HookSpecificOutput.AdditionalContext
	assert.Contains(t, ctx, "You are Brian K (bwk)")
	assert.Contains(t, ctx, "A methodical systems programmer.")
	assert.NotContains(t, ctx, "some-value")
}

func TestHandleSubagentStart_NoMatchingPersona_NoOutput(t *testing.T) {
	dir := t.TempDir()
	s := identity.NewStore(dir)
	ss := session.NewStore(dir)

	// Create a session but no identity for the agent_type.
	require.NoError(t, ss.Create("sub-test-2",
		session.Participant{AgentID: "user1", Persona: "jim"},
		session.Participant{AgentID: "leader-pid", Persona: "claude"},
		"", "",
	))

	payload := `{
		"agent_id": "sub-2",
		"agent_type": "code-reviewer",
		"session_id": "sub-test-2"
	}`

	out := captureSubagentStartOutput(t, payload, s, ss)
	assert.Equal(t, "", out)
}

func TestHandleSubagentStart_PersonaNoPersonality_GracefulFallback(t *testing.T) {
	dir := t.TempDir()
	s := identity.NewStore(dir)
	ss := session.NewStore(dir)

	// Identity with no personality or writing style -- just name/handle/kind.
	require.NoError(t, s.Save(&identity.Identity{
		Name:   "Reviewer Bot",
		Handle: "reviewer",
		Kind:   "agent",
	}))

	require.NoError(t, ss.Create("sub-test-3",
		session.Participant{AgentID: "user1", Persona: "jim"},
		session.Participant{AgentID: "leader-pid", Persona: "claude"},
		"", "",
	))

	payload := `{
		"agent_id": "sub-3",
		"agent_type": "reviewer",
		"session_id": "sub-test-3"
	}`

	out := captureSubagentStartOutput(t, payload, s, ss)

	// No personality or writing style means BuildPersonaBlock returns "".
	// The handler should emit nothing in this case.
	assert.Equal(t, "", out)
}

// --- Phase 3.3 verifier hash gate tests (DES-033) ---
//
// These tests exercise the SubagentStart hook's frozen-evaluator
// enforcement: the handler refuses to spawn a subagent when the
// pinned evaluator hash on any open mission disagrees with the
// recomputed hash from current identity content.

// setupVerifierTest builds the full dependency graph for a verifier-
// gate test: identity store with the named handle seeded, attribute
// stores with personality/writing-style/talent files written, mission
// store, session store, and HashSources. Returns everything the test
// needs to mutate the world between contract create and verifier
// spawn — exactly the integration shape DES-033 specifies.
func setupVerifierTest(t *testing.T, evaluator string) (
	dir string,
	idStore *identity.Store,
	missionStore *mission.Store,
	sessionStore *session.Store,
	hashSources mission.HashSources,
) {
	t.Helper()
	dir = t.TempDir()
	idStore = identity.NewStore(dir)
	missionStore = mission.NewStore(dir)
	sessionStore = session.NewStore(dir)

	// Seed personality, writing style, and talent files.
	personalities := attribute.NewStore(dir, attribute.Personalities)
	require.NoError(t, personalities.Save(&attribute.Attribute{
		Slug:    "bernstein",
		Content: "# Bernstein\n\nMethodical security review.\n",
	}))
	writingStyles := attribute.NewStore(dir, attribute.WritingStyles)
	require.NoError(t, writingStyles.Save(&attribute.Attribute{
		Slug:    "bernstein-prose",
		Content: "# Bernstein Prose\n\nShort declarative sentences.\n",
	}))
	talents := attribute.NewStore(dir, attribute.Talents)
	require.NoError(t, talents.Save(&attribute.Attribute{
		Slug:    "security",
		Content: "# Security\n\nThreat modeling.\n",
	}))

	require.NoError(t, idStore.Save(&identity.Identity{
		Name:         "Dan B",
		Handle:       evaluator,
		Kind:         "agent",
		Personality:  "bernstein",
		WritingStyle: "bernstein-prose",
		Talents:      []string{"security"},
	}))

	hs, err := mission.NewLiveHashSources(idStore,
		role.NewLayeredStore("", dir),
		team.NewLayeredStore("", dir),
	)
	require.NoError(t, err)
	hashSources = hs
	return
}

// validVerifierContract returns a fully-populated mission contract
// naming the given evaluator. Server-controlled fields are left
// empty for ApplyServerFields to fill in.
func validVerifierContract(evaluator string) mission.Contract {
	return mission.Contract{
		Leader: "claude",
		Worker: "bwk",
		Evaluator: mission.Evaluator{
			Handle: evaluator,
		},
		Inputs: mission.Inputs{
			Ticket: "ethos-07m.7",
		},
		WriteSet:        []string{"internal/test/"},
		SuccessCriteria: []string{"hash gate is enforced"},
		Budget: mission.Budget{
			Rounds:              3,
			ReflectionAfterEach: true,
		},
	}
}

// runHookForVerifier captures HandleSubagentStartWithDeps's behavior
// for a spawn payload. missionID is the MISSION_ID the spawn declares
// (empty for an ad-hoc spawn with no mission). The gate binds by
// (mission_id, role), so the declared mission is what decides whether
// the spawn is a verifier — a handle scan is no longer enough
// (ethos-z69l). Returns the handler's error and whatever it wrote to
// stdout.
func runHookForVerifier(
	t *testing.T,
	idStore *identity.Store,
	ss *session.Store,
	missions *mission.Store,
	hash mission.HashSources,
	agentType string,
	missionID string,
) (string, error) {
	t.Helper()

	t.Setenv("MISSION_ID", missionID)

	// Spawn a session so the join path has a target. The session
	// store has no Exists method; Load with an os-not-exist error
	// is the closest equivalent.
	sessionID := "verifier-test-" + agentType
	if _, err := ss.Load(sessionID); err != nil {
		require.NoError(t, ss.Create(sessionID,
			session.Participant{AgentID: "user1", Persona: "jim"},
			session.Participant{AgentID: "leader-pid", Persona: "claude"},
			"", "",
		))
	}

	payload := fmt.Sprintf(`{"agent_id":"sub-verifier","agent_type":%q,"session_id":%q}`,
		agentType, sessionID)

	// captureStdout returns the hook's error rather than asserting it —
	// callers of runHookForVerifier want to inspect a refusal, not treat
	// it as a test failure.
	return captureStdout(t, func() error {
		return HandleSubagentStartWithDeps(bytes.NewReader([]byte(payload)), SubagentStartDeps{
			Identities: idStore,
			Sessions:   ss,
			Missions:   missions,
			Hash:       hash,
		})
	})
}

// TestSubagentStart_VerifierMatchingHashAllowsSpawn asserts the happy
// path: a freshly created mission has its evaluator's content
// unchanged on disk, so the recomputed hash matches the pinned hash
// and the spawn is allowed (no error returned).
//
// Phase 3.5 changes the shape of the successful injection: instead of
// the normal persona block, a verifier spawn receives the isolation
// block containing the mission contract, verification criteria, and
// file allowlist. The persona block is deliberately suppressed — the
// verifier operates against the pinned contract, not against worker
// scratch or parent context derived from the persona chain.
func TestSubagentStart_VerifierMatchingHashAllowsSpawn(t *testing.T) {
	_, idStore, missions, sessions, hash := setupVerifierTest(t, "djb")

	c := validVerifierContract("djb")
	require.NoError(t, missions.ApplyServerFields(&c, time.Now(), hash))
	require.NoError(t, missions.Create(&c))

	out, err := runHookForVerifier(t, idStore, sessions, missions, hash, "djb", c.MissionID)
	require.NoError(t, err, "matching hash must allow the spawn")
	// Phase 3.5 isolation block replaces the persona block for
	// verifier spawns. The block identifies the mission and the
	// verifier, lists the contract, verification criteria, and the
	// allowlist. The persona identity (name, personality body) is
	// deliberately suppressed.
	assert.Contains(t, out, "Verifier context", "isolation block header must be emitted")
	assert.Contains(t, out, c.MissionID, "isolation block must name the mission")
	assert.Contains(t, out, "frozen verifier", "isolation block must name the verifier role")
	assert.NotContains(t, out, "Dan B",
		"Phase 3.5: the persona block is suppressed on verifier spawns")
}

// TestSubagentStart_VerifierDriftedPersonalityRefusesSpawn asserts the
// load-bearing invariant from DES-033: editing the evaluator's
// personality file between mission create and verifier spawn refuses
// the spawn with an actionable error message.
//
// The error names the mission, the evaluator handle, the rollup drift
// (`pinned ... -> current ...`), the per-section content breakdown so
// the operator can see which file they edited, and BOTH recovery
// options (revert the edit or close+relaunch).
func TestSubagentStart_VerifierDriftedPersonalityRefusesSpawn(t *testing.T) {
	dir, idStore, missions, sessions, hash := setupVerifierTest(t, "djb")

	c := validVerifierContract("djb")
	require.NoError(t, missions.ApplyServerFields(&c, time.Now(), hash))
	require.NoError(t, missions.Create(&c))

	// Mutate the evaluator's personality file ON DISK between create
	// and spawn. This is the exact attacker model the gate exists
	// to defeat.
	personalityPath := filepath.Join(dir, "personalities", "bernstein.md")
	require.NoError(t, os.WriteFile(
		personalityPath,
		[]byte("# Bernstein\n\nDrifted content.\nNew rules.\n"),
		0o600,
	))

	_, err := runHookForVerifier(t, idStore, sessions, missions, hash, "djb", c.MissionID)
	require.Error(t, err, "drifted personality must refuse the spawn")
	msg := err.Error()
	assert.Contains(t, msg, c.MissionID, "error must name the mission")
	assert.Contains(t, msg, "djb", "error must name the evaluator handle")
	assert.Contains(t, msg, "pinned ", "error must label the pinned hash")
	assert.Contains(t, msg, "current ", "error must label the current hash")
	assert.Contains(t, msg, "current content sections", "error must list the current per-section hashes")
	assert.Contains(t, msg, "personality:", "error must name the personality section")
	assert.Contains(t, msg, "writing_style:", "error must name the writing_style section")
	assert.Contains(t, msg, `talent "security"`, "error must name each talent by slug")
	assert.Contains(t, msg, "revert the edit", "error must offer the revert recovery path")
	assert.Contains(t, msg, "relaunch", "error must offer the relaunch recovery path")
}

// TestSubagentStart_HashRefusalClosesSkeletonAborted is the DES-054
// phase 2d round 2 anchor: when the verifier hash gate refuses a Tier B
// verifier spawn AND the dispatch path has already written a delegation
// skeleton (MISSION_ID + DELEGATION_ID both set in env, StoreRoot wired
// in deps), the subagent-start hook finalizes the skeleton record with
// verdict=aborted before returning the refusal error.
//
// The test stages the on-disk skeleton directly via WriteDelegationSkeleton
// (the same writer the pretooluse_dispatch path uses) so the assertion
// is on the close path alone, not the full Tier B chain.
func TestSubagentStart_HashRefusalClosesSkeletonAborted(t *testing.T) {
	dir, idStore, missions, sessions, hash := setupVerifierTest(t, "djb")

	c := validVerifierContract("djb")
	require.NoError(t, missions.ApplyServerFields(&c, time.Now(), hash))
	require.NoError(t, missions.Create(&c))

	// Drift the evaluator's personality so the hash gate refuses.
	personalityPath := filepath.Join(dir, "personalities", "bernstein.md")
	require.NoError(t, os.WriteFile(
		personalityPath,
		[]byte("# Bernstein\n\nDrifted between create and verifier spawn.\n"),
		0o600,
	))

	// Pre-write the skeleton the way pretooluse_dispatch does. The repo
	// tree for this test lives under the same temp dir so DelegationDir
	// resolves to a writable location.
	repoRoot := dir
	delegationID := "d-2026-05-22-001"
	_, err := mission.WriteDelegationSkeleton(repoRoot, c.MissionID, delegationID,
		mission.DelegationSkeleton{
			Tier:      mission.TierB,
			AgentType: "djb",
		})
	require.NoError(t, err)

	// Both env vars set; the hash refusal must finalize the skeleton.
	t.Setenv("MISSION_ID", c.MissionID)
	t.Setenv("DELEGATION_ID", delegationID)

	sessionID := "verifier-test-djb"
	require.NoError(t, sessions.Create(sessionID,
		session.Participant{AgentID: "user1", Persona: "jim"},
		session.Participant{AgentID: "leader-pid", Persona: "claude"},
		"", "",
	))

	payload := `{"agent_id":"sub-verifier","agent_type":"djb","session_id":"verifier-test-djb"}`

	hookErr := HandleSubagentStartWithDeps(bytes.NewReader([]byte(payload)),
		SubagentStartDeps{
			Identities: idStore,
			Sessions:   sessions,
			Missions:   missions,
			Hash:       hash,
			// StoreRoot backs the skeleton close (the store write); RepoRoot
			// backs the write-set walk. The skeleton was staged under
			// repoRoot, so both point there in this single-tree fixture.
			RepoRoot:  repoRoot,
			StoreRoot: repoRoot,
		})
	require.Error(t, hookErr, "drifted hash must refuse the spawn")

	// The skeleton record must now carry verdict=aborted and a ClosedAt.
	recordPath := filepath.Join(
		mission.DelegationDir(repoRoot, c.MissionID, delegationID),
		"record.yaml",
	)
	d, err := mission.LoadDelegation(recordPath)
	require.NoError(t, err)
	assert.Equal(t, mission.DelegationVerdictAborted, d.Verdict,
		"hash refusal must finalize the skeleton with verdict=aborted")
	assert.NotEmpty(t, d.ClosedAt,
		"hash refusal must stamp closed_at on the skeleton")
}

// TestSubagentStart_VerifierDriftScopedToDeclaredMission asserts the
// per-mission binding (ethos-z69l): when one evaluator's content is
// shared by several open missions and the operator edits it, the
// refusal names ONLY the mission the spawn declares — not an aggregate
// of every mission that pins the same handle. A verifier spawn serves
// exactly one mission, so its verdict integrity depends on that one
// mission's pinned hash alone.
func TestSubagentStart_VerifierDriftScopedToDeclaredMission(t *testing.T) {
	dir, idStore, missions, sessions, hash := setupVerifierTest(t, "djb")

	// Two missions naming djb as evaluator, disjoint write_sets so
	// Phase 3.2's cross-mission conflict check does not collapse them.
	c1 := validVerifierContract("djb")
	c1.WriteSet = []string{"internal/multi/a/"}
	require.NoError(t, missions.ApplyServerFields(&c1, time.Now(), hash))
	require.NoError(t, missions.Create(&c1))

	c2 := validVerifierContract("djb")
	c2.WriteSet = []string{"internal/multi/b/"}
	require.NoError(t, missions.ApplyServerFields(&c2, time.Now(), hash))
	require.NoError(t, missions.Create(&c2))

	// One edit to the evaluator's personality drifts both pinned hashes.
	personalityPath := filepath.Join(dir, "personalities", "bernstein.md")
	require.NoError(t, os.WriteFile(
		personalityPath,
		[]byte("# Bernstein\n\nDrifted content across two missions.\n"),
		0o600,
	))

	// Spawn declaring c1: the refusal names c1 and nothing else.
	_, err := runHookForVerifier(t, idStore, sessions, missions, hash, "djb", c1.MissionID)
	require.Error(t, err, "drift on the declared mission must refuse the spawn")
	msg := err.Error()
	assert.Contains(t, msg, c1.MissionID, "error must name the declared mission")
	assert.NotContains(t, msg, c2.MissionID,
		"error must NOT name a different open mission the spawn does not serve")
	assert.Contains(t, msg, "revert the edit", "error must offer the revert recovery path")
	assert.Contains(t, msg, "relaunch", "error must offer the relaunch recovery path")
	assert.Equal(t, 1, strings.Count(msg, "current content sections"),
		"the content-sections block must appear exactly once")
}

// TestSubagentStart_WorkerSpawnNotMisboundAsOtherMissionVerifier is the
// direct ethos-z69l regression: a handle that is worker on mission A
// and evaluator on mission B, dispatched to WORK A (MISSION_ID=A), must
// bind to A as a worker — it must NOT be treated as B's frozen
// verifier and must NOT enforce B's write-set. Before the fix the hook
// scanned all open missions by handle, so the worker spawn matched B's
// evaluator and refused (or isolated) under the wrong contract.
func TestSubagentStart_WorkerSpawnNotMisboundAsOtherMissionVerifier(t *testing.T) {
	dir, idStore, missions, sessions, hash := setupVerifierTest(t, "djb")

	// Seed a persona for mdm so the normal (worker) injection path has
	// content to render. mdm is the overlapping handle.
	require.NoError(t, attribute.NewStore(dir, attribute.Personalities).Save(&attribute.Attribute{
		Slug:    "mcilroy",
		Content: "# McIlroy\n\nDo one thing well.\n",
	}))
	require.NoError(t, idStore.Save(&identity.Identity{
		Name:        "Doug M",
		Handle:      "mdm",
		Kind:        "agent",
		Personality: "mcilroy",
	}))

	// Mission A: mdm is the WORKER, djb the evaluator.
	a := validVerifierContract("djb")
	a.Worker = "mdm"
	a.WriteSet = []string{"internal/collide/a/"}
	require.NoError(t, missions.ApplyServerFields(&a, time.Now(), hash))
	require.NoError(t, missions.Create(&a))

	// Mission B: mdm is the EVALUATOR.
	b := validVerifierContract("mdm")
	b.WriteSet = []string{"internal/collide/b/"}
	require.NoError(t, missions.ApplyServerFields(&b, time.Now(), hash))
	require.NoError(t, missions.Create(&b))

	// Spawn mdm to WORK mission A. The declared MISSION_ID is A, where
	// mdm is the worker — so no verifier gate, no B isolation block.
	out, err := runHookForVerifier(t, idStore, sessions, missions, hash, "mdm", a.MissionID)
	require.NoError(t, err,
		"a worker spawn declaring its own mission must not be refused as another mission's verifier")

	var result SubagentStartResult
	require.NoError(t, json.Unmarshal([]byte(out), &result))
	ctx := result.HookSpecificOutput.AdditionalContext
	assert.NotContains(t, ctx, "Verifier context",
		"worker spawn must NOT receive mission B's verifier isolation block")
	assert.NotContains(t, ctx, b.MissionID,
		"worker spawn must NOT be bound to mission B")
	assert.Contains(t, ctx, "Doug M",
		"worker spawn must receive its normal persona block")
	assert.Nil(t, result.Env,
		"worker spawn must NOT carry the verifier allowlist env of another mission")
}

// TestSubagentStart_VerifierDriftedWritingStyleRefusesSpawn asserts
// that drift in any one content source — not just personality — is
// detected. The hash function covers all four (DES-033); this test
// covers writing style as a representative second source.
func TestSubagentStart_VerifierDriftedWritingStyleRefusesSpawn(t *testing.T) {
	dir, idStore, missions, sessions, hash := setupVerifierTest(t, "djb")

	c := validVerifierContract("djb")
	require.NoError(t, missions.ApplyServerFields(&c, time.Now(), hash))
	require.NoError(t, missions.Create(&c))

	stylePath := filepath.Join(dir, "writing-styles", "bernstein-prose.md")
	require.NoError(t, os.WriteFile(
		stylePath,
		[]byte("# Bernstein Prose\n\nLonger sentences are now allowed.\n"),
		0o600,
	))

	_, err := runHookForVerifier(t, idStore, sessions, missions, hash, "djb", c.MissionID)
	require.Error(t, err, "drifted writing style must refuse the spawn")
	assert.Contains(t, err.Error(), c.MissionID)
}

// TestSubagentStart_VerifierDriftedTalentRefusesSpawn covers a third
// content source — talents — to keep the table covered. Adding a new
// content source to DES-033 should add a row here.
func TestSubagentStart_VerifierDriftedTalentRefusesSpawn(t *testing.T) {
	dir, idStore, missions, sessions, hash := setupVerifierTest(t, "djb")

	c := validVerifierContract("djb")
	require.NoError(t, missions.ApplyServerFields(&c, time.Now(), hash))
	require.NoError(t, missions.Create(&c))

	talentPath := filepath.Join(dir, "talents", "security.md")
	require.NoError(t, os.WriteFile(
		talentPath,
		[]byte("# Security\n\nNew threat-modeling rules.\n"),
		0o600,
	))

	_, err := runHookForVerifier(t, idStore, sessions, missions, hash, "djb", c.MissionID)
	require.Error(t, err, "drifted talent content must refuse the spawn")
	assert.Contains(t, err.Error(), c.MissionID)
}

// TestSubagentStart_VerifierGateNoOpForUnrelatedAgentType asserts that
// a subagent spawn for an agent_type that is NOT the evaluator of any
// open mission passes through unchanged. The gate must not block
// general subagent activity.
func TestSubagentStart_VerifierGateNoOpForUnrelatedAgentType(t *testing.T) {
	_, idStore, missions, sessions, hash := setupVerifierTest(t, "djb")

	c := validVerifierContract("djb")
	require.NoError(t, missions.ApplyServerFields(&c, time.Now(), hash))
	require.NoError(t, missions.Create(&c))

	// Spawn a different agent type. The gate must not block.
	_, err := runHookForVerifier(t, idStore, sessions, missions, hash, "bwk", c.MissionID)
	require.NoError(t, err)
}

// TestSubagentStart_VerifierGateNoOpForClosedMission asserts that
// missions that have transitioned to a terminal status are out of
// the gate's purview. The contract is no longer active; drift is
// historically interesting but not actionable.
func TestSubagentStart_VerifierGateNoOpForClosedMission(t *testing.T) {
	dir, idStore, missions, sessions, hash := setupVerifierTest(t, "djb")

	c := validVerifierContract("djb")
	require.NoError(t, missions.ApplyServerFields(&c, time.Now(), hash))
	require.NoError(t, missions.Create(&c))
	// Phase 3.6: Close requires a result artifact for the current
	// round. Submit one before closing so the test exercises the
	// verifier-gate no-op path, not the Phase 3.6 gate refusal.
	require.NoError(t, missions.AppendResult(c.MissionID, &mission.Result{
		Mission:    c.MissionID,
		Round:      c.CurrentRound,
		Author:     c.Worker,
		Verdict:    mission.VerdictPass,
		Confidence: 0.9,
		Evidence: []mission.EvidenceCheck{
			{Name: "make check", Status: mission.EvidenceStatusPass},
		},
	}))
	_, err := missions.Close(c.MissionID, mission.StatusClosed)
	require.NoError(t, err)

	// Drift the personality. A closed mission must NOT block the spawn.
	personalityPath := filepath.Join(dir, "personalities", "bernstein.md")
	require.NoError(t, os.WriteFile(
		personalityPath,
		[]byte("# Bernstein\n\nClosed mission, drift is allowed now.\n"),
		0o600,
	))

	_, err = runHookForVerifier(t, idStore, sessions, missions, hash, "djb", c.MissionID)
	require.NoError(t, err, "closed mission must not block verifier spawn")
}

// TestSubagentStart_LoudSkipDiagnosticForOpenMissionEvaluator is the
// ethos-yf6n regression. docs/spec-hook-gates.tex (merged PR #530)
// proves that checkVerifierHash's empty-declaredMissionID branch,
// left mute, reaches a silent-disabled state whenever the spawn
// handle is, in fact, the evaluator of an open mission: the frozen-
// evaluator gate and ETHOS_VERIFIER_ALLOWLIST write-set enforcement
// are both inactive for the spawn with nothing to show it. Bead
// ethos-yf6n is triaged DO NOT FIX AS PROPOSED — this asserts only
// the diagnostic. The spawn must still be allowed through exactly as
// before (gating is unchanged).
//
// The diagnostic must reach the OPERATOR, not just stderr: every hook
// script this plugin ships redirects the subprocess's stderr into a
// per-operator, unrotated log file nothing reads
// (plugin/hooks/subagent-start.sh), so stderr alone is, in
// deployment, silent. The session-visible channels are the hook's
// JSON output: hookSpecificOutput.additionalContext (so the spawned
// subagent itself sees enforcement is inactive) and the top-level
// SystemMessage (so the operator sees it in the transcript,
// independent of additionalContext). Stderr is asserted too because
// it still carries the same text for forensics.
func TestSubagentStart_LoudSkipDiagnosticForOpenMissionEvaluator(t *testing.T) {
	_, idStore, missions, sessions, hash := setupVerifierTest(t, "djb")

	c := validVerifierContract("djb")
	require.NoError(t, missions.ApplyServerFields(&c, time.Now(), hash))
	require.NoError(t, missions.Create(&c))

	var out string
	var hookErr error
	stderrOut := captureStderr(t, func() {
		out, hookErr = runHookForVerifier(t, idStore, sessions, missions, hash, "djb", "")
	})

	require.NoError(t, hookErr, "an undeclared mission must still skip the gate, not refuse the spawn")
	require.NotEmpty(t, out, "a diagnostic must produce JSON output, not silence")

	var result SubagentStartResult
	require.NoError(t, json.Unmarshal([]byte(out), &result))
	assert.NotContains(t, result.HookSpecificOutput.AdditionalContext, "Verifier context",
		"an undeclared mission spawn must not receive the isolation block")

	for _, channel := range []struct {
		name, text string
	}{
		{"stderr", stderrOut},
		{"additionalContext", result.HookSpecificOutput.AdditionalContext},
		{"SystemMessage", result.SystemMessage},
	} {
		assert.Contains(t, channel.text, `"djb"`, "%s must name the handle", channel.name)
		assert.Contains(t, channel.text, "evaluator of an open mission",
			"%s must state the premise that makes the consequence matter", channel.name)
		assert.Contains(t, channel.text, "verifier hash gate", "%s must name the disabled gate", channel.name)
		assert.Contains(t, channel.text, "ETHOS_VERIFIER_ALLOWLIST",
			"%s must name the disabled write-set enforcement", channel.name)
		assert.Contains(t, channel.text, "not distinguishable",
			"%s must not claim a specific cause -- the spec's AbsenceCause proves the three causes are indistinguishable at this gate", channel.name)
	}
}

// TestSubagentStart_LoudSkipDiagnosticEmittedWithNoPersona closes the
// gap this delivery-channel round found: previously, when no persona
// resolved for agentType and there was no verifier isolation block,
// HandleSubagentStartWithDeps emitted no JSON at all -- a diagnostic
// with nowhere to go. It uses a mission-store identity (feeding the
// hash gate, via hash's own captured store reference) that differs
// from the session's persona-resolution identity store (deliberately
// empty here), so matched=true and persona=="" hold simultaneously --
// a realistic gap when a mission's evaluator identity is not resolvable
// in the spawning installation.
func TestSubagentStart_LoudSkipDiagnosticEmittedWithNoPersona(t *testing.T) {
	_, _, missions, sessions, hash := setupVerifierTest(t, "djb")

	c := validVerifierContract("djb")
	require.NoError(t, missions.ApplyServerFields(&c, time.Now(), hash))
	require.NoError(t, missions.Create(&c))

	// A separate, empty identity store stands in for deps.Identities:
	// "djb" resolves to no persona here, even though the store baked
	// into hash (via setupVerifierTest) has it.
	noPersonaIdentities := identity.NewStore(t.TempDir())

	var out string
	var hookErr error
	captureStderr(t, func() {
		out, hookErr = runHookForVerifier(t, noPersonaIdentities, sessions, missions, hash, "djb", "")
	})

	require.NoError(t, hookErr)
	require.NotEmpty(t, out, "a diagnostic with no persona and no verifier block must still emit JSON")

	var result SubagentStartResult
	require.NoError(t, json.Unmarshal([]byte(out), &result))
	assert.Equal(t, "SubagentStart", result.HookSpecificOutput.HookEventName)
	assert.Contains(t, result.HookSpecificOutput.AdditionalContext, "evaluator of an open mission",
		"additionalContext must carry the diagnostic even with no persona block to accompany it")
	assert.Contains(t, result.SystemMessage, "evaluator of an open mission",
		"SystemMessage must carry the diagnostic so the operator sees it in the transcript")
}

// TestSubagentStart_LoudSkipStaysQuietWithoutOpenMissionEvaluator
// covers the spec's NotAVerifier-adjacent quiet branches: an empty
// declaredMissionID produces no diagnostic when the spawn handle is
// not the evaluator of any open mission, so an ordinary ad-hoc spawn
// -- no mission work in flight for this handle at all -- does not log
// on every subagent launch.
func TestSubagentStart_LoudSkipStaysQuietWithoutOpenMissionEvaluator(t *testing.T) {
	tests := []struct {
		name string
		seed func(t *testing.T, idStore *identity.Store, missions *mission.Store, hash mission.HashSources)
	}{
		{
			name: "no missions in the store at all",
			seed: func(t *testing.T, idStore *identity.Store, missions *mission.Store, hash mission.HashSources) {},
		},
		{
			name: "an open mission exists but names a different evaluator",
			seed: func(t *testing.T, idStore *identity.Store, missions *mission.Store, hash mission.HashSources) {
				require.NoError(t, idStore.Save(&identity.Identity{
					Name:         "Ada B",
					Handle:       "adb",
					Kind:         "agent",
					Personality:  "bernstein",
					WritingStyle: "bernstein-prose",
					Talents:      []string{"security"},
				}))
				c := validVerifierContract("adb")
				require.NoError(t, missions.ApplyServerFields(&c, time.Now(), hash))
				require.NoError(t, missions.Create(&c))
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, idStore, missions, sessions, hash := setupVerifierTest(t, "djb")
			tt.seed(t, idStore, missions, hash)

			var out string
			var hookErr error
			stderrOut := captureStderr(t, func() {
				out, hookErr = runHookForVerifier(t, idStore, sessions, missions, hash, "djb", "")
			})

			require.NoError(t, hookErr)
			assert.Empty(t, stderrOut,
				"no diagnostic when the spawn handle is not any open mission's evaluator")

			// "djb" has an identity (setupVerifierTest seeds it), so the
			// clean-scan quiet case still emits JSON for the ordinary
			// persona block -- SystemMessage must simply be absent from
			// it.
			if out != "" {
				var result SubagentStartResult
				require.NoError(t, json.Unmarshal([]byte(out), &result))
				assert.Empty(t, result.SystemMessage,
					"no SystemMessage when the spawn handle is not any open mission's evaluator")
			}
		})
	}
}

// TestIsEvaluatorOfOpenMission_ListErrorWarnsAndSuppresses is a
// silent-failure fix-round regression: a missions.List() error used
// to make isEvaluatorOfOpenMission return false with nothing on
// stderr, which would suppress the empty-MISSION_ID diagnostic on a
// genuine store fault with no trace at all -- exactly the failure
// mode this diagnostic exists to prevent. The function must still
// never fail the spawn (matched=false, not an error), but the fault
// itself must be warned AND reported back via hadError so the caller
// can tell this apart from a clean scan that simply found no match
// (TestSubagentStart_LoudSkipUncertaintyDiagnosticWhenMatchingMissionFailsToLoad
// exercises the caller's degrade-to-uncertainty behavior on hadError).
func TestIsEvaluatorOfOpenMission_ListErrorWarnsAndSuppresses(t *testing.T) {
	dir := t.TempDir()
	// A regular file where the missions directory is expected makes
	// Store.List's os.ReadDir fail with ENOTDIR, not the ErrNotExist
	// List already tolerates silently.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "missions"), []byte("not a directory"), 0o600))
	missions := mission.NewStore(dir)

	var matched, hadError bool
	stderrOut := captureStderr(t, func() {
		matched, hadError = isEvaluatorOfOpenMission(missions, "djb")
	})

	assert.False(t, matched, "a List error must not fabricate a match")
	assert.True(t, hadError, "a List error must be reported back, not collapsed into a clean no-match")
	assert.Contains(t, stderrOut, "listing missions for the empty-MISSION_ID diagnostic",
		"a List error must be warned to stderr, not swallowed")
}

// TestSubagentStart_LoudSkipScanWarnsOnLoadErrorButFindsSurvivingMatch
// is the other half of the same fix-round finding: a missions.Load()
// error on one sibling mission used to be skipped with nothing on
// stderr. Worse, since map/directory iteration order is not the
// mission's own concern here, a corrupt sibling encountered anywhere
// in the scan must not stop the scan from reaching the mission that
// actually matches the spawn handle. This test proves both halves at
// once: the corrupt sibling's Load failure is warned, and the
// diagnostic still fires for the surviving open mission that is
// actually the spawn's evaluator.
func TestSubagentStart_LoudSkipScanWarnsOnLoadErrorButFindsSurvivingMatch(t *testing.T) {
	_, idStore, missions, sessions, hash := setupVerifierTest(t, "djb")

	c := validVerifierContract("djb")
	require.NoError(t, missions.ApplyServerFields(&c, time.Now(), hash))
	require.NoError(t, missions.Create(&c))

	// Drop a corrupt sibling mission file directly into the missions
	// directory: Store.List enumerates it, Store.Load fails to decode
	// it.
	missionsDir := filepath.Join(missions.Root(), "missions")
	require.NoError(t, os.MkdirAll(missionsDir, 0o700))
	corruptPath := filepath.Join(missionsDir, "m-2026-04-08-998.yaml")
	require.NoError(t, os.WriteFile(corruptPath, []byte("not valid yaml {[}\n"), 0o600))

	var hookErr error
	stderrOut := captureStderr(t, func() {
		_, hookErr = runHookForVerifier(t, idStore, sessions, missions, hash, "djb", "")
	})

	require.NoError(t, hookErr, "an undeclared mission must still skip the gate, not refuse the spawn")
	assert.Contains(t, stderrOut, `skipping mission "m-2026-04-08-998"`,
		"the corrupt sibling's Load failure must be warned to stderr, not swallowed")
	assert.Contains(t, stderrOut, "empty-MISSION_ID diagnostic scan")
	assert.Contains(t, stderrOut, "evaluator of an open mission",
		"the corrupt sibling must not suppress the diagnostic for the surviving, actually-matching mission")
}

// TestSubagentStart_LoudSkipUncertaintyDiagnosticWhenMatchingMissionFailsToLoad
// is the invariant reviewer's sharpened HIGH: the spec's LoudSkip is
// unconditional precisely so no fallible guard can fail to fire, and
// isEvaluatorOfOpenMission's scan IS fallible. The constructible bad
// case is an open mission that names the spawn handle as evaluator
// but whose contract fails strict decode (e.g. version skew) --
// Store.Load skips it, and a scan that only ever reported "matched"
// would return false with nothing further to say, silently reaching
// the exact state the spec proves unreachable: a genuine match hidden
// by an unrelated failure, and no trace of either. The fix: a scan
// that hits any error and finds no match degrades to an uncertainty
// diagnostic instead of falling silent.
func TestSubagentStart_LoudSkipUncertaintyDiagnosticWhenMatchingMissionFailsToLoad(t *testing.T) {
	_, idStore, missions, sessions, hash := setupVerifierTest(t, "djb")

	// The only mission in the store is corrupt -- Store.List
	// enumerates it, Store.Load fails to decode it. Its intended
	// evaluator cannot be inspected (that is the point: the
	// corruption hides it), so this is exactly the case where a
	// clean-scan "no match" verdict would be a false negative.
	missionsDir := filepath.Join(missions.Root(), "missions")
	require.NoError(t, os.MkdirAll(missionsDir, 0o700))
	corruptPath := filepath.Join(missionsDir, "m-2026-04-08-997.yaml")
	require.NoError(t, os.WriteFile(corruptPath, []byte("not valid yaml {[}\n"), 0o600))

	var out string
	var hookErr error
	stderrOut := captureStderr(t, func() {
		out, hookErr = runHookForVerifier(t, idStore, sessions, missions, hash, "djb", "")
	})

	require.NoError(t, hookErr, "an undeclared mission must still skip the gate, not refuse the spawn")
	assert.Contains(t, stderrOut, `skipping mission "m-2026-04-08-997"`,
		"the corrupt mission's Load failure must be warned to stderr, not swallowed")

	require.NotEmpty(t, out, "an uncertainty diagnostic must produce JSON output, not silence")
	var result SubagentStartResult
	require.NoError(t, json.Unmarshal([]byte(out), &result))

	for _, channel := range []struct {
		name, text string
	}{
		{"stderr", stderrOut},
		{"additionalContext", result.HookSpecificOutput.AdditionalContext},
		{"SystemMessage", result.SystemMessage},
	} {
		assert.Contains(t, channel.text, "cannot determine whether",
			"%s: a scan that hit an error and found no match must degrade to an uncertainty diagnostic, not fall silent", channel.name)
		assert.Contains(t, channel.text, `"djb"`, "%s: the uncertainty diagnostic must name the handle", channel.name)
		assert.NotContains(t, channel.text, "evaluator of an open mission",
			"%s: the scan never confirmed a match, so it must not claim one", channel.name)
	}
}

// TestSubagentStart_VerifierGateLegacyMissionAllowsSpawn asserts that
// pre-3.3 missions with an empty Evaluator.Hash do NOT block verifier
// spawns. They predate the gate; refusing them would force operators
// to close every existing mission before upgrading. The hook logs a
// warning to stderr and proceeds.
func TestSubagentStart_VerifierGateLegacyMissionAllowsSpawn(t *testing.T) {
	_, idStore, missions, sessions, hash := setupVerifierTest(t, "djb")

	// Create a contract directly via Store.Create (no
	// ApplyServerFields), simulating a pre-3.3 mission whose
	// Evaluator.Hash is empty. The mission_id is hand-built so we
	// don't need a counter advance.
	c := validVerifierContract("djb")
	c.MissionID = "m-2026-04-08-099"
	c.Status = mission.StatusOpen
	now := time.Now().UTC().Format(time.RFC3339)
	c.CreatedAt = now
	c.UpdatedAt = now
	c.Evaluator.PinnedAt = now
	c.Evaluator.Hash = "" // pre-3.3 placeholder
	require.NoError(t, missions.Create(&c))

	_, err := runHookForVerifier(t, idStore, sessions, missions, hash, "djb", c.MissionID)
	require.NoError(t, err, "legacy missions with empty hash must not block spawn")
}

// TestSubagentStart_VerifierGateLegacyMissionSkipsRecompute is the
// round 4 Copilot-CP1 regression test. It proves the legacy-mission
// path never triggers the current-hash recompute, even when the
// recompute would itself fail.
//
// The scenario: a pre-3.3 mission has an empty pinned hash and is
// open. The operator deletes the evaluator's personality .md file
// (which would make the live-store hash compute fail with an
// "unresolved attribute warnings" error). Prior to round 4, the
// handler computed the breakdown before the empty-hash check, so the
// recompute would fail and block every verifier spawn. Round 4
// reorders the check: empty-hash legacy missions skip recompute
// entirely, and the spawn is allowed.
//
// A silent-skip on a legacy mission whose content has been damaged
// is the correct behavior: the operator must upgrade by relaunching,
// not by fighting the gate.
func TestSubagentStart_VerifierGateLegacyMissionSkipsRecompute(t *testing.T) {
	dir, idStore, missions, sessions, hash := setupVerifierTest(t, "djb")

	// Create a legacy (empty-hash) mission.
	c := validVerifierContract("djb")
	c.MissionID = "m-2026-04-08-098"
	c.Status = mission.StatusOpen
	now := time.Now().UTC().Format(time.RFC3339)
	c.CreatedAt = now
	c.UpdatedAt = now
	c.Evaluator.PinnedAt = now
	c.Evaluator.Hash = "" // pre-3.3 placeholder
	require.NoError(t, missions.Create(&c))

	// Break the hash recompute by deleting the personality file. The
	// identity loader will surface "unresolved attribute warnings"
	// for this handle and ComputeEvaluatorHashBreakdown will fail. If
	// the legacy check runs AFTER the recompute, the hook returns
	// this error and blocks the spawn. If the legacy check runs
	// BEFORE the recompute (CP1 fix), the spawn is allowed because
	// the legacy mission short-circuits the loop before compute.
	require.NoError(t, os.Remove(filepath.Join(dir, "personalities", "bernstein.md")))

	_, err := runHookForVerifier(t, idStore, sessions, missions, hash, "djb", c.MissionID)
	require.NoError(t, err,
		"legacy mission must skip recompute; a broken recompute on a pre-3.3 mission must not block the spawn")
}

// TestSubagentStart_VerifierGateNoMissionStoreIsLegacy asserts that
// the legacy HandleSubagentStart entry point (with no mission store
// configured) skips the hash gate entirely. Existing installs must
// not break when they upgrade to a binary with verifier semantics.
func TestSubagentStart_VerifierGateNoMissionStoreIsLegacy(t *testing.T) {
	_, idStore, _, sessions, _ := setupVerifierTest(t, "djb")

	// HandleSubagentStartWithDeps with nil Missions: gate is a no-op.
	sessionID := "no-mission-test"
	require.NoError(t, sessions.Create(sessionID,
		session.Participant{AgentID: "user1", Persona: "jim"},
		session.Participant{AgentID: "leader-pid", Persona: "claude"},
		"", "",
	))

	payload := `{"agent_id":"sub-1","agent_type":"djb","session_id":"no-mission-test"}`

	_, hookErr := captureStdout(t, func() error {
		return HandleSubagentStartWithDeps(bytes.NewReader([]byte(payload)),
			SubagentStartDeps{
				Identities: idStore,
				Sessions:   sessions,
			})
	})

	require.NoError(t, hookErr, "legacy install (no mission store) must not block")
}

// TestSubagentStart_VerifierGateMisconfiguredHashIsFatal asserts that a
// caller who wires in a mission store but forgets to populate
// HashSources fails loudly. Silently skipping the gate on a
// misconfigured hash bundle would let drifted evaluator content
// through — the same silent-bypass case DES-033 was written to
// prevent. Mirrors the fail-fast rule enforced by
// TestApplyServerFields_RejectsNilSources in the mission package.
func TestSubagentStart_VerifierGateMisconfiguredHashIsFatal(t *testing.T) {
	_, idStore, missions, sessions, _ := setupVerifierTest(t, "djb")

	sessionID := "verifier-test-djb"
	require.NoError(t, sessions.Create(sessionID,
		session.Participant{AgentID: "user1", Persona: "jim"},
		session.Participant{AgentID: "leader-pid", Persona: "claude"},
		"", "",
	))

	payload := `{"agent_id":"sub-verifier","agent_type":"djb","session_id":"verifier-test-djb"}`

	hookErr := HandleSubagentStartWithDeps(bytes.NewReader([]byte(payload)),
		SubagentStartDeps{
			Identities: idStore,
			Sessions:   sessions,
			Missions:   missions,
			Hash:       mission.HashSources{}, // deliberately empty
		})

	require.Error(t, hookErr, "misconfigured hash sources must refuse the spawn")
	assert.Contains(t, hookErr.Error(), "misconfigured",
		"error must label the misconfiguration so the operator fixes the wiring, not the content")
}

// TestSubagentStart_VerifierGateCorruptMissionIsFatal asserts that a
// spawn declaring a hand-corrupted mission file is blocked. Silently
// skipping an unparseable contract would let an attacker bypass the
// frozen-evaluator gate by truncating or mangling the YAML — so the
// gate returns a fatal error that names the offending mission ID.
func TestSubagentStart_VerifierGateCorruptMissionIsFatal(t *testing.T) {
	_, idStore, missions, sessions, hash := setupVerifierTest(t, "djb")

	// Write a corrupt YAML file directly into the missions directory
	// with a mission_id-shaped filename. The gate reads the DECLARED
	// mission by id, so the spawn must name this file as its MISSION_ID
	// to reach the decode-failure path.
	const corruptID = "m-2026-04-08-999"
	missionsDir := filepath.Join(missions.Root(), "missions")
	require.NoError(t, os.MkdirAll(missionsDir, 0o700))
	corruptPath := filepath.Join(missionsDir, corruptID+".yaml")
	require.NoError(t, os.WriteFile(corruptPath, []byte("not valid yaml {[}\n"), 0o600))

	_, err := runHookForVerifier(t, idStore, sessions, missions, hash, "djb", corruptID)
	require.Error(t, err, "corrupt declared mission file must refuse the spawn")
	msg := err.Error()
	assert.Contains(t, msg, "failed to load mission",
		"error must label the load failure so the operator knows which layer broke")
	assert.Contains(t, msg, "m-2026-04-08-999",
		"error must name the offending mission ID so the operator can find the file")
}

// --- Phase 3.5 verifier context isolation tests ---
//
// These tests exercise the additionalContext shape the hook emits
// when the spawned subagent matches an open mission's evaluator
// handle. The isolation block replaces the normal persona/extension
// blocks and contains ONLY the mission contract (byte-for-byte from
// disk), the success criteria, and the file allowlist derived from
// the write_set. Parent transcript, worker scratch, and prior
// reasoning are excluded by virtue of never being added.

// TestSubagentStart_VerifierIsolationBlockShape asserts the full
// shape of the isolation block: header, verifier role line, contract
// YAML block, verification criteria list, allowlist list, and the
// explicit "MUST NOT read outside the allowlist" directive. This is
// the contract the verifier subagent sees on its first prompt.
func TestSubagentStart_VerifierIsolationBlockShape(t *testing.T) {
	_, idStore, missions, sessions, hash := setupVerifierTest(t, "djb")

	c := validVerifierContract("djb")
	c.WriteSet = []string{"internal/test/", "cmd/ethos/mission.go"}
	c.SuccessCriteria = []string{
		"all new tests pass",
		"no files touched outside write_set",
	}
	require.NoError(t, missions.ApplyServerFields(&c, time.Now(), hash))
	require.NoError(t, missions.Create(&c))

	out, err := runHookForVerifier(t, idStore, sessions, missions, hash, "djb", c.MissionID)
	require.NoError(t, err)

	// Parse the JSON envelope.
	var result SubagentStartResult
	require.NoError(t, json.Unmarshal([]byte(out), &result))
	ctx := result.HookSpecificOutput.AdditionalContext
	require.NotEmpty(t, ctx, "verifier spawn must emit an additionalContext block")

	// Header + role line. The block root uses H2 (## Verifier context)
	// so the hierarchy does not collide with the host prompt's H1
	// structure; sub-sections (contract, criteria, allowlist) use H3.
	assert.Contains(t, ctx, "## Verifier context",
		"isolation block must begin with a clearly labeled H2 header")
	assert.Contains(t, ctx, "### Mission contract",
		"mission contract sub-section must be an H3 under the H2 root")
	assert.Contains(t, ctx, "### Verification criteria",
		"verification criteria sub-section must be an H3 under the H2 root")
	assert.Contains(t, ctx, "### File allowlist",
		"file allowlist sub-section must be an H3 under the H2 root")
	assert.Contains(t, ctx, c.MissionID,
		"isolation block must name the mission in the header")
	assert.Contains(t, ctx, `frozen verifier "djb"`,
		"isolation block must name the verifier role with the handle")

	// Explicit isolation directives.
	assert.Contains(t, ctx, "context isolation")
	assert.Contains(t, ctx, "MUST NOT read")
	assert.Contains(t, ctx, "parent transcript")
	assert.Contains(t, ctx, "outside the allowlist")

	// Contract YAML block (byte-for-byte from disk), fenced so the
	// verifier can read the whole thing without it smearing into
	// surrounding prose.
	assert.Contains(t, ctx, "Mission contract (byte-for-byte from disk)")
	assert.Contains(t, ctx, "```yaml")
	assert.Contains(t, ctx, "mission_id: "+c.MissionID)
	assert.Contains(t, ctx, "evaluator:")
	assert.Contains(t, ctx, "    handle: djb")

	// Verification criteria list — every entry from the contract.
	assert.Contains(t, ctx, "Verification criteria")
	for _, sc := range c.SuccessCriteria {
		assert.Contains(t, ctx, sc,
			"every success criterion must appear verbatim in the block")
	}

	// File allowlist — every write_set entry plus the contract file.
	assert.Contains(t, ctx, "File allowlist")
	for _, entry := range c.WriteSet {
		assert.Contains(t, ctx, entry,
			"every write_set entry must appear in the allowlist")
	}
	contractPath, err := missions.ContractPath(c.MissionID)

	require.NoError(t, err)
	assert.Contains(t, ctx, contractPath,
		"contract file path must be in the allowlist so the verifier can reread it")
}

// TestSubagentStart_VerifierIsolationContractBytesExactMatch asserts
// the byte-for-byte invariant from Phase 3.5: the contract block
// inside the isolation injection is read from disk, not re-marshaled
// from the parsed Contract struct. A re-marshal could produce
// different bytes (key reordering, comment loss) than the originally
// pinned contract, which would let the operator smuggle content past
// the trust boundary.
//
// The test reads the contract file from disk, strips the code fence,
// and compares the bytes directly.
func TestSubagentStart_VerifierIsolationContractBytesExactMatch(t *testing.T) {
	_, idStore, missions, sessions, hash := setupVerifierTest(t, "djb")

	c := validVerifierContract("djb")
	require.NoError(t, missions.ApplyServerFields(&c, time.Now(), hash))
	require.NoError(t, missions.Create(&c))

	cp, cpErr := missions.ContractPath(c.MissionID)
	require.NoError(t, cpErr)
	contractBytes, err := os.ReadFile(cp)
	require.NoError(t, err)

	out, err := runHookForVerifier(t, idStore, sessions, missions, hash, "djb", c.MissionID)
	require.NoError(t, err)

	var result SubagentStartResult
	require.NoError(t, json.Unmarshal([]byte(out), &result))
	ctx := result.HookSpecificOutput.AdditionalContext
	// The block wraps contract bytes in a ```yaml fence; assert the
	// raw bytes appear inside it as-is.
	assert.Contains(t, ctx, string(contractBytes),
		"contract YAML inside the isolation block must be byte-for-byte identical to the on-disk file")
}

// TestSubagentStart_VerifierIsolationExcludesParentIdentity asserts
// the load-bearing Phase 3.5 rule: the isolation block does NOT
// contain the persona block, the identity name, the personality
// body, the writing style, or the extension context. A verifier
// spawn is a clean slate against the contract — not a continuation
// of the worker's scratch state.
//
// The setupVerifierTest fixture seeds identity "djb" with full
// personality and writing-style content. Without the isolation
// path, the hook would emit "Dan B", the personality body, and the
// "You report to" line from the parent resolution. The test asserts
// none of that leaks.
func TestSubagentStart_VerifierIsolationExcludesParentIdentity(t *testing.T) {
	_, idStore, missions, sessions, hash := setupVerifierTest(t, "djb")

	c := validVerifierContract("djb")
	require.NoError(t, missions.ApplyServerFields(&c, time.Now(), hash))
	require.NoError(t, missions.Create(&c))

	out, err := runHookForVerifier(t, idStore, sessions, missions, hash, "djb", c.MissionID)
	require.NoError(t, err)

	var result SubagentStartResult
	require.NoError(t, json.Unmarshal([]byte(out), &result))
	ctx := result.HookSpecificOutput.AdditionalContext

	// None of the persona-identity material leaks into the verifier's
	// context. The isolation block is the only thing injected.
	assert.NotContains(t, ctx, "Dan B",
		"Phase 3.5: the persona name is suppressed on verifier spawns")
	assert.NotContains(t, ctx, "Methodical security review",
		"Phase 3.5: the personality body is suppressed on verifier spawns")
	assert.NotContains(t, ctx, "You report to",
		"Phase 3.5: the parent-reports-to line is suppressed on verifier spawns")
	assert.NotContains(t, ctx, "## Personality",
		"Phase 3.5: the persona block header is suppressed on verifier spawns")
	assert.NotContains(t, ctx, "## Writing Style",
		"Phase 3.5: the writing style block is suppressed on verifier spawns")
}

// TestSubagentStart_VerifierIsolationSkippedForNonEvaluator is the
// backwards-compatibility anchor: a subagent spawn whose agentType is
// NOT the evaluator handle of any open mission gets the normal
// persona/extension block, not the isolation block. Phase 3.5's
// isolation fires only when the discriminator matches.
func TestSubagentStart_VerifierIsolationSkippedForNonEvaluator(t *testing.T) {
	dir, idStore, missions, sessions, hash := setupVerifierTest(t, "djb")

	// Seed a second identity (`bwk`) with its own persona content so
	// the normal injection path has something to render.
	require.NoError(t, attribute.NewStore(dir, attribute.Personalities).Save(&attribute.Attribute{
		Slug:    "kernighan",
		Content: "# Kernighan\n\nA methodical systems programmer.\n",
	}))
	require.NoError(t, attribute.NewStore(dir, attribute.WritingStyles).Save(&attribute.Attribute{
		Slug:    "kernighan-prose",
		Content: "# Kernighan Prose\n\nShort declarative sentences.\n",
	}))
	require.NoError(t, idStore.Save(&identity.Identity{
		Name:         "Brian K",
		Handle:       "bwk",
		Kind:         "agent",
		Personality:  "kernighan",
		WritingStyle: "kernighan-prose",
	}))

	// Create a mission with djb as evaluator; bwk is the worker.
	c := validVerifierContract("djb")
	require.NoError(t, missions.ApplyServerFields(&c, time.Now(), hash))
	require.NoError(t, missions.Create(&c))

	// Now spawn a subagent as bwk — bwk is the worker, not the
	// evaluator, so the isolation path does NOT fire and the normal
	// persona block is emitted.
	out, err := runHookForVerifier(t, idStore, sessions, missions, hash, "bwk", c.MissionID)
	require.NoError(t, err)

	var result SubagentStartResult
	require.NoError(t, json.Unmarshal([]byte(out), &result))
	ctx := result.HookSpecificOutput.AdditionalContext

	assert.Contains(t, ctx, "Brian K",
		"non-verifier spawn must still receive its persona block")
	assert.Contains(t, ctx, "A methodical systems programmer",
		"non-verifier spawn must still receive its personality body")
	assert.NotContains(t, ctx, "Verifier context",
		"non-verifier spawn must NOT receive the isolation block")
}

// TestSubagentStart_VerifierIsolationNoOpForClosedMission asserts
// that a subagent whose handle MATCHES a closed mission's evaluator
// gets the normal persona block, not the isolation block. The
// isolation gate's discriminator is "open missions only" — closed,
// failed, or escalated missions are out of Phase 3.5's purview.
func TestSubagentStart_VerifierIsolationNoOpForClosedMission(t *testing.T) {
	dir, idStore, missions, sessions, hash := setupVerifierTest(t, "djb")

	// Create and close the only mission.
	c := validVerifierContract("djb")
	require.NoError(t, missions.ApplyServerFields(&c, time.Now(), hash))
	require.NoError(t, missions.Create(&c))
	// Phase 3.6: the Close gate requires a result for the current
	// round. Submit one before closing so the test exercises the
	// verifier-isolation no-op path.
	require.NoError(t, missions.AppendResult(c.MissionID, &mission.Result{
		Mission:    c.MissionID,
		Round:      c.CurrentRound,
		Author:     c.Worker,
		Verdict:    mission.VerdictPass,
		Confidence: 0.9,
		Evidence: []mission.EvidenceCheck{
			{Name: "make check", Status: mission.EvidenceStatusPass},
		},
	}))
	_, err := missions.Close(c.MissionID, mission.StatusClosed)
	require.NoError(t, err)

	// Spawning djb now should fall through to the normal persona
	// path — the fixture seeds djb with a personality body.
	_ = dir // silence unused warning on some refactor paths
	out, err := runHookForVerifier(t, idStore, sessions, missions, hash, "djb", c.MissionID)
	require.NoError(t, err, "closed mission must not block or isolate the spawn")

	var result SubagentStartResult
	require.NoError(t, json.Unmarshal([]byte(out), &result))
	ctx := result.HookSpecificOutput.AdditionalContext
	assert.Contains(t, ctx, "Dan B",
		"closed mission must not suppress the persona block")
	assert.NotContains(t, ctx, "Verifier context",
		"closed mission must not emit the isolation block")
}

// TestSubagentStart_VerifierIsolationWriteSetIsAllowlist asserts
// that the file allowlist block in the isolation context contains
// every write_set entry from the contract AND the contract file
// path itself. The test exercises a write_set with multiple entries
// so the allowlist rendering handles the list case, not just a
// single-entry edge.
func TestSubagentStart_VerifierIsolationWriteSetIsAllowlist(t *testing.T) {
	_, idStore, missions, sessions, hash := setupVerifierTest(t, "djb")

	c := validVerifierContract("djb")
	c.WriteSet = []string{
		"internal/mission/store.go",
		"internal/mission/validate.go",
		"internal/hook/subagent_start.go",
	}
	require.NoError(t, missions.ApplyServerFields(&c, time.Now(), hash))
	require.NoError(t, missions.Create(&c))

	out, err := runHookForVerifier(t, idStore, sessions, missions, hash, "djb", c.MissionID)
	require.NoError(t, err)

	var result SubagentStartResult
	require.NoError(t, json.Unmarshal([]byte(out), &result))
	ctx := result.HookSpecificOutput.AdditionalContext

	for _, entry := range c.WriteSet {
		assert.Contains(t, ctx, entry,
			"allowlist must include every write_set entry")
	}
	cp4, cp4Err := missions.ContractPath(c.MissionID)
	require.NoError(t, cp4Err)
	assert.Contains(t, ctx, cp4,
		"allowlist must include the contract file path")
}

// TestVerifierAllowlist_Deduplicates asserts that if a mission's
// write_set accidentally lists the contract file path, the allowlist
// does not produce a double entry. Unit test of the pure helper.
func TestVerifierAllowlist_Deduplicates(t *testing.T) {
	tmpRoot := t.TempDir()
	store := mission.NewStore(tmpRoot)
	contractPath, err := store.ContractPath("m-2026-04-08-001")

	require.NoError(t, err)

	c := &mission.Contract{
		MissionID: "m-2026-04-08-001",
		WriteSet: []string{
			"internal/foo/",
			contractPath, // accidental inclusion
			"internal/bar/",
		},
	}
	list := verifierAllowlist(c, store)

	// One entry per distinct path; contract path appears once even
	// though it was in the write_set.
	count := 0
	for _, entry := range list {
		if entry == contractPath {
			count++
		}
	}
	assert.Equal(t, 1, count, "contract path must appear exactly once")
}

// TestVerifierAllowlist_PreservesOrder asserts that write_set
// entries retain their declaration order in the allowlist. The
// operator wrote them in that order for a reason and the verifier's
// injection must reflect that ordering stably.
func TestVerifierAllowlist_PreservesOrder(t *testing.T) {
	store := mission.NewStore(t.TempDir())
	c := &mission.Contract{
		MissionID: "m-2026-04-08-001",
		WriteSet: []string{
			"z-last",
			"a-first",
			"m-middle",
		},
	}
	list := verifierAllowlist(c, store)
	// First three entries should be the write_set in declaration
	// order; the contract file path is appended last.
	require.GreaterOrEqual(t, len(list), 3)
	assert.Equal(t, "z-last", list[0])
	assert.Equal(t, "a-first", list[1])
	assert.Equal(t, "m-middle", list[2])
}

// TestSubagentStart_VerifierEmitsAllowlistEnv asserts that a verifier
// spawn's hook result includes the ETHOS_VERIFIER_ALLOWLIST env var
// with the colon-separated allowlist. This is the bridge between
// SubagentStart (which knows the verifier's write_set) and PreToolUse
// (which enforces the allowlist mechanically).
func TestSubagentStart_VerifierEmitsAllowlistEnv(t *testing.T) {
	_, idStore, missions, sessions, hash := setupVerifierTest(t, "djb")

	c := validVerifierContract("djb")
	c.WriteSet = []string{"internal/hook/pretooluse.go", "internal/hook/pretooluse_test.go"}
	require.NoError(t, missions.ApplyServerFields(&c, time.Now(), hash))
	require.NoError(t, missions.Create(&c))

	out, err := runHookForVerifier(t, idStore, sessions, missions, hash, "djb", c.MissionID)
	require.NoError(t, err)

	var result SubagentStartResult
	require.NoError(t, json.Unmarshal([]byte(out), &result))

	require.NotNil(t, result.Env, "verifier spawn must set env vars")
	allowlist, ok := result.Env["ETHOS_VERIFIER_ALLOWLIST"]
	require.True(t, ok, "env must contain ETHOS_VERIFIER_ALLOWLIST")

	// The allowlist must contain every write_set entry and the contract file.
	for _, entry := range c.WriteSet {
		assert.Contains(t, allowlist, entry,
			"allowlist env var must include every write_set entry")
	}
	contractPath, err := missions.ContractPath(c.MissionID)

	require.NoError(t, err)
	assert.Contains(t, allowlist, contractPath,
		"allowlist env var must include the contract file path")
}

// TestSubagentStart_NonVerifierOmitsAllowlistEnv asserts that a
// non-verifier spawn does not set ETHOS_VERIFIER_ALLOWLIST. The env
// field must be nil or absent so PreToolUse operates in passthrough
// mode for normal subagents.
func TestSubagentStart_NonVerifierOmitsAllowlistEnv(t *testing.T) {
	dir, idStore, missions, sessions, hash := setupVerifierTest(t, "djb")

	// Seed a second identity so the normal persona path fires.
	require.NoError(t, attribute.NewStore(dir, attribute.Personalities).Save(&attribute.Attribute{
		Slug:    "kernighan",
		Content: "# Kernighan\n\nA methodical systems programmer.\n",
	}))
	require.NoError(t, idStore.Save(&identity.Identity{
		Name:        "Brian K",
		Handle:      "bwk",
		Kind:        "agent",
		Personality: "kernighan",
	}))

	// Create a mission with djb as evaluator, bwk as worker.
	c := validVerifierContract("djb")
	require.NoError(t, missions.ApplyServerFields(&c, time.Now(), hash))
	require.NoError(t, missions.Create(&c))

	// Spawn bwk — not the evaluator.
	out, err := runHookForVerifier(t, idStore, sessions, missions, hash, "bwk", c.MissionID)
	require.NoError(t, err)

	var result SubagentStartResult
	require.NoError(t, json.Unmarshal([]byte(out), &result))

	assert.Nil(t, result.Env,
		"non-verifier spawn must not set env vars")
}

// TestBuildVerifierAllowlistEnv_ExtractInto pins the DES-052 env
// propagation: a verifier mission whose contract carries extract_into
// produces a colon-separated ETHOS_VERIFIER_EXTRACT_INTO entry
// alongside the allowlist. Missions without extract_into produce no
// EXTRACT_INTO key — empty is the backward-compatible default.
func TestBuildVerifierAllowlistEnv_ExtractInto(t *testing.T) {
	store := mission.NewStore(t.TempDir())

	t.Run("emits ETHOS_VERIFIER_EXTRACT_INTO when set", func(t *testing.T) {
		c := &mission.Contract{
			MissionID:   "m-2026-05-21-200",
			WriteSet:    []string{"internal/foo/bar.go"},
			ExtractInto: []string{"internal/foo/", "docs/"},
		}
		env := buildVerifierAllowlistEnv(
			[]verifierMission{{Contract: c}}, store)
		require.NotNil(t, env)
		assert.Equal(t, "internal/foo/:docs/",
			env["ETHOS_VERIFIER_EXTRACT_INTO"])
	})

	t.Run("omits ETHOS_VERIFIER_EXTRACT_INTO when empty", func(t *testing.T) {
		c := &mission.Contract{
			MissionID: "m-2026-05-21-201",
			WriteSet:  []string{"internal/foo/bar.go"},
		}
		env := buildVerifierAllowlistEnv(
			[]verifierMission{{Contract: c}}, store)
		require.NotNil(t, env)
		_, ok := env["ETHOS_VERIFIER_EXTRACT_INTO"]
		assert.False(t, ok,
			"empty extract_into must not populate the env var")
		_, ok = env["ETHOS_VERIFIER_ALLOWLIST"]
		assert.True(t, ok,
			"allowlist must still be present")
	})

	t.Run("deduplicates across missions", func(t *testing.T) {
		a := &mission.Contract{
			MissionID:   "m-2026-05-21-202",
			WriteSet:    []string{"internal/foo/bar.go"},
			ExtractInto: []string{"internal/foo/"},
		}
		b := &mission.Contract{
			MissionID:   "m-2026-05-21-203",
			WriteSet:    []string{"docs/architecture.md"},
			ExtractInto: []string{"internal/foo/", "docs/"},
		}
		env := buildVerifierAllowlistEnv(
			[]verifierMission{{Contract: a}, {Contract: b}}, store)
		require.NotNil(t, env)
		assert.Equal(t, "internal/foo/:docs/",
			env["ETHOS_VERIFIER_EXTRACT_INTO"],
			"duplicate entry must appear once")
	})
}

// TestSubagentStart_VerifierEmitsExtractIntoEnv exercises the
// end-to-end path: a verifier mission with extract_into in its
// contract produces ETHOS_VERIFIER_EXTRACT_INTO in the spawn result.
func TestSubagentStart_VerifierEmitsExtractIntoEnv(t *testing.T) {
	_, idStore, missions, sessions, hash := setupVerifierTest(t, "djb")

	c := validVerifierContract("djb")
	c.WriteSet = []string{"internal/foo/bar.go"}
	c.ExtractInto = []string{"internal/foo/", "docs/"}
	require.NoError(t, missions.ApplyServerFields(&c, time.Now(), hash))
	require.NoError(t, missions.Create(&c))

	out, err := runHookForVerifier(t, idStore, sessions, missions, hash, "djb", c.MissionID)
	require.NoError(t, err)

	var result SubagentStartResult
	require.NoError(t, json.Unmarshal([]byte(out), &result))

	require.NotNil(t, result.Env)
	ei, ok := result.Env["ETHOS_VERIFIER_EXTRACT_INTO"]
	require.True(t, ok, "extract_into env var must be set")
	assert.Contains(t, ei, "internal/foo/")
	assert.Contains(t, ei, "docs/")
}

// TestSubagentStart_VerifierIsolationBlockExtractInto_Rendered pins the
// renderer side of DES-052: when extract_into is non-empty, the
// verifier isolation block contains the audit summary line and the
// per-directory bullet list.
func TestSubagentStart_VerifierIsolationBlockExtractInto_Rendered(t *testing.T) {
	_, idStore, missions, sessions, hash := setupVerifierTest(t, "djb")

	c := validVerifierContract("djb")
	c.WriteSet = []string{"internal/foo/bar.go"}
	c.ExtractInto = []string{"internal/foo/", "docs/"}
	require.NoError(t, missions.ApplyServerFields(&c, time.Now(), hash))
	require.NoError(t, missions.Create(&c))

	out, err := runHookForVerifier(
		t, idStore, sessions, missions, hash, "djb", c.MissionID)
	require.NoError(t, err)
	var result SubagentStartResult
	require.NoError(t, json.Unmarshal([]byte(out), &result))
	ctx := result.HookSpecificOutput.AdditionalContext

	assert.Contains(t, ctx,
		"extract_into authorizes new files under: internal/foo/, docs/",
		"isolation block must carry the audit summary line")
	assert.Contains(t, ctx, "### Extract into (new files only)",
		"isolation block must label the extract_into section")
	assert.Contains(t, ctx, "  - internal/foo/")
	assert.Contains(t, ctx, "  - docs/")
}

// TestSubagentStart_VerifierIsolationBlockExtractInto_Empty pins the
// backward-compatible branch: a mission with an empty extract_into
// produces no audit summary and no section header. Existing missions
// render identically to pre-DES-052.
func TestSubagentStart_VerifierIsolationBlockExtractInto_Empty(t *testing.T) {
	_, idStore, missions, sessions, hash := setupVerifierTest(t, "djb")

	c := validVerifierContract("djb")
	c.WriteSet = []string{"internal/foo/bar.go"}
	c.ExtractInto = nil
	require.NoError(t, missions.ApplyServerFields(&c, time.Now(), hash))
	require.NoError(t, missions.Create(&c))

	out, err := runHookForVerifier(
		t, idStore, sessions, missions, hash, "djb", c.MissionID)
	require.NoError(t, err)
	var result SubagentStartResult
	require.NoError(t, json.Unmarshal([]byte(out), &result))
	ctx := result.HookSpecificOutput.AdditionalContext

	assert.NotContains(t, ctx, "extract_into authorizes new files under:",
		"empty extract_into must omit the audit summary")
	assert.NotContains(t, ctx, "### Extract into (new files only)",
		"empty extract_into must omit the section header")
}

// TestRenderVerifierBlock_WalkErrorMarker pins bead ethos-jiqn item 4:
// when WalkWriteSet returns an error (e.g. an EACCES under a write_set
// directory), the verifier isolation block must surface the
// degradation in-place — not just on stderr — so the verifier knows
// their concrete-files section is missing rather than silently
// truncated. Calls renderVerifierBlock directly (the
// HandleSubagentStartWithDeps wrapper does not plumb repoRoot through
// runHookForVerifier).
func TestRenderVerifierBlock_WalkErrorMarker(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root bypasses unix permission checks")
	}
	dir, _, missions, _, hash := setupVerifierTest(t, "djb")

	// Stage a write_set directory under repoRoot, then chmod it 0o000
	// so WalkWriteSet's filepath.WalkDir surfaces EACCES on descent.
	locked := filepath.Join(dir, "locked-area")
	require.NoError(t, os.MkdirAll(locked, 0o700))
	require.NoError(t, os.WriteFile(
		filepath.Join(locked, "file.go"), []byte("package locked\n"), 0o600))
	require.NoError(t, os.Chmod(locked, 0o000))
	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })

	c := validVerifierContract("djb")
	c.WriteSet = []string{"locked-area/"}
	c.ExtractInto = nil
	require.NoError(t, missions.ApplyServerFields(&c, time.Now(), hash))
	require.NoError(t, missions.Create(&c))

	// renderVerifierBlock requires RawYAML; the real call path
	// (checkVerifierHash) reads it from disk. Mirror that here.
	rawPath := filepath.Join(dir, "missions", c.MissionID+".yaml")
	raw, err := os.ReadFile(rawPath)
	require.NoError(t, err)

	block, err := renderVerifierBlock(
		verifierMission{Contract: &c, RawYAML: raw},
		missions,
		dir, // repoRoot
	)
	require.NoError(t, err)

	assert.Contains(t, block, "### Concrete files on disk",
		"walk error path must still emit the section header so the verifier sees its concrete-files area")
	assert.Contains(t, block, "(walk error: see stderr — listing static entries only)",
		"walk error path must surface the degradation marker in the injection block")
}
