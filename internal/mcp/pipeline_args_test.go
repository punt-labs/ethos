package mcp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/punt-labs/ethos/v4/internal/mission"

	"github.com/mark3labs/mcp-go/client"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// selfReviewPipelineYAML is two stages whose second names the same handle as
// worker and as the pipeline's default evaluator, a contract Store.Create
// refuses. Nothing before Create looks at it.
const selfReviewPipelineYAML = `name: selfreview
description: Second stage reviews its own work
stages:
  - name: build
    archetype: implement
    budget:
      rounds: 2
      reflection_after_each: true
    write_set:
      - "{target}/build.go"
    success_criteria:
      - builds
  - name: verify
    archetype: implement
    worker: djb
    budget:
      rounds: 2
      reflection_after_each: true
    inputs_from: build
    write_set:
      - "{target}/verify.go"
    success_criteria:
      - verified
`

// pipelineFixtureWith is pipelineFixture with extra pipelines in the global
// layer, keyed by file name.
func pipelineFixtureWith(t *testing.T, files map[string]string) (*Handler, *client.Client) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".punt-labs", "ethos", "pipelines")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "ship.yaml"), []byte(testPipelineYAML), 0o644))
	for name, body := range files {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644))
	}
	h := testHandlerWithMissions(t)
	return h, pipelineClient(t, h)
}

// TestMissionTool_DispatchBudgetMinutes: budget_minutes is stored as
// budget.minutes and survives a reload.
func TestMissionTool_DispatchBudgetMinutes(t *testing.T) {
	h, c := pipelineFixture(t)
	text, isErr := callVia(t, c, "mission", dispatchArgs(map[string]any{"budget_minutes": 45}))
	require.False(t, isErr, text)
	var got mission.Contract
	require.NoError(t, json.Unmarshal([]byte(text), &got))
	assert.Equal(t, 45, got.Budget.Minutes)
	assert.Equal(t, mission.DefaultDispatchBudget, got.Budget.Rounds, "rounds keep their default")
	stored, err := h.missionStore.Load(got.MissionID)
	require.NoError(t, err)
	assert.Equal(t, 45, stored.Budget.Minutes)

	text, isErr = callVia(t, c, "mission", dispatchArgs(map[string]any{"write_set": []any{"other/"}}))
	require.False(t, isErr, text)
	assert.NotContains(t, text, `"minutes"`, "an unset time box is not written")
}

func TestMissionTool_DispatchRejectsBadBudgetMinutes(t *testing.T) {
	for name, val := range map[string]any{"string": "30", "fraction": 1.5, "negative": -5} {
		t.Run(name, func(t *testing.T) {
			h, c := pipelineFixture(t)
			text, isErr := callVia(t, c, "mission", dispatchArgs(map[string]any{"budget_minutes": val}))
			assert.True(t, isErr, text)
			assert.Contains(t, text, "budget_minutes")
			ids, err := h.missionStore.List()
			require.NoError(t, err)
			assert.Empty(t, ids)
		})
	}
}

// TestMissionTool_DispatchJoinsPipelineRun: after a stage fails, its
// successor is dispatched with the run's pipeline ID and depends_on. It may
// claim the failed stage's file, which an unrelated dispatch may not.
func TestMissionTool_DispatchJoinsPipelineRun(t *testing.T) {
	h, c := pipelineFixture(t)
	text, isErr := callVia(t, c, "pipeline", instantiateArgs(map[string]any{"id": "run-1"}))
	require.False(t, isErr, text)
	var run wireInstantiate
	require.NoError(t, json.Unmarshal([]byte(text), &run))
	require.Len(t, run.Missions, 2)
	build := run.Missions[0].ID

	successor := dispatchArgs(map[string]any{
		"write_set":  []any{"pkg/widget/build.go"},
		"pipeline":   "run-1",
		"depends_on": []any{build},
	})
	text, isErr = callVia(t, c, "mission", successor)
	require.False(t, isErr, text)
	var got mission.Contract
	require.NoError(t, json.Unmarshal([]byte(text), &got))
	assert.Equal(t, "run-1", got.Pipeline)
	assert.Equal(t, []string{build}, got.DependsOn)
	stored, err := h.missionStore.Load(got.MissionID)
	require.NoError(t, err)
	assert.Equal(t, "run-1", stored.Pipeline)
	assert.Equal(t, []string{build}, stored.DependsOn)

	delete(successor, "pipeline")
	delete(successor, "depends_on")
	text, isErr = callVia(t, c, "mission", successor)
	assert.True(t, isErr, text)
	assert.Contains(t, text, "write_set conflict")
}

func TestMissionTool_DispatchRejectsBadPipelineAndDependsOn(t *testing.T) {
	for name, extra := range map[string]map[string]any{
		"pipeline type":     {"pipeline": 7},
		"pipeline slug":     {"pipeline": "Not A Slug"},
		"depends_on type":   {"depends_on": "m-2026-12-25-001"},
		"depends_on entry":  {"depends_on": []any{"bogus"}},
		"depends_on number": {"depends_on": []any{3}},
	} {
		t.Run(name, func(t *testing.T) {
			h, c := pipelineFixture(t)
			text, isErr := callVia(t, c, "mission", dispatchArgs(extra))
			assert.True(t, isErr, text)
			ids, err := h.missionStore.List()
			require.NoError(t, err)
			assert.Empty(t, ids)
		})
	}
}

// TestPipelineTool_LaterStageInvalidCreatesNothing: a contract the store
// would refuse at stage two must be refused before stage one is stored, by
// instantiate and by dry_run alike, and the error names the stage.
func TestPipelineTool_LaterStageInvalidCreatesNothing(t *testing.T) {
	for _, dry := range []bool{false, true} {
		h, c := pipelineFixtureWith(t, map[string]string{"selfreview.yaml": selfReviewPipelineYAML})
		args := instantiateArgs(map[string]any{"name": "selfreview", "dry_run": dry})
		text, isErr := callVia(t, c, "pipeline", args)
		assert.True(t, isErr, "dry_run=%v: %s", dry, text)
		assert.Contains(t, text, `"verify"`, "dry_run=%v", dry)
		ids, err := h.missionStore.List()
		require.NoError(t, err)
		assert.Empty(t, ids, "dry_run=%v: refusing stage two must leave stage one unstored", dry)
	}
}

// TestPipelineTool_LaterStageOverlapCreatesNothing: an open mission already
// claims the second stage's file. The overlap is found before the first
// stage is stored, and dry_run finds it too.
func TestPipelineTool_LaterStageOverlapCreatesNothing(t *testing.T) {
	for _, dry := range []bool{false, true} {
		h, c := pipelineFixture(t)
		_, isErr := callVia(t, c, "mission", dispatchArgs(map[string]any{
			"write_set": []any{"pkg/widget/verify.go"},
		}))
		require.False(t, isErr)
		before, err := h.missionStore.List()
		require.NoError(t, err)

		text, isErr := callVia(t, c, "pipeline", instantiateArgs(map[string]any{"dry_run": dry}))
		assert.True(t, isErr, "dry_run=%v: %s", dry, text)
		assert.Contains(t, text, `"verify"`, "dry_run=%v", dry)
		assert.Contains(t, text, "verify.go", "dry_run=%v", dry)
		after, err := h.missionStore.List()
		require.NoError(t, err)
		assert.Equal(t, before, after, "dry_run=%v: no mission may be added", dry)
	}
}
