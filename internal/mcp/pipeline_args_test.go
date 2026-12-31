package mcp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/punt-labs/ethos/v4/internal/identity"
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

// secondEvaluator saves a second evaluator identity so a test can tell the
// default evaluator from a per-stage one.
func secondEvaluator(t *testing.T, h *Handler) {
	t.Helper()
	require.NoError(t, h.store.Save(&identity.Identity{
		Name: "Second Evaluator", Handle: "ev2", Kind: "agent",
		Personality: "bernstein", WritingStyle: "bernstein-prose", Talents: []string{"security"},
	}))
}

// TestPipelineTool_StartStageOverrides: stage_workers and
// stage_evaluators set one stage's handles, context, ticket and
// budget_minutes reach every stage, and a stage's own default is untouched.
func TestPipelineTool_StartStageOverrides(t *testing.T) {
	h, c := pipelineFixture(t)
	secondEvaluator(t, h)
	text, isErr := callVia(t, c, "pipeline", startArgs(map[string]any{
		"id":               "run-1",
		"stage_workers":    map[string]any{"verify": "mdm"},
		"stage_evaluators": map[string]any{"verify": "ev2"},
		"context":          "the widget must ship",
		"ticket":           "PL-9",
		"budget_minutes":   30,
	}))
	require.False(t, isErr, text)
	var got wireStart
	require.NoError(t, json.Unmarshal([]byte(text), &got))
	require.Len(t, got.Missions, 2)

	build, err := h.missionStore.Load(got.Missions[0].ID)
	require.NoError(t, err)
	verify := passAndNext(t, h, "run-1", build)
	assert.Equal(t, "bwk", build.Worker)
	assert.Equal(t, "djb", build.Evaluator.Handle)
	assert.Equal(t, "mdm", verify.Worker)
	assert.Equal(t, "ev2", verify.Evaluator.Handle)
	for _, m := range []*mission.Contract{build, verify} {
		assert.Contains(t, m.Context, "the widget must ship")
		assert.Equal(t, "PL-9", m.Inputs.Ticket)
		assert.Equal(t, 30, m.Budget.Minutes)
		assert.Equal(t, 2, m.Budget.Rounds, "the stage's own rounds stay")
	}
}

// passAndNext passes first, the first stage's mission of run, creates the
// stage it frees and returns that stage's mission.
func passAndNext(t *testing.T, h *Handler, run string, first *mission.Contract) *mission.Contract {
	t.Helper()
	require.NoError(t, h.missionStore.AppendResult(first.MissionID, &mission.Result{
		Mission: first.MissionID, Round: 1, Author: first.Worker, Verdict: mission.VerdictPass,
		Confidence: 0.9, Evidence: []mission.EvidenceCheck{{Name: "check", Status: "pass"}},
	}))
	_, err := h.missionStore.Close(first.MissionID, mission.StatusClosed)
	require.NoError(t, err)
	sources, err := mission.NewLiveHashSources(h.store, h.roles, h.teams)
	require.NoError(t, err)
	res, err := mission.NextStages(h.missionStore, sources, run, time.Now())
	require.NoError(t, err)
	require.Len(t, res.Contracts, 1)
	return res.Contracts[0]
}

// TestPipelineTool_StageWorkerOverridesStageDefault: a pipeline stage that
// names its own worker is still overridden by stage_workers.
func TestPipelineTool_StageWorkerOverridesStageDefault(t *testing.T) {
	h, c := pipelineFixtureWith(t, map[string]string{"selfreview.yaml": selfReviewPipelineYAML})
	args := startArgs(map[string]any{
		"name":          "selfreview",
		"stage_workers": map[string]any{"verify": "bwk"},
	})
	text, isErr := callVia(t, c, "pipeline", args)
	require.False(t, isErr, text)
	var got wireStart
	require.NoError(t, json.Unmarshal([]byte(text), &got))
	build, err := h.missionStore.Load(got.Missions[0].ID)
	require.NoError(t, err)
	verify := passAndNext(t, h, build.Pipeline, build)
	assert.Equal(t, "bwk", verify.Worker)
}

func TestPipelineTool_StartRefusesBadOverrides(t *testing.T) {
	for name, tc := range map[string]struct {
		extra map[string]any
		want  string
	}{
		"unknown worker stage":    {map[string]any{"stage_workers": map[string]any{"deploy": "bwk"}}, `stage_workers: unknown stage "deploy"`},
		"unknown evaluator stage": {map[string]any{"stage_evaluators": map[string]any{"deploy": "djb"}}, `stage_evaluators: unknown stage "deploy"`},
		"same handle on a stage":  {map[string]any{"stage_workers": map[string]any{"build": "djb"}}, `stage "build"`},
		"empty handle":            {map[string]any{"stage_workers": map[string]any{"build": ""}}, "stage_workers"},
		"workers not an object":   {map[string]any{"stage_workers": "bwk"}, "stage_workers must be an object"},
		"handle not a string":     {map[string]any{"stage_evaluators": map[string]any{"build": 7}}, "stage_evaluators"},
		"context not a string":    {map[string]any{"context": 7}, "context"},
		"ticket not a string":     {map[string]any{"ticket": []any{"PL-1"}}, "ticket"},
		"minutes not a number":    {map[string]any{"budget_minutes": "30"}, "budget_minutes"},
		"minutes a fraction":      {map[string]any{"budget_minutes": 2.5}, "budget_minutes"},
		"minutes negative":        {map[string]any{"budget_minutes": -1}, "budget_minutes"},
	} {
		for _, dry := range []bool{false, true} {
			t.Run(name, func(t *testing.T) {
				h, c := pipelineFixture(t)
				extra := map[string]any{"dry_run": dry}
				for k, v := range tc.extra {
					extra[k] = v
				}
				text, isErr := callVia(t, c, "pipeline", startArgs(extra))
				assert.True(t, isErr, "dry_run=%v: %s", dry, text)
				assert.Contains(t, text, tc.want)
				ids, err := h.missionStore.List()
				require.NoError(t, err)
				assert.Empty(t, ids, "a refused start must create nothing")
			})
		}
	}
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
	text, isErr := callVia(t, c, "pipeline", startArgs(map[string]any{"id": "run-1"}))
	require.False(t, isErr, text)
	var run wireStart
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

// TestMissionTool_DispatchReplaces: a dispatch may stand in for an ended
// stage of its run, and is refused for one that is still open.
func TestMissionTool_DispatchReplaces(t *testing.T) {
	h, c := pipelineFixture(t)
	text, isErr := callVia(t, c, "pipeline", startArgs(map[string]any{"id": "run-1"}))
	require.False(t, isErr, text)
	var run wireStart
	require.NoError(t, json.Unmarshal([]byte(text), &run))
	build := run.Missions[0].ID

	replacement := dispatchArgs(map[string]any{
		"write_set": []any{"pkg/widget/build.go"},
		"pipeline":  "run-1",
		"replaces":  build,
	})
	text, isErr = callVia(t, c, "mission", replacement)
	require.True(t, isErr, text)
	assert.Contains(t, text, "is still open")

	_, err := h.missionStore.WithRepoRoot(t.TempDir()).Abandon(build, "starting over")
	require.NoError(t, err)
	text, isErr = callVia(t, c, "mission", replacement)
	require.False(t, isErr, text)
	var got mission.Contract
	require.NoError(t, json.Unmarshal([]byte(text), &got))
	assert.Equal(t, build, got.Replaces)
	stored, err := h.missionStore.Load(got.MissionID)
	require.NoError(t, err)
	assert.Equal(t, build, stored.Replaces)

	// A dependent mission's refusal reaches the tool's caller with the next step.
	text, isErr = callVia(t, c, "mission", dispatchArgs(map[string]any{
		"write_set":  []any{"pkg/widget/check.go"},
		"pipeline":   "run-1",
		"depends_on": []any{build},
	}))
	require.False(t, isErr, text)
	var dependent mission.Contract
	require.NoError(t, json.Unmarshal([]byte(text), &dependent))
	text, isErr = callVia(t, c, "mission", map[string]any{
		"method":     "result",
		"mission_id": dependent.MissionID,
		"result": "mission: " + dependent.MissionID + "\nround: 1\nauthor: bwk\nverdict: pass\n" +
			"confidence: 0.9\nfiles_changed: []\nevidence:\n  - name: proof\n    status: pass\n",
	})
	assert.True(t, isErr, text)
	assert.Contains(t, text, `its replacement "`+got.MissionID+`" is open`)

	replacement["replaces"] = 7
	text, isErr = callVia(t, c, "mission", replacement)
	assert.True(t, isErr, text)
	assert.Contains(t, text, "replaces")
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
// start and by dry_run alike, and the error names the stage.
func TestPipelineTool_LaterStageInvalidCreatesNothing(t *testing.T) {
	for _, dry := range []bool{false, true} {
		h, c := pipelineFixtureWith(t, map[string]string{"selfreview.yaml": selfReviewPipelineYAML})
		args := startArgs(map[string]any{"name": "selfreview", "dry_run": dry})
		text, isErr := callVia(t, c, "pipeline", args)
		assert.True(t, isErr, "dry_run=%v: %s", dry, text)
		assert.Contains(t, text, `"verify"`, "dry_run=%v", dry)
		assert.NotContains(t, text, "1970", "dry_run=%v: a refusal names the stage, not a stand-in ID", dry)
		ids, err := h.missionStore.List()
		require.NoError(t, err)
		assert.Empty(t, ids, "dry_run=%v: refusing stage two must leave stage one unstored", dry)
	}
}

// TestPipelineTool_ReportsEveryRefusedStage: both stages overlap open
// missions. dry_run and start name both, and create nothing.
func TestPipelineTool_ReportsEveryRefusedStage(t *testing.T) {
	for _, dry := range []bool{false, true} {
		h, c := pipelineFixture(t)
		for _, f := range []string{"pkg/widget/build.go", "pkg/widget/verify.go"} {
			_, isErr := callVia(t, c, "mission", dispatchArgs(map[string]any{"write_set": []any{f}}))
			require.False(t, isErr)
		}
		before, err := h.missionStore.List()
		require.NoError(t, err)

		text, isErr := callVia(t, c, "pipeline", startArgs(map[string]any{"dry_run": dry}))
		assert.True(t, isErr, "dry_run=%v: %s", dry, text)
		assert.Contains(t, text, `stage "build"`, "dry_run=%v", dry)
		assert.Contains(t, text, `stage "verify"`, "dry_run=%v", dry)
		assert.NotContains(t, text, "1970", "dry_run=%v", dry)
		after, err := h.missionStore.List()
		require.NoError(t, err)
		assert.Equal(t, before, after, "dry_run=%v", dry)
	}
}

// TestPipelineTool_ExplicitIDOfAStoredRunIsRefused: a second run that takes
// the first run's id would share its write-set exemption.
func TestPipelineTool_ExplicitIDOfAStoredRunIsRefused(t *testing.T) {
	for _, dry := range []bool{false, true} {
		h, c := pipelineFixture(t)
		text, isErr := callVia(t, c, "pipeline", startArgs(map[string]any{"id": "run-1"}))
		require.False(t, isErr, text)
		before, err := h.missionStore.List()
		require.NoError(t, err)

		text, isErr = callVia(t, c, "pipeline", startArgs(map[string]any{"id": "run-1", "dry_run": dry}))
		assert.True(t, isErr, "dry_run=%v: %s", dry, text)
		assert.Contains(t, text, `"run-1" is already the pipeline of a stored mission`)
		after, err := h.missionStore.List()
		require.NoError(t, err)
		assert.Equal(t, before, after)
	}
}

// TestMissionTool_DispatchRefusesUnknownPipelineAndDependsOn: a pipeline ID
// carries an overlap exemption, so it must name a run that exists; a
// depends_on must name a mission that exists.
func TestMissionTool_DispatchRefusesUnknownPipelineAndDependsOn(t *testing.T) {
	for name, tc := range map[string]struct {
		extra map[string]any
		want  string
	}{
		"pipeline":   {map[string]any{"pipeline": "no-such-run"}, `pipeline "no-such-run"`},
		"depends_on": {map[string]any{"depends_on": []any{"m-2026-01-01-999"}}, `depends_on "m-2026-01-01-999": no such mission`},
	} {
		t.Run(name, func(t *testing.T) {
			h, c := pipelineFixture(t)
			text, isErr := callVia(t, c, "mission", dispatchArgs(tc.extra))
			assert.True(t, isErr, text)
			assert.Contains(t, text, tc.want)
			ids, err := h.missionStore.List()
			require.NoError(t, err)
			assert.Empty(t, ids)
		})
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

		text, isErr := callVia(t, c, "pipeline", startArgs(map[string]any{"dry_run": dry}))
		assert.True(t, isErr, "dry_run=%v: %s", dry, text)
		assert.Contains(t, text, `"verify"`, "dry_run=%v", dry)
		assert.Contains(t, text, "verify.go", "dry_run=%v", dry)
		after, err := h.missionStore.List()
		require.NoError(t, err)
		assert.Equal(t, before, after, "dry_run=%v: no mission may be added", dry)
	}
}

// TestMissionTool_ShowReplacedBy: show of an ended stage carries the mission
// that stands in for it.
func TestMissionTool_ShowReplacedBy(t *testing.T) {
	h, c := pipelineFixture(t)
	text, isErr := callVia(t, c, "pipeline", startArgs(map[string]any{"id": "run-1"}))
	require.False(t, isErr, text)
	var run wireStart
	require.NoError(t, json.Unmarshal([]byte(text), &run))
	build := run.Missions[0].ID
	_, err := h.missionStore.WithRepoRoot(t.TempDir()).Abandon(build, "starting over")
	require.NoError(t, err)
	text, isErr = callVia(t, c, "mission", dispatchArgs(map[string]any{
		"write_set": []any{"pkg/widget/build.go"}, "pipeline": "run-1", "replaces": build,
	}))
	require.False(t, isErr, text)
	var got mission.Contract
	require.NoError(t, json.Unmarshal([]byte(text), &got))

	text, isErr = callVia(t, c, "mission", map[string]any{"method": "show", "mission_id": build})
	require.False(t, isErr, text)
	var shown struct {
		ReplacedBy []map[string]string `json:"replaced_by"`
	}
	require.NoError(t, json.Unmarshal([]byte(text), &shown))
	assert.Equal(t, []map[string]string{{"mission_id": got.MissionID, "status": "open"}}, shown.ReplacedBy)
}
