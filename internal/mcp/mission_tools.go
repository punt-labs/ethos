package mcp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/punt-labs/ethos/v4/internal/hook"
	"github.com/punt-labs/ethos/v4/internal/layout"
	"github.com/punt-labs/ethos/v4/internal/mission"
	"github.com/punt-labs/ethos/v4/internal/resolve"

	mcplib "github.com/mark3labs/mcp-go/mcp"
)

// missionTool defines the consolidated `mission` MCP tool. The single
// tool dispatches on the `method` enum so callers see one entry point in
// their MCP server's tool list, mirroring how the team and identity
// tools are exposed.
func (h *Handler) missionTool() mcplib.Tool {
	return mcplib.NewTool("mission",
		mcplib.WithDescription("Manage mission contracts (typed delegation artifacts). Methods: create, dispatch, show, list, close, abandon, reflect, reflections, advance, result, results, log, correct. Dispatch is create without the YAML: pass worker, evaluator, write_set and criteria and the contract is built for you; use it for a single mission, and the pipeline tool for multi-stage work. Create resolves the evaluator handle and pins a content hash; verifier spawns are refused if the content has drifted. Reflect submits a structured reflection for the current round, advance bumps to the next round, and reflections fetches the round-by-round log. Result submits the typed worker handoff for the current round; close refuses the terminal transition until a valid result exists. Abandon retires a mission that was created but never had a worker actually spawned — it refuses if any BLOCKING delegation record or any result artifact exists, at any round; use close (after a result is submitted) for missions with real work. A delegation with verdict \"aborted\" (refused before its worker ever ran) is excluded automatically, no disclaim needed. disclaim (DES-076) names specific OTHER delegation IDs proven to be dispatch-sidecar captures, not real work — mechanically checked, never a blanket bypass; result artifacts still block regardless. Log returns the append-only event audit trail for post-mortem analysis; filters by event type and RFC3339 timestamp. Correct files an additive-only annotation against a CLOSED mission — a fact discovered afterward, an integrity finding, or a leader's post-escalation decision — as a new event on the log; it never rewrites the contract, results, or reflections and is refused on an open mission."),
		mcplib.WithString("method", mcplib.Required(),
			mcplib.Enum("create", "dispatch", "show", "list", "close", "abandon", "reflect", "reflections", "advance", "result", "results", "log", "correct"),
			mcplib.Description("Operation to perform."),
		),
		mcplib.WithString("worker",
			mcplib.Description("Worker handle. Required for dispatch."),
		),
		mcplib.WithString("evaluator",
			mcplib.Description("Evaluator handle, pinned at create time. Required for dispatch."),
		),
		mcplib.WithArray("write_set",
			mcplib.Description("File or directory paths the worker may modify or create. Required for dispatch."),
			mcplib.Items(map[string]any{"type": "string"}),
		),
		mcplib.WithArray("extract_into",
			mcplib.Description("Directories where the worker may create new files only, never modify existing ones (DES-052). Optional for dispatch. Each element is split on commas and whitespace, as in the write_set; a split is reported in warnings."),
			mcplib.Items(map[string]any{"type": "string"}),
		),
		mcplib.WithArray("criteria",
			mcplib.Description("Success criteria the evaluator checks. Required for dispatch."),
			mcplib.Items(map[string]any{"type": "string"}),
		),
		mcplib.WithString("context",
			mcplib.Description("Why the mission exists. Optional for dispatch."),
		),
		mcplib.WithString("ticket",
			mcplib.Description("Ticket the mission serves, e.g. PL-123. Optional for dispatch."),
		),
		mcplib.WithString("type",
			mcplib.Description("Archetype for dispatch; default implement."),
		),
		mcplib.WithNumber("budget",
			mcplib.Description("Round budget for dispatch; default 2."),
		),
		mcplib.WithString("pipeline",
			mcplib.Description("Pipeline ID, as printed by the pipeline tool's start, for dispatch. The mission joins that run: it does not conflict with the run's open missions on write_set. Use it to give a failed stage a successor. A pipeline that no stored mission carries is refused. Optional."),
		),
		mcplib.WithArray("depends_on",
			mcplib.Description("Mission IDs, full IDs like m-2026-01-02-003, that this mission waits on, for dispatch. The mission takes no result and does not close until each of them has closed with a pass, or a mission replacing it has. Optional."),
			mcplib.Items(map[string]any{"type": "string"}),
		),
		mcplib.WithString("replaces",
			mcplib.Description("Full ID of a mission this one stands in for, for dispatch. It must be in the run named by pipeline and have ended without a pass: failed, escalated, abandoned, or closed with another verdict. Missions that depend on it are satisfied when this one closes with a pass. Optional."),
		),
		mcplib.WithNumber("budget_minutes",
			mcplib.Description("Time box in minutes for dispatch, a positive whole number. Recorded in the contract as budget.minutes and shown by show; nothing enforces it. Optional."),
		),
		mcplib.WithString("mission_id",
			mcplib.Description("Mission ID or unique prefix. Required for show, close, abandon, reflect, reflections, advance, result, results, log, and correct."),
		),
		mcplib.WithString("contract",
			mcplib.Description("Full contract YAML body. Required for create."),
		),
		mcplib.WithString("reflection",
			mcplib.Description("Full reflection YAML body. Required for reflect."),
		),
		mcplib.WithString("result",
			mcplib.Description("Full result YAML body. Required for result."),
		),
		mcplib.WithString("correction",
			mcplib.Description("Full correction YAML body (mission, round, kind, author, claim, corrected, supersedes, evidence). Required for correct. kind is one of factual, fabrication, decision; claim is required unless kind is decision. author must resolve to a real identity."),
		),
		mcplib.WithString("actor",
			mcplib.Description("Optional handle to record on the round_advanced event for advance. Defaults to the contract's leader."),
		),
		mcplib.WithString("status",
			// No enum constraint: the valid values differ per method
			// (list accepts "open|closed|failed|escalated|abandoned|
			// all", close accepts "closed|failed|escalated" only —
			// "abandoned" is deliberately not a valid close status,
			// see Store.Close). A shared enum would advertise "open"
			// and "all" as valid for close, which is wrong. Each
			// handler validates its own input.
			mcplib.Description("Filter for list (open|closed|failed|escalated|abandoned|all) or terminal status for close (closed|failed|escalated)."),
		),
		mcplib.WithString("reason",
			mcplib.Description("Why the mission is being retired without a worker ever spawning. Required for abandon. Also used as the disclaim reason for every entry in disclaim, if given."),
		),
		mcplib.WithArray("disclaim",
			mcplib.Description("Optional for abandon (DES-076): delegation IDs to disclaim before attempting the abandon — each must have been bound via an active-mission-sidecar dispatch capture and already be closed; explicit-env and inherited delegations are refused by name. Repeatable; a disclaim failure stops before abandon is attempted."),
			mcplib.Items(map[string]any{"type": "string"}),
		),
		mcplib.WithString("event",
			mcplib.Description("Optional comma-separated list of event types for log (e.g. create,close). Unknown types are accepted and return empty."),
		),
		mcplib.WithString("since",
			mcplib.Description("Optional RFC3339 timestamp for log; events on or after the cutoff are included."),
		),
		callerOption(),
	)
}

// handleMission dispatches on the method argument to the per-method
// handlers. Unknown methods return a tool error result rather than a Go
// error so the MCP client sees a structured failure.
func (h *Handler) handleMission(_ context.Context, req mcplib.CallToolRequest) (*mcplib.CallToolResult, error) {
	if h.missionStore == nil {
		return mcplib.NewToolResultError("mission store not configured"), nil
	}
	method := stringArg(req, "method", "")
	switch method {
	case "create":
		return h.handleCreateMission(req)
	case "dispatch":
		return h.handleDispatchMission(req)
	case "show":
		return h.handleShowMission(req)
	case "list":
		return h.handleListMissions(req)
	case "close":
		return h.handleCloseMission(req)
	case "abandon":
		return h.handleAbandonMission(req)
	case "reflect":
		return h.handleReflectMission(req)
	case "reflections":
		return h.handleReflectionsMission(req)
	case "advance":
		return h.handleAdvanceMission(req)
	case "result":
		return h.handleResultMission(req)
	case "results":
		return h.handleResultsMission(req)
	case "log":
		return h.handleLogMission(req)
	case "correct":
		return h.handleCorrectMission(req)
	default:
		return mcplib.NewToolResultError(fmt.Sprintf("unknown method %q", method)), nil
	}
}

// handleCreateMission parses the contract YAML, fills in
// server-controlled fields, and persists. The contract argument is the
// trust boundary; we use yaml.v3's KnownFields(true) so unrecognized
// keys are an error rather than silently dropped.
func (h *Handler) handleCreateMission(req mcplib.CallToolRequest) (*mcplib.CallToolResult, error) {
	body := stringArg(req, "contract", "")
	if strings.TrimSpace(body) == "" {
		return mcplib.NewToolResultError("contract YAML body is required for create"), nil
	}

	// Strict decode via the shared helper: unknown fields, multi-doc
	// YAML, and trailing content are all rejected. CLI and MCP share
	// this entry point so the input trust boundary is enforced
	// identically regardless of how the YAML reached the store.
	parsed, err := mission.DecodeContractStrict([]byte(body), "mcp create request")
	if err != nil {
		return mcplib.NewToolResultError(err.Error()), nil
	}
	// A success criterion or context citing a PR or bead number decodes
	// to a silently shortened string when it is unquoted; only the raw
	// body can show it. Checked here rather than inside the decoder,
	// which also reads ethos's own marshalled contracts back off disk.
	if err := mission.CheckContractHashTruncation([]byte(body), "mcp create request"); err != nil {
		return mcplib.NewToolResultError(err.Error()), nil
	}
	// DES-049: warn about the deprecated inputs.bead only for the
	// contract the user submitted here, not for the old missions the
	// store scans during conflict checking (ethos-c0yp).
	if bead := mission.BeadAlias([]byte(body)); bead != "" {
		mission.WarnBeadDeprecated(os.Stderr, bead)
	}
	c := *parsed

	// Apply server-controlled fields (mission_id, status, timestamps,
	// evaluator.pinned_at, evaluator.hash) via the shared helper.
	// CLI and MCP entry points are in lockstep: any caller-supplied
	// values for these fields are overwritten identically regardless
	// of where the YAML came from. Hash sources resolve the evaluator
	// against the live identity, role, and team stores; an
	// unresolvable handle is fatal — see DES-033.
	//
	// NewLiveHashSources rejects nil role or team stores so an MCP
	// handler built without WithRoleStore/WithTeamStore fails loudly
	// here instead of silently pinning a role-free hash that the
	// verifier hook (always wired with both stores) could never match.
	sources, err := mission.NewLiveHashSources(h.store, h.roles, h.teams)
	if err != nil {
		return mcplib.NewToolResultError(err.Error()), nil
	}
	if err := h.missionStore.ApplyServerFields(&c, time.Now(), sources); err != nil {
		return mcplib.NewToolResultError(err.Error()), nil
	}

	if err := h.missionStore.Create(&c); err != nil {
		return mcplib.NewToolResultError(fmt.Sprintf("failed to create mission: %v", err)), nil
	}
	// Parity with the CLI's create/dispatch: minting a fresh mission is
	// the leader naming one explicitly, so a pending-dispatch entry must
	// follow immediately (ethos-5jsf) -- otherwise a later Agent() spawn
	// whose agent type matches this contract's Worker finds no entry to
	// consume, d-040's original pattern, reachable through the MCP
	// surface even though dispatchTierB's own status re-check (facet 2)
	// already closes the post-close half of the same root cause.
	// DES-076 round 3 keys this per mission (review finding C1,
	// m-2026-09-08-004 round 2) — it no longer overwrites a DIFFERENT
	// mission's own pending dispatch the way the old single slot did.
	return h.boundMissionResult(req, &c)
}

// boundMissionResult stages the pending-dispatch entry for a freshly created
// mission and returns the contract with the binding's warnings.
// bindDispatchedMission always returns at least one line, so the
// warnings key is always present. create and dispatch share it so both
// mint the same result.
func (h *Handler) boundMissionResult(req mcplib.CallToolRequest, c *mission.Contract, notes ...string) (*mcplib.CallToolResult, error) {
	warnings := append(notes, h.bindDispatchedMission(req, c.MissionID, c.Worker)...)
	return jsonResult(createMissionResponse{Contract: c, Warnings: warnings})
}

// handleDispatchMission builds a contract from flag-sized arguments and
// creates it through mission.Dispatch, the code `ethos mission dispatch`
// runs: evaluator pinning, write_set overlap check and archetype
// validation fire identically. The leader is the repo's configured agent,
// as in the CLI. Like create, it stages the pending dispatch for the
// worker's next Agent() spawn.
func (h *Handler) handleDispatchMission(req mcplib.CallToolRequest) (*mcplib.CallToolResult, error) {
	spec, err := dispatchSpecFromRequest(req)
	if err != nil {
		return mcplib.NewToolResultError(fmt.Sprintf("mission dispatch: %v", err)), nil
	}
	var notes, extractNotes []string
	spec.WriteSet, notes = mission.SplitPaths("write_set", spec.WriteSet)
	spec.ExtractInto, extractNotes = mission.SplitPaths("extract_into", spec.ExtractInto)
	notes = append(notes, extractNotes...)
	if err := spec.Validate(); err != nil {
		return mcplib.NewToolResultError(fmt.Sprintf("mission dispatch: %v", err)), nil
	}
	spec.Leader, err = h.dispatchLeader()
	if err != nil {
		return mcplib.NewToolResultError(fmt.Sprintf("mission dispatch: %v", err)), nil
	}
	sources, err := mission.NewLiveHashSources(h.store, h.roles, h.teams)
	if err != nil {
		return mcplib.NewToolResultError(err.Error()), nil
	}
	c, err := mission.Dispatch(h.missionStore, sources, spec, time.Now())
	if err != nil {
		return mcplib.NewToolResultError(fmt.Sprintf("mission dispatch: %v", err)), nil
	}
	return h.boundMissionResult(req, c, notes...)
}

// dispatchLeader is the repo's configured agent, or "claude" when none is
// configured -- the CLI's resolveLeader.
func (h *Handler) dispatchLeader() (string, error) {
	agent, err := resolve.ResolveAgent(h.missionStore.RepoRoot())
	if err != nil {
		return "", fmt.Errorf("resolving the leader from the repo config: %w", err)
	}
	if agent != "" {
		return agent, nil
	}
	return "claude", nil
}

// dispatchSpecFromRequest reads dispatch's arguments strictly: a present
// argument of the wrong type is an error, never a silent default.
func dispatchSpecFromRequest(req mcplib.CallToolRequest) (mission.DispatchSpec, error) {
	spec := mission.DispatchSpec{Type: mission.DefaultDispatchType, Budget: mission.DefaultDispatchBudget}
	for key, dst := range map[string]*string{
		"worker": &spec.Worker, "evaluator": &spec.Evaluator,
		"context": &spec.Context, "ticket": &spec.Ticket,
	} {
		s, err := stringArgStrict(req, key)
		if err != nil {
			return spec, err
		}
		*dst = s
	}
	typ, err := stringArgStrict(req, "type")
	if err != nil {
		return spec, err
	}
	if typ != "" {
		spec.Type = typ
	}
	if spec.WriteSet, err = stringListArg(req, "write_set"); err != nil {
		return spec, err
	}
	if spec.ExtractInto, err = stringListArg(req, "extract_into"); err != nil {
		return spec, err
	}
	if spec.Criteria, err = stringListArg(req, "criteria"); err != nil {
		return spec, err
	}
	if raw, ok := req.GetArguments()["budget"]; ok {
		n, ok := raw.(float64)
		if !ok || n != float64(int(n)) {
			return spec, fmt.Errorf("budget must be a whole number, got %v", raw)
		}
		spec.Budget = int(n)
	}
	if spec.BudgetMinutes, err = wholeNumberArg(req, "budget_minutes"); err != nil {
		return spec, err
	}
	if spec.Pipeline, err = stringArgStrict(req, "pipeline"); err != nil {
		return spec, err
	}
	if spec.DependsOn, err = stringListArg(req, "depends_on"); err != nil {
		return spec, err
	}
	if spec.Replaces, err = stringArgStrict(req, "replaces"); err != nil {
		return spec, err
	}
	return spec, nil
}

// wholeNumberArg reads an optional whole-number argument. An absent key is
// zero; a present one of another type, or with a fraction, is an error.
func wholeNumberArg(req mcplib.CallToolRequest, key string) (int, error) {
	raw, ok := req.GetArguments()[key]
	if !ok {
		return 0, nil
	}
	n, ok := raw.(float64)
	if !ok || n != float64(int(n)) {
		return 0, fmt.Errorf("%s must be a whole number, got %v", key, raw)
	}
	return int(n), nil
}

// createMissionResponse is the wire shape for handleCreateMission's
// binding warnings: the created contract plus an optional warnings
// list, present whenever bindDispatchedMission has something for the
// caller to see (which per DES-076 round 3 is unconditional -- see
// that function's own doc comment). Mirrors ShowPayload/LogPayload's
// warnings convention (internal/mission/mission.go) as a local type
// rather than a shared one -- mission.go is outside this fix's
// write-set.
type createMissionResponse struct {
	*mission.Contract
	Warnings []string `json:"warnings,omitempty"`
}

// bindDispatchedMission mirrors the CLI's bindDispatchedMission
// (cmd/ethos/mission.go) for the MCP create surface -- ethos-5jsf.
// Creating a mission is the leader naming one explicitly, so it is the
// moment a pending-dispatch entry must be written: without this, a
// later Agent() spawn matching this mission's Worker finds no entry to
// consume (observed pre-DES-076: d-078 under m-017, d-040 under m-002,
// back when an unscoped single slot captured whatever spawned next
// regardless of type).
//
// The entry produces NO commit trailers -- creating a mission on
// someone's behalf must not turn on trailers for this session; only an
// explicit `ethos mission claim` does that. DES-076 round 1 scoped
// consumption to the ONE spawn whose agent type matches worker,
// single-use; round 3 (review finding C1, m-2026-09-08-004 round 2)
// additionally keys the entry by MISSION, so creating mission B no
// longer overwrites or disturbs a still-pending dispatch for mission A
// -- see internal/mission/active.go's dispatch-pending doc comment and
// internal/hook/pretooluse_dispatch.go's readActiveMissionForDispatch,
// which is what actually matches and consumes it. This function only
// writes the entry and reports what it wrote, mirroring the CLI's own
// bindDispatchedMission split. There is no "rebind" case anymore:
// dispatching never displaces a DIFFERENT mission's pending entry, so
// there is nothing to warn about losing.
//
// Every step is advisory: a mission that was created stays created
// regardless of whether the write below succeeds. But "advisory" means
// the create call does not fail -- it does not mean the caller is left
// with no signal. No session store wired, or no session in context,
// means the write is skipped, and a warning says so: an MCP client
// that trusts "creating a mission binds the session" has no other way
// to distinguish "bound" from "silently skipped." Failures, skips, AND
// a successful bind are all returned as strings for the caller to fold
// into the result's warnings array -- MCP has no stderr channel to
// print the CLI's line to, so this is the only signal an MCP-driven
// leader gets that the binding exists and which worker it is scoped to.
func (h *Handler) bindDispatchedMission(req mcplib.CallToolRequest, missionID, worker string) []string {
	if h.sessionStore == nil {
		return []string{
			"binding mission: no session store wired -- pending-dispatch entry not written; " +
				"the worker's matching Agent() spawn will not be attributed to this mission",
		}
	}
	sessionID, err := h.callerSessionID(req)
	if err != nil {
		// Mission 005 finding A: distinguish the ordinary "no session was
		// ever expected" case (resolve.ErrNotUnderClaudeCode) from a
		// genuine resolution failure (resolve.ErrNoSession, e.g. a corrupt
		// pointer file) -- collapsing both into "no session in context"
		// mirrors the same problem this whole decision exists to close:
		// a wrong-looking answer instead of a distinguishable one. MCP
		// has no stderr channel (unlike the CLI's bindDispatchedMission,
		// which this mirrors), so the real cause rides in the warning
		// text instead of being silent.
		if errors.Is(err, resolve.ErrNotUnderClaudeCode) {
			return []string{
				"binding mission: no session in context -- pending-dispatch entry not written; " +
					"the worker's matching Agent() spawn will not be attributed to this mission",
			}
		}
		return []string{
			fmt.Sprintf("binding mission: resolving session: %v -- pending-dispatch entry not "+
				"written; the worker's matching Agent() spawn will not be attributed to this mission", err),
		}
	}
	globalRoot, err := layout.MachineRoot()
	if err != nil {
		return []string{fmt.Sprintf("binding mission: user home dir: %v", err)}
	}

	// This MCP call runs as its own process, so staging a new pending
	// entry must take the dispatch-pending lock itself rather than
	// write unlocked — an unlocked write could interleave with a
	// concurrent dispatchAgent invocation's own held-lock read of the
	// pending directory (mission.WithDispatchPendingLock's own doc
	// comment).
	//
	// hook.RefuseIfSessionGone runs FIRST, inside the same critical
	// section, so a writer that was waiting on this lock cannot proceed
	// into a session Store.Delete has already torn down — see that
	// function's own doc comment for the reorder this closes.
	if err := mission.WithDispatchPendingLock(globalRoot, sessionID, func() error {
		if err := hook.RefuseIfSessionGone(h.sessionStore, sessionID); err != nil {
			return err
		}
		return mission.WriteDispatchPending(globalRoot, sessionID, missionID, worker)
	}); err != nil {
		return []string{fmt.Sprintf("binding mission: recording dispatch for %s: %v", missionID, err)}
	}
	// Reported unconditionally (ethos-7tqd triage suggestion #3), and
	// the only place an MCP-driven leader learns the binding is scoped
	// to worker at all, since MCP has no stderr channel to print the
	// CLI's equivalent line to.
	//
	// Review finding J1 (full-branch review, m-2026-09-08-004 round 3),
	// correcting K8: hook.DispatchBoundMessage shares
	// mission.ClassifyPendingDispatches with matchDispatchPending
	// itself, so the reported queue position and the entry the hook
	// would actually match at spawn time cannot disagree — K8's own fix
	// filtered on bare Worker equality, which could name an unresolvable
	// or stale entry as "ahead of it" when the matcher would actually
	// skip that entry and match THIS one instead. Also collapses what
	// was ~30 duplicated lines with the CLI twin
	// (cmd/ethos/mission.go's bindDispatchedMission) into one shared
	// implementation.
	remedy := fmt.Sprintf(
		"call mission release to clear every pending dispatch in this session, or close/abandon %s "+
			"to clear this one specifically, if that is not what you want",
		missionID)
	return []string{hook.DispatchBoundMessage(h.missionStore, globalRoot, sessionID, missionID, worker, remedy)}
}

// handleShowMission resolves the requested mission by exact ID or
// prefix and returns its contract plus the round-by-round result
// log. Round 2 of Phase 3.6 added results to the show payload so
// the MCP surface carries the same verdict information as the CLI —
// otherwise a leader reading `mission show` via MCP would have the
// same invisible-verdict gap mdm flagged at the CLI.
//
// Results load is advisory: a corrupt sibling file produces a
// warnings entry in the payload (MCP has no stderr channel), but
// the show still succeeds with the contract visible. Round 3
// replaced the round-2 hand-rolled payload map with ShowPayload so
// the Contract's own json tags drive serialization and fields like
// `session` and `repo` round-trip without the handler having to
// enumerate them.
func (h *Handler) handleShowMission(req mcplib.CallToolRequest) (*mcplib.CallToolResult, error) {
	idArg := stringArg(req, "mission_id", "")
	if idArg == "" {
		return mcplib.NewToolResultError("mission_id is required for show"), nil
	}
	id, err := h.missionStore.MatchByPrefix(idArg)
	if err != nil {
		return mcplib.NewToolResultError(err.Error()), nil
	}
	c, err := h.missionStore.Load(id)
	if err != nil {
		return mcplib.NewToolResultError(fmt.Sprintf("failed to load mission: %v", err)), nil
	}
	// Load results as an advisory extension. A missing or empty
	// sibling file becomes `[]` in the output (never null) so MCP
	// clients can decode into []mission.Result without a nil guard.
	// A load error becomes a warning in the payload so the caller
	// has a scriptable signal that the results file is corrupt;
	// without this, a corrupt file was indistinguishable from "no
	// result submitted".
	results, loadErr := h.missionStore.LoadResults(id)
	if results == nil {
		results = []mission.Result{}
	}
	payload := missionShowResponse{ShowPayload: mission.ShowPayload{Contract: c, Results: results}}
	if loadErr != nil {
		payload.Warnings = append(payload.Warnings,
			fmt.Sprintf("loading results: %v", loadErr))
	}
	// Corrections are advisory in the same way results are: a corrupt
	// event log becomes a warning, never a failed show — the payload
	// still carries the mission the caller asked for.
	corrections, corrWarnings, corrErr := h.missionStore.LoadCorrections(id)
	if corrections == nil {
		corrections = []mission.Correction{}
	}
	if corrErr != nil {
		payload.Warnings = append(payload.Warnings,
			fmt.Sprintf("loading corrections: %v", corrErr))
	}
	for _, w := range corrWarnings {
		payload.Warnings = append(payload.Warnings,
			fmt.Sprintf("loading corrections: %s", w))
	}
	payload.Corrections = corrections
	payload.ReplacedBy, payload.ReplacedByError = h.missionStore.ReplacedBy(c)
	return jsonResult(payload)
}

// missionShowResponse extends mission.ShowPayload with a corrections
// section (DES-072). Defined here rather than adding a field to
// mission.ShowPayload itself — mission.go is outside this fix's
// write-set, and Go's JSON marshaler flattens an embedded struct's
// fields to the top level regardless of how many levels are embedded,
// so wrapping ShowPayload (which itself embeds *Contract) still
// produces one flat JSON object. Mirrors createMissionResponse's
// local-wrapper convention above.
type missionShowResponse struct {
	mission.ShowPayload
	Corrections []mission.Correction `json:"corrections"`
}

// handleListMissions returns the missions matching the status filter.
// The default filter is "open" so callers see their pending work, not
// closed historical records.
func (h *Handler) handleListMissions(req mcplib.CallToolRequest) (*mcplib.CallToolResult, error) {
	status := stringArg(req, "status", "open")
	if !mission.IsValidStatusFilter(status) {
		return mcplib.NewToolResultError(fmt.Sprintf(
			"invalid status filter %q: must be one of open, closed, failed, escalated, abandoned, all",
			status,
		)), nil
	}
	ids, err := h.missionStore.List()
	if err != nil {
		return mcplib.NewToolResultError(fmt.Sprintf("failed to list missions: %v", err)), nil
	}

	entries := []mission.ListEntry{}
	for _, id := range ids {
		c, loadErr := h.missionStore.Load(id)
		if loadErr != nil {
			// Skip corrupt rows; the CLI will surface them.
			continue
		}
		if !mission.StatusMatches(status, c.Status) {
			continue
		}
		entries = append(entries, mission.NewListEntry(c))
	}
	return jsonResult(entries)
}

// handleCloseMission resolves the mission by ID or prefix and applies
// the requested terminal status. Defaults to StatusClosed when no status
// argument is supplied.
func (h *Handler) handleCloseMission(req mcplib.CallToolRequest) (*mcplib.CallToolResult, error) {
	idArg := stringArg(req, "mission_id", "")
	if idArg == "" {
		return mcplib.NewToolResultError("mission_id is required for close"), nil
	}
	status := stringArg(req, "status", mission.StatusClosed)

	id, err := h.missionStore.MatchByPrefix(idArg)
	if err != nil {
		return mcplib.NewToolResultError(err.Error()), nil
	}
	result, outcome, err := h.missionStore.CloseWithOutcome(id, status)
	if err != nil {
		return missionMutationError(fmt.Sprintf("failed to close mission: %v", err), outcome, nil)
	}
	payload := map[string]any{
		"mission_id": id,
		"status":     status,
		"round":      result.Round,
		"verdict":    result.Verdict,
	}
	if len(outcome.Warnings) > 0 {
		payload["warnings"] = outcome.Warnings
	}
	// Parity with the CLI close: a terminal transition ends this
	// session's work on the mission, so clear its sidecars. Closing via
	// MCP used to skip this, leaving the active-mission sidecar in place
	// and the commit-msg hook tagging later missionless commits with the
	// closed mission (ethos-jawp).
	if problems := h.clearClosedMissionBindings(req, id); len(problems) > 0 {
		return bindingsNotCleared(id, status, problems, outcome)
	}
	return jsonResult(payload)
}

// handleAbandonMission resolves the mission by ID or prefix and
// retires it via Store.Abandon — a distinct, more narrowly gated
// operation from Close (see the Abandon doc comment in
// internal/mission/store.go). reason is required.
//
// disclaim (DES-076 round 2), when given, runs Store.DisclaimDelegation
// for each named delegation ID BEFORE attempting the abandon itself —
// the same reason text covers both. A disclaim failure (wrong
// provenance, still open, already disclaimed) returns immediately,
// naming which delegation ID failed and why, without ever calling
// Abandon.
//
// M3 (full-branch review, m-2026-09-08-004 round 3): DisclaimDelegation
// is irreversible the moment it succeeds. Every failure path below
// names any delegation IDs that already committed before the failure —
// a subsequent disclaim in this loop, or the Abandon call after the
// loop finishes — so a caller who only sees an error never has to
// wonder whether some of the requested disclaims already stuck.
func (h *Handler) handleAbandonMission(req mcplib.CallToolRequest) (*mcplib.CallToolResult, error) {
	idArg := stringArg(req, "mission_id", "")
	if idArg == "" {
		return mcplib.NewToolResultError("mission_id is required for abandon"), nil
	}
	reason := stringArg(req, "reason", "")
	if strings.TrimSpace(reason) == "" {
		return mcplib.NewToolResultError("reason is required for abandon"), nil
	}
	disclaim, err := stringListArg(req, "disclaim")
	if err != nil {
		return mcplib.NewToolResultError(err.Error()), nil
	}

	id, err := h.missionStore.MatchByPrefix(idArg)
	if err != nil {
		return mcplib.NewToolResultError(err.Error()), nil
	}
	var disclaimed []string
	for _, delegationID := range disclaim {
		if _, dErr := h.missionStore.DisclaimDelegation(id, delegationID, reason); dErr != nil {
			if len(disclaimed) > 0 {
				return mcplib.NewToolResultError(fmt.Sprintf(
					"failed to disclaim delegation %q: %v (already disclaimed and cannot be undone: %s)",
					delegationID, dErr, strings.Join(disclaimed, ", "))), nil
			}
			return mcplib.NewToolResultError(
				fmt.Sprintf("failed to disclaim delegation %q: %v", delegationID, dErr)), nil
		}
		disclaimed = append(disclaimed, delegationID)
	}
	c, outcome, err := h.missionStore.AbandonWithOutcome(id, reason)
	if err != nil {
		if len(disclaimed) > 0 {
			return missionMutationError(fmt.Sprintf(
				"failed to abandon mission: %v (disclaimed and cannot be undone despite the failed abandon: %s)",
				err, strings.Join(disclaimed, ", ")), outcome, nil)
		}
		return missionMutationError(fmt.Sprintf("failed to abandon mission: %v", err), outcome, nil)
	}
	payload := map[string]any{
		"mission_id": id,
		"status":     c.Status,
		"reason":     reason,
		"disclaimed": disclaim,
	}
	if len(outcome.Warnings) > 0 {
		payload["warnings"] = outcome.Warnings
	}
	// Parity with close: a terminal transition ends this session's work
	// on the mission, so clear its sidecars.
	if problems := h.clearClosedMissionBindings(req, id); len(problems) > 0 {
		return bindingsNotCleared(id, c.Status, problems, outcome)
	}
	return jsonResult(payload)
}

// bindingsNotCleared is the error result for a mission that reached a terminal
// status but whose session bindings could not be cleared. The status change is
// on disk and stands; the result says so and is an error, because a sidecar
// left behind keeps stamping the closed mission on later commits, which a
// warning in a successful result does not stop anyone from missing.
func bindingsNotCleared(missionID, status string, problems []string, outcome mission.MutationOutcome) (*mcplib.CallToolResult, error) {
	return missionMutationError(fmt.Sprintf(
		"mission %s is %s, but its session bindings were not cleared and it may still stamp commit trailers: %s",
		missionID, status, strings.Join(problems, "; ")), outcome, map[string]any{
		"mission_id": missionID,
		"status":     status,
	})
}

// missionMutationError keeps ordinary errors unchanged unless there is accepted
// state or prior accepted-recovery work to report. JSON diagnostics never turn
// the tool error into success; a refused mutation supplies no terminal status.
func missionMutationError(message string, outcome mission.MutationOutcome, payload map[string]any) (*mcplib.CallToolResult, error) {
	if payload == nil && len(outcome.Warnings) == 0 {
		return mcplib.NewToolResultError(message), nil
	}
	if payload == nil {
		payload = make(map[string]any)
	}
	payload["error"] = message
	if len(outcome.Warnings) > 0 {
		payload["warnings"] = outcome.Warnings
	}
	result, err := jsonResult(payload)
	if err != nil {
		return nil, err
	}
	result.IsError = true
	return result, nil
}

// clearClosedMissionBindings clears the calling session's mission
// sidecars for a mission that just closed, and returns one problem per
// genuine failure — nil when there was nothing to do.
//
// The close is already on disk and cannot be undone, but a cleanup failure
// is not advisory: a sidecar left behind keeps tagging commits with a
// closed mission. The caller turns any problem into an error result
// (bindingsNotCleared), including a Claude Code call that declared no
// caller (errNoCaller), whose session cannot be known.
//
// No session in context means no sidecars to clear, which is ordinary
// and silent. A session that WAS expected but could not be resolved
// (mission 005 finding A) is a different case: silently returning nil
// here left a closed mission's sidecar in place, still stamping trailers
// on a mission that is no longer open, with no signal to the caller at
// all -- collapsing both sentinels the same way bindDispatchedMission
// used to.
func (h *Handler) clearClosedMissionBindings(req mcplib.CallToolRequest, missionID string) []string {
	if h.sessionStore == nil {
		return nil
	}
	sessionID, err := h.callerSessionID(req)
	if err != nil {
		if errors.Is(err, resolve.ErrNotUnderClaudeCode) {
			return nil
		}
		return []string{fmt.Sprintf("clearing mission bindings: resolving session: %v", err)}
	}
	globalRoot, err := layout.MachineRoot()
	if err != nil {
		return []string{fmt.Sprintf("clearing mission bindings: user home dir: %v", err)}
	}
	return clearBindingWarnings(mission.ClearMissionBindings(globalRoot, sessionID, missionID))
}

// clearBindingWarnings flattens a ClearMissionBindings error into one
// warning per cause. The two sidecars are independent, so the error may
// carry two causes joined by errors.Join, which reports them through
// Unwrap() []error. One entry per cause keeps each on its own bullet in
// the formatter's Warnings section — a single joined string would render
// as one bullet with an embedded newline.
func clearBindingWarnings(err error) []string {
	if err == nil {
		return nil
	}
	joined, ok := err.(interface{ Unwrap() []error })
	if !ok {
		return []string{"clearing mission bindings: " + err.Error()}
	}
	causes := joined.Unwrap()
	out := make([]string, 0, len(causes))
	for _, c := range causes {
		out = append(out, "clearing mission bindings: "+c.Error())
	}
	return out
}

// handleReflectMission parses the reflection YAML and appends it to
// the mission's round-by-round reflection log via the store. The
// reflection argument is the trust boundary; the strict decoder
// rejects unknown keys, multi-document YAML, and trailing content
// the same way the contract create path does.
func (h *Handler) handleReflectMission(req mcplib.CallToolRequest) (*mcplib.CallToolResult, error) {
	idArg := stringArg(req, "mission_id", "")
	if idArg == "" {
		return mcplib.NewToolResultError("mission_id is required for reflect"), nil
	}
	body := stringArg(req, "reflection", "")
	if strings.TrimSpace(body) == "" {
		return mcplib.NewToolResultError("reflection YAML body is required for reflect"), nil
	}
	id, err := h.missionStore.MatchByPrefix(idArg)
	if err != nil {
		return mcplib.NewToolResultError(err.Error()), nil
	}
	r, err := mission.DecodeReflectionStrict([]byte(body), "mcp reflect request")
	if err != nil {
		return mcplib.NewToolResultError(err.Error()), nil
	}
	var outcome mission.OperationResult
	if _, repository := h.missionStore.RepositoryPolicy(); repository {
		outcome, err = h.missionStore.ApplyReflection(id, r)
	} else {
		err = h.missionStore.AppendReflection(id, r)
	}
	warnings := mission.MutationOutcome{Warnings: outcome.Diagnostics}
	if err != nil {
		var payload map[string]any
		if len(warnings.Warnings) > 0 {
			payload = map[string]any{"mission_id": id, "outcome": outcome}
		}
		return missionMutationError(fmt.Sprintf("failed to record reflection: %v", err), warnings, payload)
	}
	payload := map[string]any{
		"mission_id":     id,
		"round":          r.Round,
		"recommendation": r.Recommendation,
		"created_at":     r.CreatedAt,
		"outcome":        outcome,
	}
	if len(warnings.Warnings) > 0 {
		payload["warnings"] = warnings.Warnings
	}
	return jsonResult(payload)
}

// handleReflectionsMission returns the round-by-round reflection
// log for a mission. Always returns an array, never null, so MCP
// clients can decode into a typed slice without a presence check.
func (h *Handler) handleReflectionsMission(req mcplib.CallToolRequest) (*mcplib.CallToolResult, error) {
	idArg := stringArg(req, "mission_id", "")
	if idArg == "" {
		return mcplib.NewToolResultError("mission_id is required for reflections"), nil
	}
	id, err := h.missionStore.MatchByPrefix(idArg)
	if err != nil {
		return mcplib.NewToolResultError(err.Error()), nil
	}
	rs, err := h.missionStore.ReadReflections(id)
	if err != nil {
		return mcplib.NewToolResultError(fmt.Sprintf("failed to load reflections: %v", err)), nil
	}
	return jsonResult(rs)
}

// handleAdvanceMission attempts to advance the mission to the next
// round. The store enforces every gate (open status, reflection
// present, recommendation not stop/escalate, budget not exhausted);
// any refusal becomes a structured tool error so the MCP client
// sees the operator-facing reason.
func (h *Handler) handleAdvanceMission(req mcplib.CallToolRequest) (*mcplib.CallToolResult, error) {
	idArg := stringArg(req, "mission_id", "")
	if idArg == "" {
		return mcplib.NewToolResultError("mission_id is required for advance"), nil
	}
	id, err := h.missionStore.MatchByPrefix(idArg)
	if err != nil {
		return mcplib.NewToolResultError(err.Error()), nil
	}
	actor := stringArg(req, "actor", "")
	if actor == "" {
		// Default to the mission's leader so the call site can omit
		// the actor argument and still get a meaningful audit trail.
		// The fallback path mirrors the CLI's resolveActor.
		c, loadErr := h.missionStore.Load(id)
		if loadErr != nil {
			return mcplib.NewToolResultError(loadErr.Error()), nil
		}
		actor = c.Leader
	}
	newRound, outcome, err := h.missionStore.AdvanceRoundWithOutcome(id, actor)
	if err != nil {
		return missionMutationError(fmt.Sprintf("failed to advance mission: %v", err), outcome, nil)
	}
	payload := map[string]any{
		"mission_id":    id,
		"current_round": newRound,
	}
	if len(outcome.Warnings) > 0 {
		payload["warnings"] = outcome.Warnings
	}
	return jsonResult(payload)
}

// handleResultMission parses the result YAML and appends it to the
// mission's round-by-round result log via the store. The result
// argument is the trust boundary; the strict decoder rejects unknown
// keys, multi-document YAML, and trailing content the same way the
// contract and reflection create paths do.
//
// Phase 3.6: this is the MCP parallel of the CLI `mission result`
// subcommand. The CLI+MCP parity test covers both surfaces to
// prevent either from regressing in isolation.
func (h *Handler) handleResultMission(req mcplib.CallToolRequest) (*mcplib.CallToolResult, error) {
	idArg := stringArg(req, "mission_id", "")
	if idArg == "" {
		return mcplib.NewToolResultError("mission_id is required for result"), nil
	}
	body := stringArg(req, "result", "")
	if strings.TrimSpace(body) == "" {
		return mcplib.NewToolResultError("result YAML body is required for result"), nil
	}
	id, err := h.missionStore.MatchByPrefix(idArg)
	if err != nil {
		return mcplib.NewToolResultError(err.Error()), nil
	}
	r, err := mission.DecodeResultStrict([]byte(body), "mcp result request")
	if err != nil {
		return mcplib.NewToolResultError(err.Error()), nil
	}
	outcome, err := h.missionStore.AppendResultWithOutcome(id, r)
	if err != nil {
		return missionMutationError(fmt.Sprintf("failed to record result: %v", err), outcome, nil)
	}
	payload := map[string]any{
		"mission_id": id,
		"round":      r.Round,
		"verdict":    r.Verdict,
		"confidence": r.Confidence,
		"created_at": r.CreatedAt,
	}
	if len(outcome.Warnings) > 0 {
		payload["warnings"] = outcome.Warnings
	}
	return jsonResult(payload)
}

// handleResultsMission returns the round-by-round result log for a
// mission, plus the corrections filed against it (DES-072). Results
// and corrections always return as arrays, never null, so MCP
// clients can decode into typed slices without a presence check — the
// same convention handleReflectionsMission uses for reflections.
// Corrections are sourced separately from results because a
// correction never touches the results file — it lives on the event
// log instead.
func (h *Handler) handleResultsMission(req mcplib.CallToolRequest) (*mcplib.CallToolResult, error) {
	idArg := stringArg(req, "mission_id", "")
	if idArg == "" {
		return mcplib.NewToolResultError("mission_id is required for results"), nil
	}
	id, err := h.missionStore.MatchByPrefix(idArg)
	if err != nil {
		return mcplib.NewToolResultError(err.Error()), nil
	}
	rs, err := h.missionStore.LoadResults(id)
	if err != nil {
		return mcplib.NewToolResultError(fmt.Sprintf("failed to load results: %v", err)), nil
	}
	if rs == nil {
		rs = []mission.Result{}
	}
	// Corrections are advisory here too (DES-072/ethos-268t): a
	// corrupt event log must not block reading results.yaml through
	// this path — it surfaces as a warning in the response, the same
	// treatment handleShowMission already gives corrections.
	cs, corrWarnings, corrErr := h.missionStore.LoadCorrections(id)
	if cs == nil {
		cs = []mission.Correction{}
	}
	resp := missionResultsResponse{Results: rs, Corrections: cs}
	if corrErr != nil {
		resp.Warnings = append(resp.Warnings, fmt.Sprintf("loading corrections: %v", corrErr))
	}
	for _, w := range corrWarnings {
		resp.Warnings = append(resp.Warnings, fmt.Sprintf("loading corrections: %s", w))
	}
	return jsonResult(resp)
}

// missionResultsResponse is the wire shape for handleResultsMission
// (DES-072): results plus the corrections filed against them.
// Warnings is omitempty and carries advisory corruption signals from
// loading corrections — a corrupt event log must not fail the whole
// response, mirroring handleShowMission's warnings field.
type missionResultsResponse struct {
	Results     []mission.Result     `json:"results"`
	Corrections []mission.Correction `json:"corrections"`
	Warnings    []string             `json:"warnings,omitempty"`
}

// handleCorrectMission files a correction against a closed mission.
// The correction YAML is decoded strictly, its author is resolved
// against the live identity store, and the event is appended via
// Store.Correct — the same three-step pipeline the CLI's
// runMissionCorrect runs. Author resolution happens here, not inside
// Store.Correct: the mission package carries no identity-store
// dependency (Store.ApplyServerFields takes HashSources as an
// explicit parameter for the same reason), so CLI and MCP both run
// ValidateCorrectionAuthor before calling the store.
func (h *Handler) handleCorrectMission(req mcplib.CallToolRequest) (*mcplib.CallToolResult, error) {
	idArg := stringArg(req, "mission_id", "")
	if idArg == "" {
		return mcplib.NewToolResultError("mission_id is required for correct"), nil
	}
	body := stringArg(req, "correction", "")
	if strings.TrimSpace(body) == "" {
		return mcplib.NewToolResultError("correction YAML body is required for correct"), nil
	}
	id, err := h.missionStore.MatchByPrefix(idArg)
	if err != nil {
		return mcplib.NewToolResultError(err.Error()), nil
	}
	c, err := mission.DecodeCorrectionStrict([]byte(body), "mcp correct request")
	if err != nil {
		return mcplib.NewToolResultError(err.Error()), nil
	}

	sources, err := mission.NewLiveHashSources(h.store, h.roles, h.teams)
	if err != nil {
		return mcplib.NewToolResultError(err.Error()), nil
	}
	if err := mission.ValidateCorrectionAuthor(c.Author, sources.Identities); err != nil {
		return mcplib.NewToolResultError(err.Error()), nil
	}

	outcome, err := h.missionStore.CorrectWithOutcome(id, *c)
	if err != nil {
		return missionMutationError(fmt.Sprintf("failed to record correction: %v", err), outcome, nil)
	}
	// Parity with the CLI: seal the canonical store's mission-log tail so the
	// correction is durable on disk even if no commit immediately
	// follows. Best-effort — the correction is already recorded.
	var sealed hook.SealResult
	if p, ok := h.missionStore.RepositoryPolicy(); ok {
		res, sErr := hook.SealMissionWithPolicy(p, id, time.Now().UTC(), hook.SealOptions{})
		sealed = res
		// What the seal withheld or unstaged goes into the tool result, which is
		// what this caller shows. The withheld rows are recorded as reported only
		// once that result has been built, below.
		if n := strings.TrimSuffix(res.Notice(), "\n"); n != "" {
			for _, line := range strings.Split(n, "\n") {
				outcome.Warnings = append(outcome.Warnings, strings.TrimPrefix(line, "ethos: "))
			}
		}
		if sErr != nil {
			outcome.Warnings = append(outcome.Warnings, fmt.Sprintf("sealing mission log: %v", sErr))
		}
	} else {
		outcome.Warnings = append(outcome.Warnings, "sealing mission log: repository policy unavailable")
	}
	payload := map[string]any{
		"mission_id": id,
		"kind":       string(c.Kind),
		"round":      c.Round,
		"author":     c.Author,
	}
	if len(outcome.Warnings) > 0 {
		payload["warnings"] = outcome.Warnings
	}
	result, err := jsonResult(payload)
	// A result that could not be built does not carry the notice, so the rows
	// stay to be reported by the next seal.
	if err == nil && !result.IsError {
		if aErr := sealed.Acknowledge(); aErr != nil {
			fmt.Fprintf(os.Stderr, "ethos: recording withheld audit rows as reported: %v\n", aErr)
		}
	}
	return result, err
}

// handleLogMission returns the append-only mission event log for
// post-mortem analysis. Phase 3.7 parallel of the CLI `mission log`
// subcommand — the two surfaces share FilterEvents and emit the
// same LogPayload wire shape so CLI and MCP consumers see the same
// audit trail.
//
// Filters AND-compose: `event` is a comma-separated list of types,
// `since` is an RFC3339 cutoff. Both are optional. An invalid
// `since` is a structured tool error so the caller can fix the
// timestamp and retry; an unknown event type in `event` is not
// rejected because event types are forward-compatible.
//
// A corrupt line in the on-disk log does not fail the call — the
// payload carries a warnings slice naming the failing line numbers,
// and events contains every parseable line before and after. An
// I/O failure reading the file (permission denied, other os.Open
// errors) is a structured tool error with the operator-facing
// reason.
func (h *Handler) handleLogMission(req mcplib.CallToolRequest) (*mcplib.CallToolResult, error) {
	idArg := stringArg(req, "mission_id", "")
	if idArg == "" {
		return mcplib.NewToolResultError("mission_id is required for log"), nil
	}
	id, err := h.missionStore.MatchByPrefix(idArg)
	if err != nil {
		return mcplib.NewToolResultError(err.Error()), nil
	}
	events, warnings, err := h.missionStore.LoadEvents(id)
	if err != nil {
		return mcplib.NewToolResultError(fmt.Sprintf("failed to load events: %v", err)), nil
	}
	types := parseEventTypeList(stringArg(req, "event", ""))
	since := stringArg(req, "since", "")
	filtered, err := mission.FilterEvents(events, types, since)
	if err != nil {
		return mcplib.NewToolResultError(err.Error()), nil
	}
	if filtered == nil {
		filtered = []mission.Event{}
	}
	payload := mission.LogPayload{Events: filtered, Warnings: warnings}
	return jsonResult(payload)
}

// parseEventTypeList splits a comma-separated event filter into
// trimmed, non-empty slugs. Mirrors the CLI's parseEventTypes but
// lives here because the MCP package cannot import cmd/ethos —
// and a shared helper in internal/mission would drag string-list
// parsing into the trust-boundary package for no gain. The two
// copies are identical and test coverage on both surfaces keeps
// them in lockstep.
//
// mirror: cmd/ethos/mission.go parseEventTypes — add or remove in
// both places. Round 2 K1: kept as a deliberate 13-line
// duplication rather than a shared helper, per mdm's argument
// against coupling the trust-boundary package to CLI argument
// parsing. If a third call site lands, hoist then.
func parseEventTypeList(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	var out []string
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		out = append(out, p)
	}
	return out
}
