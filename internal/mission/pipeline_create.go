package mission

import (
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"
)

// PipelineParams are the caller's inputs to instantiating a pipeline.
type PipelineParams struct {
	Leader    string
	Worker    string // default worker; Stage.Worker overrides
	Evaluator string // default evaluator; Stage.Evaluator overrides
	ID        string // pipeline ID; generated when empty
	Vars      map[string]string

	// Team fills the roles stages name. A stage's handle is, in this order:
	// its StageWorkers or StageEvaluators entry, its own handle, Worker or
	// Evaluator above, the member of Team that holds its role.
	Team TeamBinding

	// Exists reports whether a handle is an identity, and is asked of every
	// handle a role gives. Nil asks nothing.
	Exists func(handle string) bool

	// StageWorkers and StageEvaluators map a stage name to the handle that
	// stage uses. A name that is not a stage of the pipeline is an error.
	StageWorkers    map[string]string
	StageEvaluators map[string]string

	// Context, Ticket and BudgetMinutes apply to every stage. Context is
	// appended, after a blank line, to the stage's own context. Zero
	// BudgetMinutes leaves the stage's budget as it is.
	Context       string
	Ticket        string
	BudgetMinutes int

	// ArgPrefix is "--" when the inputs came from CLI flags and "" when
	// they came from MCP arguments. It only shapes error text.
	ArgPrefix string
}

// ExpandPipeline checks that every stage resolves a worker and an
// evaluator, then expands p into one unsaved contract per stage. Nothing
// is stored, so a failure here leaves no mission behind. The checks run
// first so the caller gets one clear error instead of a per-stage
// validation failure from deep inside Instantiate.
func ExpandPipeline(p *Pipeline, params PipelineParams, as *ArchetypeStore, now time.Time) ([]*Contract, error) {
	if err := CheckPipelineID(params.ArgPrefix, params.ID); err != nil {
		return nil, err
	}
	if err := checkOverrides(p, params); err != nil {
		return nil, err
	}
	resolved, err := resolveStages(p, params)
	if err != nil {
		return nil, err
	}
	contracts, err := Instantiate(resolved, InstantiateOptions{
		PipelineID: params.ID,
		Vars:       params.Vars,
		Leader:     params.Leader,
		Evaluator:  params.Evaluator,
		Worker:     params.Worker,
		Now:        now,
		Archetypes: as,
	})
	if err != nil {
		return nil, fmt.Errorf("pipeline start: %w", err)
	}
	for i, c := range contracts {
		if p.Stages[i].Pipeline != "" {
			continue
		}
		if params.Context != "" {
			if c.Context != "" {
				c.Context += "\n\n"
			}
			c.Context += params.Context
		}
		if params.Ticket != "" {
			c.Inputs.Ticket = params.Ticket
		}
		if params.BudgetMinutes > 0 {
			c.Budget.Minutes = params.BudgetMinutes
		}
	}
	return contracts, nil
}

// CheckGiven refuses a worker or evaluator the caller gave and left blank:
// ignoring it would let a role fill the handle the caller meant to set. arg
// is the argument as the caller spells it.
func CheckGiven(arg, handle string) error {
	if strings.TrimSpace(handle) == "" {
		return fmt.Errorf("%s is empty; name an identity or leave it out", arg)
	}
	return nil
}

// checkOverrides refuses an override that names no stage of p, an empty
// handle, and a negative time box, each in the caller's own words.
func checkOverrides(p *Pipeline, params PipelineParams) error {
	names := make([]string, len(p.Stages))
	known := make(map[string]bool, len(p.Stages))
	for i, s := range p.Stages {
		names[i] = s.Name
		known[s.Name] = true
	}
	for _, o := range []struct {
		label   string
		handles map[string]string
	}{
		{argName(params.ArgPrefix, "stage_workers", "stage-worker"), params.StageWorkers},
		{argName(params.ArgPrefix, "stage_evaluators", "stage-evaluator"), params.StageEvaluators},
	} {
		stages := make([]string, 0, len(o.handles))
		for stage := range o.handles {
			stages = append(stages, stage)
		}
		sort.Strings(stages)
		for _, stage := range stages {
			if i := stageIndex(p, stage); i >= 0 && p.Stages[i].Pipeline != "" {
				return fmt.Errorf("pipeline %q: %s: stage %q starts pipelines and has no mission",
					p.Name, o.label, stage)
			}
			if !known[stage] {
				return fmt.Errorf("pipeline %q: %s: unknown stage %q (stages: %s)",
					p.Name, o.label, stage, strings.Join(names, ", "))
			}
			if strings.TrimSpace(o.handles[stage]) == "" {
				return fmt.Errorf("pipeline %q: %s: stage %q has an empty handle", p.Name, o.label, stage)
			}
		}
	}
	if params.BudgetMinutes < 0 {
		return fmt.Errorf("pipeline %q: %s %d must be positive", p.Name,
			argName(params.ArgPrefix, "budget_minutes", "budget-minutes"), params.BudgetMinutes)
	}
	return nil
}

// argName is an argument's name as the caller spells it: the flag under a
// "--" prefix, the MCP argument otherwise.
func argName(prefix, mcp, flag string) string {
	if prefix == "--" {
		return prefix + flag
	}
	return mcp
}

// CheckPipelineID refuses a caller-supplied pipeline ID that is not a slug.
// An empty id is fine: one is generated. prefix is PipelineParams.ArgPrefix.
// The CLI calls it before parsing --var so the id error comes first.
func CheckPipelineID(prefix, id string) error {
	if id != "" && !PipelineIDValid(id) {
		return fmt.Errorf("%sid %q: must match ^[a-z0-9][a-z0-9-]*$ (max 128 chars)", prefix, id)
	}
	return nil
}

// CheckPipelineMissions runs, for every stage, the checks Store.Create runs
// before it writes: evaluator resolution, contract validation, archetype
// constraints, self-verification, the write-set overlap scan against the
// missions already open, and the redaction of the record. It also checks
// that the day's ID counter has an ID for every stage, and that no stored
// mission already carries the run's pipeline ID. Nothing is stored and no
// mission ID is allocated. Every stage that fails is reported, by name.
// Stages of one run never conflict with each other, because they share the
// pipeline ID.
//
// After it passes, only a mission another process stores in the meantime, or
// an I/O failure, can make CreatePipelineMissions stop part way.
func CheckPipelineMissions(ms *Store, sources HashSources, p *Pipeline, contracts []*Contract, now time.Time) error {
	if err := sources.Validate(); err != nil {
		return fmt.Errorf("pipeline start: %w", err)
	}
	issued, err := PeekIDsAt(ms.root, NamespaceMissions, len(contracts), now)
	if err != nil {
		return fmt.Errorf("pipeline start: %d stages need %d mission IDs: %w", len(contracts), len(contracts), err)
	}
	stored, runs, err := ms.stored()
	if err != nil {
		return fmt.Errorf("pipeline start: %w", err)
	}
	// A reset or restored counter can issue an ID a stored mission has;
	// Create would refuse that stage after the earlier ones were stored.
	for _, id := range issued {
		if stored[id] {
			return fmt.Errorf("pipeline start: the ID counter will issue %s, which is already stored; "+
				"nothing created (the counter is behind the stored missions)", id)
		}
	}
	if len(contracts) > 0 && contracts[0].Pipeline != "" && runs[contracts[0].Pipeline] {
		return fmt.Errorf("pipeline start: %w", runIDUsedError(contracts[0].Pipeline))
	}
	// Stand-in IDs make each contract well-formed without drawing from the
	// counter. They never reach the caller: stageRefusal names the stage.
	standIn := make([]string, len(contracts))
	for i := range contracts {
		standIn[i] = fmt.Sprintf("m-1970-01-01-%03d", i+1)
	}
	var refused []string
	for i, c := range contracts {
		if p.Stages[i].Pipeline != "" {
			continue
		}
		// A later stage is made when it is ready, so its overlap is only a
		// note (overlapNotes).
		err := checkStage(ms, sources, p, i, c, standIn, p.Stages[i].InputsFrom == "")
		if err != nil {
			refused = append(refused, stageRefusal(p.Stages[i].Name, standIn[i], err))
		}
	}
	switch len(refused) {
	case 0:
		return nil
	case 1:
		return fmt.Errorf("pipeline start: %s", refused[0])
	}
	return fmt.Errorf("pipeline start: %d of %d stages refused, nothing created:\n  - %s",
		len(refused), len(contracts), strings.Join(refused, "\n  - "))
}

// stored returns the IDs of the stored missions and the pipeline IDs they
// carry, whatever their status. A mission that cannot be loaded in full still
// counts by what its file claims; one that cannot be read at all is skipped,
// as the write-set scan skips it.
func (s *Store) stored() (ids, pipelines map[string]bool, err error) {
	all, err := s.List()
	if err != nil {
		return nil, nil, fmt.Errorf("listing missions: %w", err)
	}
	ids = make(map[string]bool, len(all))
	pipelines = make(map[string]bool)
	for _, id := range all {
		ids[id] = true
		c, err := s.Load(id)
		if err != nil {
			if c, err = s.loadClaim(id); err != nil {
				continue
			}
		}
		if c.Pipeline != "" {
			pipelines[c.Pipeline] = true
		}
	}
	return ids, pipelines, nil
}

// checkStage runs the store's create checks on stage i's contract as it would
// be stored, with the stand-in IDs.
func checkStage(ms *Store, sources HashSources, p *Pipeline, i int, c *Contract, standIn []string, overlap bool) error {
	staged := *c
	staged.MissionID = standIn[i]
	var err error
	if staged.DependsOn, err = upstreamOf(p, i, standIn); err != nil {
		return err
	}
	if staged.Evaluator.Hash, err = pinEvaluator(staged.Evaluator.Handle, sources); err != nil {
		return err
	}
	return ms.checkCreate(&staged, overlap)
}

// stageRefusal renders a refusal of stage name, with the stage's stand-in ID
// replaced by words: the ID was never allocated and means nothing to the
// caller.
func stageRefusal(name, standIn string, err error) string {
	msg := err.Error()
	for _, r := range []struct{ from, to string }{
		{fmt.Sprintf("mission %q", standIn), "the stage"},
		{"writing contract " + standIn, "writing the contract"},
		{standIn, "the stage"},
	} {
		msg = strings.ReplaceAll(msg, r.from, r.to)
	}
	return fmt.Sprintf("stage %q: %s", name, msg)
}

// pipelineCheckedHook runs between CheckPipelineMissions and the first create.
// It is a test seam: a test stores a rival run there, deterministically
// reproducing the window another process has in production. The zero value is
// a no-op.
var pipelineCheckedHook = func() {}

// CreatePipelineMissions stores, of the contracts ExpandPipeline returned,
// those of the stages with no inputs_from, in stage order, through the same
// create path as `mission create`: evaluator pinning, write-set overlap and
// archetype checks run per stage. A later stage's mission is made by NextStages
// once the stage it waits on has passed.
//
// CheckPipelineMissions runs first, for every stage, so a stage the store
// would refuse leaves nothing behind. Store.Create still runs its own checks
// and has the last word; only a mission stored by someone else between the
// two, or an I/O failure, can make a later stage fail after earlier ones were
// stored.
func CreatePipelineMissions(ms *Store, sources HashSources, p *Pipeline, contracts []*Contract, now time.Time) error {
	if err := CheckPipelineMissions(ms, sources, p, contracts, now); err != nil {
		return err
	}
	pipelineCheckedHook()
	create := ms.CreateFirstStage
	for i, c := range contracts {
		if p.Stages[i].InputsFrom != "" {
			continue
		}
		// ApplyServerFields overwrites MissionID, timestamps and hash, and
		// does not set Pipeline, so carry it across.
		pipeline := c.Pipeline
		if err := ms.ApplyServerFields(c, now, sources); err != nil {
			return fmt.Errorf("pipeline start: stage %q: %w", p.Stages[i].Name, err)
		}
		c.Pipeline = pipeline
		c.DependsOn = nil

		if err := create(c); err != nil {
			return fmt.Errorf("pipeline start: stage %q (mission %s): %w",
				p.Stages[i].Name, c.MissionID, err)
		}
		create = ms.Create
	}
	return nil
}

// stageIndex returns the index of the stage of p called name, or -1.
func stageIndex(p *Pipeline, name string) int {
	return slices.IndexFunc(p.Stages, func(s Stage) bool { return s.Name == name })
}

// upstreamOf returns the mission ID stage i waits on: the ID in ids of the
// earlier stage its inputs_from names. ids holds the IDs of stages 0..i-1. A
// stage with no inputs_from waits on nothing.
func upstreamOf(p *Pipeline, i int, ids []string) ([]string, error) {
	from := p.Stages[i].InputsFrom
	if from == "" {
		return nil, nil
	}
	for j := 0; j < i; j++ {
		if p.Stages[j].Name == from && p.Stages[j].Pipeline != "" {
			return nil, nil
		}
		if p.Stages[j].Name == from {
			return []string{ids[j]}, nil
		}
	}
	return nil, fmt.Errorf("pipeline start: stage %q references unknown upstream stage %q via inputs_from",
		p.Stages[i].Name, from)
}

// UnusedVarNotes names each variable that no stage of p takes. Start does
// not record such a variable: no contract holds its value.
func UnusedVarNotes(p *Pipeline, vars map[string]string) []string {
	used := usedVars(p, vars)
	var notes []string
	for _, k := range slices.Sorted(maps.Keys(vars)) {
		if _, ok := used[k]; !ok {
			notes = append(notes, fmt.Sprintf(
				"pipeline start: variable %q is used by no stage, so it is not recorded", k))
		}
	}
	return notes
}

// UntakenSettingNotes says, for each stage of p that starts pipelines, which
// of the settings given to start its child runs do not take.
func UntakenSettingNotes(p *Pipeline, worker, evaluator string, budgetMinutes int) []string {
	var given []string
	if budgetMinutes != 0 {
		given = append(given, "budget")
	}
	if worker != "" {
		given = append(given, "worker")
	}
	if evaluator != "" {
		given = append(given, "evaluator")
	}
	if len(given) == 0 {
		return nil
	}
	var notes []string
	for _, stage := range p.Stages {
		if stage.Pipeline != "" {
			notes = append(notes, fmt.Sprintf(
				"pipeline start: stage %q: its child runs of %s do not take the %s given here",
				stage.Name, stage.Pipeline, strings.Join(given, ", ")))
		}
	}
	return notes
}

// usedVars returns the variables some stage of p takes.
func usedVars(p *Pipeline, vars map[string]string) map[string]string {
	used := map[string]string{}
	for _, stage := range p.Stages {
		texts := append(append([]string{stage.Context}, stage.WriteSet...), stage.SuccessCriteria...)
		for _, text := range texts {
			for _, k := range templateKeys(text) {
				if v, ok := vars[k]; ok {
					used[k] = v
				}
			}
		}
	}
	return used
}

// WriteSetNotes names every stage whose write_set grew during template
// expansion, which happens when a var value holds several paths
// (ethos-t2lb).
//
// Splitting is what makes a multi-path var work, but it also widens the
// claim: a stray space in `--var target="zz space/dir.md"` turns one
// intended file into two entries, one of them a whole-tree claim on `zz`
// that admission control enforces against every other mission. The
// start summary shows mission IDs, not paths, so without a note the
// leader has no way to see it.
//
// A SHRINK is reported too, in its own words. Expansion refuses an entry
// that names no path, so a shorter list should be unreachable -- but
// "should be unreachable" is exactly what the silent-omission bug relied
// on (Bugbot on PR #415), and a count that drops without a word is how a
// narrowed write_set ships unnoticed.
func WriteSetNotes(stages []Stage, contracts []*Contract) []string {
	var notes []string
	for i, c := range contracts {
		if i >= len(stages) || c == nil {
			continue
		}
		before, after := len(stages[i].WriteSet), len(c.WriteSet)
		switch {
		case after > before:
			notes = append(notes, fmt.Sprintf(
				"pipeline start: stage %q write_set expanded to %d entries: %s",
				stages[i].Name, after, QuoteEntries(c.WriteSet)))
		case after < before:
			notes = append(notes, fmt.Sprintf(
				"pipeline start: stage %q write_set SHRANK from %d to %d entries: %s — "+
					"an entry named no path; report this, the contract claims less than the pipeline declares",
				stages[i].Name, before, after, QuoteEntries(c.WriteSet)))
		}
	}
	return notes
}
