//go:build !windows

package mission

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// stopBeforeRecord makes p's next call create the mission and fail to record
// it, and returns the mission's ID.
func stopBeforeRecord(t *testing.T, f *stageFixture, p NextParams) string {
	t.Helper()
	dir := f.s.runsDir()
	keep := nextReservedHook
	t.Cleanup(func() { nextReservedHook = keep; _ = os.Chmod(dir, 0o700) })
	nextReservedHook = func() error { return os.Chmod(dir, 0o500) }
	res, err := f.nextWith(p)
	require.ErrorContains(t, err, "was created and not recorded")
	require.Len(t, res.Missions, 1)
	nextReservedHook = keep
	require.NoError(t, os.Chmod(dir, 0o700))
	return res.Missions[0].Contract.MissionID
}

// The arguments of a call that stopped after Create are the ones its mission
// was made with, so giving them again changes nothing.
func TestNextStages_RetryWithTheSameArgumentsReturnsTheMission(t *testing.T) {
	more, minutes, worker := "more", 7, "w2"
	asked := NextParams{
		WriteSet: []string{"a.md"}, Criteria: []string{"first"}, Context: &more,
		Worker: &worker, BudgetMinutes: &minutes,
	}
	for name, p := range map[string]NextParams{
		"all": asked, "one of them": {Context: &more},
		"named stage": {Stage: "review", WriteSet: []string{"a.md"}},
	} {
		t.Run(name, func(t *testing.T) {
			f := readyFixture(t)
			id := stopBeforeRecord(t, f, asked)

			for _, dry := range []bool{true, false} {
				again := p
				again.DryRun = dry
				res, err := f.nextWith(again)
				require.NoError(t, err)
				require.Len(t, res.Missions, 1)
				assert.Equal(t, id, res.Missions[0].Contract.MissionID)
				assert.True(t, res.Missions[0].Existing)
			}
			assert.Equal(t, []string{id}, f.run().Stages[1].Missions)
		})
	}
}

func TestNextStages_RetryWithOtherArgumentsIsRefused(t *testing.T) {
	more, other := "more", "other"
	for _, dry := range []bool{true, false} {
		f := readyFixture(t)
		id := stopBeforeRecord(t, f, NextParams{Context: &more})

		_, err := f.nextWith(NextParams{Context: &other, DryRun: dry})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "already has mission "+id)
	}
}

// forkFixture is run gs-1 with the passed stage open and two stages after it:
// pr, whose mission is open, and review, which is ready.
func forkFixture(t *testing.T) *stageFixture {
	t.Helper()
	f := readyFixture(t)
	r := f.run()
	r.Stages = []RunStage{r.Stages[0], {Name: "pr", After: "open", Missions: []string{f.stage["pr"]}}, r.Stages[1]}
	require.NoError(t, f.s.writeRun(r))
	return f
}

func TestNextStages_RefusesAnOverlapWithAnotherBranchOfTheRun(t *testing.T) {
	for name, dry := range map[string]bool{"create": false, "dry run": true} {
		t.Run(name, func(t *testing.T) {
			f := forkFixture(t)
			res, err := f.nextWith(NextParams{
				Stage: "review", WriteSet: []string{"m-2026-01-01-002.txt"}, DryRun: dry,
			})
			require.Error(t, err)
			assert.Nil(t, res)
			assert.Contains(t, err.Error(), f.stage["pr"])
			assert.Empty(t, f.reviewMissions())
			assert.Empty(t, f.run().Stages[2].Creating, "nothing is reserved")
		})
	}
}

// Two stages ready at once are branches of each other, made or only planned.
func TestNextStages_RefusesAnOverlapBetweenReadyStages(t *testing.T) {
	for name, dry := range map[string]bool{"create": false, "dry run": true} {
		t.Run(name, func(t *testing.T) {
			f := readyFixture(t)
			r := f.run()
			second := r.Stages[1]
			second.Name = "audit"
			r.Stages = append(r.Stages, second)
			require.NoError(t, f.s.writeRun(r))

			res, err := f.nextWith(NextParams{DryRun: dry})
			require.ErrorContains(t, err, `stage "audit"`)
			assert.ErrorContains(t, err, "review.md")
			require.Len(t, res.Missions, 1)
			assert.Equal(t, "review", res.Missions[0].Stage)
		})
	}
}
