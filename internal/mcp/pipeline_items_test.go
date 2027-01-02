package mcp

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	mcplib "github.com/mark3labs/mcp-go/mcp"
	"github.com/punt-labs/ethos/v4/internal/mission"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPipelineTool_NextItems(t *testing.T) {
	h, c := pipelineFixture(t)
	dir := filepath.Join(os.Getenv("HOME"), ".punt-labs", "ethos", "pipelines")
	for name, body := range map[string]string{
		"item-child": "name: item-child\nstages:\n  - name: work\n    archetype: implement\n    worker: bwk\n" +
			"    evaluator: djb\n    write_set: [\"{dir}/\"]\n    success_criteria: [done]\n",
		"item-parent": "name: item-parent\nstages:\n  - name: plan\n    archetype: implement\n    worker: bwk\n" +
			"    evaluator: djb\n    write_set: [plan.md]\n    success_criteria: [listed]\n" +
			"  - name: deliver\n    inputs_from: plan\n    pipeline: item-child\n",
	} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name+".yaml"), []byte(body), 0o600))
	}
	call := func(args map[string]any) (string, bool) { return callVia(t, c, "pipeline", args) }
	text, isErr := call(map[string]any{"method": "start", "name": "item-parent", "leader": "claude", "id": "run-1"})
	require.False(t, isErr, text)
	var started mission.PipelinePlan
	require.NoError(t, json.Unmarshal([]byte(text), &started))
	assert.Equal(t, "item-child", started.Missions[1].Starts)
	passMission(t, h, started.Missions[0].ID)

	text, isErr = call(nextArgs(nil))
	require.True(t, isErr, text)
	assert.Contains(t, text, "give them as items")

	for name, tc := range map[string]struct {
		items any
		want  string
	}{
		"unknown field": {[]any{map[string]any{"ticket": "PL-1", "worker": "x"}}, "field worker not found"},
		"null":          {nil, "there are no items"},
		"not a list":    {"PL-1", "cannot unmarshal"},
	} {
		text, isErr = call(nextArgs(map[string]any{"items": tc.items}))
		assert.True(t, isErr, name)
		assert.Contains(t, text, tc.want, name)
	}
	text, isErr = call(map[string]any{"method": "start", "name": "item-parent", "leader": "claude", "items": []any{}})
	assert.True(t, isErr)
	assert.Contains(t, text, "start takes no items")

	text, isErr = call(nextArgs(map[string]any{"items": []any{
		map[string]any{"ticket": "PL-1", "vars": map[string]any{"dir": "one"}},
	}}))
	require.False(t, isErr, text)
	var got mission.PipelinePlan
	require.NoError(t, json.Unmarshal([]byte(text), &got))
	require.Len(t, got.Children, 1)
	r, err := h.missionStore.LoadRun(got.Children[0].Run)
	require.NoError(t, err)
	assert.Equal(t, "run-1", r.ParentRun)

	// An empty list records that nothing was chosen.
	text, isErr = call(map[string]any{"method": "start", "name": "item-parent", "leader": "claude", "id": "run-2"})
	require.False(t, isErr, text)
	require.NoError(t, json.Unmarshal([]byte(text), &started))
	passMission(t, h, started.Missions[0].ID)
	text, isErr = call(map[string]any{"method": "next", "id": "run-2", "items": []any{}})
	require.False(t, isErr, text)
	assert.Contains(t, text, "nothing was chosen")
}

// A failed next names the child runs it started before the failure.
func TestNextFailure_NamesTheChildRuns(t *testing.T) {
	text := (&Handler{}).nextFailure(mcplib.CallToolRequest{}, &mission.NextResult{
		Children: []mission.ChildRun{{Stage: "deliver", Ticket: "PL-1", Run: "child-1"}},
	}, false, errors.New("item PL-2: stopped"))
	assert.Equal(t, "item PL-2: stopped\ncreated before the failure:\nstage deliver: child run child-1 (PL-1)", text)
}

// A failed next prints the warnings made before it failed.
func TestNextFailure_PrintsWarnings(t *testing.T) {
	text := (&Handler{}).nextFailure(mcplib.CallToolRequest{}, &mission.NextResult{
		Warnings: []string{"item PL-1: redaction rewrote its context"},
	}, false, errors.New("stopped"))
	assert.Equal(t, "stopped\nwarning: item PL-1: redaction rewrote its context", text)
}

func TestPipelineTool_ItemsIsForNextAlone(t *testing.T) {
	_, c := pipelineFixture(t)
	for _, method := range []string{"status", "show", "list"} {
		text, isErr := callVia(t, c, "pipeline", map[string]any{"method": method, "items": []any{}})
		assert.True(t, isErr, method)
		assert.Contains(t, text, "pipeline "+method+" takes no items")
	}
}

func TestPipelineTool_StartSaysWhatChildRunsDoNotTake(t *testing.T) {
	_, c := pipelineFixture(t)
	dir := filepath.Join(os.Getenv("HOME"), ".punt-labs", "ethos", "pipelines")
	for name, body := range map[string]string{
		"item-child": "name: item-child\nstages:\n  - name: work\n    archetype: implement\n    worker: bwk\n" +
			"    evaluator: djb\n    write_set: [work.md]\n    success_criteria: [done]\n",
		"item-parent": "name: item-parent\nstages:\n  - name: plan\n    archetype: implement\n    worker: bwk\n" +
			"    evaluator: djb\n    write_set: [plan.md]\n    success_criteria: [listed]\n" +
			"  - name: deliver\n    inputs_from: plan\n    pipeline: item-child\n",
	} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name+".yaml"), []byte(body), 0o600))
	}
	text, isErr := callVia(t, c, "pipeline", map[string]any{"method": "start", "name": "item-parent",
		"leader": "claude", "budget_minutes": 5, "dry_run": true})
	require.False(t, isErr, text)
	assert.Contains(t, text, "its child runs of item-child do not take the budget given here")
}

func TestPipelineTool_NextItemsNeedAStageWhenSeveralStartPipelines(t *testing.T) {
	h, c := pipelineFixture(t)
	dir := filepath.Join(os.Getenv("HOME"), ".punt-labs", "ethos", "pipelines")
	for name, body := range map[string]string{
		"item-child": "name: item-child\nstages:\n  - name: work\n    archetype: implement\n    worker: bwk\n" +
			"    evaluator: djb\n    write_set: [\"{dir}/\"]\n    success_criteria: [done]\n",
		"item-parent": "name: item-parent\nstages:\n  - name: plan\n    archetype: implement\n    worker: bwk\n" +
			"    evaluator: djb\n    write_set: [plan.md]\n    success_criteria: [listed]\n" +
			"  - name: deliver\n    inputs_from: plan\n    pipeline: item-child\n" +
			"  - name: accept\n    inputs_from: deliver\n    pipeline: item-child\n",
	} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name+".yaml"), []byte(body), 0o600))
	}
	call := func(args map[string]any) (string, bool) { return callVia(t, c, "pipeline", args) }
	text, isErr := call(map[string]any{"method": "start", "name": "item-parent", "leader": "claude", "id": "run-1"})
	require.False(t, isErr, text)
	var started mission.PipelinePlan
	require.NoError(t, json.Unmarshal([]byte(text), &started))
	passMission(t, h, started.Missions[0].ID)

	text, isErr = call(map[string]any{"method": "next", "id": "run-1", "items": []any{}})
	require.True(t, isErr, text)
	assert.Contains(t, text, "name one with stage; can take items now: deliver")

	text, isErr = call(map[string]any{"method": "next", "id": "run-1", "stage": "deliver", "items": []any{}})
	require.False(t, isErr, text)
}
