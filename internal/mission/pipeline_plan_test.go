package mission

import (
	"encoding/json"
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
