package mission

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// childTemplate is a one-stage template a pipeline stage starts.
const childTemplate = `name: child
stages:
  - name: work
    archetype: implement
    worker: w
    evaluator: e
    budget: {rounds: 1}
    write_set: ["{dir}/"]
    success_criteria: ["done"]
    context: "work on {dir}"
`

// parentTemplate plans, then starts child once for each item.
const parentTemplate = `name: parent
stages:
  - name: plan
    archetype: implement
    worker: w
    evaluator: e
    budget: {rounds: 1}
    write_set: ["plan.md"]
    success_criteria: ["listed"]
  - name: deliver
    inputs_from: plan
    pipeline: child
`

// templates writes the named templates into a fresh repository layer.
func templates(t *testing.T, files map[string]string) *PipelineStore {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "pipelines")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	for name, body := range files {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name+".yaml"), []byte(body), 0o600))
	}
	return NewPipelineStore(root, "")
}

func TestPipelineStore_LoadsAPipelineStage(t *testing.T) {
	ps := templates(t, map[string]string{"child": childTemplate, "parent": parentTemplate})
	p, err := ps.Load("parent")
	require.NoError(t, err)
	assert.Len(t, p.Stages, 2)
}

// delivery is a started run of parentTemplate whose plan stage has passed.
type delivery struct {
	s   *Store
	env ChildEnv
	run string
}

func startDelivery(t *testing.T, files map[string]string) delivery {
	t.Helper()
	s := testStore(t)
	ps := templates(t, files)
	env := ChildEnv{Pipelines: ps, Archetypes: NewArchetypeStore("", "")}
	p, err := ps.Load("parent")
	require.NoError(t, err)
	contracts, err := ExpandPipeline(p, PipelineParams{
		Leader: "claude", ID: "parent-1", Context: "shared rules",
	}, env.Archetypes, time.Now())
	require.NoError(t, err)
	_, err = StartRun(s, sourcesFor("e"), p, contracts, RunInput{Context: "shared rules"}, time.Now())
	require.NoError(t, err)
	c, err := s.Load(contracts[0].MissionID)
	require.NoError(t, err)
	finish(t, s, c, VerdictPass, StatusClosed)
	return delivery{s: s, env: env, run: "parent-1"}
}

func delivering(t *testing.T) delivery {
	t.Helper()
	return startDelivery(t, map[string]string{"child": childTemplate, "parent": parentTemplate})
}

func (d delivery) next(items []Item) (*NextResult, error) {
	return NextStages(d.s, sourcesFor("e"), d.run, NextParams{Items: items, Children: d.env}, time.Now())
}

func TestNextStages_StartsOneChildRunForAnItem(t *testing.T) {
	d := delivering(t)
	res, err := d.next([]Item{{Ticket: "PL-1", Vars: map[string]string{"dir": "one"}, Context: "only this"}})
	require.NoError(t, err)
	require.Len(t, res.Children, 1)
	child := res.Children[0]
	assert.Equal(t, "deliver", child.Stage)
	assert.Equal(t, "PL-1", child.Ticket)

	r, err := d.s.LoadRun(child.Run)
	require.NoError(t, err)
	assert.Equal(t, d.run, r.ParentRun)
	assert.Equal(t, "claude", r.Leader)
	assert.Equal(t, "child", r.Pipeline)
	assert.Equal(t, "PL-1", r.Ticket)
	c, err := d.s.Load(r.Stages[0].Missions[0])
	require.NoError(t, err)
	assert.Equal(t, "work on one\n\nshared rules\n\nonly this", c.Context)
}

func TestPipelineStore_RefusesAStageOfBothOrNeither(t *testing.T) {
	const head = "name: parent\nstages:\n  - name: plan\n    archetype: implement\n  - name: deliver\n    inputs_from: plan\n"
	for name, tc := range map[string]struct{ stage, want string }{
		"both":        {"    archetype: implement\n    pipeline: child\n", "has both archetype and pipeline"},
		"neither":     {"", "has empty archetype"},
		"empty":       {"    pipeline: \"\"\n", "has empty pipeline"},
		"worker":      {"    pipeline: child\n    worker: w\n", "takes no worker"},
		"worker_role": {"    pipeline: child\n    worker_role: r\n", "takes no worker_role"},
		"write_set":   {"    pipeline: child\n    write_set: []\n", "takes no write_set"},
		"budget":      {"    pipeline: child\n    budget: {rounds: 1}\n", "takes no budget"},
		"criteria":    {"    pipeline: child\n    success_criteria: [x]\n", "takes no success_criteria"},
		"context":     {"    pipeline: child\n    context: \"\"\n", "takes no context"},
	} {
		t.Run(name, func(t *testing.T) {
			ps := templates(t, map[string]string{"child": childTemplate, "parent": head + tc.stage})
			_, err := ps.Load("parent")
			assert.ErrorContains(t, err, tc.want)
		})
	}
	t.Run("no inputs_from", func(t *testing.T) {
		ps := templates(t, map[string]string{"child": childTemplate, "parent": "name: parent\nstages:\n  - name: deliver\n    pipeline: child\n"})
		_, err := ps.Load("parent")
		assert.ErrorContains(t, err, "has no inputs_from")
	})
}

// starting is a template called name whose second stage starts child.
func starting(name, child string) string {
	return "name: " + name + "\nstages:\n  - name: plan\n    archetype: implement\n" +
		"  - name: deliver\n    inputs_from: plan\n    pipeline: " + child + "\n"
}

func TestPipelineStore_FollowsPipelineStages(t *testing.T) {
	for name, tc := range map[string]struct {
		files map[string]string
		want  string
	}{
		"missing": {map[string]string{"a": starting("a", "gone")},
			`pipeline "a": stage "deliver" starts "gone"`},
		"itself": {map[string]string{"a": starting("a", "a")}, "a -> a"},
		"cycle of three": {map[string]string{"a": starting("a", "b"), "b": starting("b", "c"), "c": starting("c", "a")},
			"a -> b -> c -> a"},
		"missing two down": {map[string]string{"a": starting("a", "b"), "b": starting("b", "gone")},
			`pipeline "b": stage "deliver" starts "gone"`},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := templates(t, tc.files).Load("a")
			require.ErrorContains(t, err, tc.want)
			// The parent is there; only what it names is not.
			assert.NotErrorIs(t, err, ErrPipelineNotFound)
		})
	}
}

func TestParseItems(t *testing.T) {
	items, err := ParseItems([]byte("- ticket: PL-1\n  vars: {dir: one}\n  context: c\n- ticket: PL-2\n  vars: {dir: two}\n"))
	require.NoError(t, err)
	assert.Equal(t, []Item{
		{Ticket: "PL-1", Vars: map[string]string{"dir": "one"}, Context: "c"},
		{Ticket: "PL-2", Vars: map[string]string{"dir": "two"}},
	}, items)

	for name, tc := range map[string]struct{ data, want string }{
		"unknown field":    {"- ticket: PL-1\n  worker: w\n", "field worker not found"},
		"null":             {"null\n", "no items"},
		"empty file":       {"", "no items"},
		"not a list":       {"ticket: PL-1\n", "cannot unmarshal"},
		"one ticket twice": {"- ticket: PL-1\n- ticket: PL-1\n  vars: {dir: x}\n", "items 1 and 2 are the same"},
		"no ticket":        {"- ticket: PL-1\n- vars: {dir: x}\n", `item 2 (dir="x") has no ticket`},
		"nothing at all":   {"- context: c\n", "item 1 has no ticket"},
		"two documents":    {"- ticket: PL-1\n---\n- ticket: PL-2\n", "one YAML list"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := ParseItems([]byte(tc.data))
			assert.ErrorContains(t, err, tc.want)
		})
	}
}

func TestNextStages_ItemsAndMissionArguments(t *testing.T) {
	one := []Item{{Ticket: "PL-1", Vars: map[string]string{"dir": "one"}}}
	context, minutes := "c", 5
	for name, tc := range map[string]struct {
		p    NextParams
		want string
	}{
		"items for a mission stage": {NextParams{Stage: "plan", Items: one},
			`stage "plan" starts a mission, so it takes no items`},
		"mission arguments with items": {NextParams{Items: one, WriteSet: []string{"x"}, BudgetMinutes: &minutes},
			`stage "deliver" starts pipelines, so it takes no write_set, budget_minutes`},
		"mission arguments for a pipeline stage": {NextParams{Stage: "deliver", Context: &context},
			`stage "deliver" starts pipelines, so it takes no context`},
		"mission arguments with only a pipeline stage ready": {NextParams{Context: &context},
			`stage "deliver" starts pipelines, so it takes no context`},
	} {
		t.Run(name, func(t *testing.T) {
			d := delivering(t)
			tc.p.Children = d.env
			_, err := NextStages(d.s, sourcesFor("e"), d.run, tc.p, time.Now())
			assert.ErrorContains(t, err, tc.want)
		})
	}
}

func TestNextStages_APipelineStageWithoutItemsSaysWhatToGive(t *testing.T) {
	d := delivering(t)
	_, err := d.next(nil)
	require.Error(t, err)
	for _, want := range []string{`stage "deliver" starts runs of pipeline "child"`, "items", "- ticket:", "vars:", "context:"} {
		assert.Contains(t, err.Error(), want)
	}
}

func item(ticket, dir string) Item {
	return Item{Ticket: ticket, Vars: map[string]string{"dir": dir}}
}

// runs returns the IDs of the runs that have a record, other than the parent.
func (d delivery) children(t *testing.T) []string {
	t.Helper()
	ids, err := d.s.ListRuns()
	require.NoError(t, err)
	return slices.DeleteFunc(ids, func(id string) bool { return id == d.run })
}

func TestNextStages_OneBadItemStartsNothing(t *testing.T) {
	for name, tc := range map[string]struct {
		second Item
		want   string
	}{
		"a variable missing": {Item{Ticket: "PL-2"}, "item PL-2"},
		"overlap":            {item("PL-2", "one"), "item PL-2: write_set one/ overlaps that of item PL-1"},
	} {
		t.Run(name, func(t *testing.T) {
			d := delivering(t)
			_, err := d.next([]Item{item("PL-1", "one"), tc.second})
			require.ErrorContains(t, err, tc.want)
			assert.Empty(t, d.children(t))
			r, err := d.s.LoadRun(d.run)
			require.NoError(t, err)
			assert.Empty(t, r.Stages[1].Items)
		})
	}
}

func TestNextStages_AnItemGivenAgainNamesItsRun(t *testing.T) {
	d := delivering(t)
	first, err := d.next([]Item{item("PL-1", "one"), item("PL-2", "two")})
	require.NoError(t, err)
	require.Len(t, first.Children, 2)

	again, err := d.next([]Item{item("PL-2", "two"), item("PL-1", "elsewhere"), item("PL-3", "three")})
	require.NoError(t, err)
	require.Len(t, again.Children, 3)
	assert.Equal(t, first.Children[1].Run, again.Children[0].Run)
	assert.Equal(t, first.Children[0].Run, again.Children[1].Run)
	assert.Len(t, d.children(t), 3)

	// With no items, next names every child.
	named, err := d.next(nil)
	require.NoError(t, err)
	require.Len(t, named.Children, 3)
	assert.Len(t, d.children(t), 3)
}

func TestNextStages_ACallStoppedPartWayIsFinishedUnderTheSameIDs(t *testing.T) {
	boom := errors.New("stopped")
	for name, stopAt := range map[string]int{"before the first child": 0, "after the first child": 1} {
		t.Run(name, func(t *testing.T) {
			d := delivering(t)
			calls := 0
			childReservedHook = func() error {
				if calls++; calls > stopAt {
					return boom
				}
				return nil
			}
			t.Cleanup(func() { childReservedHook = func() error { return nil } })
			_, err := d.next([]Item{item("PL-1", "one"), item("PL-2", "two")})
			require.ErrorIs(t, err, boom)
			assert.Len(t, d.children(t), stopAt)
			r, err := d.s.LoadRun(d.run)
			require.NoError(t, err)
			require.Len(t, r.Stages[1].Items, 2, "the items are recorded before a child starts")

			childReservedHook = func() error { return nil }
			res, err := d.next(nil)
			require.NoError(t, err)
			require.Len(t, res.Children, 2)
			want := []string{r.Stages[1].Items[0].Run, r.Stages[1].Items[1].Run}
			assert.Equal(t, want, []string{res.Children[0].Run, res.Children[1].Run})
			assert.ElementsMatch(t, want, d.children(t))
		})
	}
}

// A call stopped after a child's mission was stored and before its record.
func TestNextStages_FinishesAChildThatHasAMissionAndNoRecord(t *testing.T) {
	d := delivering(t)
	res, err := d.next([]Item{item("PL-1", "one")})
	require.NoError(t, err)
	id := res.Children[0].Run
	require.NoError(t, os.Remove(filepath.Join(d.s.runsDir(), id+".yaml")))
	require.NoError(t, d.s.updateStage(d.run, 1, func(rs *RunStage) { rs.Items[0].Started = false }))
	before, err := d.s.List()
	require.NoError(t, err)

	_, err = d.next(nil)
	require.NoError(t, err)
	r, err := d.s.LoadRun(id)
	require.NoError(t, err)
	assert.Equal(t, d.run, r.ParentRun)
	after, err := d.s.List()
	require.NoError(t, err)
	assert.Equal(t, before, after, "the stored mission is the child's, not a second one")
}

func TestNextStages_TwoCallsStartOneChildPerItem(t *testing.T) {
	d := delivering(t)
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := d.next([]Item{item("PL-1", "one"), item("PL-2", "two")})
			assert.NoError(t, err)
		}()
	}
	wg.Wait()
	assert.Len(t, d.children(t), 2)
}

// work returns the mission of the child run of the ticket.
func (d delivery) work(t *testing.T, res *NextResult, n int) *Contract {
	t.Helper()
	r, err := d.s.LoadRun(res.Children[n].Run)
	require.NoError(t, err)
	c, err := d.s.Load(r.Stages[0].Missions[0])
	require.NoError(t, err)
	return c
}

func TestStore_RunStatusOfAPipelineStage(t *testing.T) {
	pass := func(t *testing.T, s *Store, c *Contract) { finish(t, s, c, VerdictPass, StatusClosed) }
	fail := func(t *testing.T, s *Store, c *Contract) { finish(t, s, c, VerdictFail, StatusClosed) }
	for name, tc := range map[string]struct {
		act           func(t *testing.T, s *Store, a, b *Contract)
		state         string
		first, second string
	}{
		"both open": {func(*testing.T, *Store, *Contract, *Contract) {}, RunOpen, RunOpen, RunOpen},
		"one passed": {func(t *testing.T, s *Store, a, _ *Contract) { pass(t, s, a) },
			RunOpen, RunPassed, RunOpen},
		"both passed": {func(t *testing.T, s *Store, a, b *Contract) { pass(t, s, a); pass(t, s, b) },
			RunPassed, RunPassed, RunPassed},
		"one failed and one open": {func(t *testing.T, s *Store, a, _ *Contract) { fail(t, s, a) },
			RunOpen, RunFailed, RunOpen},
		"one failed and one passed": {func(t *testing.T, s *Store, a, b *Contract) { fail(t, s, a); pass(t, s, b) },
			RunFailed, RunFailed, RunPassed},
		"one abandoned": {func(t *testing.T, s *Store, a, b *Contract) { abandon(t, s, a); pass(t, s, b) },
			RunAbandoned, RunAbandoned, RunPassed},
	} {
		t.Run(name, func(t *testing.T) {
			d := delivering(t)
			d.s = d.s.WithRepoRoot(t.TempDir()) // abandon needs a repository
			res, err := d.next([]Item{item("PL-1", "one"), item("PL-2", "two")})
			require.NoError(t, err)
			tc.act(t, d.s, d.work(t, res, 0), d.work(t, res, 1))

			st, err := d.s.RunStatus(d.run)
			require.NoError(t, err)
			stage := st.Stages[1]
			assert.Equal(t, tc.state, stage.State)
			assert.Equal(t, tc.state, st.State)
			at := func(state string) string {
				if state == RunPassed {
					return ""
				}
				return "work"
			}
			assert.Equal(t, []ChildStatus{
				{Ticket: "PL-1", Run: res.Children[0].Run, State: tc.first, Stage: at(tc.first)},
				{Ticket: "PL-2", Run: res.Children[1].Run, State: tc.second, Stage: at(tc.second)},
			}, stage.Children)
		})
	}
}

func TestStore_RunStatusOfAChildThatIsNotHere(t *testing.T) {
	d := delivering(t)
	res, err := d.next([]Item{item("PL-1", "one")})
	require.NoError(t, err)
	pass := d.work(t, res, 0)
	finish(t, d.s, pass, VerdictPass, StatusClosed)
	id := res.Children[0].Run
	require.NoError(t, os.Remove(filepath.Join(d.s.runsDir(), id+".yaml")))

	st, err := d.s.RunStatus(d.run)
	require.NoError(t, err)
	assert.Equal(t, RunUnknown, st.Stages[1].State)
	assert.Equal(t, RunUnknown, st.State)
	assert.Contains(t, strings.Join(st.Problems, "\n"), id)
}

// A failed child is replaced inside the child run, and the parent follows.
func TestStore_RunStatusFollowsAChildsReplacement(t *testing.T) {
	d := delivering(t)
	res, err := d.next([]Item{item("PL-1", "one")})
	require.NoError(t, err)
	old := d.work(t, res, 0)
	finish(t, d.s, old, VerdictFail, StatusClosed)
	_, err = d.next(nil)
	require.NoError(t, err)

	c := *old
	c.MissionID, c.Replaces, c.Status, c.ClosedAt = "m-2099-01-01-001", old.MissionID, StatusOpen, ""
	require.NoError(t, d.s.Create(&c))
	finish(t, d.s, &c, VerdictPass, StatusClosed)
	st, err := d.s.RunStatus(d.run)
	require.NoError(t, err)
	assert.Equal(t, RunPassed, st.State)
}

func TestNextStages_APassedPipelineStageTakesNoNewItem(t *testing.T) {
	d := delivering(t)
	res, err := d.next([]Item{item("PL-1", "one")})
	require.NoError(t, err)
	finish(t, d.s, d.work(t, res, 0), VerdictPass, StatusClosed)

	again, err := d.next([]Item{item("PL-1", "one")})
	require.NoError(t, err)
	assert.Equal(t, res.Children, again.Children)
	_, err = d.next([]Item{item("PL-2", "two")})
	assert.ErrorContains(t, err, "has passed, so it takes no new item")
	done, err := d.next(nil)
	require.NoError(t, err)
	assert.Contains(t, done.Message, "has passed")
}

// A mission stage may take its input from a pipeline stage. It is made once
// every child passed, and depends on no mission.
func TestNextStages_AStageAfterAPipelineStage(t *testing.T) {
	after := parentTemplate + `  - name: report
    inputs_from: deliver
    archetype: implement
    worker: w
    evaluator: e
    budget: {rounds: 1}
    write_set: ["report.md"]
    success_criteria: ["reported"]
`
	d := startDelivery(t, map[string]string{"child": childTemplate, "parent": after})
	ask := func() (*NextResult, error) {
		return NextStages(d.s, sourcesFor("e"), d.run, NextParams{Stage: "report", Children: d.env}, time.Now())
	}
	_, err := ask()
	assert.ErrorContains(t, err, `stage "report" waits on stage "deliver", which has no runs yet`)

	res, err := d.next([]Item{item("PL-1", "one")})
	require.NoError(t, err)
	child := d.work(t, res, 0)
	_, err = ask()
	assert.ErrorContains(t, err, "ethos pipeline next "+res.Children[0].Run)

	finish(t, d.s, child, VerdictFail, StatusClosed)
	_, err = ask()
	assert.ErrorContains(t, err, "ethos pipeline status "+res.Children[0].Run)
	failed, err := d.next(nil)
	require.NoError(t, err)
	assert.Contains(t, strings.Join(failed.Warnings, "\n"), "ethos pipeline status "+res.Children[0].Run)

	c := *child
	c.MissionID, c.Replaces, c.Status, c.ClosedAt = "m-2099-01-01-001", child.MissionID, StatusOpen, ""
	require.NoError(t, d.s.Create(&c))
	finish(t, d.s, &c, VerdictPass, StatusClosed)
	made, err := ask()
	require.NoError(t, err)
	require.Len(t, made.Missions, 1)
	assert.Empty(t, made.Missions[0].Contract.DependsOn)
}

// A pipeline stage may follow a pipeline stage. It takes no items until every
// child of the one before has passed, and the run passes only after it.
func TestNextStages_APipelineStageAfterAPipelineStage(t *testing.T) {
	then := parentTemplate + "  - name: accept\n    inputs_from: deliver\n    pipeline: child\n"
	for name, tc := range map[string]struct{ stories []Item }{
		"items":        {[]Item{item("PL-9", "story")}},
		"nothing made": {[]Item{}},
	} {
		t.Run(name, func(t *testing.T) {
			d := startDelivery(t, map[string]string{"child": childTemplate, "parent": then})
			accept := func(items []Item) (*NextResult, error) {
				return NextStages(d.s, sourcesFor("e"), d.run,
					NextParams{Stage: "accept", Items: items, Children: d.env}, time.Now())
			}
			_, err := accept(tc.stories)
			require.ErrorContains(t, err, `stage "accept" waits on stage "deliver", which has no runs yet`)

			res, err := NextStages(d.s, sourcesFor("e"), d.run, NextParams{Stage: "deliver",
				Items: []Item{item("PL-1", "one"), item("PL-2", "two")}, Children: d.env}, time.Now())
			require.NoError(t, err)
			finish(t, d.s, d.work(t, res, 0), VerdictPass, StatusClosed)
			_, err = accept(tc.stories)
			require.ErrorContains(t, err, `stage "accept" waits on stage "deliver"`)

			finish(t, d.s, d.work(t, res, 1), VerdictPass, StatusClosed)
			_, err = d.next(nil)
			require.ErrorContains(t, err, `stage "accept" starts runs of pipeline "child"`)
			st, err := d.s.RunStatus(d.run)
			require.NoError(t, err)
			assert.Equal(t, StageReady, st.Stages[2].State)
			assert.NotEqual(t, RunPassed, st.State)

			// Passed or not, the other stage keeps the name in demand.
			_, err = d.next(tc.stories)
			require.ErrorContains(t, err, "name one with stage")
			made, err := accept(tc.stories)
			require.NoError(t, err)
			require.Len(t, made.Children, len(tc.stories))
			if len(tc.stories) > 0 {
				assert.Equal(t, "accept", made.Children[0].Stage)
				st, err = d.s.RunStatus(d.run)
				require.NoError(t, err)
				assert.Equal(t, RunOpen, st.State)
				finish(t, d.s, d.work(t, made, 0), VerdictPass, StatusClosed)
			}
			st, err = d.s.RunStatus(d.run)
			require.NoError(t, err)
			assert.Equal(t, RunPassed, st.Stages[2].State)
			assert.Equal(t, RunPassed, st.State)
		})
	}
}

// Inside {} YAML reads the text after a comma as another variable.
func TestNextStages_RefusesAVariableTheChildDoesNotTake(t *testing.T) {
	d := delivering(t)
	items, err := ParseItems([]byte("- ticket: PL-1\n  vars: {dir: internal/a, internal/b}\n"))
	require.NoError(t, err)
	_, err = d.next(items)
	require.ErrorContains(t, err, `item PL-1: pipeline "child" takes no variable internal/b`)
	assert.Empty(t, d.children(t))
}

// The format a refusal shows must survive a comma in a value.
func TestNextStages_TheShownItemsFormatIsInBlockForm(t *testing.T) {
	d := delivering(t)
	_, err := d.next(nil)
	require.ErrorContains(t, err, "  vars:\n    dir: <dir>\n")
}

// An explicit empty list says nothing was chosen. An empty file says nothing.
func TestNextStages_AnEmptyListPassesAPipelineStage(t *testing.T) {
	d := delivering(t)
	items, err := ParseItems([]byte("[]\n"))
	require.NoError(t, err)

	dry, err := NextStages(d.s, sourcesFor("e"), d.run, NextParams{Items: items, DryRun: true, Children: d.env}, time.Now())
	require.NoError(t, err)
	assert.Contains(t, dry.Message, "would pass")
	r, err := d.s.LoadRun(d.run)
	require.NoError(t, err)
	assert.False(t, r.Stages[1].NoItems, "a dry run records nothing")

	for range 2 {
		res, err := d.next(items)
		require.NoError(t, err)
		assert.Contains(t, res.Message, `stage "deliver" has passed: nothing was chosen`)
	}
	r, err = d.s.LoadRun(d.run)
	require.NoError(t, err)
	assert.True(t, r.Stages[1].NoItems)
	st, err := d.s.RunStatus(d.run)
	require.NoError(t, err)
	assert.Equal(t, RunPassed, st.Stages[1].State)
	assert.True(t, st.Stages[1].NoItems)
	assert.Equal(t, RunPassed, st.State)
	assert.Empty(t, d.children(t))

	_, err = d.next([]Item{item("PL-1", "one")})
	assert.ErrorContains(t, err, "has passed, so it takes no new item")
}

func TestNextStages_AStageWithItemsTakesNoEmptyList(t *testing.T) {
	d := delivering(t)
	_, err := d.next([]Item{item("PL-1", "one")})
	require.NoError(t, err)
	_, err = d.next([]Item{})
	assert.ErrorContains(t, err, `stage "deliver": it has items, so it takes no empty list`)
}

// sideTemplate is parentTemplate plus a mission stage beside deliver.
const sideTemplate = parentTemplate + `  - name: side
    inputs_from: plan
    archetype: implement
    worker: w
    evaluator: e
    budget: {rounds: 1}
    write_set: ["side.md"]
    success_criteria: ["done"]
`

// stuck records an item for dir and leaves it unstarted, with an open mission
// of no run claiming dir.
func stuck(t *testing.T, dir string) delivery {
	t.Helper()
	d := startDelivery(t, map[string]string{"child": childTemplate, "parent": sideTemplate})
	childReservedHook = func() error { return errors.New("stopped") }
	t.Cleanup(func() { childReservedHook = func() error { return nil } })
	_, err := d.next([]Item{item("PL-1", dir)})
	require.Error(t, err)
	childReservedHook = func() error { return nil }

	r, err := d.s.LoadRun(d.run)
	require.NoError(t, err)
	plan, err := d.s.Load(r.Stages[0].Missions[0])
	require.NoError(t, err)
	c := *plan
	c.MissionID, c.Pipeline, c.DependsOn = "m-2099-01-01-001", "", nil
	c.Status, c.ClosedAt, c.WriteSet = StatusOpen, "", []string{dir + "/"}
	require.NoError(t, d.s.Create(&c))
	return d
}

func TestNextStages_AStuckItemDoesNotStopOtherStages(t *testing.T) {
	d := stuck(t, "one")
	res, err := d.next(nil)
	require.ErrorContains(t, err, "item PL-1")
	assert.ErrorContains(t, err, "is not started")
	require.NotNil(t, res)
	require.Len(t, res.Missions, 1)
	assert.Equal(t, "side", res.Missions[0].Stage)
	assert.Empty(t, res.Children)
	assert.NotContains(t, strings.Join(res.Warnings, "\n"), "is not started", "said once, by the error")
}

// With nothing else to name, the failure is the answer.
func TestNextStages_AStuckItemAloneFails(t *testing.T) {
	d := stuck(t, "one")
	_, err := NextStages(d.s, sourcesFor("e"), d.run, NextParams{Stage: "deliver", Children: d.env}, time.Now())
	assert.ErrorContains(t, err, "item PL-1")
}

func TestNextStages_AStuckItemDoesNotStopANewOne(t *testing.T) {
	d := stuck(t, "one")
	res, err := d.next([]Item{item("PL-2", "two")})
	require.ErrorContains(t, err, "item PL-1")
	require.NotNil(t, res)
	require.Len(t, res.Children, 1)
	assert.Equal(t, "PL-2", res.Children[0].Ticket)
	assert.Len(t, d.children(t), 1)
}

// Giving an unstarted item again corrects it.
func TestNextStages_AnUnstartedItemTakesNewVars(t *testing.T) {
	d := stuck(t, "one")
	r, err := d.s.LoadRun(d.run)
	require.NoError(t, err)
	id := r.Stages[1].Items[0].Run

	res, err := d.next([]Item{{Ticket: "PL-1", Vars: map[string]string{"dir": "free"}, Context: "again"}})
	require.NoError(t, err)
	require.Len(t, res.Children, 1)
	assert.Equal(t, id, res.Children[0].Run)
	child, err := d.s.LoadRun(id)
	require.NoError(t, err)
	assert.Equal(t, "free", child.Vars["dir"])
	r, err = d.s.LoadRun(d.run)
	require.NoError(t, err)
	assert.Equal(t, []RunItem{{Ticket: "PL-1", Vars: map[string]string{"dir": "free"}, Context: "again", Run: id, Started: true}},
		r.Stages[1].Items)
}

// laterTemplate is a child with a second stage, so a start has something to say.
const laterTemplate = childTemplate + `  - name: after
    inputs_from: work
    archetype: implement
    worker: w
    evaluator: e
    budget: {rounds: 1}
    write_set: ["held/"]
    success_criteria: ["done"]
`

// claim stores an open mission of no run on files, copied from the parent's
// first.
func (d delivery) claim(t *testing.T, id, files string) {
	t.Helper()
	r, err := d.s.LoadRun(d.run)
	require.NoError(t, err)
	plan, err := d.s.Load(r.Stages[0].Missions[0])
	require.NoError(t, err)
	c := *plan
	c.MissionID, c.Pipeline, c.DependsOn = id, "", nil
	c.Status, c.ClosedAt, c.WriteSet = StatusOpen, "", []string{files}
	require.NoError(t, d.s.Create(&c))
}

func TestNextStages_PassesOnTheNotesOfAChildStart(t *testing.T) {
	for name, dry := range map[string]bool{"start": false, "dry run": true} {
		t.Run(name, func(t *testing.T) {
			d := startDelivery(t, map[string]string{"child": laterTemplate, "parent": parentTemplate})
			d.claim(t, "m-2099-01-01-001", "held/")
			res, err := NextStages(d.s, sourcesFor("e"), d.run,
				NextParams{Items: []Item{item("PL-1", "one")}, DryRun: dry, Children: d.env}, time.Now())
			require.NoError(t, err)
			assert.Contains(t, strings.Join(res.Warnings, "\n"), `item PL-1: stage "after" is not created yet`)
		})
	}
}

// The parent's next finishes a child start, so the child's start must not say
// to abandon what it stored.
func TestNextStages_AChildStartThatStopsPartWay(t *testing.T) {
	d := startDelivery(t, map[string]string{"child": childTemplate + `  - name: also
    archetype: implement
    worker: w
    evaluator: e
    budget: {rounds: 1}
    write_set: ["{dir}-also/"]
    success_criteria: ["done"]
`, "parent": parentTemplate})
	pipelineCheckedHook = func() { d.claim(t, "m-2099-01-01-001", "one-also/") }
	t.Cleanup(func() { pipelineCheckedHook = func() {} })
	_, err := d.next([]Item{item("PL-1", "one")})
	require.ErrorContains(t, err, "run pipeline next again")
	assert.NotContains(t, err.Error(), "abandon")
	pipelineCheckedHook = func() {}

	// An abandoned mission of the stopped start is not taken as the stage's.
	r, err := d.s.LoadRun(d.run)
	require.NoError(t, err)
	id := r.Stages[1].Items[0].Run
	stored, _, err := d.s.missionsOf(id)
	require.NoError(t, err)
	require.Len(t, stored, 1)
	d.s = d.s.WithRepoRoot(t.TempDir()) // abandon needs a repository
	abandon(t, d.s, stored[0])
	held, err := d.s.Load("m-2099-01-01-001")
	require.NoError(t, err)
	abandon(t, d.s, held)

	_, err = d.next(nil)
	require.NoError(t, err)
	child, err := d.s.LoadRun(id)
	require.NoError(t, err)
	assert.NotEqual(t, []string{stored[0].MissionID}, child.Stages[0].Missions)
	st, err := d.s.RunStatus(id)
	require.NoError(t, err)
	assert.Equal(t, RunOpen, st.State)
}

func TestNextStages_NamesTheChildrenStartedBeforeAFailure(t *testing.T) {
	d := delivering(t)
	calls := 0
	childReservedHook = func() error {
		if calls++; calls > 1 {
			return errors.New("stopped")
		}
		return nil
	}
	t.Cleanup(func() { childReservedHook = func() error { return nil } })
	res, err := d.next([]Item{item("PL-1", "one"), item("PL-2", "two")})
	require.ErrorContains(t, err, "item PL-2")
	require.NotNil(t, res)
	require.Len(t, res.Children, 1)
	assert.Equal(t, "PL-1", res.Children[0].Ticket)
}

func TestNextStages_WarnsOnceOfABlockedPipelineStage(t *testing.T) {
	d := startDelivery(t, map[string]string{"child": childTemplate, "parent": sideTemplate})
	res, err := d.next([]Item{item("PL-1", "one")})
	require.NoError(t, err)
	finish(t, d.s, d.work(t, res, 0), VerdictFail, StatusClosed)

	named, err := d.next(nil)
	require.NoError(t, err)
	require.Len(t, named.Missions, 1)
	assert.Equal(t, 1, strings.Count(strings.Join(named.Warnings, "\n"), `stage "deliver" is failed`))
}

// status of a child with no record fails, so it is not what to run.
func TestNextStages_AMissingChildSaysToPublishIt(t *testing.T) {
	d := delivering(t)
	res, err := d.next([]Item{item("PL-1", "one")})
	require.NoError(t, err)
	id := res.Children[0].Run
	require.NoError(t, os.Remove(filepath.Join(d.s.runsDir(), id+".yaml")))

	again, err := d.next(nil)
	require.NoError(t, err)
	warnings := strings.Join(again.Warnings, "\n")
	assert.Contains(t, warnings, "ethos pipeline publish "+id)
	assert.NotContains(t, warnings, "ethos pipeline status "+id)
}

// The damaged file belongs to another run, so the parent's other stages go on.
func TestNextStages_ADamagedChildRecordStopsOnlyItsStage(t *testing.T) {
	d := startDelivery(t, map[string]string{"child": childTemplate, "parent": sideTemplate})
	res, err := d.next([]Item{item("PL-1", "one")})
	require.NoError(t, err)
	id := res.Children[0].Run
	require.NoError(t, os.WriteFile(filepath.Join(d.s.runsDir(), id+".yaml"), []byte("not: [a record"), 0o600))

	st, err := d.s.RunStatus(d.run)
	require.NoError(t, err)
	assert.Equal(t, RunUnknown, st.Stages[1].State)
	assert.Contains(t, strings.Join(st.Problems, "\n"), id)
	side, err := NextStages(d.s, sourcesFor("e"), d.run, NextParams{Stage: "side", Children: d.env}, time.Now())
	require.NoError(t, err)
	require.Len(t, side.Missions, 1)

	named, err := d.next(nil)
	require.NoError(t, err)
	warnings := strings.Join(named.Warnings, "\n")
	assert.Contains(t, warnings, "child run "+id+" cannot be read")
	assert.NotContains(t, warnings, "ethos pipeline publish "+id)
}

// fakeToken is a made-up credential that redaction blanks.
func fakeToken(c string) string { return "ghp_" + strings.Repeat(c, 36) }

func TestNextStages_ChecksItemsAsTheRecordHoldsThem(t *testing.T) {
	d := delivering(t)
	_, err := d.next([]Item{item("/home/alice/x", "one"), item("/home/bob/x", "two")})
	require.ErrorContains(t, err, "items 1 and 2 are the same")
	assert.NotContains(t, err.Error(), "alice")
	assert.Empty(t, d.children(t))
	r, err := d.s.LoadRun(d.run)
	require.NoError(t, err)
	assert.Empty(t, r.Stages[1].Items)
}

func TestNextStages_SaysWhatRedactionRewrote(t *testing.T) {
	for name, dry := range map[string]bool{"start": false, "dry run": true} {
		t.Run(name, func(t *testing.T) {
			d := delivering(t)
			it := item("PL-1", "one")
			it.Context = "use " + fakeToken("a")
			res, err := NextStages(d.s, sourcesFor("e"), d.run,
				NextParams{Items: []Item{it}, DryRun: dry, Children: d.env}, time.Now())
			require.NoError(t, err)
			warnings := strings.Join(res.Warnings, "\n")
			assert.Contains(t, warnings, "item PL-1: redaction rewrote its context")
			assert.NotContains(t, warnings, fakeToken("a"))
		})
	}
}

func TestDecodeRun_RefusesItemsThatCannotBeToldApart(t *testing.T) {
	head := "run: r-1\npipeline: p\ntemplate_hash: h\ncreated_at: \"2026-01-01T00:00:00Z\"\nleader: claude\n" +
		"stages:\n  - name: a\n    missions: [m-2026-01-01-001]\n  - name: b\n    after: a\n    pipeline: c\n    items:\n"
	for name, tc := range map[string]struct{ items, want string }{
		"one ticket": {"      - {ticket: PL-1, run: c-1}\n      - {ticket: PL-1, run: c-2}\n", "two items have ticket PL-1"},
		"one run":    {"      - {ticket: PL-1, run: c-1}\n      - {ticket: PL-2, run: c-1}\n", "two items have run c-1"},
		"no ticket":  {"      - {run: c-1}\n", "has no ticket"},
	} {
		_, err := DecodeRun("r-1", []byte(head+tc.items))
		assert.ErrorContains(t, err, tc.want, name)
	}
}

// twoFirstTemplate is a child with two first stages, so a start can stop with
// one mission stored.
const twoFirstTemplate = childTemplate + `  - name: also
    archetype: implement
    worker: w
    evaluator: e
    budget: {rounds: 1}
    write_set: ["{dir}-also/"]
    success_criteria: ["done"]
`

// stoppedChild records an item for one and stops its child start after the
// first mission, with another mission still claiming the second's files.
func stoppedChild(t *testing.T) (delivery, string) {
	t.Helper()
	d := startDelivery(t, map[string]string{"child": twoFirstTemplate, "parent": parentTemplate})
	pipelineCheckedHook = func() { d.claim(t, "m-2099-01-01-001", "one-also/") }
	t.Cleanup(func() { pipelineCheckedHook = func() {} })
	_, err := d.next([]Item{item("PL-1", "one")})
	require.Error(t, err)
	pipelineCheckedHook = func() {}
	r, err := d.s.LoadRun(d.run)
	require.NoError(t, err)
	return d, r.Stages[1].Items[0].Run
}

func TestNextStages_DoesNotOfferToCorrectABegunItem(t *testing.T) {
	d, _ := stoppedChild(t)
	_, err := d.next(nil)
	require.ErrorContains(t, err, "item PL-1")
	assert.NotContains(t, err.Error(), "give the item again")
}

func TestNextStages_SaysWhatWasNotApplied(t *testing.T) {
	d := delivering(t)
	first, err := d.next([]Item{item("PL-1", "one")})
	require.NoError(t, err)
	id := first.Children[0].Run

	res, err := d.next([]Item{item("PL-1", "two")})
	require.NoError(t, err)
	assert.Contains(t, strings.Join(res.Warnings, "\n"),
		"item PL-1 (run "+id+"): the vars and context given were not applied")

	quiet, err := d.next([]Item{{Ticket: "PL-1"}})
	require.NoError(t, err)
	assert.Empty(t, quiet.Warnings)
}

// A ticket alone changes nothing on an item that has not started either.
func TestNextStages_ATicketAloneKeepsTheRecordedVars(t *testing.T) {
	d := stuck(t, "one")
	_, err := d.next([]Item{{Ticket: "PL-1"}})
	require.ErrorContains(t, err, "write_set conflict")
}

func TestChildrenState_AnUnknownStateIsNotAPass(t *testing.T) {
	passed := ChildStatus{State: RunPassed}
	assert.Equal(t, RunPassed, childrenState([]ChildStatus{passed}))
	for _, state := range []string{StageWaiting, "", "new"} {
		assert.Equal(t, RunUnknown, childrenState([]ChildStatus{passed, {State: state}}), state)
	}
}

// The template changed between the stop and the retry, so the stored mission
// is no stage's: a second one would leave it open beside the run.
func TestNextStages_RefusesToResumeAroundAStoredMission(t *testing.T) {
	d, id := stoppedChild(t)
	d.env.Pipelines = templates(t, map[string]string{
		"child": strings.Replace(twoFirstTemplate, `["{dir}/"]`, `["{dir}/new/"]`, 1), "parent": parentTemplate,
	})
	stored, _, err := d.s.missionsOf(id)
	require.NoError(t, err)
	require.Len(t, stored, 1)
	before, err := d.s.List()
	require.NoError(t, err)

	_, err = d.next(nil)
	require.ErrorContains(t, err, stored[0].MissionID+" matches no stage")
	after, err := d.s.List()
	require.NoError(t, err)
	assert.Equal(t, before, after)
}

// recordedChild starts one child and takes back the parent's mark on it.
func recordedChild(t *testing.T) (delivery, *NextResult) {
	t.Helper()
	d := delivering(t)
	res, err := d.next([]Item{item("PL-1", "one")})
	require.NoError(t, err)
	require.NoError(t, d.s.updateStage(d.run, 1, func(rs *RunStage) { rs.Items[0].Started = false }))
	return d, res
}

func TestNextStages_RefusesAChildRecordOfAnotherRun(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*Run)
		want   string
	}{
		"another parent":   {func(r *Run) { r.ParentRun = "other" }, `parent_run "other"`},
		"another template": {func(r *Run) { r.Pipeline = "elsewhere" }, `pipeline "elsewhere"`},
	} {
		t.Run(name, func(t *testing.T) {
			d, res := recordedChild(t)
			r, err := d.s.LoadRun(res.Children[0].Run)
			require.NoError(t, err)
			tc.change(r)
			require.NoError(t, d.s.writeRun(r))

			_, err = d.next(nil)
			require.ErrorContains(t, err, tc.want)
			assert.ErrorContains(t, err, d.run)
			parent, err := d.s.LoadRun(d.run)
			require.NoError(t, err)
			assert.False(t, parent.Stages[1].Items[0].Started)
		})
	}
}

func TestNextStages_MarksAChildFoundOnAPassedStage(t *testing.T) {
	d, res := recordedChild(t)
	finish(t, d.s, d.work(t, res, 0), VerdictPass, StatusClosed)
	done, err := d.next(nil)
	require.NoError(t, err)
	assert.Contains(t, done.Message, "has passed")
	r, err := d.s.LoadRun(d.run)
	require.NoError(t, err)
	assert.True(t, r.Stages[1].Items[0].Started)
}

func TestNextStages_RefusesToResumeAroundAnUnreadableMission(t *testing.T) {
	d, id := stoppedChild(t)
	stored, _, err := d.s.missionsOf(id)
	require.NoError(t, err)
	require.Len(t, stored, 1)
	path, err := d.s.contractPath(stored[0].MissionID)
	require.NoError(t, err)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, append(data, "bogus: 1\n"...), 0o600))

	_, err = d.next(nil)
	require.ErrorContains(t, err, stored[0].MissionID+" cannot be read")
}

func warningsOf(res *NextResult) string {
	if res == nil {
		return ""
	}
	return strings.Join(res.Warnings, "\n")
}

// A warning made before a refusal is not lost with it.
func TestNextStages_KeepsWarningsOnAFailure(t *testing.T) {
	d := delivering(t)
	childReservedHook = func() error { return errors.New("stopped") }
	t.Cleanup(func() { childReservedHook = func() error { return nil } })
	it := item("PL-1", "one")
	it.Context = "use " + fakeToken("a")
	res, err := d.next([]Item{it})
	require.ErrorContains(t, err, "stopped")
	assert.Contains(t, warningsOf(res), "redaction rewrote its context")
}

// A refusal of the arguments comes before any child is started.
func TestNextStages_RefusesArgumentsBeforeStartingChildren(t *testing.T) {
	d := stuck(t, "one")
	_, err := d.next(nil) // makes side's mission
	require.Error(t, err)
	claimed, err := d.s.Load("m-2099-01-01-001")
	require.NoError(t, err)
	finish(t, d.s, claimed, VerdictPass, StatusClosed)
	words := "more"
	_, err = NextStages(d.s, sourcesFor("e"), d.run,
		NextParams{Context: &words, Children: d.env}, time.Now())
	require.ErrorContains(t, err, "cannot change it")
	assert.Empty(t, d.children(t))
}

func TestNextStages_RefusesMissionArgumentsOnAPassedRun(t *testing.T) {
	d := delivering(t)
	res, err := d.next([]Item{item("PL-1", "one")})
	require.NoError(t, err)
	finish(t, d.s, d.work(t, res, 0), VerdictPass, StatusClosed)
	words := "more"
	_, err = NextStages(d.s, sourcesFor("e"), d.run,
		NextParams{Context: &words, Children: d.env}, time.Now())
	require.ErrorContains(t, err, "takes no context")
}

func TestNextStages_ItemsReportsWhatElseIsWrong(t *testing.T) {
	d := delivering(t)
	res, err := d.next([]Item{item("PL-1", "one")})
	require.NoError(t, err)
	child := res.Children[0].Run
	finish(t, d.s, d.work(t, res, 0), VerdictFail, StatusFailed)

	again, err := d.next([]Item{item("PL-2", "two")})
	require.NoError(t, err)
	assert.Contains(t, warningsOf(again), "child run "+child)
	assert.Contains(t, warningsOf(again), "is failed")
}

func TestNextStages_KeepsTheSplitNoteOfARefusedCall(t *testing.T) {
	d := delivering(t)
	res, err := d.next([]Item{item("PL-1", "one")})
	require.NoError(t, err)
	finish(t, d.s, d.work(t, res, 0), VerdictPass, StatusClosed)
	got, err := NextStages(d.s, sourcesFor("e"), d.run,
		NextParams{WriteSet: []string{"a.md,b.md"}, Children: d.env}, time.Now())
	require.ErrorContains(t, err, "takes no write_set")
	assert.Contains(t, warningsOf(got), "split into 2 entries")
}

// A new item needs the child template to reserve its run ID: without one it is
// not recorded, and the record stays readable.
func TestNextStages_RecordsNoItemWithoutTheChildTemplate(t *testing.T) {
	for name, dry := range map[string]bool{"start": false, "dry run": true} {
		t.Run(name, func(t *testing.T) {
			d := delivering(t)
			d.env.Pipelines = templates(t, map[string]string{"parent": parentTemplate})
			_, err := NextStages(d.s, sourcesFor("e"), d.run,
				NextParams{Items: []Item{item("PL-1", "one")}, DryRun: dry, Children: d.env}, time.Now())
			require.ErrorContains(t, err, `"child"`)
			r, err := d.s.LoadRun(d.run)
			require.NoError(t, err)
			assert.Empty(t, r.Stages[1].Items)
		})
	}
}

// A list given without a stage could be meant for either of two pipeline
// stages, and an empty one would pass the wrong stage for good.
func TestNextStages_ItemsNeedAStageWhenSeveralStartPipelines(t *testing.T) {
	then := parentTemplate + "  - name: accept\n    inputs_from: deliver\n    pipeline: child\n"
	d := startDelivery(t, map[string]string{"child": childTemplate, "parent": then})

	_, err := d.next(nil)
	require.ErrorContains(t, err, `stage "deliver" starts runs of pipeline "child"`)
	assert.ErrorContains(t, err, "with stage deliver")

	for name, items := range map[string][]Item{"empty": {}, "items": {item("PL-1", "one")}} {
		t.Run(name, func(t *testing.T) {
			_, err := d.next(items)
			require.ErrorContains(t, err, "name one with stage; can take items now: deliver")
			r, err := d.s.LoadRun(d.run)
			require.NoError(t, err)
			assert.False(t, r.Stages[1].NoItems)
			assert.Empty(t, r.Stages[1].Items)
		})
	}
}
