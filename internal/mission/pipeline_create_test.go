package mission

import (
	"os"
	"path/filepath"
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

func TestExpandPipeline_InstantiateFailureNamesPipeline(t *testing.T) {
	_, err := ExpandPipeline(twoStagePipeline(), PipelineParams{Worker: "w", Evaluator: "e"}, nil, time.Now())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "pipeline start:")
	assert.Contains(t, err.Error(), "leader is required")
}

func TestExpandPipeline_Overrides(t *testing.T) {
	p := twoStagePipeline()
	p.Stages[0].Context = "own context"
	p.Stages[1].Worker = "stage-default"
	got, err := ExpandPipeline(p, PipelineParams{
		Leader: "claude", Worker: "w", Evaluator: "e",
		StageWorkers:    map[string]string{"b": "bwk"},
		StageEvaluators: map[string]string{"a": "ev-a"},
		Context:         "shared", Ticket: "PL-1", BudgetMinutes: 20,
	}, nil, time.Now())
	require.NoError(t, err)
	assert.Equal(t, "w", got[0].Worker)
	assert.Equal(t, "bwk", got[1].Worker, "an override beats the stage's own worker")
	assert.Equal(t, "ev-a", got[0].Evaluator.Handle)
	assert.Equal(t, "e", got[1].Evaluator.Handle)
	assert.Equal(t, "own context\n\nshared", got[0].Context)
	assert.Equal(t, "shared", got[1].Context, "no blank lines before a context that has no predecessor")
	for _, c := range got {
		assert.Equal(t, "PL-1", c.Inputs.Ticket)
		assert.Equal(t, 20, c.Budget.Minutes)
	}
}

func TestExpandPipeline_OverrideSatisfiesMissingDefault(t *testing.T) {
	_, err := ExpandPipeline(twoStagePipeline(), PipelineParams{
		Leader:          "claude",
		StageWorkers:    map[string]string{"a": "w", "b": "w"},
		StageEvaluators: map[string]string{"a": "e", "b": "e"},
	}, nil, time.Now())
	require.NoError(t, err)
}

func TestExpandPipeline_RefusesBadOverrides(t *testing.T) {
	for name, tc := range map[string]struct {
		params PipelineParams
		want   string
	}{
		"unknown worker stage":    {PipelineParams{StageWorkers: map[string]string{"zzz": "w"}}, `stage_workers: unknown stage "zzz" (stages: a, b)`},
		"unknown evaluator stage": {PipelineParams{StageEvaluators: map[string]string{"zzz": "e"}}, `stage_evaluators: unknown stage "zzz"`},
		"flag spelling":           {PipelineParams{ArgPrefix: "--", StageWorkers: map[string]string{"zzz": "w"}}, `--stage-worker: unknown stage "zzz"`},
		"empty handle":            {PipelineParams{StageWorkers: map[string]string{"a": " "}}, `stage_workers: stage "a" has an empty handle`},
		"negative minutes":        {PipelineParams{BudgetMinutes: -2}, "budget_minutes -2 must be positive"},
		"negative minutes flag":   {PipelineParams{ArgPrefix: "--", BudgetMinutes: -2}, "--budget-minutes -2 must be positive"},
	} {
		t.Run(name, func(t *testing.T) {
			tc.params.Leader, tc.params.Worker, tc.params.Evaluator = "claude", "w", "e"
			_, err := ExpandPipeline(twoStagePipeline(), tc.params, nil, time.Now())
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}

func expandedTwoStage(t *testing.T) (*Pipeline, []*Contract) {
	t.Helper()
	p := twoStagePipeline()
	for i := range p.Stages {
		p.Stages[i].Budget = &Budget{Rounds: 2, ReflectionAfterEach: true}
	}
	contracts, err := ExpandPipeline(p, PipelineParams{Leader: "claude", Worker: "w", Evaluator: "e"}, nil, time.Now())
	require.NoError(t, err)
	return p, contracts
}

func TestCreatePipelineMissions_StoresOnlyStagesThatWaitOnNothing(t *testing.T) {
	s := testStore(t)
	p, contracts := expandedTwoStage(t)
	require.NoError(t, CreatePipelineMissions(s, sourcesFor("e"), p, contracts, time.Now()))

	a, err := s.Load(contracts[0].MissionID)
	require.NoError(t, err)
	assert.Equal(t, contracts[0].Pipeline, a.Pipeline, "the pipeline ID survives ApplyServerFields")
	assert.Empty(t, a.DependsOn)
	ids, err := s.List()
	require.NoError(t, err)
	assert.Equal(t, []string{a.MissionID}, ids, "stage b waits on a")
}

func TestCreatePipelineMissions_UnknownUpstreamStage(t *testing.T) {
	s := testStore(t)
	p, contracts := expandedTwoStage(t)
	p.Stages[1].InputsFrom = "nope"
	err := CreatePipelineMissions(s, sourcesFor("e"), p, contracts, time.Now())
	require.Error(t, err)
	assert.Contains(t, err.Error(), `stage "b" references unknown upstream stage "nope"`)
	ids, lerr := s.List()
	require.NoError(t, lerr)
	assert.Empty(t, ids, "the bad inputs_from is found before stage a is stored")
}

func TestCreatePipelineMissions_UnresolvableEvaluatorNamesStage(t *testing.T) {
	s := testStore(t)
	p, contracts := expandedTwoStage(t)
	err := CreatePipelineMissions(s, sourcesFor("someone-else"), p, contracts, time.Now())
	require.Error(t, err)
	assert.Contains(t, err.Error(), `stage "a"`)
	ids, lerr := s.List()
	require.NoError(t, lerr)
	assert.Empty(t, ids)
}

// storeRival stores an open mission of another run that claims rival's
// write_set.
func storeRival(t *testing.T, s *Store, from *Contract, writeSet []string) {
	t.Helper()
	rival := *from
	rival.Pipeline = "rival-run"
	rival.DependsOn = nil
	rival.WriteSet = writeSet
	require.NoError(t, s.ApplyServerFields(&rival, time.Now(), sourcesFor("e")))
	require.NoError(t, s.Create(&rival))
}

func TestCreatePipelineMissions_WriteSetOverlapNamesStage(t *testing.T) {
	s := testStore(t)
	p, contracts := expandedTwoStage(t)
	// Two stages start creates: a later stage's overlap is only a note.
	p.Stages[1].InputsFrom = ""
	storeRival(t, s, contracts[1], []string{"x/b.go"})
	err := CreatePipelineMissions(s, sourcesFor("e"), p, contracts, time.Now())
	require.Error(t, err)
	assert.Contains(t, err.Error(), `stage "b"`)
	assert.Contains(t, err.Error(), "write_set conflict")
	ids, lerr := s.List()
	require.NoError(t, lerr)
	assert.Len(t, ids, 1, "only the rival is stored; stage b is refused before stage a is")
}

func TestCheckPipelineMissions_ReportsEveryRefusedStage(t *testing.T) {
	s := testStore(t)
	p, contracts := expandedTwoStage(t)
	// Two stages start creates: a later stage's overlap is only a note.
	p.Stages[1].InputsFrom = ""
	storeRival(t, s, contracts[1], []string{"x/a.go", "x/b.go"})
	err := CheckPipelineMissions(s, sourcesFor("e"), p, contracts, time.Now())
	require.Error(t, err)
	assert.Contains(t, err.Error(), `stage "a"`)
	assert.Contains(t, err.Error(), `stage "b"`)
	assert.Contains(t, err.Error(), "2 of 2 stages refused")

	err = CreatePipelineMissions(s, sourcesFor("e"), p, contracts, time.Now())
	require.Error(t, err)
	assert.Contains(t, err.Error(), `stage "a"`)
	assert.Contains(t, err.Error(), `stage "b"`)
	ids, lerr := s.List()
	require.NoError(t, lerr)
	assert.Len(t, ids, 1, "only the rival is stored")
}

// A refusal names the stage. The stand-in ID the check gives the stage was
// never allocated and must not appear.
func TestCheckPipelineMissions_RefusalNamesStageNotStandInID(t *testing.T) {
	s := testStore(t)
	p, contracts := expandedTwoStage(t)
	contracts[0].Worker = "e" // the evaluator: checkSelfVerification refuses
	for name, run := range map[string]func() error{
		"check":  func() error { return CheckPipelineMissions(s, sourcesFor("e"), p, contracts, time.Now()) },
		"create": func() error { return CreatePipelineMissions(s, sourcesFor("e"), p, contracts, time.Now()) },
	} {
		t.Run(name, func(t *testing.T) {
			err := run()
			require.Error(t, err)
			assert.Contains(t, err.Error(), `stage "a"`)
			assert.Contains(t, err.Error(), "cannot also be evaluator")
			assert.NotContains(t, err.Error(), "1970")
		})
	}
}

func TestCheckPipelineMissions_RefusesAnIDAStoredMissionCarries(t *testing.T) {
	s := testStore(t)
	p, contracts := expandedTwoStage(t)
	storeRival(t, s, contracts[1], []string{"elsewhere/"})
	for _, c := range contracts {
		c.Pipeline = "rival-run"
	}
	err := CheckPipelineMissions(s, sourcesFor("e"), p, contracts, time.Now())
	require.Error(t, err)
	assert.Contains(t, err.Error(), `"rival-run" is already the pipeline of a stored mission`)
}

// A reset or restored counter can issue an ID a stored mission already has.
// The check refuses the run before its first create instead of storing the
// earlier stages and failing on the taken one.
func TestCheckPipelineMissions_RefusesACounterThatWillIssueAStoredID(t *testing.T) {
	s := testStore(t)
	p, contracts := expandedTwoStage(t)
	now := time.Now()
	storeRival(t, s, contracts[1], []string{"elsewhere/"}) // takes ...-001 at time.Now
	day := now.UTC().Format(counterDateFormat)
	counter := filepath.Join(s.root, "counters", NamespaceMissions+"-"+day)
	require.NoError(t, writeCounterAtomic(counter, 0), "reset the counter below the stored mission")

	err := CheckPipelineMissions(s, sourcesFor("e"), p, contracts, now)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "m-"+day+"-001")
	assert.Contains(t, err.Error(), "already stored")

	err = CreatePipelineMissions(s, sourcesFor("e"), p, contracts, now)
	require.Error(t, err)
	ids, lerr := s.List()
	require.NoError(t, lerr)
	assert.Len(t, ids, 1, "only the rival is stored; no stage of the run is")
}

// expandedRun expands the two-stage pipeline under the explicit run id.
func expandedRun(t *testing.T, id string) (*Pipeline, []*Contract) {
	t.Helper()
	p := twoStagePipeline()
	for i := range p.Stages {
		p.Stages[i].Budget = &Budget{Rounds: 2, ReflectionAfterEach: true}
	}
	contracts, err := ExpandPipeline(p, PipelineParams{ID: id, Leader: "claude", Worker: "w", Evaluator: "e"}, nil, time.Now())
	require.NoError(t, err)
	return p, contracts
}

// Two instantiations with one explicit run id both pass the pre-create check
// when neither has stored a stage yet. The second must still be refused, by
// the create that admits its first stage, before it stores any stage: the
// write-set scan exempts missions of one run, so admitting it would let two
// runs claim the same files.
func TestCreatePipelineMissions_SecondRunWithSameIDRefusedUnderCreateLock(t *testing.T) {
	s := testStore(t)
	pA, a := expandedRun(t, "shared-run")
	pB, b := expandedRun(t, "shared-run")

	var rival error
	ran := false
	pipelineCheckedHook = func() {
		if ran {
			return
		}
		ran = true
		// Run B has passed its check; run A now stores its stages.
		rival = CreatePipelineMissions(s, sourcesFor("e"), pA, a, time.Now())
	}
	t.Cleanup(func() { pipelineCheckedHook = func() {} })

	err := CreatePipelineMissions(s, sourcesFor("e"), pB, b, time.Now())
	require.NoError(t, rival, "run A is the first to store a stage")
	require.Error(t, err, "run B passed its check before A stored, but must be refused at create")
	assert.Contains(t, err.Error(), `"shared-run" is already the pipeline of a stored mission`)
	ids, lerr := s.List()
	require.NoError(t, lerr)
	assert.Len(t, ids, 1, "only run A's first stage is stored")
}

func TestCheckPipelineMissions_StoresNothingAndBurnsNoID(t *testing.T) {
	s := testStore(t)
	p, contracts := expandedTwoStage(t)
	require.NoError(t, CheckPipelineMissions(s, sourcesFor("e"), p, contracts, time.Now()))
	ids, err := s.List()
	require.NoError(t, err)
	assert.Empty(t, ids)
	assert.Equal(t, "m-placeholder-001", contracts[0].MissionID, "the caller's contracts are not modified")
	assert.Equal(t, []string{"m-placeholder-001"}, contracts[1].DependsOn)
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

	assert.Empty(t, WriteSetNotes(stages, []*Contract{nil}), "a nil contract is skipped")
	assert.Empty(t, WriteSetNotes(nil, grew), "a contract with no stage is skipped")
}

// A name that is not a slug must be refused before any path is built: the
// canary file sits where "../x" would resolve from the store dir.
func TestStores_RefuseTraversalNames(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "pipelines"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(root, "archetypes"), 0o755))
	canary := "name: canary\ndescription: outside the store\nstages:\n  - name: s\n    archetype: implement\n"
	require.NoError(t, os.WriteFile(filepath.Join(root, "canary.yaml"), []byte(canary), 0o644))

	ps := NewPipelineStore(root, "")
	as := NewArchetypeStore(root, "")
	for _, name := range []string{"../canary", "../../" + filepath.Base(root) + "/canary", "a/b", `a\b`, "", "Upper", ".hidden"} {
		_, err := ps.Load(name)
		require.Error(t, err, "pipeline Load(%q)", name)
		assert.False(t, exists(t, ps, name), "pipeline Exists(%q)", name)
		_, err = as.Load(name)
		require.Error(t, err, "archetype Load(%q)", name)
		_, _, err = as.LoadLayer(name)
		require.Error(t, err, "archetype LoadLayer(%q)", name)
		assert.False(t, exists(t, as, name), "archetype Exists(%q)", name)
	}
}

func TestDispatchSpec_ValidateRejectsTraversalType(t *testing.T) {
	d := DispatchSpec{Worker: "w", Evaluator: "e", WriteSet: []string{"a/"}, Criteria: []string{"c"}, Type: "../../tmp/x"}
	err := d.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "type")
	d.Type = "implement"
	require.NoError(t, d.Validate())
	d.Type = ""
	require.NoError(t, d.Validate(), "an empty type means the default")
}
