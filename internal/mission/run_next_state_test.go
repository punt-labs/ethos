//go:build !windows

package mission

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const reservedID = "m-2026-01-01-009"

// reserve stores a mission of the run under reservedID, without a result, and
// names it as the review stage's reservation: a call that stopped before the
// record.
func reserve(t *testing.T, f *stageFixture) {
	t.Helper()
	require.NoError(t, f.s.updateStage("gs-1", 1, func(rs *RunStage) { rs.Creating = reservedID }))
	c := newContract(reservedID)
	c.Pipeline, c.WriteSet = "gs-1", []string{"reserved.md"}
	require.NoError(t, f.s.Create(c))
}

// abandonIn abandons mission id of the fixture's run.
func abandonIn(t *testing.T, f *stageFixture, id string) {
	t.Helper()
	_, err := f.s.WithRepoRoot(f.repo).Abandon(id, "wrong scope")
	require.NoError(t, err)
}

func TestNextStages_AnAdoptedMissionIsAnsweredFromItsState(t *testing.T) {
	f := readyFixture(t)
	reserve(t, f)
	abandonIn(t, f, reservedID)

	res, err := f.next()
	require.Error(t, err)
	assert.Nil(t, res, "an ended mission is not named as one to work")
	assert.Contains(t, err.Error(), `stage "review" (mission `+reservedID+`) is abandoned`)
	assert.Equal(t, []string{reservedID}, f.run().Stages[1].Missions, "it is recorded")
}

func TestRunStatus_AReservedMissionIsItsStages(t *testing.T) {
	f := readyFixture(t)
	reserve(t, f)

	st, err := f.s.RunStatus("gs-1")
	require.NoError(t, err)
	assert.Equal(t, RunOpen, st.Stages[1].State)
	assert.Equal(t, reservedID, st.Stages[1].Mission)
	for _, other := range st.OtherMissions {
		assert.NotEqual(t, reservedID, other.Mission)
	}
}

func TestNextStages_AMissionStoredAndNotRecordedIsReturned(t *testing.T) {
	f := readyFixture(t)
	dir := f.s.runsDir()
	keep := nextReservedHook
	t.Cleanup(func() { nextReservedHook = keep; _ = os.Chmod(dir, 0o700) })
	nextReservedHook = func() error { return os.Chmod(dir, 0o500) }

	res, err := f.next()
	require.Error(t, err)
	require.NotNil(t, res)
	require.Len(t, res.Missions, 1)
	id := res.Missions[0].Contract.MissionID
	assert.Contains(t, err.Error(), "mission "+id+" was created and not recorded")
	assert.Contains(t, err.Error(), "run pipeline next again")

	nextReservedHook = keep
	require.NoError(t, os.Chmod(dir, 0o700))
	again, err := f.next()
	require.NoError(t, err)
	assert.Equal(t, id, again.Missions[0].Contract.MissionID)
	assert.Equal(t, []string{id}, f.run().Stages[1].Missions)
}

func TestNextStages_NamesWhatBlocks(t *testing.T) {
	// escalate closes the review mission as escalated.
	review := func(t *testing.T, f *stageFixture) string {
		t.Helper()
		res, err := f.next()
		require.NoError(t, err)
		return res.Missions[0].Contract.MissionID
	}

	t.Run("a named stage whose upstream is open", func(t *testing.T) {
		f := nextFixture(t)
		_, err := f.nextWith(NextParams{Stage: "review"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), `waits on stage "open"`)
		assert.Contains(t, err.Error(), "mission "+f.stage["open"]+") is open")
		assert.Contains(t, err.Error(), "ethos mission close "+f.stage["open"])
	})
	t.Run("a named stage whose upstream failed", func(t *testing.T) {
		f := readyFixture(t)
		id := review(t, f)
		abandonIn(t, f, id)
		r := f.run()
		r.Stages = append(r.Stages, RunStage{Name: "after", After: "review", Plan: r.Stages[0].Plan})
		r.Stages[2].Plan = &StagePlan{
			Type: "implement", Worker: "w", Evaluator: "e",
			SuccessCriteria: []string{"ok"}, Budget: Budget{Rounds: 1},
		}
		require.NoError(t, f.s.writeRun(r))

		_, err := f.nextWith(NextParams{Stage: "after"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), `waits on stage "review"`)
		assert.Contains(t, err.Error(), "mission "+id+") is abandoned")
		assert.Contains(t, err.Error(), "\nethos mission dispatch --pipeline gs-1 --replaces "+id)
	})
	t.Run("another mission is all that is open", func(t *testing.T) {
		f := readyFixture(t)
		id := review(t, f)
		result := validResult()
		result.Mission, result.FilesChanged = id, []FileChange{{Path: "review.md"}}
		require.NoError(t, f.s.AppendResult(id, &result))
		_, err := f.s.Close(id, StatusClosed)
		require.NoError(t, err)

		_, err = f.next()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "every stage has passed")
		assert.Contains(t, err.Error(), f.stage["pr"]+", "+f.stage["land"])
	})
	t.Run("one stage open and another abandoned", func(t *testing.T) {
		f := readyFixture(t)
		id := review(t, f)
		abandonIn(t, f, id)
		r := f.run()
		r.Stages = append(r.Stages, RunStage{Name: "side", Missions: []string{f.stage["pr"]}})
		require.NoError(t, f.s.writeRun(r))

		res, err := f.next()
		require.NoError(t, err)
		require.Len(t, res.Missions, 1)
		assert.Equal(t, "side", res.Missions[0].Stage)
		said := strings.Join(res.Warnings, "\n")
		assert.Contains(t, said, `stage "review" (mission `+id+`) is abandoned`)
		assert.Contains(t, said, "\nethos mission dispatch --pipeline gs-1 --replaces "+id)
	})
	t.Run("a stage closed as escalated", func(t *testing.T) {
		f := readyFixture(t)
		id := review(t, f)
		result := validResult()
		result.Mission, result.FilesChanged = id, []FileChange{{Path: "review.md"}}
		result.Verdict = VerdictEscalate
		require.NoError(t, f.s.AppendResult(id, &result))
		_, err := f.s.Close(id, StatusEscalated)
		require.NoError(t, err)

		_, err = f.next()
		require.Error(t, err)
		said := err.Error()
		ruling := strings.Index(said, "was closed as escalated, so the run ends there unless someone decides otherwise")
		require.GreaterOrEqual(t, ruling, 0, said)
		assert.Greater(t, strings.Index(said, "ethos mission dispatch"), ruling)
	})
}

func TestNextStages_ProblemsAreSaid(t *testing.T) {
	// A missions.jsonl line that cannot be read is a problem of the run.
	damage := func(t *testing.T, f *stageFixture) {
		t.Helper()
		f.s = f.s.WithRepoRoot(f.repo)
		require.NoError(t, os.MkdirAll(RepoStatePath(f.repo), 0o700))
		require.NoError(t, os.WriteFile(RepoStatePath(f.repo, "missions.jsonl"), []byte("not json\n"), 0o600))
	}
	t.Run("as warnings", func(t *testing.T) {
		f := nextFixture(t)
		damage(t, f)
		res, err := f.next()
		require.NoError(t, err)
		assert.Contains(t, strings.Join(res.Warnings, "\n"), "missions.jsonl was not fully read")
	})
	t.Run("in the nothing-ready error, before the command", func(t *testing.T) {
		f := readyFixture(t)
		reserve(t, f)
		abandonIn(t, f, reservedID)
		damage(t, f)
		_, err := f.next()
		require.Error(t, err)
		said := err.Error()
		problem := strings.Index(said, "missions.jsonl was not fully read")
		require.GreaterOrEqual(t, problem, 0, said)
		assert.Less(t, problem, strings.Index(said, "\nethos mission dispatch"))
	})
}

func TestLoadRun_RefusesAPlanThatCannotMakeAMission(t *testing.T) {
	for name, damage := range map[string]func(*StagePlan){
		"type":             func(p *StagePlan) { p.Type = "" },
		"worker":           func(p *StagePlan) { p.Worker = "" },
		"evaluator":        func(p *StagePlan) { p.Evaluator = "" },
		"success_criteria": func(p *StagePlan) { p.SuccessCriteria = nil },
		"budget rounds":    func(p *StagePlan) { p.Budget.Rounds = 0 },
	} {
		t.Run(name, func(t *testing.T) {
			f := nextFixture(t)
			r := f.run()
			damage(r.Stages[1].Plan)
			require.NoError(t, f.s.writeRun(r))
			_, err := f.s.LoadRun("gs-1")
			require.Error(t, err)
			assert.Contains(t, err.Error(), `stage "review": its plan has no `+name)
		})
	}
	f := nextFixture(t)
	r := f.run()
	r.Stages[1].Plan.WriteSet = nil
	require.NoError(t, f.s.writeRun(r))
	_, err := f.s.LoadRun("gs-1")
	require.NoError(t, err, "an empty write set is valid")
}

func TestDispatch_ReplacementTakesTheLeaderItReplaces(t *testing.T) {
	f := readyFixture(t)
	reserve(t, f)
	abandonIn(t, f, reservedID)
	old, err := f.s.Load(reservedID)
	require.NoError(t, err)

	spec := dispatchSpec()
	spec.Leader, spec.Evaluator, spec.WriteSet = "someone-else", "e", []string{"new.md"}
	spec.Pipeline, spec.Replaces = "gs-1", reservedID
	c, err := Dispatch(f.s, sourcesFor("e"), spec, time.Now())
	require.NoError(t, err)
	assert.Equal(t, old.Leader, c.Leader)
}
