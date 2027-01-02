package mcp

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/punt-labs/ethos/v4/internal/bundle"
	"github.com/punt-labs/ethos/v4/internal/layout"
	"github.com/punt-labs/ethos/v4/internal/mission"
	"github.com/punt-labs/ethos/v4/internal/resolve"

	mcplib "github.com/mark3labs/mcp-go/mcp"
)

// pipelineMethods are the methods of the pipeline tool: the schema's enum and
// the list an unknown method is answered with.
var pipelineMethods = []string{"list", "show", "start", "next", "status"}

// pipelineTool defines the `pipeline` MCP tool. It is a tool of its own,
// not a method of `mission`, because Claude Code lists deferred MCP tools
// by name only: the name has to say what the tool is for.
func (h *Handler) pipelineTool() mcplib.Tool {
	return mcplib.NewTool("pipeline",
		mcplib.WithDescription("Run multi-stage work (design, implement, test, review) as a pipeline: one linked mission per stage, each stage waiting on the one before it. Use this instead of writing one mission contract per stage yourself. Methods: list (available pipelines), show (one pipeline's stages), start (create the mission of each stage that takes no input, usually one, and write the run record, which plans the later ones), next (create the mission of each stage whose upstream stage has passed, from that plan; run again it names the open mission; pass the run ID as id; a stage that starts pipelines takes items instead and starts one child run for each, which next then names), status (a run's state, each stage's state, and what each finished stage left; pass the run ID as id). Start and next create missions as mission create does: evaluator pinned, write_set overlap refused. A stage's worker or evaluator is, in this order: its stage_workers or stage_evaluators entry, its own handle in the template, worker or evaluator, then the member holding its worker_role or evaluator_role in the team named by team: in .punt-labs/ethos.yaml (else the team with the active bundle's name; first listed wins). A role with no member is refused, and so are a worker and evaluator who share a role. Give one stage another worker or evaluator with stage_workers and stage_evaluators (stage name to handle; an unknown stage name is refused, and a stage's worker and evaluator must differ), and set context, ticket and budget_minutes for every stage. Before any mission is created, every stage is checked: the id, the vars, that the stage has a worker and an evaluator, contract validation, write_set overlap with the missions already open, the redaction of each record, and an ID for every stage from the day's counter. A failure creates nothing and names every stage that fails, except that a write_set overlap of a later stage is only a warning: next refuses it if it still holds. When one mission is made or named and its worker is not the leader, the next spawn of that worker is bound to it. An id that a stored mission already carries is refused. dry_run runs the same checks without creating. After the checks pass, only a mission another process stores in the meantime, or an I/O failure, can leave earlier stages stored; list those missions and abandon them before retrying."),
		mcplib.WithString("method", mcplib.Required(),
			mcplib.Enum(pipelineMethods...),
			mcplib.Description("Operation to perform."),
		),
		mcplib.WithString("name",
			mcplib.Description("Pipeline name, as printed by list. Required for show and start."),
		),
		mcplib.WithString("leader",
			mcplib.Description("Leader handle for every stage. Required for start."),
		),
		mcplib.WithString("worker",
			mcplib.Description("Worker for every stage with no handle of its own; wins over the stage's role. Required for start only when some stage gets none otherwise. For next: the worker of the stage it creates."),
		),
		mcplib.WithString("evaluator",
			mcplib.Description("Evaluator for every stage with no handle of its own; wins over the stage's role. Required for start only when some stage gets none otherwise. For next: the evaluator of the stage it creates."),
		),
		mcplib.WithObject("stage_workers",
			mcplib.Description("For start: worker handle per stage, as stage name to handle. It wins over the stage's own worker, worker and its role. A name that is not a stage of the pipeline is refused; run show to see the stage names."),
			mcplib.AdditionalProperties(map[string]any{"type": "string"}),
		),
		mcplib.WithObject("stage_evaluators",
			mcplib.Description("For start: evaluator handle per stage, as stage name to handle. It wins over the stage's own evaluator, evaluator and its role. A name that is not a stage of the pipeline is refused. A stage's worker and evaluator must differ."),
			mcplib.AdditionalProperties(map[string]any{"type": "string"}),
		),
		mcplib.WithString("context",
			mcplib.Description("For start: why the work exists. Added to every stage's context, after the stage's own, separated by a blank line. For next: added after the stage's context."),
		),
		mcplib.WithString("ticket",
			mcplib.Description("For start: ticket every stage serves, e.g. PL-123. Recorded as the stage's inputs.ticket."),
		),
		mcplib.WithNumber("budget_minutes",
			mcplib.Description("For start, and next for the stage it creates: time box in minutes, a positive whole number. Recorded as budget.minutes and shown by mission show; nothing enforces it."),
		),
		mcplib.WithObject("vars",
			mcplib.Description("Template variables as key to string value, filling {key} in each stage's write_set, context and success_criteria. Run show to see which keys a pipeline uses."),
			mcplib.AdditionalProperties(map[string]any{"type": "string"}),
		),
		mcplib.WithString("id",
			mcplib.Description("Run ID: lowercase letters, digits and hyphens. For start it is generated when omitted; next and status require it."),
		),
		mcplib.WithString("stage",
			mcplib.Description("For next: the one stage to create. Required when the other arguments are given and more than one stage is ready."),
		),
		mcplib.WithArray("write_set",
			mcplib.Description("For next: files the stage may change, in place of the plan's."),
			mcplib.WithStringItems(),
		),
		mcplib.WithArray("criteria",
			mcplib.Description("For next: success criteria, in place of the plan's."),
			mcplib.WithStringItems(),
		),
		mcplib.WithArray("items",
			mcplib.Description("For next, on a stage that starts pipelines: the work, one child run each. An item has a ticket, vars for the child template, and an optional context; every item needs a ticket, which it is known by. An empty list records that nothing was chosen and passes the stage. Give stage too: a run with several such stages requires it. Each stage has its own list in the result of the mission that chose the work. For deliver of iterate, pass an empty list only when that result says its list is empty. Its accept list is a forecast: after deliver passes, check the tracker and give the stories as they stand then, adding or removing from the list; pass an empty list only when that check finds none. Such a stage takes no write_set, criteria, context, worker, evaluator or budget_minutes."),
			mcplib.Items(map[string]any{
				"type": "object",
				"properties": map[string]any{
					"ticket":  map[string]any{"type": "string"},
					"vars":    map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}},
					"context": map[string]any{"type": "string"},
				},
				"additionalProperties": false,
			}),
		),
		mcplib.WithString("parent",
			mcplib.Description("For start: ID of the run this run is part of. It must have a run record."),
		),
		mcplib.WithBoolean("dry_run",
			mcplib.Description("For start and next: return the plan without creating missions. Mission IDs in the plan are placeholders."),
		),
		callerOption(),
	)
}

// otherMethodArgs are the arguments of the tool that a method refuses: they
// belong to another method, and ignoring one would do something other than
// what was asked for.
var otherMethodArgs = map[string][]string{
	"list":   {"items"},
	"show":   {"items"},
	"status": {"items"},
	"start":  {"stage", "write_set", "criteria", "items"},
	"next":   {"name", "leader", "stage_workers", "stage_evaluators", "ticket", "vars", "parent"},
}

// handlePipeline dispatches on the method argument. An unknown method is a
// tool error result so the client sees a structured failure.
func (h *Handler) handlePipeline(_ context.Context, req mcplib.CallToolRequest) (*mcplib.CallToolResult, error) {
	method := stringArg(req, "method", "")
	for _, name := range otherMethodArgs[method] {
		if _, given := req.GetArguments()[name]; given {
			return mcplib.NewToolResultError(fmt.Sprintf("pipeline %s takes no %s", method, name)), nil
		}
	}
	switch method {
	case "list":
		return h.handleListPipelines()
	case "show":
		return h.handleShowPipeline(req)
	case "start":
		return h.handleStartPipeline(req)
	case "next":
		return h.handlePipelineNext(req)
	case "status":
		return h.handlePipelineStatus(req)
	default:
		return mcplib.NewToolResultError(fmt.Sprintf("unknown method %q; methods are %s",
			method, strings.Join(pipelineMethods, ", "))), nil
	}
}

// pipelineStores builds the pipeline and archetype stores the way the CLI
// does: repo layer, the active bundle, built-in, then global. The repo root is
// the mission store's own, so the pipeline tool reads the repository the
// mission tool writes to.
func (h *Handler) pipelineStores() (*mission.PipelineStore, *mission.ArchetypeStore, mission.TeamBinding, error) {
	none := mission.TeamBinding{}
	global, err := layout.MachineRoot()
	if err != nil {
		return nil, nil, none, fmt.Errorf("cannot determine home directory: %w", err)
	}
	var repoEthos, bundleRoot, configTeam, bundleName string
	if repo := h.missionStore.RepoRoot(); repo != "" {
		// EthosDirOf refuses a directory ethos cannot read. The stores take
		// the path even when it is absent: they read the repository's
		// resolution through it, and a bundle-only repository may be
		// repo-only.
		if _, err := resolve.EthosDirOf(repo); err != nil {
			return nil, nil, none, fmt.Errorf("locating .punt-labs/ethos: %w", err)
		}
		repoEthos = filepath.Join(repo, ".punt-labs", "ethos")
		cfg, err := resolve.ConfigOf(repo)
		if err != nil {
			return nil, nil, none, fmt.Errorf("reading repository config: %w", err)
		}
		var active *bundle.Bundle
		if bundleRoot, active, err = bundle.ResolveRootFromConfig(repo, global, cfg); err != nil {
			return nil, nil, none, fmt.Errorf("bundle resolution failed: %w", err)
		}
		if cfg != nil {
			configTeam = cfg.Team
		}
		if active != nil && active.Source != bundle.SourceLegacy {
			bundleName = active.Name
		}
	}
	// The handler has no repository outside one, and when the one it is in
	// cannot be used: storeErr then says why.
	binding := mission.TeamBinding{Missing: mission.NoRepository}
	switch {
	case h.missionStore.RepoRoot() != "":
		binding = mission.BindTeam(configTeam, bundleName, h.teams)
	case h.storeErr != nil:
		binding.Missing = fmt.Sprintf("the repository cannot be used: %v", h.storeErr)
	}
	return mission.NewPipelineStoreWithBundle(repoEthos, bundleRoot, global),
		mission.NewArchetypeStoreWithBundle(repoEthos, bundleRoot, global), binding, nil
}

// pipelineListEntry is one row of list.
type pipelineListEntry struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	When        string `json:"when,omitempty"`
	EndsWith    string `json:"ends_with,omitempty"`
	Stages      int    `json:"stages"`
}

// pipelineListResponse carries the load failures with the pipelines that
// did load: MCP has no stderr, and a pipeline missing from the list
// without a word reads as "not installed".
type pipelineListResponse struct {
	Pipelines []pipelineListEntry `json:"pipelines"`
	Warnings  []string            `json:"warnings,omitempty"`
}

func (h *Handler) handleListPipelines() (*mcplib.CallToolResult, error) {
	ps, _, _, err := h.pipelineStores()
	if err != nil {
		return mcplib.NewToolResultError(fmt.Sprintf("pipeline list: %v", err)), nil
	}
	// Names come back beside an error about a file List will not read.
	names, listErr := ps.List()
	if names == nil && listErr != nil {
		return mcplib.NewToolResultError(fmt.Sprintf("pipeline list: %v", listErr)), nil
	}
	out := pipelineListResponse{Pipelines: []pipelineListEntry{}}
	if listErr != nil {
		out.Warnings = append(out.Warnings, listErr.Error())
	}
	for _, name := range names {
		p, loadErr := ps.Load(name)
		if loadErr != nil {
			out.Warnings = append(out.Warnings, fmt.Sprintf("%s: %v", name, loadErr))
			continue
		}
		out.Pipelines = append(out.Pipelines, pipelineListEntry{
			Name:        p.Name,
			Description: p.Description,
			When:        p.When,
			EndsWith:    p.EndsWith,
			Stages:      len(p.Stages),
		})
	}
	return jsonResult(out)
}

func (h *Handler) handleShowPipeline(req mcplib.CallToolRequest) (*mcplib.CallToolResult, error) {
	name, err := stringArgStrict(req, "name")
	if err != nil {
		return mcplib.NewToolResultError(fmt.Sprintf("pipeline show: %v", err)), nil
	}
	if name == "" {
		return mcplib.NewToolResultError("name is required for show"), nil
	}
	ps, _, binding, err := h.pipelineStores()
	if err != nil {
		return mcplib.NewToolResultError(fmt.Sprintf("pipeline show: %v", err)), nil
	}
	p, err := ps.Load(name)
	if err != nil {
		return mcplib.NewToolResultError(fmt.Sprintf("pipeline show: %v", err)), nil
	}
	return jsonResult(mission.Show(p, binding))
}

// handlePipelineStatus returns a run's record with the state derived from its
// missions.
func (h *Handler) handlePipelineStatus(req mcplib.CallToolRequest) (*mcplib.CallToolResult, error) {
	id, err := stringArgStrict(req, "id")
	if err != nil {
		return mcplib.NewToolResultError(fmt.Sprintf("pipeline status: %v", err)), nil
	}
	if id == "" {
		return mcplib.NewToolResultError("id is required for status"), nil
	}
	st, err := h.missionStore.RunStatus(id)
	if err != nil {
		return mcplib.NewToolResultError(fmt.Sprintf("pipeline status: %v", err)), nil
	}
	return jsonResult(st)
}

// strictStrings reads each key as a string argument, failing on the first
// that is present with another type. It returns the values in key order.
func strictStrings(req mcplib.CallToolRequest, keys ...string) ([]string, error) {
	out := make([]string, len(keys))
	for i, k := range keys {
		s, err := stringArgStrict(req, k)
		if err != nil {
			return nil, err
		}
		out[i] = s
	}
	return out, nil
}

func (h *Handler) handleStartPipeline(req mcplib.CallToolRequest) (*mcplib.CallToolResult, error) {
	s, err := strictStrings(req, "name", "leader", "worker", "evaluator", "id", "context", "ticket", "parent")
	if err != nil {
		return mcplib.NewToolResultError(fmt.Sprintf("pipeline start: %v", err)), nil
	}
	name, leader, worker, evaluator, id := s[0], s[1], s[2], s[3], s[4]
	for key, handle := range map[string]string{"worker": worker, "evaluator": evaluator} {
		if _, given := req.GetArguments()[key]; given {
			if err := mission.CheckGiven(key, handle); err != nil {
				return mcplib.NewToolResultError(fmt.Sprintf("pipeline start: %v", err)), nil
			}
		}
	}
	stageWorkers, err := stringMapArg(req, "stage_workers")
	if err != nil {
		return mcplib.NewToolResultError(fmt.Sprintf("pipeline start: %v", err)), nil
	}
	stageEvaluators, err := stringMapArg(req, "stage_evaluators")
	if err != nil {
		return mcplib.NewToolResultError(fmt.Sprintf("pipeline start: %v", err)), nil
	}
	minutes, err := wholeNumberArg(req, "budget_minutes")
	if err != nil {
		return mcplib.NewToolResultError(fmt.Sprintf("pipeline start: %v", err)), nil
	}
	dryRun, err := boolArgStrict(req, "dry_run")
	if err != nil {
		return mcplib.NewToolResultError(fmt.Sprintf("pipeline start: %v", err)), nil
	}
	if name == "" {
		return mcplib.NewToolResultError("name is required for start"), nil
	}
	vars, err := stringMapArg(req, "vars")
	if err != nil {
		return mcplib.NewToolResultError(fmt.Sprintf("pipeline start: %v", err)), nil
	}
	ps, as, binding, err := h.pipelineStores()
	if err != nil {
		return mcplib.NewToolResultError(fmt.Sprintf("pipeline start: %v", err)), nil
	}
	p, err := ps.Load(name)
	if err != nil {
		return mcplib.NewToolResultError(fmt.Sprintf("pipeline start: %v", err)), nil
	}
	now := time.Now()
	contracts, err := mission.ExpandPipeline(p, mission.PipelineParams{
		Leader:    leader,
		Worker:    worker,
		Evaluator: evaluator,
		ID:        id,
		Vars:      vars,
		Team:      binding,
		Exists:    h.store.Exists,

		StageWorkers:    stageWorkers,
		StageEvaluators: stageEvaluators,
		Context:         s[5],
		Ticket:          s[6],
		BudgetMinutes:   minutes,
	}, as, now)
	if err != nil {
		return mcplib.NewToolResultError(err.Error()), nil
	}
	sources, err := mission.NewLiveHashSources(h.store, h.roles, h.teams)
	if err != nil {
		return mcplib.NewToolResultError(err.Error()), nil
	}
	in := mission.RunInput{Vars: vars, Parent: s[7], Context: s[5]}
	var notes []string
	if dryRun {
		if notes, err = mission.CheckRun(h.missionStore, p, contracts, in, now); err == nil {
			err = mission.CheckPipelineMissions(h.missionStore, sources, p, contracts, now)
		}
	} else {
		var run *mission.Run
		if run, err = mission.StartRun(h.missionStore, sources, p, contracts, in, now); err == nil {
			notes = run.Notes
		}
	}
	if err != nil {
		return mcplib.NewToolResultError(err.Error()), nil
	}
	// The CLI prints these on stderr; MCP has none.
	resp, err := mission.PlanPipeline(h.missionStore.RepoRoot(), p.Stages, contracts, dryRun)
	if err != nil {
		return mcplib.NewToolResultError(err.Error()), nil
	}
	resp.Warnings = append(append(mission.WriteSetNotes(p.Stages, contracts), mission.UnusedVarNotes(p, vars)...), notes...)
	resp.Warnings = append(resp.Warnings, mission.UntakenSettingNotes(p, worker, evaluator, minutes)...)
	var made []*mission.Contract
	for i, c := range contracts {
		if p.Stages[i].InputsFrom == "" {
			made = append(made, c)
		}
	}
	if !dryRun && len(made) == 1 {
		resp.Warnings = append(resp.Warnings, h.bindStage(req, made[0])...)
	}
	return jsonResult(resp)
}

// stringMapArg reads an object-of-strings argument, erroring when the key
// is present but is not an object or holds a non-string value, so a
// malformed var never reaches the template as if omitted (the silent-drop
// class DES-066 closes). An absent key returns nil.
func stringMapArg(req mcplib.CallToolRequest, key string) (map[string]string, error) {
	rawVal, ok := req.GetArguments()[key]
	if !ok {
		return nil, nil
	}
	raw, ok := rawVal.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%s must be an object, got %T", key, rawVal)
	}
	out := make(map[string]string, len(raw))
	for k, v := range raw {
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("%s[%q] must be a string, got %T", key, k, v)
		}
		if k == "" {
			return nil, fmt.Errorf("%s has an empty key", key)
		}
		out[k] = s
	}
	return out, nil
}

// bindStage binds the next spawn to c, as dispatch does. A mission the leader
// works has no spawn to bind.
func (h *Handler) bindStage(req mcplib.CallToolRequest, c *mission.Contract) []string {
	if c.Worker == c.Leader {
		return nil
	}
	return h.bindDispatchedMission(req, c.MissionID, c.Worker)
}
