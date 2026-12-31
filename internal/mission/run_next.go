package mission

import (
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/punt-labs/ethos/v4/internal/audit"
)

// NextParams is what a caller of next may give. A nil or empty field leaves the
// plan as it is. WriteSet and Criteria replace the plan's; Context is added
// after it.
type NextParams struct {
	Stage             string
	WriteSet          []string // non-nil and empty is a refusal
	Criteria          []string // non-nil and empty is a refusal
	Context           *string
	Worker, Evaluator *string
	BudgetMinutes     *int
	DryRun            bool
	// ArgPrefix is "--" for the command and empty for the tool.
	ArgPrefix string
}

// NextMission is a stage's mission: one next made, or one already open.
type NextMission struct {
	Stage    string
	Contract *Contract
	Existing bool
}

// NextResult is what NextStages did.
type NextResult struct {
	Run      *Run
	Missions []NextMission // in run order
	// Message is set when there is no mission to name: the run has passed.
	Message string
	// Warnings says what next read differently from how it was given.
	Warnings []string
}

// NextStages creates the mission of every stage of run id that is ready, or of
// p.Stage alone, from the plan in the run's record. With none ready it returns
// the open ones. When a stage fails after others were made, the result holds
// those and the error says why the next one was not.
func NextStages(ms *Store, sources HashSources, id string, p NextParams, now time.Time) (*NextResult, error) {
	res, err := ms.nextStages(sources, id, p, now)
	if err != nil {
		if res == nil || len(res.Missions) == 0 {
			res = nil
		}
		return res, fmt.Errorf("pipeline next: %w", err)
	}
	return res, nil
}

func (s *Store) nextStages(sources HashSources, id string, p NextParams, now time.Time) (res *NextResult, err error) {
	if err := p.check(); err != nil {
		return nil, err
	}
	var notes []string
	if p.WriteSet != nil {
		p.WriteSet, notes = SplitPaths(argName(p.ArgPrefix, "write_set", "write-set"), p.WriteSet)
	}
	// LoadRun first, so that an unknown run takes no lock.
	r, err := s.LoadRun(id)
	if err != nil {
		return nil, err
	}
	names := make([]string, len(r.Stages))
	for i, stage := range r.Stages {
		names[i] = stage.Name
	}
	if p.Stage != "" && !slices.Contains(names, p.Stage) {
		return nil, fmt.Errorf("run %q: unknown stage %q (stages: %s)", id, p.Stage, strings.Join(names, ", "))
	}
	// The next lock serializes calls of next. It is not the record's lock:
	// that one is taken by a close that holds a mission's lock, so no create
	// may run under it.
	err = s.withRunFileLock("pipeline-next", ".next", id, func() error {
		res, err = s.nextLocked(sources, id, p, now)
		if res != nil {
			res.Warnings = append(res.Warnings, notes...)
		}
		return err
	})
	return res, err
}

func (s *Store) nextLocked(sources HashSources, id string, p NextParams, now time.Time) (*NextResult, error) {
	st, err := s.RunStatus(id)
	if err != nil {
		return nil, err
	}
	res := &NextResult{Run: &st.Run}
	var ready, open []int
	for i, stage := range st.Stages {
		if p.Stage != "" && stage.Name != p.Stage {
			continue
		}
		switch stage.State {
		case StageReady:
			ready = append(ready, i)
		case RunOpen:
			open = append(open, i)
		}
	}
	args := p.given()
	switch {
	case len(ready) > 1 && len(args) > 0:
		names := make([]string, len(ready))
		for n, i := range ready {
			names[n] = st.Stages[i].Name
		}
		return nil, fmt.Errorf("several stages are ready, and %s is for one of them; name one with %s: %s",
			strings.Join(args, ", "), argName(p.ArgPrefix, "stage", "stage"), strings.Join(names, ", "))
	case len(ready) > 0:
		for _, i := range ready {
			m, err := s.stageMission(sources, st, i, p, now, len(res.Missions))
			if err != nil {
				return res, fmt.Errorf("stage %q: %w", st.Stages[i].Name, err)
			}
			res.Missions = append(res.Missions, m)
		}
	case len(open) > 0:
		for _, i := range open {
			stage := st.Stages[i]
			if len(args) > 0 {
				return nil, fmt.Errorf("stage %q already has mission %s, which is open; %s cannot change it",
					stage.Name, stage.Mission, strings.Join(args, ", "))
			}
			c, err := s.Load(stage.Mission)
			if err != nil {
				return nil, fmt.Errorf("stage %q: %w", stage.Name, err)
			}
			res.Missions = append(res.Missions, NextMission{Stage: stage.Name, Contract: c, Existing: true})
		}
	default:
		if res.Message, err = s.nothingReady(st, p.Stage); err != nil {
			return nil, err
		}
	}
	return res, nil
}

// nothingReady says that the run, or stage, has passed, or returns why no
// stage can be given a mission.
func (s *Store) nothingReady(st *RunStatus, stage string) (string, error) {
	for _, stg := range st.Stages {
		if stage != "" && stg.Name != stage {
			continue
		}
		switch stg.State {
		case RunFailed, RunAbandoned:
			c, err := s.Load(stg.Mission)
			if err != nil {
				return "", fmt.Errorf("stage %q is %s: loading mission %s: %w", stg.Name, stg.State, stg.Mission, err)
			}
			return "", fmt.Errorf("nothing is ready: stage %q (mission %s) is %s; replace it with:\n%s",
				stg.Name, stg.Mission, stg.State, replacementCommand(st.ID, c))
		case RunUnknown:
			return "", fmt.Errorf("nothing is ready: stage %q is unknown: mission %s is not in this copy; fetch it",
				stg.Name, stg.Mission)
		case StageWaiting:
			if stage != "" {
				return "", fmt.Errorf("stage %q waits on stage %q, which has not passed", stg.Name, stg.After)
			}
		}
	}
	if stage != "" {
		return "", fmt.Errorf("stage %q has passed", stage)
	}
	if st.State != RunPassed {
		return "", fmt.Errorf("nothing is ready: run %q is %s", st.ID, st.State)
	}
	message := fmt.Sprintf("run %s has passed: every stage has passed", st.ID)
	for _, m := range st.OtherMissions {
		if m.State == RunOpen {
			message += fmt.Sprintf("; mission %s is still open", m.Mission)
		}
	}
	return message, nil
}

// maxPrintedContext is the longest context the replacement command repeats. A
// longer one is pointed at, so the command stays short enough to copy.
const maxPrintedContext = 300

// replacementCommand is the shell command that dispatches c's replacement in
// run, on c's terms.
func replacementCommand(run string, c *Contract) string {
	words := []string{"ethos", "mission", "dispatch"}
	add := func(flag, value string) {
		if value != "" {
			words = append(words, flag, audit.ShellQuote(value))
		}
	}
	add("--pipeline", run)
	add("--replaces", c.MissionID)
	add("--type", c.Type)
	add("--worker", c.Worker)
	add("--evaluator", c.Evaluator.Handle)
	add("--write-set", strings.Join(c.WriteSet, ","))
	add("--extract-into", strings.Join(c.ExtractInto, ","))
	for _, criterion := range c.SuccessCriteria {
		add("--criteria", criterion)
	}
	for _, id := range c.DependsOn {
		add("--depends-on", id)
	}
	add("--ticket", c.Inputs.Ticket)
	context := c.Context
	if len(context) > maxPrintedContext {
		context = fmt.Sprintf("Read the context of mission %s first: ethos mission show %s", c.MissionID, c.MissionID)
	}
	add("--context", context)
	add("--budget", strconv.Itoa(c.Budget.Rounds))
	if c.Budget.Minutes > 0 {
		add("--budget-minutes", strconv.Itoa(c.Budget.Minutes))
	}
	return strings.Join(words, " ")
}

// stageMission creates the mission of the ready stage i, or in a dry run
// describes it. n counts the missions before it, for a dry run's stand-in ID.
func (s *Store) stageMission(sources HashSources, st *RunStatus, i int, p NextParams, now time.Time, n int) (NextMission, error) {
	stage := st.Run.Stages[i]
	out := NextMission{Stage: stage.Name}
	upstream := decider(st, stage.After)
	if stage.Creating != "" {
		// An earlier call reserved this ID and stopped before recording it.
		c, err := s.Load(stage.Creating)
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			return out, fmt.Errorf("mission %s, which this run reserved for it: %w", stage.Creating, err)
		case c.Pipeline != st.ID:
			return out, fmt.Errorf("mission %s, which run %q reserved for it, belongs to run %q; "+
				"repair the run record before going on", stage.Creating, st.ID, c.Pipeline)
		default:
			if args := p.given(); len(args) > 0 {
				return out, fmt.Errorf("mission %s is already made; %s cannot change it",
					c.MissionID, strings.Join(args, ", "))
			}
			out.Contract, out.Existing = c, true
			if p.DryRun {
				return out, nil
			}
			return out, s.recordStageMission(st.ID, i, c.MissionID)
		}
	}
	plan := p.apply(*stage.Plan)
	c := planned(&st.Run, plan, upstream)
	out.Contract = c
	if p.DryRun {
		return out, s.checkPlanned(sources, c, fmt.Sprintf("m-1970-01-01-%03d", n+1), now)
	}
	if err := s.ApplyServerFields(c, now, sources); err != nil {
		return out, err
	}
	if stage.Creating != "" {
		c.MissionID = stage.Creating
	}
	// Refused here, nothing is written to the record.
	if err := s.CheckCreate(c); err != nil {
		return out, err
	}
	// The plan is saved as changed, so a call that stops here loses nothing.
	err := s.updateStage(st.ID, i, func(rs *RunStage) { rs.Creating, rs.Plan = c.MissionID, &plan })
	if err != nil {
		return out, fmt.Errorf("reserving mission %s: %w", c.MissionID, err)
	}
	if err := nextReservedHook(); err != nil {
		return out, err
	}
	if err := s.Create(c); err != nil {
		return out, fmt.Errorf("mission %s: %w", c.MissionID, err)
	}
	return out, s.recordStageMission(st.ID, i, c.MissionID)
}

// checkPlanned runs the create checks on c, as a dry run.
func (s *Store) checkPlanned(sources HashSources, c *Contract, id string, now time.Time) error {
	hash, err := pinEvaluator(c.Evaluator.Handle, sources)
	if err != nil {
		return err
	}
	at := now.UTC().Format(time.RFC3339)
	c.MissionID, c.Status, c.CreatedAt, c.UpdatedAt = id, StatusOpen, at, at
	c.Evaluator.Hash, c.Evaluator.PinnedAt = hash, at
	return s.CheckCreate(c)
}

func (s *Store) recordStageMission(run string, i int, id string) error {
	err := s.updateStage(run, i, func(rs *RunStage) {
		rs.Missions, rs.Plan, rs.Creating = []string{id}, nil, ""
	})
	if err != nil {
		return fmt.Errorf("recording mission %s: %w", id, err)
	}
	return nil
}

// updateStage changes stage i of run's record under the record's lock, which
// it holds for this write alone.
func (s *Store) updateStage(run string, i int, change func(*RunStage)) error {
	return s.withRunLock(run, func() error {
		r, err := s.LoadRun(run)
		if err != nil {
			return err
		}
		if i >= len(r.Stages) {
			return fmt.Errorf("run %q: its record no longer has stage %d", run, i+1)
		}
		change(&r.Stages[i])
		r.Revision++
		return s.writeRun(r)
	})
}

// decider is the mission that decides the state of the stage called name: its
// own, or the replacement that stands in for it.
func decider(st *RunStatus, name string) string {
	for _, stage := range st.Stages {
		if stage.Name == name {
			return stage.Mission
		}
	}
	return ""
}

// given names the arguments of p that are set, as the caller spells them.
func (p NextParams) given() []string {
	var out []string
	for _, a := range []struct {
		set       bool
		arg, flag string
	}{
		{p.WriteSet != nil, "write_set", "write-set"},
		{p.Criteria != nil, "criteria", "criteria"},
		{p.Context != nil, "context", "context"},
		{p.Worker != nil, "worker", "worker"},
		{p.Evaluator != nil, "evaluator", "evaluator"},
		{p.BudgetMinutes != nil, "budget_minutes", "budget-minutes"},
	} {
		if a.set {
			out = append(out, argName(p.ArgPrefix, a.arg, a.flag))
		}
	}
	return out
}

// check refuses an argument that is given and says nothing.
func (p NextParams) check() error {
	for _, list := range []struct {
		values    []string
		arg, flag string
	}{{p.WriteSet, "write_set", "write-set"}, {p.Criteria, "criteria", "criteria"}} {
		blank := func(v string) bool { return strings.TrimSpace(v) == "" }
		if list.values != nil && (len(list.values) == 0 || slices.ContainsFunc(list.values, blank)) {
			return fmt.Errorf("%s is empty; give a value or leave it out", argName(p.ArgPrefix, list.arg, list.flag))
		}
	}
	if p.Context != nil && strings.TrimSpace(*p.Context) == "" {
		return fmt.Errorf("%s is empty; give a value or leave it out", argName(p.ArgPrefix, "context", "context"))
	}
	for _, h := range []struct {
		handle *string
		arg    string
	}{{p.Worker, "worker"}, {p.Evaluator, "evaluator"}} {
		if h.handle == nil {
			continue
		}
		if err := CheckGiven(argName(p.ArgPrefix, h.arg, h.arg), *h.handle); err != nil {
			return err
		}
	}
	if p.BudgetMinutes != nil && *p.BudgetMinutes <= 0 {
		return fmt.Errorf("%s %d must be positive",
			argName(p.ArgPrefix, "budget_minutes", "budget-minutes"), *p.BudgetMinutes)
	}
	return nil
}

// apply returns plan changed by the arguments of p. Context replaces what an
// earlier call added, so the same call made twice adds it once.
func (p NextParams) apply(plan StagePlan) StagePlan {
	if p.WriteSet != nil {
		plan.WriteSet = p.WriteSet
	}
	if p.Criteria != nil {
		plan.SuccessCriteria = p.Criteria
	}
	if p.Context != nil {
		plan.Added = *p.Context
	}
	if p.Worker != nil {
		plan.Worker = *p.Worker
	}
	if p.Evaluator != nil {
		plan.Evaluator = *p.Evaluator
	}
	if p.BudgetMinutes != nil {
		plan.Budget.Minutes = *p.BudgetMinutes
	}
	return plan
}

// nextReservedHook runs between the reservation of a mission ID and Create. It
// is a test seam; the zero value lets next go on.
var nextReservedHook = func() error { return nil }

func joinContext(first, then string) string {
	if first == "" || then == "" {
		return first + then
	}
	return first + "\n\n" + then
}

// planStage keeps what a mission for c will need. shared is the context the
// run stores once, which c's context ends with.
func planStage(c *Contract, shared string) *StagePlan {
	own := c.Context
	if shared != "" {
		own = strings.TrimSuffix(strings.TrimSuffix(own, shared), "\n\n")
	}
	return &StagePlan{
		Type:            c.Type,
		Worker:          c.Worker,
		Evaluator:       c.Evaluator.Handle,
		WriteSet:        c.WriteSet,
		SuccessCriteria: c.SuccessCriteria,
		Context:         own,
		Ticket:          c.Inputs.Ticket,
		Budget:          c.Budget,
	}
}

// planned is the contract plan describes in r, waiting on upstream, before the
// server fields.
func planned(r *Run, plan StagePlan, upstream string) *Contract {
	return &Contract{
		Type:            plan.Type,
		Leader:          r.Leader,
		Worker:          plan.Worker,
		Evaluator:       Evaluator{Handle: plan.Evaluator},
		Inputs:          Inputs{Ticket: plan.Ticket},
		WriteSet:        plan.WriteSet,
		SuccessCriteria: plan.SuccessCriteria,
		Budget:          plan.Budget,
		CurrentRound:    1,
		Context:         joinContext(joinContext(plan.Context, r.Context), plan.Added),
		Pipeline:        r.ID,
		DependsOn:       []string{upstream},
	}
}

// overlapNotes names each stage made later whose write set overlaps an open
// mission now. Start does not refuse it: next checks again when it creates the
// mission.
func (s *Store) overlapNotes(p *Pipeline, contracts []*Contract) ([]string, error) {
	var notes []string
	err := s.withAdmissionLock("", func(scanIDs []string) error {
		for i, c := range contracts {
			if p.Stages[i].InputsFrom == "" {
				continue
			}
			err := s.checkWriteSetConflicts(c, scanIDs)
			if err == nil {
				continue
			}
			if !errors.As(err, new(writeSetError)) {
				return fmt.Errorf("stage %q: %w", p.Stages[i].Name, err)
			}
			notes = append(notes, fmt.Sprintf("stage %q is not created yet, and cannot be while this holds: %v",
				p.Stages[i].Name, err))
		}
		return nil
	})
	return notes, err
}
