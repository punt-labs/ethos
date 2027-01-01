//go:build !windows

package mission

import (
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// nextFixture is run gs-1 with a git open stage, whose mission has a passing
// result, and a review stage planned after it.
func nextFixture(t *testing.T) *stageFixture {
	t.Helper()
	f := newStageFixture(t)
	f.git("switch", "-q", "-c", "feat/x")
	r := f.run()
	r.Stages = []RunStage{r.Stages[0], {Name: "review", After: "open", Plan: &StagePlan{
		Type: "implement", Worker: "w", Evaluator: "e",
		WriteSet: []string{"review.md"}, SuccessCriteria: []string{"ok"}, Budget: Budget{Rounds: 1},
	}}}
	require.NoError(t, f.s.writeRun(r))
	return f
}

func (f *stageFixture) next() (*NextResult, error) {
	return NextStages(f.s, sourcesFor("e"), "gs-1", NextParams{}, time.Now())
}

// within fails the test when fn has not returned in 20 seconds.
func within(t *testing.T, what string, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatalf("%s: still waiting after 20s; a deadlock", what)
	}
}

func (f *stageFixture) reviewMissions() []string {
	f.t.Helper()
	ids, err := f.s.List()
	require.NoError(f.t, err)
	var out []string
	for _, id := range ids {
		c, err := f.s.Load(id)
		require.NoError(f.t, err)
		if c.MissionID != f.stage["open"] && c.MissionID != f.stage["pr"] && c.MissionID != f.stage["land"] {
			out = append(out, id)
		}
	}
	return out
}

// next must not hold the record's lock while it creates: a close holds its
// mission's lock and then takes the record's.
func TestNextStages_CreatesWithoutTheRecordLock(t *testing.T) {
	f := nextFixture(t)
	_, err := f.close("open")
	require.NoError(t, err)

	result := make(chan error, 1)
	within(t, "taking the record's lock while next waits to create", func() {
		assert.NoError(t, f.s.withCreateLock(func() error {
			go func() {
				_, err := f.next()
				result <- err
			}()
			// Long enough for next to reach the create lock.
			time.Sleep(500 * time.Millisecond)
			return f.s.withRunLock("gs-1", func() error { return nil })
		}))
	})
	within(t, "next", func() { assert.NoError(t, <-result) })
}

func TestNextStages_DuringACloseOfTheUpstreamStage(t *testing.T) {
	for i := range 15 {
		f := nextFixture(t)
		var wg sync.WaitGroup
		wg.Add(3)
		go func() {
			defer wg.Done()
			_, err := f.close("open")
			assert.NoError(t, err)
		}()
		go func() {
			defer wg.Done()
			// Refused until the close has passed the stage.
			for range 500 {
				if res, err := f.next(); err == nil && len(res.Missions) == 1 && res.Missions[0].Stage == "review" {
					return
				}
				time.Sleep(2 * time.Millisecond)
			}
			t.Error("next never created the review stage")
		}()
		go func() {
			defer wg.Done()
			// Takes the create lock and then the mission's. It refuses an
			// open mission; only the locks matter.
			_, _ = f.s.ForceReleaseWriteSet(f.stage["open"], "test")
		}()
		within(t, "close, next and force-release", wg.Wait)
		if t.Failed() {
			t.Fatalf("iteration %d", i)
		}
		r := f.run()
		require.Equal(t, "feat/x", r.Branch, "the close's write is kept")
		require.Len(t, r.Stages[1].Missions, 1, "next's write is kept")
	}
}

func TestNextStages_ConcurrentCallsCreateOneMission(t *testing.T) {
	f := nextFixture(t)
	_, err := f.close("open")
	require.NoError(t, err)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := f.next()
			if assert.NoError(t, err) {
				assert.Len(t, res.Missions, 1)
			}
		}()
	}
	within(t, "concurrent next", wg.Wait)
	assert.Len(t, f.reviewMissions(), 1)
}

// A call that stopped part way leaves the reserved ID on the record.
func TestNextStages_FinishesAStoppedCall(t *testing.T) {
	const reserved = "m-2026-01-01-009"
	stopped := func(t *testing.T) *stageFixture {
		f := nextFixture(t)
		_, err := f.close("open")
		require.NoError(t, err)
		require.NoError(t, f.s.updateStage("gs-1", 1, func(rs *RunStage) { rs.Creating = reserved }))
		return f
	}
	stored := func(t *testing.T, f *stageFixture, run string) {
		c := newContract(reserved)
		c.Pipeline, c.WriteSet = run, []string{"reserved.md"}
		require.NoError(t, f.s.Create(c))
	}
	recorded := func(t *testing.T, f *stageFixture) {
		s := f.run().Stages[1]
		assert.Equal(t, []string{reserved}, s.Missions)
		assert.Empty(t, s.Creating)
		assert.Nil(t, s.Plan)
		assert.Equal(t, []string{reserved}, f.reviewMissions())
	}

	t.Run("before the create", func(t *testing.T) {
		f := stopped(t)
		_, err := f.next()
		require.NoError(t, err)
		recorded(t, f)
	})
	t.Run("after the create", func(t *testing.T) {
		f := stopped(t)
		stored(t, f, "gs-1")
		res, err := f.next()
		require.NoError(t, err)
		require.Len(t, res.Missions, 1)
		assert.True(t, res.Missions[0].Existing)
		recorded(t, f)
	})
	t.Run("the ID went to another run", func(t *testing.T) {
		f := stopped(t)
		stored(t, f, "other-run")
		_, err := f.next()
		require.Error(t, err)
		assert.Contains(t, err.Error(), reserved)
		assert.Contains(t, err.Error(), `"gs-1"`)
		assert.Contains(t, err.Error(), `"other-run"`)
		s := f.run().Stages[1]
		assert.Empty(t, s.Missions)
		assert.Equal(t, reserved, s.Creating, "not overwritten")
		assert.Equal(t, []string{reserved}, f.reviewMissions())
	})
}
