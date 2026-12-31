package mission

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// A stop between Create and the record leaves the mission only in creating. It
// is still its stage's mission, so closing it runs the stage's git check.
func TestCloseReservedStage_RunsTheGitCheck(t *testing.T) {
	f := newStageFixture(t)
	r := f.run()
	plan := &StagePlan{
		Type: gitStageType, Worker: "w", Evaluator: "e", SuccessCriteria: []string{"ok"}, Budget: Budget{Rounds: 1},
	}
	r.Stages = []RunStage{
		{Name: "first", Missions: []string{f.stage["land"]}},
		{Name: "open", After: "first", Creating: f.stage["open"], Plan: plan},
	}
	require.NoError(t, f.s.writeRun(r))

	// The default branch is checked out, which the open stage refuses.
	_, err := f.close("open")
	require.Error(t, err)
	require.Contains(t, err.Error(), "the default branch")
}
