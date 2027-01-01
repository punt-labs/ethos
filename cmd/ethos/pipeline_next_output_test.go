//go:build !windows

package main

import (
	"encoding/json"
	"testing"

	"github.com/punt-labs/ethos/v4/internal/mission"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// threeStages is quickPipeline with a third stage after review.
const threeStages = quickPipeline + `  - name: again
    archetype: review
    write_set:
      - ".tmp/again.md"
    success_criteria:
      - "findings reported"
    context: "Review again"
    inputs_from: review
    budget:
      rounds: 1
      reflection_after_each: true
`

func TestPipelineStart_PlannedStagesNameTheStageTheyWaitOn(t *testing.T) {
	start := []string{
		"pipeline", "start", "quick-test", "--id", "q-1", "--leader", "claude",
		"--worker", "bwk", "--evaluator", "djb", "--var", "target=internal/foo/", "--dry-run",
	}
	home := pipelineInProcessEnv(t)
	seedPipelineYAML(t, home, "quick-test", threeStages)

	stdout, stderr, err := execRun(t, start...)
	require.NoError(t, err, stderr)
	assert.Regexp(t, `(?m)^review\s.*\simplement\s*$`, stdout)
	assert.Regexp(t, `(?m)^again\s.*\sreview\s*$`, stdout)

	stdout, stderr, err = execRun(t, append(start, "--json")...)
	require.NoError(t, err, stderr)
	var plan mission.PipelinePlan
	require.NoError(t, json.Unmarshal([]byte(stdout), &plan))
	require.Len(t, plan.Missions, 3)
	for _, m := range plan.Missions[1:] {
		assert.NotEmpty(t, m.After)
		assert.Equal(t, []string{}, m.DependsOn, m.Stage)
	}
}

func TestPipelineNext_DryRunOfAnOpenMissionPromisesNoPlaceholders(t *testing.T) {
	runStart(t)
	stdout, stderr, err := execRun(t, "pipeline", "next", "q-1", "--dry-run")
	require.NoError(t, err, stderr)
	assert.Contains(t, stdout, "already has mission")
	assert.NotContains(t, stdout, "placeholders")
}

func TestPipelineNext_BindingLineNamesTheCommand(t *testing.T) {
	home := pipelineInProcessEnv(t)
	seedPipelineYAML(t, home, "quick-test", quickPipeline)
	t.Setenv("ETHOS_SESSION", "sess-line")
	seedRosterForSession(t, "sess-line")
	_, stderr, err := execRun(t, "pipeline", "start", "quick-test", "--id", "q-1", "--leader", "claude",
		"--worker", "bwk", "--evaluator", "djb", "--var", "target=internal/foo/")
	require.NoError(t, err, stderr)
	passFirst(t)
	_, stderr, err = execRunCapturingStderr(t, "pipeline", "next", "q-1")
	require.NoError(t, err, stderr)
	assert.Contains(t, stderr, "ethos: pipeline next: session sess-line")
	assert.NotContains(t, stderr, "mission pipeline")
}
