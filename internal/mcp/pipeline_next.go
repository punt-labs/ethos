package mcp

import (
	"fmt"
	"strings"
	"time"

	"github.com/punt-labs/ethos/v4/internal/mission"
	"gopkg.in/yaml.v3"

	mcplib "github.com/mark3labs/mcp-go/mcp"
)

// handlePipelineNext creates the missions of a run's ready stages, as
// `ethos pipeline next` does.
func (h *Handler) handlePipelineNext(req mcplib.CallToolRequest) (*mcplib.CallToolResult, error) {
	refuse := func(err error) (*mcplib.CallToolResult, error) {
		return mcplib.NewToolResultError(fmt.Sprintf("pipeline next: %v", err)), nil
	}
	id, err := stringArgStrict(req, "id")
	if err != nil {
		return refuse(err)
	}
	if id == "" {
		return mcplib.NewToolResultError("id is required for next"), nil
	}
	p, err := nextParams(req)
	if err != nil {
		return refuse(err)
	}
	sources, err := mission.NewLiveHashSources(h.store, h.roles, h.teams)
	if err != nil {
		return refuse(err)
	}
	ps, as, binding, err := h.pipelineStores()
	if err != nil {
		return refuse(err)
	}
	p.Children = mission.ChildEnv{Pipelines: ps, Archetypes: as, Team: binding, Exists: h.store.Exists}
	res, err := mission.NextStages(h.missionStore, sources, id, p, time.Now())
	if err != nil {
		return mcplib.NewToolResultError(h.nextFailure(req, res, p.DryRun, err)), nil
	}
	plan, err := mission.NextPlan(h.missionStore.RepoRoot(), res, p.DryRun)
	if err != nil {
		return refuse(err)
	}
	if !p.DryRun && len(res.Missions) == 1 {
		plan.Warnings = append(plan.Warnings, h.bindStage(req, res.Missions[0].Contract)...)
	}
	return jsonResult(plan)
}

// nextFailure is the text of a failed next: the error, then the missions and
// child runs made before it, and the warnings.
func (h *Handler) nextFailure(req mcplib.CallToolRequest, res *mission.NextResult, dryRun bool, err error) string {
	if res == nil {
		return err.Error()
	}
	lines := []string{err.Error()}
	if len(res.Missions)+len(res.Children) > 0 {
		heading := "created before the failure:"
		if dryRun {
			heading = "would be created before the failure:"
		}
		lines = append(lines, heading)
	}
	for _, m := range res.Missions {
		lines = append(lines, fmt.Sprintf("stage %s: %s (worker %s)", m.Stage, m.Contract.MissionID, m.Contract.Worker))
	}
	for _, c := range res.Children {
		line := fmt.Sprintf("stage %s: child run %s", c.Stage, c.Run)
		if c.Ticket != "" {
			line += " (" + mission.Printable(c.Ticket) + ")"
		}
		lines = append(lines, line)
	}
	for _, w := range res.Warnings {
		lines = append(lines, "warning: "+w)
	}
	if !dryRun && len(res.Missions) == 1 {
		lines = append(lines, h.bindStage(req, res.Missions[0].Contract)...)
	}
	return strings.Join(lines, "\n")
}

// nextParams reads the arguments of next. An argument that is present is
// given, even when empty.
func nextParams(req mcplib.CallToolRequest) (p mission.NextParams, err error) {
	if p.Stage, err = stringArgStrict(req, "stage"); err != nil {
		return p, err
	}
	if p.DryRun, err = boolArgStrict(req, "dry_run"); err != nil {
		return p, err
	}
	args := req.GetArguments()
	if _, given := args["stage"]; given && p.Stage == "" {
		return p, fmt.Errorf("stage is empty; name a stage or leave it out")
	}
	for _, list := range []struct {
		key string
		to  *[]string
	}{{"write_set", &p.WriteSet}, {"criteria", &p.Criteria}} {
		if _, given := args[list.key]; !given {
			continue
		}
		values, err := stringListArg(req, list.key)
		if err != nil {
			return p, err
		}
		*list.to = append([]string{}, values...)
	}
	for _, text := range []struct {
		key string
		to  **string
	}{{"context", &p.Context}, {"worker", &p.Worker}, {"evaluator", &p.Evaluator}} {
		if _, given := args[text.key]; !given {
			continue
		}
		value, err := stringArgStrict(req, text.key)
		if err != nil {
			return p, err
		}
		*text.to = &value
	}
	if items, given := args["items"]; given {
		// The list is read by the parser of the command's --items file.
		data, err := yaml.Marshal(items)
		if err != nil {
			return p, fmt.Errorf("items: %w", err)
		}
		if p.Items, err = mission.ParseItems(data); err != nil {
			return p, err
		}
	}
	if _, given := args["budget_minutes"]; given {
		minutes, err := wholeNumberArg(req, "budget_minutes")
		if err != nil {
			return p, err
		}
		p.BudgetMinutes = &minutes
	}
	return p, nil
}
