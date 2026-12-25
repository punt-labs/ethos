package mission

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func twoStagePipeline() *Pipeline {
	return &Pipeline{
		Name: "p",
		Stages: []Stage{
			{Name: "a", Archetype: "implement", WriteSet: []string{"x/a.go"}, SuccessCriteria: []string{"ok"}},
			{Name: "b", Archetype: "implement", InputsFrom: "a", WriteSet: []string{"x/b.go"}, SuccessCriteria: []string{"ok"}},
		},
	}
}

func TestExpandPipeline_RejectsBadID(t *testing.T) {
	_, err := ExpandPipeline(twoStagePipeline(),
		PipelineParams{Leader: "claude", Worker: "w", Evaluator: "e", ID: "Bad ID", ArgPrefix: "--"},
		nil, time.Now())
	require.Error(t, err)
	assert.Contains(t, err.Error(), `--id "Bad ID"`)
}

func TestExpandPipeline_MissingWorkerAndEvaluatorNamedTogether(t *testing.T) {
	_, err := ExpandPipeline(twoStagePipeline(), PipelineParams{Leader: "claude", ArgPrefix: ""}, nil, time.Now())
	require.Error(t, err)
	msg := err.Error()
	assert.Contains(t, msg, `stage "a" has no worker (set stage.worker or pass worker)`)
	assert.Contains(t, msg, `stage "b" has no evaluator (set stage.evaluator or pass evaluator)`)
}

func TestExpandPipeline_ArgPrefixShapesText(t *testing.T) {
	_, err := ExpandPipeline(twoStagePipeline(), PipelineParams{Leader: "claude", ArgPrefix: "--"}, nil, time.Now())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "pass --worker")
}

func TestExpandPipeline_StageOverrideSatisfiesDefault(t *testing.T) {
	p := twoStagePipeline()
	for i := range p.Stages {
		p.Stages[i].Worker = "w"
		p.Stages[i].Evaluator = "e"
	}
	got, err := ExpandPipeline(p, PipelineParams{Leader: "claude"}, nil, time.Now())
	require.NoError(t, err)
	assert.Len(t, got, 2)
}

func TestWriteSetNotes(t *testing.T) {
	stages := []Stage{{Name: "s", WriteSet: []string{"{t}"}}}
	grew := []*Contract{{WriteSet: []string{"a", "b"}}}
	notes := WriteSetNotes(stages, grew)
	require.Len(t, notes, 1)
	assert.Contains(t, notes[0], `stage "s" write_set expanded to 2 entries: "a", "b"`)

	shrank := []*Contract{{WriteSet: nil}}
	notes = WriteSetNotes(stages, shrank)
	require.Len(t, notes, 1)
	assert.Contains(t, notes[0], "SHRANK from 1 to 0")

	assert.Empty(t, WriteSetNotes(stages, []*Contract{{WriteSet: []string{"a"}}}))
}
