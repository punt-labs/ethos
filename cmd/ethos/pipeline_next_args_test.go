//go:build !windows

package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/punt-labs/ethos/v4/internal/layout"
	"github.com/punt-labs/ethos/v4/internal/mission"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// passFirst passes the implement stage of run q-1, which runStart began.
func passFirst(t *testing.T) string {
	t.Helper()
	id := stageMissions(t, "q-1")["implement"]
	submitResult(t, id)
	closePasses(t, id)
	return id
}

func loadStage(t *testing.T, run, stage string) *mission.Contract {
	t.Helper()
	c, err := missionStore().Load(stageMissions(t, run)[stage])
	require.NoError(t, err)
	return c
}

func TestPipelineNext_TakesTheStagesArguments(t *testing.T) {
	home := runStart(t)
	seedSecondEvaluator(t, home)
	passFirst(t)
	_, stderr, err := execRun(t, "pipeline", "next", "q-1",
		"--write-set", "a.md,b.md", "--criteria", "first", "--criteria", "second",
		"--context", "read this too", "--worker", "mdm", "--evaluator", "ev2", "--budget-minutes", "7")
	require.NoError(t, err, stderr)
	c := loadStage(t, "q-1", "review")
	assert.Equal(t, []string{"a.md", "b.md"}, c.WriteSet)
	assert.Equal(t, []string{"first", "second"}, c.SuccessCriteria)
	assert.Equal(t, "Review changes\n\nread this too", c.Context)
	assert.Equal(t, "mdm", c.Worker)
	assert.Equal(t, "ev2", c.Evaluator.Handle)
	assert.NotEmpty(t, c.Evaluator.Hash)
	assert.Equal(t, 7, c.Budget.Minutes)
	assert.Equal(t, "PL-1", c.Inputs.Ticket)
}

func TestPipelineNext_RefusesBadArguments(t *testing.T) {
	for name, tc := range map[string]struct {
		args []string
		want string
	}{
		"unknown stage":    {[]string{"--stage", "deploy"}, `unknown stage "deploy" (stages: implement, review)`},
		"empty worker":     {[]string{"--worker", " "}, "--worker is empty"},
		"empty write set":  {[]string{"--write-set", ""}, "--write-set is empty"},
		"negative minutes": {[]string{"--budget-minutes", "-1"}, "--budget-minutes -1 must be positive"},
		"passed stage":     {[]string{"--stage", "implement"}, `stage "implement" has passed`},
	} {
		t.Run(name, func(t *testing.T) {
			runStart(t)
			passFirst(t)
			_, _, err := execRun(t, append([]string{"pipeline", "next", "q-1"}, tc.args...)...)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
			assert.Len(t, contractDirs(t), 1, "a refusal creates nothing")
		})
	}
}

func TestPipelineNext_NamesAStageWhenSeveralAreReady(t *testing.T) {
	home := pipelineInProcessEnv(t)
	fork := strings.Replace(quickPipeline, "name: quick-test", "name: fork", 1) + `  - name: note
    archetype: review
    write_set: [".tmp/note.md"]
    success_criteria: ["written"]
    context: "Note it"
    inputs_from: implement
    budget:
      rounds: 1
      reflection_after_each: true
`
	seedPipelineYAML(t, home, "fork", fork)
	_, stderr, err := execRun(t, "pipeline", "start", "fork", "--id", "q-1", "--leader", "claude",
		"--worker", "bwk", "--evaluator", "djb", "--var", "target=internal/foo/")
	require.NoError(t, err, stderr)
	passFirst(t)

	_, _, err = execRun(t, "pipeline", "next", "q-1", "--context", "for one of them")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "name one with --stage: review, note")

	_, stderr, err = execRun(t, "pipeline", "next", "q-1", "--stage", "note", "--context", "for one of them")
	require.NoError(t, err, stderr)
	assert.Contains(t, loadStage(t, "q-1", "note").Context, "for one of them")
	assert.NotContains(t, stageMissions(t, "q-1"), "review")
}

func TestPipelineNext_ReadsThePlanNotTheTemplate(t *testing.T) {
	home := runStart(t)
	passFirst(t)
	seedPipelineYAML(t, home, "quick-test", strings.Replace(quickPipeline, "findings reported", "edited since", 1))
	_, stderr, err := execRun(t, "pipeline", "next", "q-1")
	require.NoError(t, err, stderr)
	assert.Equal(t, []string{"findings reported"}, loadStage(t, "q-1", "review").SuccessCriteria)
}

func TestPipelineNext_DryRunCreatesNothing(t *testing.T) {
	runStart(t)
	passFirst(t)
	before := readRunRecord(t, "q-1")
	stdout, stderr, err := execRun(t, "pipeline", "next", "q-1", "--dry-run")
	require.NoError(t, err, stderr)
	assert.Contains(t, stdout, "Dry run")
	assert.Contains(t, stdout, "findings reported")
	assert.Len(t, contractDirs(t), 1)
	assert.Equal(t, before, readRunRecord(t, "q-1"))
}

func TestPipelineNext_AgainNamesTheOpenMission(t *testing.T) {
	runStart(t)
	passFirst(t)
	_, stderr, err := execRun(t, "pipeline", "next", "q-1")
	require.NoError(t, err, stderr)
	id := stageMissions(t, "q-1")["review"]

	stdout, stderr, err := execRun(t, "pipeline", "next", "q-1", "--json")
	require.NoError(t, err, stderr)
	var plan mission.PipelinePlan
	require.NoError(t, json.Unmarshal([]byte(stdout), &plan))
	require.Len(t, plan.Missions, 1)
	assert.Equal(t, id, plan.Missions[0].ID)
	assert.Equal(t, "bwk", plan.Missions[0].Worker)
	assert.True(t, plan.Missions[0].Existing)
	assert.Len(t, contractDirs(t), 2)

	_, _, err = execRun(t, "pipeline", "next", "q-1", "--context", "too late")
	require.Error(t, err)
	assert.Contains(t, err.Error(), id)
}

func TestPipelineNext_NothingReady(t *testing.T) {
	runStart(t)
	id := stageMissions(t, "q-1")["implement"]
	_, stderr, err := execRun(t, "mission", "abandon", id, "--reason", "wrong scope")
	require.NoError(t, err, stderr)

	_, _, err = execRun(t, "pipeline", "next", "q-1")
	require.Error(t, err)
	assert.Contains(t, err.Error(), `stage "implement" (mission `+id+`) is abandoned`)
	assert.Contains(t, err.Error(), "ethos mission dispatch --pipeline q-1 --replaces "+id)

	replacement := dispatchInRun(t, "q-1", id)
	submitResult(t, replacement)
	closePasses(t, replacement)
	_, stderr, err = execRun(t, "pipeline", "next", "q-1")
	require.NoError(t, err, stderr)
	assert.Equal(t, []string{replacement}, loadStage(t, "q-1", "review").DependsOn)

	review := stageMissions(t, "q-1")["review"]
	submitResult(t, review)
	closePasses(t, review)
	stdout, stderr, err := execRun(t, "pipeline", "next", "q-1")
	require.NoError(t, err, stderr)
	assert.Contains(t, stdout, "run q-1 has passed")
}

// dispatchInRun dispatches the replacement of old in run and returns its ID.
func dispatchInRun(t *testing.T, run, old string) string {
	t.Helper()
	_, stderr, err := execRun(t, "mission", "dispatch", "--pipeline", run, "--replaces", old,
		"--worker", "bwk", "--evaluator", "djb", "--write-set", "internal/foo/", "--criteria", "done")
	require.NoError(t, err, stderr)
	ids, _, err := mission.RunMissionIDs(mustGetwd(t), run)
	require.NoError(t, err)
	return ids[len(ids)-1]
}

func mustGetwd(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	require.NoError(t, err)
	return wd
}

func TestPipelineNext_BindsTheNextSpawn(t *testing.T) {
	pending := func(t *testing.T) []string {
		t.Helper()
		root, err := layout.MachineRoot()
		require.NoError(t, err)
		entries, _, err := mission.ReadDispatchPending(root, "sess-next")
		require.NoError(t, err)
		var ids []string
		for _, e := range entries {
			ids = append(ids, e.MissionID)
		}
		return ids
	}
	home := pipelineInProcessEnv(t)
	seedPipelineYAML(t, home, "quick-test", quickPipeline)
	t.Setenv("ETHOS_SESSION", "sess-next")
	seedRosterForSession(t, "sess-next")
	_, stderr, err := execRun(t, "pipeline", "start", "quick-test", "--id", "q-1", "--leader", "claude",
		"--worker", "bwk", "--evaluator", "djb", "--var", "target=internal/foo/")
	require.NoError(t, err, stderr)
	first := stageMissions(t, "q-1")["implement"]
	assert.Contains(t, pending(t), first, "start binds its first stage")

	passFirst(t)
	_, stderr, err = execRun(t, "pipeline", "next", "q-1", "--worker", "mdm")
	require.NoError(t, err, stderr)
	assert.Contains(t, pending(t), stageMissions(t, "q-1")["review"])
}

func TestPipelineNext_SaysWhenThereIsNoSession(t *testing.T) {
	runStart(t)
	t.Setenv("ETHOS_SESSION", "")
	passFirst(t)
	_, stderr, err := execRunCapturingStderr(t, "pipeline", "next", "q-1")
	require.NoError(t, err, stderr)
	assert.Contains(t, stderr, "no session")
}

func TestPipelineStatus_ShowsWaitingAndReadyStages(t *testing.T) {
	runStart(t)
	stdout, stderr, err := execRun(t, "pipeline", "status", "q-1")
	require.NoError(t, err, stderr)
	assert.Regexp(t, `(?m)^review\s+waiting\s.*after implement`, stdout)
	passFirst(t)
	stdout, stderr, err = execRun(t, "pipeline", "status", "q-1")
	require.NoError(t, err, stderr)
	assert.Regexp(t, `(?m)^review\s+ready\s`, stdout)
	assert.Regexp(t, `(?m)^State:\s+open$`, stdout)
}

func TestPipelineStart_LaterStageOverlapIsANote(t *testing.T) {
	home := pipelineInProcessEnv(t)
	seedPipelineYAML(t, home, "quick-test", quickPipeline)
	_, stderr, err := execRun(t, "mission", "dispatch", "--worker", "bwk",
		"--evaluator", "djb", "--write-set", ".tmp/review.md", "--criteria", "done")
	require.NoError(t, err, stderr)
	for _, extra := range [][]string{{"--dry-run"}, nil} {
		_, stderr, err = execRunCapturingStderr(t, append([]string{"pipeline", "start", "quick-test", "--id", "q-1",
			"--leader", "claude", "--worker", "bwk", "--evaluator", "djb", "--var", "target=internal/foo/"}, extra...)...)
		require.NoError(t, err, stderr)
		assert.Contains(t, stderr, `stage "review" is not created yet`)
		assert.Contains(t, stderr, "write_set conflict")
	}
	passFirst(t)
	_, _, err = execRun(t, "pipeline", "next", "q-1")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "write_set conflict")
	assert.NotContains(t, stageMissions(t, "q-1"), "review")
}

func TestPipelineStart_SaysWhichStagesItCreates(t *testing.T) {
	home := pipelineInProcessEnv(t)
	seedPipelineYAML(t, home, "quick-test", quickPipeline)
	args := []string{"pipeline", "start", "quick-test", "--id", "q-1", "--leader", "claude",
		"--worker", "bwk", "--evaluator", "djb", "--var", "target=internal/foo/"}
	stdout, stderr, err := execRun(t, append(args, "--dry-run")...)
	require.NoError(t, err, stderr)
	assert.Contains(t, stdout, "review (made by pipeline next, after implement)")
	stdout, stderr, err = execRun(t, args...)
	require.NoError(t, err, stderr)
	assert.Regexp(t, `(?m)^review\s+\(after implement\)`, stdout)
	assert.Contains(t, stdout, "ethos pipeline next q-1")
}

// When a later stage of the same call is refused, the missions already made
// are still named.
func TestPipelineNext_NamesWhatItMadeBeforeARefusal(t *testing.T) {
	home := pipelineInProcessEnv(t)
	fork := strings.Replace(quickPipeline, "name: quick-test", "name: fork", 1) + `  - name: note
    archetype: review
    write_set: [".tmp/note.md"]
    success_criteria: ["written"]
    context: "Note it"
    inputs_from: implement
    budget:
      rounds: 1
      reflection_after_each: true
`
	seedPipelineYAML(t, home, "fork", fork)
	_, stderr, err := execRun(t, "pipeline", "start", "fork", "--id", "q-1", "--leader", "claude",
		"--worker", "bwk", "--evaluator", "djb", "--var", "target=internal/foo/")
	require.NoError(t, err, stderr)
	passFirst(t)
	_, stderr, err = execRun(t, "mission", "dispatch", "--worker", "bwk",
		"--evaluator", "djb", "--write-set", ".tmp/note.md", "--criteria", "done")
	require.NoError(t, err, stderr)

	stdout, _, err := execRun(t, "pipeline", "next", "q-1")
	require.Error(t, err)
	assert.Contains(t, err.Error(), `stage "note"`)
	assert.Contains(t, err.Error(), "write_set conflict")
	assert.Contains(t, stdout, stageMissions(t, "q-1")["review"])
}
