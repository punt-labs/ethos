package mcp

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/punt-labs/ethos/v4/internal/mission"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// startShip starts run-1 and passes its first stage.
func startShip(t *testing.T) (*Handler, func(map[string]any) (string, bool), string) {
	t.Helper()
	h, c := pipelineFixture(t)
	call := func(args map[string]any) (string, bool) { return callVia(t, c, "pipeline", args) }
	text, isErr := call(startArgs(map[string]any{"id": "run-1"}))
	require.False(t, isErr, text)
	var got mission.PipelinePlan
	require.NoError(t, json.Unmarshal([]byte(text), &got))
	first := got.Missions[0].ID
	require.NoError(t, h.missionStore.AppendResult(first, &mission.Result{
		Mission: first, Round: 1, Author: "bwk", Verdict: mission.VerdictPass,
		Confidence: 0.9, Evidence: []mission.EvidenceCheck{{Name: "check", Status: "pass"}},
	}))
	_, err := h.missionStore.Close(first, mission.StatusClosed)
	require.NoError(t, err)
	return h, call, first
}

func nextArgs(extra map[string]any) map[string]any {
	args := map[string]any{"method": "next", "id": "run-1"}
	for k, v := range extra {
		args[k] = v
	}
	return args
}

func TestPipelineTool_Next(t *testing.T) {
	h, call, first := startShip(t)

	text, isErr := call(nextArgs(map[string]any{"dry_run": true}))
	require.False(t, isErr, text)
	ids, err := h.missionStore.List()
	require.NoError(t, err)
	require.Len(t, ids, 1, "a dry run creates nothing")

	text, isErr = call(nextArgs(map[string]any{
		"stage": "verify", "write_set": []any{"a.md"}, "criteria": []any{"one", "two"},
		"context": "and this", "evaluator": "djb", "budget_minutes": 9,
	}))
	require.False(t, isErr, text)
	var got mission.PipelinePlan
	require.NoError(t, json.Unmarshal([]byte(text), &got))
	require.Len(t, got.Missions, 1)
	m := got.Missions[0]
	assert.Equal(t, "verify", m.Stage)
	assert.Equal(t, []string{"a.md"}, m.WriteSet)
	assert.Equal(t, []string{"one", "two"}, m.SuccessCriteria)
	assert.True(t, strings.HasSuffix(m.Context, "and this"), m.Context)
	assert.Equal(t, 9, m.BudgetMinutes)
	assert.Equal(t, []string{first}, m.DependsOn)
	assert.NotEmpty(t, got.Warnings, "it says whether the spawn is bound")

	text, isErr = call(nextArgs(nil))
	require.False(t, isErr, text)
	require.NoError(t, json.Unmarshal([]byte(text), &got))
	assert.True(t, got.Missions[0].Existing)
	assert.Equal(t, m.ID, got.Missions[0].ID)
}

func TestPipelineTool_NextRefusesBadArguments(t *testing.T) {
	_, call, _ := startShip(t)
	for name, tc := range map[string]struct {
		args map[string]any
		want string
	}{
		"no run":          {map[string]any{"id": ""}, "id is required for next"},
		"unknown stage":   {map[string]any{"stage": "deploy"}, `unknown stage "deploy"`},
		"empty write_set": {map[string]any{"write_set": []any{}}, "write_set is empty"},
		"write_set type":  {map[string]any{"write_set": "a.md"}, "write_set must be an array"},
		"blank criteria":  {map[string]any{"criteria": []any{" "}}, "criteria is empty"},
		"blank worker":    {map[string]any{"worker": ""}, "worker is empty"},
		"zero minutes":    {map[string]any{"budget_minutes": 0}, "budget_minutes 0 must be positive"},
		"dry_run type":    {map[string]any{"dry_run": "yes"}, "dry_run must be a boolean"},
		"context type":    {map[string]any{"context": 1}, "context must be a string"},
	} {
		text, isErr := call(nextArgs(tc.args))
		assert.True(t, isErr, "%s: %s", name, text)
		assert.Contains(t, text, tc.want, name)
	}
}
