package mission

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDispatchSpec_Validate(t *testing.T) {
	ok := DispatchSpec{Worker: "bwk", Evaluator: "djb", WriteSet: []string{"a/"}, Criteria: []string{"c"}}
	require.NoError(t, ok.Validate())

	for name, mut := range map[string]func(*DispatchSpec){
		"worker":    func(d *DispatchSpec) { d.Worker = " " },
		"evaluator": func(d *DispatchSpec) { d.Evaluator = "" },
		"write_set": func(d *DispatchSpec) { d.WriteSet = nil },
		"criteria":  func(d *DispatchSpec) { d.Criteria = nil },
	} {
		t.Run(name, func(t *testing.T) {
			d := ok
			mut(&d)
			err := d.Validate()
			require.Error(t, err)
			assert.Contains(t, err.Error(), name)
		})
	}
}

// The replacement of a stage that claims no files has no write set to give.
func TestDispatchSpec_Validate_ReplacementNeedsNoWriteSet(t *testing.T) {
	d := DispatchSpec{Worker: "bwk", Evaluator: "djb", Criteria: []string{"c"}, Replaces: "m-2026-01-01-001"}
	require.NoError(t, d.Validate())
}

func TestDispatchSpec_Contract(t *testing.T) {
	crit := []string{"one", "two"}
	d := DispatchSpec{
		Leader: "claude", Worker: "bwk", Evaluator: "djb",
		WriteSet: []string{"a/"}, ExtractInto: []string{"b/"}, Criteria: crit,
		Context: "ctx", Type: "design", Ticket: "PL-9", Budget: 4,
	}
	c := d.Contract()
	assert.Equal(t, "claude", c.Leader)
	assert.Equal(t, "bwk", c.Worker)
	assert.Equal(t, "djb", c.Evaluator.Handle)
	assert.Equal(t, []string{"a/"}, c.WriteSet)
	assert.Equal(t, []string{"b/"}, c.ExtractInto)
	assert.Equal(t, crit, c.SuccessCriteria)
	assert.Equal(t, "ctx", c.Context)
	assert.Equal(t, "design", c.Type)
	assert.Equal(t, "PL-9", c.Inputs.Ticket)
	assert.Equal(t, 4, c.Budget.Rounds)
	assert.True(t, c.Budget.ReflectionAfterEach)

	c.SuccessCriteria[0] = "changed"
	assert.Equal(t, "one", crit[0], "the contract must not alias the caller's criteria")
}

// sourcesFor resolves each handle to the canonical test identity. It is
// defined here rather than reusing store_test.go's fake, which is not built
// on Windows, so these files compile there too.
func sourcesFor(handles ...string) HashSources {
	ids := make(map[string]*EvaluatorIdentity, len(handles))
	for _, h := range handles {
		id := seedDjb()
		id.Handle = h
		ids[h] = id
	}
	return newTestSources(ids, nil)
}

func dispatchSpec() DispatchSpec {
	return DispatchSpec{
		Leader: "claude", Worker: "bwk", Evaluator: "djb",
		WriteSet: []string{"a/"}, Criteria: []string{"c"}, Type: DefaultDispatchType, Budget: DefaultDispatchBudget,
	}
}

func TestDispatch_DefaultsType(t *testing.T) {
	s := testStore(t)
	spec := dispatchSpec()
	spec.Type = ""
	got, err := Dispatch(s, sourcesFor("djb"), spec, time.Now())
	require.NoError(t, err)
	assert.Equal(t, DefaultDispatchType, got.Type)
}

// A zero budget is a value, not an omission: the CLI flag and the MCP
// argument apply the default when the caller leaves it out, so a zero that
// reaches Dispatch was asked for and must fail the one-round minimum.
func TestDispatch_ZeroBudgetIsRefused(t *testing.T) {
	s := testStore(t)
	spec := dispatchSpec()
	spec.Budget = 0
	_, err := Dispatch(s, sourcesFor("djb"), spec, time.Now())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "budget.rounds")
	ids, err := s.List()
	require.NoError(t, err)
	assert.Empty(t, ids, "a refused dispatch stores nothing")
}

func TestDispatch_StoresPinnedContract(t *testing.T) {
	s := testStore(t)
	got, err := Dispatch(s, sourcesFor("djb"), dispatchSpec(), time.Now())
	require.NoError(t, err)
	assert.NotEmpty(t, got.MissionID)
	assert.Len(t, got.Evaluator.Hash, 64, "the evaluator must be pinned")

	stored, err := s.Load(got.MissionID)
	require.NoError(t, err)
	assert.Equal(t, got.MissionID, stored.MissionID)
	assert.Equal(t, []string{"a/"}, stored.WriteSet)
}

func TestDispatch_UnknownEvaluatorStoresNothing(t *testing.T) {
	s := testStore(t)
	_, err := Dispatch(s, sourcesFor("someone-else"), dispatchSpec(), time.Now())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "djb")
	ids, err := s.List()
	require.NoError(t, err)
	assert.Empty(t, ids)
}

func TestDispatch_RefusesWriteSetOverlap(t *testing.T) {
	s := testStore(t)
	sources := sourcesFor("djb")
	first, err := Dispatch(s, sources, dispatchSpec(), time.Now())
	require.NoError(t, err)

	_, err = Dispatch(s, sources, dispatchSpec(), time.Now())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "write_set conflict")
	ids, err := s.List()
	require.NoError(t, err)
	assert.Equal(t, []string{first.MissionID}, ids, "the refused dispatch must leave no mission")
}

func TestDispatch_PipelineMustNameARun(t *testing.T) {
	s := testStore(t)
	spec := dispatchSpec()
	spec.Pipeline = "no-such-run"
	_, err := Dispatch(s, sourcesFor("djb"), spec, time.Now())
	require.Error(t, err)
	assert.Contains(t, err.Error(), `pipeline "no-such-run"`)
	assert.Contains(t, err.Error(), "no stored mission carries it")
	ids, lerr := s.List()
	require.NoError(t, lerr)
	assert.Empty(t, ids, "a refused dispatch stores nothing")

	p, contracts := expandedTwoStage(t)
	require.NoError(t, CreatePipelineMissions(s, sourcesFor("e"), p, contracts, time.Now()))
	spec.Pipeline = contracts[0].Pipeline
	spec.WriteSet = []string{"x/a.go"}
	_, err = Dispatch(s, sourcesFor("djb"), spec, time.Now())
	require.NoError(t, err, "a run that exists is joined, and its overlap is exempt")
}

func TestDispatch_DependsOnMustExist(t *testing.T) {
	s := testStore(t)
	first, err := Dispatch(s, sourcesFor("djb"), dispatchSpec(), time.Now())
	require.NoError(t, err)

	spec := dispatchSpec()
	spec.WriteSet = []string{"b/"}
	spec.DependsOn = []string{first.MissionID, "m-2026-01-01-999"}
	_, err = Dispatch(s, sourcesFor("djb"), spec, time.Now())
	require.Error(t, err)
	assert.Contains(t, err.Error(), `depends_on "m-2026-01-01-999"`)
	assert.Contains(t, err.Error(), "no such mission")
	ids, lerr := s.List()
	require.NoError(t, lerr)
	assert.Equal(t, []string{first.MissionID}, ids)

	spec.DependsOn = []string{first.MissionID}
	got, err := Dispatch(s, sourcesFor("djb"), spec, time.Now())
	require.NoError(t, err)
	assert.Equal(t, []string{first.MissionID}, got.DependsOn)
}

func TestQuoteEntries(t *testing.T) {
	assert.Equal(t, `"zz", "space/dir.md"`, QuoteEntries([]string{"zz", "space/dir.md"}))
	assert.Equal(t, "", QuoteEntries(nil))
}

func TestSplitPaths(t *testing.T) {
	entries, notes := SplitPaths("write_set", []string{"a.go b.go", "c.go", "d/,e/"})
	assert.Equal(t, []string{"a.go", "b.go", "c.go", "d/", "e/"}, entries)
	require.Len(t, notes, 2, "one note per value that split, none for c.go")
	assert.Equal(t, `write_set split into 2 entries: "a.go", "b.go"`, notes[0])
	assert.Equal(t, `write_set split into 2 entries: "d/", "e/"`, notes[1])

	entries, notes = SplitPaths("write_set", []string{"a.go", "b.go"})
	assert.Equal(t, []string{"a.go", "b.go"}, entries)
	assert.Empty(t, notes)

	entries, _ = SplitPaths("write_set", []string{" "})
	assert.Equal(t, []string{" "}, entries, "a value naming no path is kept for the contract validator to refuse")

	entries, notes = SplitPaths("write_set", nil)
	assert.Empty(t, entries)
	assert.Empty(t, notes)
}
