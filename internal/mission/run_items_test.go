package mission

import (
	"os"
	"path/filepath"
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
