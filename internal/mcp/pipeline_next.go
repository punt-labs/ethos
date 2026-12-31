package mcp

import (
	"fmt"
	"time"

	"github.com/punt-labs/ethos/v4/internal/mission"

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
	res, err := mission.NextStages(h.missionStore, sources, id, p, time.Now())
	if err != nil {
		return mcplib.NewToolResultError(err.Error()), nil
	}
	plan, err := mission.NextPlan(h.missionStore.RepoRoot(), res, p.DryRun)
	if err != nil {
		return refuse(err)
	}
	if !p.DryRun && len(res.Missions) == 1 {
		plan.Warnings = h.bindStage(req, res.Missions[0].Contract)
	}
	return jsonResult(plan)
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
	if _, given := args["budget_minutes"]; given {
		minutes, err := wholeNumberArg(req, "budget_minutes")
		if err != nil {
			return p, err
		}
		p.BudgetMinutes = &minutes
	}
	return p, nil
}
