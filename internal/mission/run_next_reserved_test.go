//go:build !windows

package mission

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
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

// A call that stopped between reserving the ID and Create keeps what it was
// given, so the next call makes the mission that was asked for.
func TestNextStages_AStoppedCallKeepsItsArguments(t *testing.T) {
	f := readyFixture(t)
	more, minutes, worker := "more", 7, "w2"
	asked := NextParams{
		WriteSet: []string{"a.md"}, Criteria: []string{"first"}, Context: &more,
		Worker: &worker, BudgetMinutes: &minutes,
	}
	keep := stopBeforeCreate(t)
	_, err := f.nextWith(asked)
	require.ErrorContains(t, err, "stopped")
	nextReservedHook = keep

	for _, again := range []NextParams{{DryRun: true}, {}} {
		res, err := f.nextWith(again)
		require.NoError(t, err)
		require.Len(t, res.Missions, 1)
		c := res.Missions[0].Contract
		assert.Equal(t, asked.WriteSet, c.WriteSet)
		assert.Equal(t, asked.Criteria, c.SuccessCriteria)
		assert.Equal(t, "more", c.Context)
		assert.Equal(t, "w2", c.Worker)
		assert.Equal(t, 7, c.Budget.Minutes)
	}
}

// Context given again after a stop is not added twice.
func TestNextStages_ContextGivenAgainAfterAStopIsAddedOnce(t *testing.T) {
	f := readyFixture(t)
	more := "more"
	keep := stopBeforeCreate(t)
	_, err := f.nextWith(NextParams{Context: &more})
	require.ErrorContains(t, err, "stopped")
	nextReservedHook = keep

	res, err := f.nextWith(NextParams{Context: &more})
	require.NoError(t, err)
	assert.Equal(t, "more", res.Missions[0].Contract.Context)
}

// stopBeforeCreate makes next fail between reserving an ID and Create, and
// returns the hook that lets it go on.
func stopBeforeCreate(t *testing.T) func() error {
	t.Helper()
	keep := nextReservedHook
	nextReservedHook = func() error { return errors.New("stopped") }
	t.Cleanup(func() { nextReservedHook = keep })
	return keep
}
