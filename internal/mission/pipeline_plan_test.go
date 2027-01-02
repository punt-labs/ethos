package mission

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A stage with nothing set says so in each field, in JSON as [] and in text
// as "-".
func TestPlanPipeline_UnsetFields(t *testing.T) {
	plan, err := PlanPipeline("", []Stage{{Name: "land"}}, []*Contract{{MissionID: "m-placeholder-001"}}, true)
	require.NoError(t, err)

	data, err := json.Marshal(plan)
	require.NoError(t, err)
	for _, want := range []string{`"depends_on":[]`, `"write_set":[]`, `"success_criteria":[]`} {
		assert.Contains(t, string(data), want)
	}
	assert.Equal(t, "land (m-placeholder-001)\n  worker: -\n  evaluator: -\n  ticket: -\n  time box: -\n"+
		"  write set: -\n  success criteria: -\n  context: -\n", plan.Details())
}

// A value of several lines stays under its label, and a control character
// cannot reach the terminal.
func TestPlannedMission_DetailsMultiLine(t *testing.T) {
	got := PipelinePlan{Missions: []PlannedMission{
		{SuccessCriteria: []string{"one\ntwo\n"}, Context: "a\n\n\x1b[2Jb\n"},
	}}.Details()

	assert.Contains(t, got, "    - one\n      two\n")
	assert.Contains(t, got, "  context:\n    a\n\n    \"\\x1b[2Jb\"\n")
	assert.NotContains(t, got, "\x1b")
}

// The shared part starts a paragraph in every stage: equal last lines of
// paragraphs that differ are not shared.
func TestPipelinePlan_SharesWholeParagraphsOnly(t *testing.T) {
	got := PipelinePlan{Missions: []PlannedMission{
		{Context: "Own a.\n\nFirst.\nKeep it short."},
		{Context: "Own b.\n\nSecond.\nKeep it short."},
	}}.Details()

	assert.NotContains(t, got, "context of every stage")
	assert.Equal(t, 2, strings.Count(got, "Keep it short."))
}

func TestPlanPipeline_UnredactableContract(t *testing.T) {
	stages := []Stage{{Name: "land"}}
	contracts := []*Contract{{MissionID: "m-1", Pipeline: "run-1", WriteSet: []string{".tmp//home/second/thing/review.md"}}}

	_, err := PlanPipeline("", stages, contracts, true)
	require.Error(t, err)
	assert.Contains(t, err.Error(), `pipeline start: stage "land": `)
	assert.NotContains(t, err.Error(), "was started")

	_, err = PlanPipeline("", stages, contracts, false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), `run run-1 was started, but its plan cannot be shown: stage "land": `)
}

// A stage that starts pipelines has no context of its own, and does not stop
// the others' shared one from being said once.
func TestPipelinePlan_SharedContextWithAPipelineStage(t *testing.T) {
	got := PipelinePlan{Missions: []PlannedMission{
		{Stage: "plan", Context: "Own.\n\nKeep it short."},
		{Stage: "build", Context: "Other.\n\nKeep it short."},
		{Stage: "deliver", After: "build", Starts: "item"},
	}}.Details()

	assert.Contains(t, got, "context of every stage:\n    Keep it short.")
	assert.Equal(t, 1, strings.Count(got, "Keep it short."))
	assert.Contains(t, got, "starts: pipeline item")
}
