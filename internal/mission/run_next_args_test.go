//go:build !windows

package mission

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func (f *stageFixture) nextWith(p NextParams) (*NextResult, error) {
	return NextStages(f.s, sourcesFor("e", "e2"), "gs-1", p, time.Now())
}

// readyFixture is nextFixture with its open stage passed, so review is ready.
func readyFixture(t *testing.T) *stageFixture {
	t.Helper()
	f := nextFixture(t)
	_, err := f.close("open")
	require.NoError(t, err)
	return f
}

func TestNextStages_Arguments(t *testing.T) {
	words := func(s string) *string { return &s }
	minutes := func(n int) *int { return &n }
	given := NextParams{
		WriteSet: []string{"a.md"}, Criteria: []string{"first"}, Context: words("more"),
		Worker: words("w2"), Evaluator: words("e2"), BudgetMinutes: minutes(7),
	}
	for _, dry := range []bool{true, false} {
		f := readyFixture(t)
		p := given
		p.DryRun = dry
		res, err := f.nextWith(p)
		require.NoError(t, err)
		require.Len(t, res.Missions, 1)
		c := res.Missions[0].Contract
		assert.Equal(t, given.WriteSet, c.WriteSet)
		assert.Equal(t, given.Criteria, c.SuccessCriteria)
		assert.Equal(t, "more", c.Context)
		assert.Equal(t, "w2", c.Worker)
		assert.Equal(t, "e2", c.Evaluator.Handle)
		assert.Equal(t, 7, c.Budget.Minutes)
		if dry {
			assert.Empty(t, f.reviewMissions())
		}
		plan, err := NextPlan(f.repo, res, dry)
		require.NoError(t, err)
		assert.Equal(t, "gs-1", plan.Run)
		require.Len(t, plan.Missions, 1)
		assert.Equal(t, plan.Missions[0].ID, plan.Missions[0].Cell())
	}
	assert.Equal(t, "(after open)", PlannedMission{After: "open"}.Cell())
}

func TestNextStages_Refuses(t *testing.T) {
	blank, zero, bad := " ", 0, "Not A Handle"
	tests := []struct {
		name   string
		params NextParams
		want   string
	}{
		{"no criteria", NextParams{Criteria: []string{}}, "criteria is empty"},
		{"blank path", NextParams{WriteSet: []string{" "}}, "write_set is empty"},
		{"blank context", NextParams{Context: &blank}, "context is empty"},
		{"bad worker", NextParams{Worker: &bad}, "worker"},
		{"no minutes", NextParams{BudgetMinutes: &zero}, "must be positive"},
		{"unknown stage", NextParams{Stage: "nope"}, `unknown stage "nope"`},
		{"waiting stage", NextParams{Stage: "review"}, `waits on stage "open"`},
		{"argument for an open mission", NextParams{Stage: "open", Context: &bad}, "already has mission"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := nextFixture(t)
			res, err := f.nextWith(tt.params)
			require.Error(t, err)
			assert.Nil(t, res)
			assert.Contains(t, err.Error(), tt.want)
		})
	}
}

func TestNextStages_ReservedMissionTakesNoArguments(t *testing.T) {
	const reserved = "m-2026-01-01-009"
	f := readyFixture(t)
	require.NoError(t, f.s.updateStage("gs-1", 1, func(rs *RunStage) { rs.Creating = reserved }))
	c := newContract(reserved)
	c.Pipeline, c.WriteSet = "gs-1", []string{"reserved.md"}
	require.NoError(t, f.s.Create(c))

	res, err := f.nextWith(NextParams{DryRun: true})
	require.NoError(t, err)
	assert.True(t, res.Missions[0].Existing)
	assert.Equal(t, reserved, f.run().Stages[1].Creating, "a dry run records nothing")

	_, err = f.nextWith(NextParams{Criteria: []string{"x"}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "already has mission "+reserved)
}

func TestNextStages_NothingReady(t *testing.T) {
	t.Run("an abandoned stage", func(t *testing.T) {
		f := readyFixture(t)
		f.s = f.s.WithRepoRoot(f.repo)
		res, err := f.next()
		require.NoError(t, err)
		id := res.Missions[0].Contract.MissionID
		_, err = f.s.Abandon(id, "wrong scope")
		require.NoError(t, err)
		_, err = f.next()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "replace it with:\nethos mission dispatch --pipeline gs-1 --replaces "+id)
	})
	t.Run("every stage passed", func(t *testing.T) {
		f := readyFixture(t)
		res, err := f.next()
		require.NoError(t, err)
		id := res.Missions[0].Contract.MissionID
		result := validResult()
		result.Mission, result.FilesChanged = id, []FileChange{{Path: "review.md"}}
		require.NoError(t, f.s.AppendResult(id, &result))
		_, err = f.s.Close(id, StatusClosed)
		require.NoError(t, err)

		// The run's missions outside the next stages are still open.
		_, err = f.next()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "these missions of the run are still open")
		for _, other := range []string{"pr", "land"} {
			_, err = f.close(other)
			require.NoError(t, err)
		}

		res, err = f.next()
		require.NoError(t, err)
		assert.Empty(t, res.Missions)
		assert.Contains(t, res.Message, "run gs-1 has passed")

		_, err = f.nextWith(NextParams{Stage: "review"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), `stage "review" has passed`)
	})
}

func TestReplacementCommand(t *testing.T) {
	c := newContract("m-2026-01-01-001")
	c.Type, c.Worker, c.Evaluator.Handle = "review", "w", "e"
	c.WriteSet, c.ExtractInto = []string{"a.md", "b.md"}, []string{"c/"}
	c.SuccessCriteria, c.DependsOn = []string{"it's done"}, []string{"m-2026-01-01-002"}
	c.Inputs.Ticket, c.Context = "PL-1", "read a.md"
	c.Budget = Budget{Rounds: 2, Minutes: 30}

	assert.Equal(t, "ethos mission dispatch --pipeline run-1 --replaces m-2026-01-01-001"+
		" --type review --worker w --evaluator e --write-set a.md,b.md --extract-into c/"+
		` --criteria 'it'\''s done' --depends-on m-2026-01-01-002 --ticket PL-1`+
		" --context 'read a.md' --budget 2 --budget-minutes 30", replacementCommand("run-1", c))

	c.Context = strings.Repeat("x", maxPrintedContext+1)
	got := replacementCommand("run-1", c)
	assert.NotContains(t, got, "xxx")
	assert.Contains(t, got, "--context 'Read the context of mission m-2026-01-01-001 first:")
}
