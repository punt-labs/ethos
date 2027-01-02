package mission

import (
	"bytes"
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
	// Items are for a stage that starts pipelines, one child run each.
	Items []Item
	// Children is what starting them needs.
	Children ChildEnv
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
	Children []ChildRun
	// Message is set when there is no mission to name: the run has passed.
	Message string
	// Warnings says what next read differently from how it was given.
	Warnings []string
}

// NextStages creates the mission of every stage of run id that is ready, or of
// p.Stage alone, from the plan in the run's record. With none ready it returns
// the open ones. When a stage or a child run fails after others were made, the
// result holds those, with the warnings, and the error says why the next one
// was not. An item that is recorded and not started is such an error, after
// everything else is done.
func NextStages(ms *Store, sources HashSources, id string, p NextParams, now time.Time) (*NextResult, error) {
	res, err := ms.nextStages(sources, id, p, now)
	if err != nil {
		if res == nil || len(res.Missions)+len(res.Children)+len(res.Warnings) == 0 {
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
		if res == nil && len(notes) > 0 {
			res = &NextResult{Run: r}
		}
		if res != nil {
			res.Warnings = append(res.Warnings, notes...)
		}
		return err
	})
	return res, err
}

func (s *Store) nextLocked(sources HashSources, id string, p NextParams, now time.Time) (*NextResult, error) {
	unrecorded, err := s.adopt(id, p.DryRun)
	if err != nil {
		return nil, err
	}
	// Read after adopting: an adopted mission decides its stage, and may
	// have ended. RunStatus counts a reserved mission in a dry run too.
	st, err := s.RunStatus(id)
	if err != nil {
		return nil, err
	}
	if p.Items != nil {
		if args := p.given(); len(args) > 0 {
			i, err := itemsStage(st, p)
			if err != nil {
				return nil, err
			}
			return nil, fmt.Errorf("stage %q starts pipelines, so it takes no %s",
				st.Stages[i].Name, strings.Join(args, ", "))
		}
		return s.nextItems(sources, st, p, now)
	}
	res := &NextResult{Run: &st.Run}
	var ready, open, starting, started []int
	for i, stage := range st.Stages {
		if p.Stage != "" && stage.Name != p.Stage {
			continue
		}
		if rs := st.Run.Stages[i]; rs.Pipeline != "" {
			switch {
			case len(rs.Items) > 0 && (stage.State != RunPassed || p.Stage != "" ||
				slices.ContainsFunc(rs.Items, func(i RunItem) bool { return !i.Started })):
				started = append(started, i)
			case len(rs.Items) == 0 && stage.State == StageReady:
				starting = append(starting, i)
			}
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
	if err := refusedByStarter(st, p, args, len(ready)+len(open) == 0); err != nil {
		return nil, err
	}
	if len(args) > 0 {
		i, ok, err := s.retried(st, unrecorded, p)
		if err != nil {
			return nil, err
		}
		if ok {
			ready, open, args = nil, []int{i}, nil
		}
	}
	switch {
	case len(ready) > 1 && len(args) > 0:
		names := make([]string, len(ready))
		for n, i := range ready {
			names[n] = st.Stages[i].Name
		}
		return nil, fmt.Errorf("several stages are ready, and %s is for one of them; name one with %s: %s",
			strings.Join(args, ", "), argName(p.ArgPrefix, "stage", "stage"), strings.Join(names, ", "))
	case len(ready) == 0 && len(open) > 0 && len(args) > 0:
		stage := st.Stages[open[0]]
		return nil, fmt.Errorf("stage %q already has mission %s, which is open; %s cannot change it",
			stage.Name, stage.Mission, strings.Join(args, ", "))
	}
	// The child runs of a pipeline stage: an earlier call's unfinished ones
	// are started, and all are named.
	var stuck []string
	for _, i := range started {
		named := len(res.Children)
		failed, err := s.startChildren(sources, st, i, p, now, res)
		// A passed stage is visited only to mark a child found on disk.
		if st.Stages[i].State == RunPassed && p.Stage == "" {
			res.Children = res.Children[:named]
		}
		stuck = append(stuck, failed...)
		if err != nil {
			res.Warnings = append(res.Warnings, stuck...)
			return res, err
		}
		if stg := st.Stages[i]; stg.State == RunFailed || stg.State == RunAbandoned || stg.State == RunUnknown {
			res.Warnings = append(res.Warnings, blockedByChild(stg, ""))
		}
	}
	// With nothing else to name, an item that cannot be started is the answer.
	if len(stuck) > 0 && len(ready)+len(open) == 0 && len(res.Children) == 0 {
		return res, errors.New(strings.Join(stuck, "\n"))
	}
	if len(ready)+len(open) == 0 && len(starting) > 0 && len(res.Children) == 0 {
		return res, itemsNeeded(st.Run, st.Run.Stages[starting[0]], p)
	}
	switch {
	case len(ready) > 0:
		for _, i := range ready {
			m, err := s.stageMission(sources, st, i, p, now, res.Missions)
			if errors.As(err, new(notRecordedError)) {
				res.Missions = append(res.Missions, m)
			}
			if err != nil {
				return res, fmt.Errorf("stage %q: %w", st.Stages[i].Name, err)
			}
			res.Missions = append(res.Missions, m)
		}
	case len(open) > 0:
		for _, i := range open {
			stage := st.Stages[i]
			c, err := s.Load(stage.Mission)
			if err != nil {
				return res, fmt.Errorf("stage %q: %w", stage.Name, err)
			}
			res.Missions = append(res.Missions, NextMission{Stage: stage.Name, Contract: c, Existing: true})
		}
	case len(res.Children) > 0:
	default:
		if res.Message, err = s.nothingReady(st, p.Stage); err != nil {
			res.Warnings = append(res.Warnings, stuck...)
			return res, err
		}
	}
	for _, i := range starting {
		res.Warnings = append(res.Warnings, itemsNeeded(st.Run, st.Run.Stages[i], p).Error())
	}
	res.Warnings = append(res.Warnings, st.Problems...)
	if err := s.warnOfBlocked(st, p, res); err != nil {
		res.Warnings = append(res.Warnings, stuck...)
		return res, err
	}
	return res, stuckError(stuck)
}

// stuckError is the failure of a call that left a recorded item unstarted.
func stuckError(stuck []string) error {
	if len(stuck) == 0 {
		return nil
	}
	return errors.New(strings.Join(stuck, "\n"))
}

// refusedByStarter refuses the mission arguments args when they are for a
// stage that starts pipelines: the named one, or, with no mission stage to
// take them, the one that is ready.
func refusedByStarter(st *RunStatus, p NextParams, args []string, noMission bool) error {
	if len(args) == 0 {
		return nil
	}
	for i, rs := range st.Run.Stages {
		if rs.Pipeline == "" {
			continue
		}
		state := st.Stages[i].State
		passed := !slices.ContainsFunc(st.Stages, func(s StageStatus) bool { return s.State != RunPassed })
		if p.Stage == rs.Name || p.Stage == "" && noMission && state != StageWaiting && (state != RunPassed || passed) {
			return fmt.Errorf("stage %q starts pipelines, so it takes no %s", rs.Name, strings.Join(args, ", "))
		}
	}
	return nil
}

// adopt records each mission an earlier call of this run created and stopped
// before recording, except in a dry run. It returns the plan each was made
// from, by stage. A reserved ID that another run's mission took stays, and
// stageMission refuses it.
func (s *Store) adopt(id string, dryRun bool) (map[int]StagePlan, error) {
	r, err := s.LoadRun(id)
	if err != nil {
		return nil, err
	}
	unrecorded := map[int]StagePlan{}
	for i, stage := range r.Stages {
		if stage.Creating == "" {
			continue
		}
		c, err := s.Load(stage.Creating)
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			return nil, fmt.Errorf("stage %q: mission %s, which this run reserved for it: %w",
				stage.Name, stage.Creating, err)
		case c.Pipeline == id:
			if stage.Plan != nil {
				unrecorded[i] = *stage.Plan
			}
			if dryRun {
				continue
			}
			if err := s.recordStageMission(id, i, c.MissionID); err != nil {
				return nil, fmt.Errorf("stage %q: %w", stage.Name, err)
			}
		}
	}
	return unrecorded, nil
}

// retried finds the open stage whose stopped call p repeats: p leaves the plan
// its mission was made from as it was. Plans are compared as the record keeps
// them, redacted.
func (s *Store) retried(st *RunStatus, unrecorded map[int]StagePlan, p NextParams) (int, bool, error) {
	for i, stage := range st.Stages {
		plan, ok := unrecorded[i]
		if !ok || stage.State != RunOpen || p.Stage != "" && stage.Name != p.Stage {
			continue
		}
		was, _, err := RedactedYAMLNotify(s.repoRoot, plan)
		if err != nil {
			return 0, false, fmt.Errorf("stage %q: %w", stage.Name, err)
		}
		asked, _, err := RedactedYAMLNotify(s.repoRoot, p.apply(plan))
		if err != nil {
			return 0, false, fmt.Errorf("stage %q: %w", stage.Name, err)
		}
		if bytes.Equal(was, asked) {
			return i, true, nil
		}
	}
	return 0, false, nil
}

// warnOfBlocked adds what else the caller must know when next names missions:
// the other stages that ended without a pass, and that two missions leave the
// spawns unbound.
func (s *Store) warnOfBlocked(st *RunStatus, p NextParams, res *NextResult) error {
	if len(res.Missions) == 0 {
		return nil
	}
	for _, stg := range st.Stages {
		if p.Stage != "" || stg.State != RunFailed && stg.State != RunAbandoned && stg.State != RunUnknown {
			continue
		}
		why, err := s.blocked(st, stg, "")
		if err != nil {
			return err
		}
		// A pipeline stage's is there already.
		if !slices.Contains(res.Warnings, why) {
			res.Warnings = append(res.Warnings, why)
		}
	}
	spawned := slices.ContainsFunc(res.Missions, func(m NextMission) bool { return m.Contract.Worker != m.Contract.Leader })
	if !p.DryRun && len(res.Missions) > 1 && spawned {
		res.Warnings = append(res.Warnings, fmt.Sprintf("no spawn is bound, since %d missions are named; "+
			"run pipeline next with %s before each spawn", len(res.Missions), argName(p.ArgPrefix, "stage", "stage")))
	}
	return nil
}

// nothingReady says that the run has passed, or returns why no stage, or not
// the named one, can be given a mission. The run's problems come before any
// command, which is last so that it can be copied.
func (s *Store) nothingReady(st *RunStatus, stage string) (string, error) {
	problems := ""
	if len(st.Problems) > 0 {
		problems = "; " + strings.Join(st.Problems, "; ")
	}
	if stage != "" {
		i := slices.IndexFunc(st.Stages, func(s StageStatus) bool { return s.Name == stage })
		stg := st.Stages[i]
		switch stg.State {
		case RunPassed:
			return "", fmt.Errorf("stage %q has passed%s", stage, problems)
		case StageWaiting:
			return "", s.waiting(st, stg, problems)
		}
		why, err := s.blocked(st, stg, problems)
		if err != nil {
			return "", err
		}
		return "", errors.New(why)
	}
	passed := true
	for _, stg := range st.Stages {
		passed = passed && stg.State == RunPassed
		if stg.State == RunFailed || stg.State == RunAbandoned || stg.State == RunUnknown {
			why, err := s.blocked(st, stg, problems)
			if err != nil {
				return "", err
			}
			return "", fmt.Errorf("nothing is ready: %s", why)
		}
	}
	if st.State == RunPassed {
		return fmt.Sprintf("run %s has passed: every stage has passed", st.ID), nil
	}
	var open []string
	for _, m := range st.OtherMissions {
		if m.State == RunOpen {
			open = append(open, m.Mission)
		}
	}
	if passed && len(open) > 0 {
		return "", fmt.Errorf("nothing is ready: every stage has passed, and these missions of the run are still open: %s%s",
			strings.Join(open, ", "), problems)
	}
	return "", fmt.Errorf("nothing is ready: run %q is %s%s", st.ID, st.State, problems)
}

// waiting is the refusal for stg, whose upstream stage has not passed: it
// names the mission in the way, or says that next can make it.
func (s *Store) waiting(st *RunStatus, stg StageStatus, problems string) error {
	i := slices.IndexFunc(st.Stages, func(s StageStatus) bool { return s.Name == stg.After })
	up := st.Stages[i]
	switch up.State {
	case StageWaiting:
		return fmt.Errorf("stage %q waits on stage %q: %w", stg.Name, up.Name, s.waiting(st, up, problems))
	case StageReady:
		if up.Pipeline != "" {
			return fmt.Errorf("stage %q waits on stage %q, which has %s; run pipeline next for it%s",
				stg.Name, up.Name, toStart(up), problems)
		}
		return fmt.Errorf("stage %q waits on stage %q, which has no mission yet; run pipeline next%s",
			stg.Name, up.Name, problems)
	}
	why, err := s.blocked(st, up, problems)
	if err != nil {
		return err
	}
	return fmt.Errorf("stage %q waits on stage %q, which has not passed: %s", stg.Name, up.Name, why)
}

// toStart is what a pipeline stage that is ready lacks.
func toStart(stg StageStatus) string {
	if len(stg.Children) == 0 {
		return "no runs yet"
	}
	return "runs still to start"
}

// blockedByChild is blocked for a stage that starts pipelines: it names the
// first child run in the state of the stage.
func blockedByChild(stg StageStatus, problems string) string {
	i := slices.IndexFunc(stg.Children, func(c ChildStatus) bool { return c.State == stg.State })
	if i < 0 {
		return fmt.Sprintf("stage %q is %s%s", stg.Name, stg.State, problems)
	}
	child, verb := stg.Children[i].Run, "status"
	switch stg.Children[i].lacks {
	case childAbsent:
		return fmt.Sprintf("stage %q is %s: child run %s is not in this copy%s; "+
			"fetch it, or publish it from the checkout that ran it:\nethos pipeline publish %s",
			stg.Name, stg.State, child, problems, child)
	case childUnreadable:
		return fmt.Sprintf("stage %q is %s: child run %s cannot be read%s", stg.Name, stg.State, child, problems)
	}
	if stg.State == RunOpen {
		verb = "next"
	}
	return fmt.Sprintf("stage %q is %s: child run %s%s; see it with:\nethos pipeline %s %s",
		stg.Name, stg.State, child, problems, verb, child)
}

// blocked says why stg, which has a mission and has not passed, stands in the
// way, and what to run.
func (s *Store) blocked(st *RunStatus, stg StageStatus, problems string) (string, error) {
	if stg.Pipeline != "" {
		return blockedByChild(stg, problems), nil
	}
	switch stg.State {
	case RunUnknown:
		return fmt.Sprintf("stage %q is unknown: mission %s is not in this copy; fetch it%s",
			stg.Name, stg.Mission, problems), nil
	case RunOpen:
		return fmt.Sprintf("stage %q (mission %s) is open%s; submit its result, then run:\nethos mission close %s",
			stg.Name, stg.Mission, problems, stg.Mission), nil
	}
	c, err := s.Load(stg.Mission)
	if err != nil {
		return "", fmt.Errorf("stage %q is %s: loading mission %s: %w", stg.Name, stg.State, stg.Mission, err)
	}
	// A leader's stop ruling closes a stage as escalated.
	if c.Status == StatusEscalated {
		return fmt.Sprintf("stage %q (mission %s) was closed as escalated, so the run ends there "+
			"unless someone decides otherwise%s; to go on, replace it with:\n%s",
			stg.Name, stg.Mission, problems, replacementCommand(st.ID, c)), nil
	}
	return fmt.Sprintf("stage %q (mission %s) is %s%s; replace it with:\n%s",
		stg.Name, stg.Mission, stg.State, problems, replacementCommand(st.ID, c)), nil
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
// describes it. before holds the missions this call made or planned.
func (s *Store) stageMission(sources HashSources, st *RunStatus, i int, p NextParams, now time.Time,
	before []NextMission,
) (NextMission, error) {
	stage := st.Run.Stages[i]
	out := NextMission{Stage: stage.Name}
	upstream := decider(st, stage.After)
	if stage.Creating != "" {
		// An earlier call reserved this ID and stopped before Create. A mission
		// of this run under it would have decided the stage, so one that
		// loads belongs to another run.
		c, err := s.Load(stage.Creating)
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			return out, fmt.Errorf("mission %s, which this run reserved for it: %w", stage.Creating, err)
		default:
			return out, fmt.Errorf("mission %s, which run %q reserved for it, belongs to run %q; "+
				"repair the run record before going on", stage.Creating, st.ID, c.Pipeline)
		}
	}
	plan := p.apply(*stage.Plan)
	c := planned(&st.Run, plan, upstream)
	out.Contract = c
	if err := s.checkBranches(c, p.DryRun, before); err != nil {
		return out, err
	}
	if p.DryRun {
		return out, s.checkPlanned(sources, c, fmt.Sprintf("m-1970-01-01-%03d", len(before)+1), now)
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
	if err := s.recordStageMission(st.ID, i, c.MissionID); err != nil {
		return out, notRecordedError{fmt.Errorf("mission %s was created and not recorded; "+
			"run pipeline next again: %w", c.MissionID, err)}
	}
	return out, nil
}

// checkBranches refuses c when its write set overlaps an open mission of
// another branch of its run. Create lets that pass, since it exempts the whole
// run; the upstream of a ready stage has ended, so what is open is not it. A
// dry run stores nothing, so the stages planned before c are checked too.
func (s *Store) checkBranches(c *Contract, dryRun bool, before []NextMission) error {
	if dryRun {
		for _, m := range before {
			if len(findWriteSetConflicts(c.WriteSet, c.ExtractInto, []*Contract{m.Contract})) > 0 {
				return fmt.Errorf("write_set %s overlaps that of stage %q, which is also ready",
					strings.Join(c.WriteSet, ", "), m.Stage)
			}
		}
	}
	other := *c
	other.Pipeline = ""
	return s.withAdmissionLock("", func(scanIDs []string) error {
		return s.checkWriteSetConflicts(&other, scanIDs)
	})
}

// notRecordedError marks a failure after the mission was stored.
type notRecordedError struct{ error }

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
	if p.Items != nil {
		if err := checkItems(p.Items); err != nil {
			return err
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
		DependsOn:       dependsOn(upstream),
	}
}

// dependsOn is depends_on for upstream, which is empty for a stage that waits
// on a pipeline stage.
func dependsOn(upstream string) []string {
	if upstream == "" {
		return nil
	}
	return []string{upstream}
}

// overlapNotes names each stage made later whose write set overlaps an open
// mission now. Start does not refuse it: next checks again when it creates the
// mission.
func (s *Store) overlapNotes(p *Pipeline, contracts []*Contract) ([]string, error) {
	var notes []string
	err := s.withAdmissionLock("", func(scanIDs []string) error {
		for i, c := range contracts {
			if p.Stages[i].InputsFrom == "" || p.Stages[i].Pipeline != "" {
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
