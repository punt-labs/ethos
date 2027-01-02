package mission

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Item is one piece of work a pipeline stage starts a child run for.
type Item struct {
	Ticket  string            `yaml:"ticket,omitempty" json:"ticket,omitempty" redact:"path"`
	Vars    map[string]string `yaml:"vars,omitempty" json:"vars,omitempty"`
	Context string            `yaml:"context,omitempty" json:"context,omitempty"`
}

// ParseItems reads the items of next: a YAML list, which JSON is too. An
// unknown field, input with no list in it and two items for one piece of work
// are refused. An empty list, [], is returned empty and not nil: it says that
// nothing was chosen.
func ParseItems(data []byte) ([]Item, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	var items []Item
	if err := dec.Decode(&items); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("items: %w", err)
	}
	if err := dec.Decode(new(any)); !errors.Is(err, io.EOF) {
		return nil, errors.New("items: give one YAML list")
	}
	return items, checkItems(items)
}

func checkItems(items []Item) error {
	if items == nil {
		return errors.New("items: there are no items; give at least one, or [] when nothing was chosen")
	}
	seen := map[string]int{}
	for i, item := range items {
		if item.Ticket == "" && len(item.Vars) == 0 {
			return fmt.Errorf("items: item %d has no ticket and no vars, so it cannot be told from another", i+1)
		}
		key := itemKey(item.Ticket, item.Vars)
		if first, ok := seen[key]; ok {
			return fmt.Errorf("items: items %d and %d are the same: %s",
				first, i+1, itemName(RunItem{Ticket: item.Ticket, Vars: item.Vars}))
		}
		seen[key] = i + 1
	}
	return nil
}

// itemKey is what an item is known by: its ticket, or its variables when it
// has none.
func itemKey(ticket string, vars map[string]string) string {
	if ticket != "" {
		return "ticket " + ticket
	}
	return "vars " + varsKey(vars)
}

// RunItem is an item on a run record, with the ID reserved for its child run.
type RunItem struct {
	Ticket  string            `yaml:"ticket,omitempty" json:"ticket,omitempty" redact:"path"`
	Vars    map[string]string `yaml:"vars,omitempty" json:"vars,omitempty"`
	Context string            `yaml:"context,omitempty" json:"context,omitempty"`
	Run     string            `yaml:"run" json:"run" redact:"keep"`
	// Started is set once the child run has its record.
	Started bool `yaml:"started,omitempty" json:"started,omitempty"`
}

// ChildEnv is what next needs to start a child run, as start needs it.
type ChildEnv struct {
	Pipelines  *PipelineStore
	Archetypes *ArchetypeStore
	Team       TeamBinding
	Exists     func(handle string) bool
}

// ChildRun is a child run next names.
type ChildRun struct {
	Stage  string `json:"stage"`
	Ticket string `json:"ticket,omitempty"`
	Run    string `json:"run,omitempty"`
}

// childStart is a child run checked and ready to be started.
type childStart struct {
	item      RunItem
	contracts []*Contract
	in        RunInput
	// recorded: the child has its record. stored: the missions it has
	// without one.
	recorded bool
	stored   []*Contract
}

// nextItems starts one child run for each item of p that has none, for the
// pipeline stage of st.
func (s *Store) nextItems(sources HashSources, st *RunStatus, p NextParams, now time.Time) (*NextResult, error) {
	i, err := itemsStage(st, p)
	if err != nil {
		return nil, err
	}
	if st.Stages[i].State == StageWaiting {
		return nil, s.waiting(st, st.Stages[i], "")
	}
	res := &NextResult{Run: &st.Run}
	return res, s.startChildren(sources, st, i, p, now, res)
}

// startChildren starts the child runs that stage i of st lacks: those of the
// recorded items an earlier call did not reach, then those of the new items
// of p. It adds to res the child of each item of p, and of every recorded item
// with no items given. Every child is checked before any is started, and the
// record holds the items with their run IDs before the first starts.
func (s *Store) startChildren(sources HashSources, st *RunStatus, i int, p NextParams, now time.Time,
	res *NextResult,
) error {
	stage := st.Run.Stages[i]
	fail := func(err error) error { return fmt.Errorf("stage %q: %w", stage.Name, err) }
	if p.Items != nil && len(p.Items) == 0 {
		return s.chooseNothing(st, i, p.DryRun, res)
	}
	if p.Children.Pipelines == nil {
		return fail(errors.New("it starts pipelines, and no template store was given"))
	}
	known := map[string]RunItem{}
	var pending []RunItem
	for _, item := range stage.Items {
		known[itemKey(item.Ticket, item.Vars)] = item
		if !item.Started {
			pending = append(pending, item)
		}
	}
	var asked, added []RunItem
	for _, given := range p.Items {
		item, err := s.asRecorded(RunItem{Ticket: given.Ticket, Vars: given.Vars, Context: given.Context})
		if err != nil {
			return fail(err)
		}
		if had, ok := known[itemKey(item.Ticket, item.Vars)]; ok {
			asked = append(asked, had)
			continue
		}
		asked, added = append(asked, item), append(added, item)
	}
	if p.Items == nil {
		asked = stage.Items
	}
	if len(added) > 0 && st.Stages[i].State == RunPassed {
		return fail(fmt.Errorf("it has passed, so it takes no new item: %s", itemName(added[0])))
	}
	var child *Pipeline
	var starts []childStart
	if len(added) > 0 || len(pending) > 0 {
		var err error
		if child, err = p.Children.Pipelines.Load(stage.Pipeline); err != nil {
			return fail(err)
		}
		if err := checkItemVars(child, added); err != nil {
			return fail(err)
		}
		for n := range added {
			id, err := generatePipelineID(child.Name, now)
			if err != nil {
				return fail(err)
			}
			added[n].Run = id
			for a := range asked {
				if asked[a].Run == "" && itemKey(asked[a].Ticket, asked[a].Vars) == itemKey(added[n].Ticket, added[n].Vars) {
					asked[a].Run = id
				}
			}
		}
		if starts, err = s.checkChildren(sources, &st.Run, child, append(pending, added...), p, now); err != nil {
			return fail(err)
		}
	}
	if p.DryRun {
		for _, item := range asked {
			if _, ok := known[itemKey(item.Ticket, item.Vars)]; !ok {
				item.Run = "" // not reserved
			}
			res.Children = append(res.Children, childRun(stage.Name, item))
		}
		return nil
	}
	if len(added) > 0 {
		err := s.updateStage(st.ID, i, func(rs *RunStage) { rs.Items = append(rs.Items, added...) })
		if err != nil {
			return fail(fmt.Errorf("recording the items: %w", err))
		}
	}
	for _, c := range starts {
		err := childReservedHook()
		if err == nil {
			err = s.startChild(sources, st.ID, i, child, c, now)
		}
		if err != nil {
			return fail(fmt.Errorf("%s (run %s): %w; run pipeline next again", itemName(c.item), c.item.Run, err))
		}
	}
	for _, item := range asked {
		res.Children = append(res.Children, childRun(stage.Name, item))
	}
	return nil
}

// chooseNothing records that nothing was chosen for stage i of st, which
// passes it with no child run.
func (s *Store) chooseNothing(st *RunStatus, i int, dryRun bool, res *NextResult) error {
	stage := st.Run.Stages[i]
	if len(stage.Items) > 0 {
		return fmt.Errorf("stage %q: it has items, so it takes no empty list", stage.Name)
	}
	if dryRun {
		res.Message = fmt.Sprintf("stage %q would pass: nothing was chosen, so it would start no run", stage.Name)
		return nil
	}
	if err := s.updateStage(st.ID, i, func(rs *RunStage) { rs.NoItems = true }); err != nil {
		return fmt.Errorf("stage %q: recording that nothing was chosen: %w", stage.Name, err)
	}
	res.Message = fmt.Sprintf("stage %q has passed: nothing was chosen, so it starts no run", stage.Name)
	return nil
}

func childRun(stage string, item RunItem) ChildRun {
	return ChildRun{Stage: stage, Ticket: item.Ticket, Run: item.Run}
}

// asRecorded is item as the run record would hold it, redacted, so that an
// item given again matches the one stored.
func (s *Store) asRecorded(item RunItem) (RunItem, error) {
	data, _, err := RedactedYAMLNotify(s.repoRoot, RunStage{Items: []RunItem{item}})
	if err != nil {
		return RunItem{}, fmt.Errorf("%s: %w", itemName(item), err)
	}
	var stage RunStage
	if err := yaml.Unmarshal(data, &stage); err != nil || len(stage.Items) != 1 {
		return RunItem{}, fmt.Errorf("%s: reading it back: %v", itemName(item), err)
	}
	return stage.Items[0], nil
}

// itemsStage is the stage of st that the items of p are for: the named one,
// else the only stage that starts pipelines and can take them.
func itemsStage(st *RunStatus, p NextParams) (int, error) {
	var all, can []int
	for i, rs := range st.Run.Stages {
		if p.Stage != "" && rs.Name != p.Stage {
			continue
		}
		if rs.Pipeline == "" {
			if p.Stage != "" {
				return 0, fmt.Errorf("stage %q starts a mission, so it takes no %s",
					rs.Name, argName(p.ArgPrefix, "items", "items"))
			}
			continue
		}
		all = append(all, i)
		if s := st.Stages[i].State; s != StageWaiting && s != RunPassed {
			can = append(can, i)
		}
	}
	switch {
	case len(can) == 1:
		return can[0], nil
	case len(can) > 1:
		names := make([]string, len(can))
		for n, i := range can {
			names[n] = st.Stages[i].Name
		}
		return 0, fmt.Errorf("several stages start pipelines; name one with %s: %s",
			argName(p.ArgPrefix, "stage", "stage"), strings.Join(names, ", "))
	case len(all) > 0:
		return all[0], nil
	}
	return 0, fmt.Errorf("run %q has no stage that starts pipelines, so it takes no %s",
		st.ID, argName(p.ArgPrefix, "items", "items"))
}

// itemsNeeded is the refusal of a stage that starts pipelines and has no
// items: which template it starts and what to give.
func itemsNeeded(stage RunStage, p NextParams) error {
	vars := []string{"<name>"}
	if p.Children.Pipelines != nil {
		child, err := p.Children.Pipelines.Load(stage.Pipeline)
		if err != nil {
			return fmt.Errorf("stage %q: %w", stage.Name, err)
		}
		vars = templateVars(child)
	}
	// Block form: inside {} a comma in a value would end it.
	var block strings.Builder
	for _, name := range vars {
		fmt.Fprintf(&block, "    %s: <%s>\n", name, name)
	}
	how := "give them as items, a list"
	if p.ArgPrefix == "--" {
		how = "give them with --items <file>, a YAML list"
	}
	return fmt.Errorf("stage %q starts runs of pipeline %q, one for each item; %s:\n"+
		"- ticket: <ticket>\n  vars:\n%s  context: <optional>", stage.Name, stage.Pipeline, how, block.String())
}

// checkItemVars refuses a variable of items that no stage of child takes. Start
// only notes one, but in an item it is usually a comma inside {}, which YAML
// reads as the start of another variable.
func checkItemVars(child *Pipeline, items []RunItem) error {
	names := templateVars(child)
	var refused []string
	for _, item := range items {
		for _, k := range slices.Sorted(maps.Keys(item.Vars)) {
			if !slices.Contains(names, k) {
				refused = append(refused, fmt.Sprintf("%s: pipeline %q takes no variable %s",
					itemName(item), child.Name, Printable(k)))
			}
		}
	}
	if len(refused) > 0 {
		return errors.New("nothing started; quote a value that holds a comma:\n  - " +
			strings.Join(refused, "\n  - "))
	}
	return nil
}

// templateVars names the variables the stages of p take, sorted.
func templateVars(p *Pipeline) []string {
	var names []string
	for _, stage := range p.Stages {
		texts := append(append([]string{stage.Context}, stage.WriteSet...), stage.SuccessCriteria...)
		for _, text := range texts {
			names = append(names, templateKeys(text)...)
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// checkChildren expands child for each item and runs the checks a start runs,
// and that no two children claim the same files. An item whose child has its
// record already needs none of it.
func (s *Store) checkChildren(sources HashSources, parent *Run, child *Pipeline, items []RunItem,
	p NextParams, now time.Time,
) ([]childStart, error) {
	var out []childStart
	var refused []string
	for _, item := range items {
		start, err := s.checkChild(sources, parent, child, item, p, now)
		if err == nil {
			err = overlapsEarlier(start, out)
		}
		if err != nil {
			refused = append(refused, fmt.Sprintf("%s: %v", itemName(item), err))
			continue
		}
		out = append(out, start)
	}
	if len(refused) > 0 {
		return nil, errors.New("nothing started:\n  - " + strings.Join(refused, "\n  - "))
	}
	return out, nil
}

func (s *Store) checkChild(sources HashSources, parent *Run, child *Pipeline, item RunItem,
	p NextParams, now time.Time,
) (childStart, error) {
	recorded, err := s.hasRunRecord(item.Run)
	if err != nil || recorded {
		return childStart{item: item, recorded: recorded}, err
	}
	context := joinContext(parent.Context, item.Context)
	contracts, err := ExpandPipeline(child, PipelineParams{
		Leader:    parent.Leader,
		ID:        item.Run,
		Vars:      item.Vars,
		Team:      p.Children.Team,
		Exists:    p.Children.Exists,
		Context:   context,
		Ticket:    item.Ticket,
		ArgPrefix: p.ArgPrefix,
	}, p.Children.Archetypes, now)
	if err != nil {
		return childStart{}, err
	}
	out := childStart{item: item, contracts: contracts, in: RunInput{Vars: item.Vars, Parent: parent.ID, Context: context}}
	if _, err := CheckRun(s, child, contracts, out.in, now); err != nil {
		return childStart{}, err
	}
	// A call stopped before the child's record left missions, which the start
	// checks would refuse as another run's.
	if out.stored, err = s.missionsOf(item.Run); err != nil {
		return childStart{}, err
	}
	if len(out.stored) == 0 {
		err = CheckPipelineMissions(s, sources, child, contracts, now)
	}
	return out, err
}

func (s *Store) hasRunRecord(id string) (bool, error) {
	_, err := publicationRead(filepath.Join(s.runsDir(), filepath.Base(id)+".yaml"))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("reading run %q: %w", id, err)
	}
	return true, nil
}

// missionsOf returns the stored missions of run.
func (s *Store) missionsOf(run string) ([]*Contract, error) {
	scan, err := s.scanMissions()
	if err != nil {
		return nil, err
	}
	var out []*Contract
	for _, id := range scan.ids {
		if c := scan.contracts[id]; c.Pipeline == run {
			out = append(out, c)
		}
	}
	return out, nil
}

// overlapsEarlier refuses c when a mission it starts with claims files that
// one of an earlier item starts with: create would refuse the second.
func overlapsEarlier(c childStart, earlier []childStart) error {
	for _, e := range earlier {
		for _, mine := range c.contracts {
			if len(mine.DependsOn) > 0 || mine.Type == "" {
				continue
			}
			for _, theirs := range e.contracts {
				if len(theirs.DependsOn) > 0 || theirs.Type == "" {
					continue
				}
				if len(findWriteSetConflicts(mine.WriteSet, mine.ExtractInto, []*Contract{theirs})) > 0 {
					return fmt.Errorf("write_set %s overlaps that of %s",
						strings.Join(mine.WriteSet, ", "), itemName(e.item))
				}
			}
		}
	}
	return nil
}

// startChild starts the child run of c, or finishes the start an earlier call
// stopped in, and marks its item on the parent's record.
func (s *Store) startChild(sources HashSources, parent string, i int, child *Pipeline, c childStart, now time.Time) error {
	var err error
	switch {
	case c.recorded:
	case len(c.stored) == 0:
		_, err = StartRun(s, sources, child, c.contracts, c.in, now)
	default:
		err = s.finishRun(sources, child, c, now)
	}
	if err != nil {
		return err
	}
	return s.updateStage(parent, i, func(rs *RunStage) {
		for n := range rs.Items {
			if rs.Items[n].Run == c.item.Run {
				rs.Items[n].Started = true
			}
		}
	})
}

// finishRun creates the first missions of a child that a stopped start did not
// reach, and writes its record.
func (s *Store) finishRun(sources HashSources, child *Pipeline, c childStart, now time.Time) error {
	r, err := checkedRun(s, child, c.contracts, c.in, now)
	if err != nil {
		return err
	}
	left := slices.Clone(c.stored)
	for i, contract := range c.contracts {
		if child.Stages[i].InputsFrom != "" {
			continue
		}
		if n := slices.IndexFunc(left, func(m *Contract) bool {
			return m.Type == contract.Type && m.Worker == contract.Worker &&
				m.Evaluator.Handle == contract.Evaluator.Handle && slices.Equal(m.WriteSet, contract.WriteSet)
		}); n >= 0 {
			r.Stages[i].Missions = []string{left[n].MissionID}
			left = slices.Delete(left, n, n+1)
			continue
		}
		run := contract.Pipeline
		if err := s.ApplyServerFields(contract, now, sources); err != nil {
			return fmt.Errorf("stage %q: %w", child.Stages[i].Name, err)
		}
		contract.Pipeline, contract.DependsOn = run, nil
		if err := s.Create(contract); err != nil {
			return fmt.Errorf("stage %q: %w", child.Stages[i].Name, err)
		}
		r.Stages[i].Missions = []string{contract.MissionID}
	}
	return s.writeRun(r)
}

// varsKey is the variables as one string, in key order.
func varsKey(vars map[string]string) string {
	pairs := make([]string, 0, len(vars))
	for _, k := range slices.Sorted(maps.Keys(vars)) {
		pairs = append(pairs, fmt.Sprintf("%s=%q", k, vars[k]))
	}
	return strings.Join(pairs, " ")
}

// itemName is how a refusal names an item: its ticket, or its variables.
func itemName(item RunItem) string {
	if item.Ticket != "" {
		return "item " + Printable(item.Ticket)
	}
	return "item " + Printable(varsKey(item.Vars))
}

// childReservedHook runs before each child run is started. It is a test seam;
// the zero value lets next go on.
var childReservedHook = func() error { return nil }

// ChildStatus is a child run of a pipeline stage, as the parent's status shows
// it.
type ChildStatus struct {
	Ticket string `json:"ticket,omitempty"`
	Run    string `json:"run"`
	State  string `json:"state"`
	// Stage is the first stage of the child that has not passed.
	Stage string `json:"stage,omitempty"`
}

// childStatuses derives the child run of each item of stage. path is the runs
// that led to it. A child that is not here is unknown, unless an earlier call
// has still to start it.
func (s *Store) childStatuses(stage RunStage, scan *missionScan, path []string) (
	out []ChildStatus, problems []string, damaged error,
) {
	var errs []error
	for _, item := range stage.Items {
		child := ChildStatus{Ticket: item.Ticket, Run: item.Run, State: RunUnknown}
		recorded, err := s.hasRunRecord(item.Run)
		switch {
		case err != nil:
			errs = append(errs, err)
		case !recorded && !item.Started:
			child.State = StageReady
		case !recorded:
			problems = append(problems, fmt.Sprintf(
				"child run %s is not in this copy; it may not be published or fetched yet", item.Run))
		case slices.Contains(path, item.Run):
			errs = append(errs, fmt.Errorf("run %q: it is a child of itself", item.Run))
		default:
			r, err := s.LoadRun(item.Run)
			if err != nil {
				errs = append(errs, err)
				break
			}
			st, err := s.deriveUnder(r, scan, path)
			if err != nil {
				errs = append(errs, fmt.Errorf("child run %s: %w", item.Run, err))
			}
			child.State = st.State
			if i := slices.IndexFunc(st.Stages, func(s StageStatus) bool { return s.State != RunPassed }); i >= 0 {
				child.Stage = st.Stages[i].Name
			}
			for _, p := range st.Problems {
				problems = append(problems, "child run "+item.Run+": "+p)
			}
		}
		out = append(out, child)
	}
	return out, problems, errors.Join(errs...)
}

// childrenState is the state of a stage with these children: passed when
// every one passed, else the first of open, ready to be started, failed,
// abandoned and unknown that any of them is.
func childrenState(children []ChildStatus) string {
	for _, state := range []string{RunOpen, StageReady, RunFailed, RunAbandoned, RunUnknown} {
		if slices.ContainsFunc(children, func(c ChildStatus) bool { return c.State == state }) {
			return state
		}
	}
	return RunPassed
}
