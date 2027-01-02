package mission

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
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
// unknown field, input with no list in it, an item without a ticket and two
// items with one ticket are refused. An empty list, [], is returned empty and not nil: it says that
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
		if item.Ticket == "" {
			vars := ""
			if len(item.Vars) > 0 {
				vars = " (" + Printable(varsText(item.Vars)) + ")"
			}
			return fmt.Errorf("items: item %d%s has no ticket; every item is known by its ticket", i+1, vars)
		}
		if first, ok := seen[item.Ticket]; ok {
			return fmt.Errorf("items: items %d and %d are the same: item %s", first, i+1, Printable(item.Ticket))
		}
		seen[item.Ticket] = i + 1
	}
	return nil
}

// RunItem is an item on a run record, with the ID reserved for its child run.
type RunItem struct {
	Ticket  string            `yaml:"ticket" json:"ticket" redact:"path"`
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
	notes    []string // what a start of the child has to say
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
	stuck, err := s.startChildren(sources, st, i, p, now, res)
	res.Warnings = append(res.Warnings, st.Problems...)
	res.Warnings = append(res.Warnings, endedChildren(st)...)
	if err != nil {
		res.Warnings = append(res.Warnings, stuck...)
		return res, err
	}
	return res, stuckError(stuck)
}

// endedChildren names each child run of st that ended without a pass.
func endedChildren(st *RunStatus) []string {
	var out []string
	for _, stg := range st.Stages {
		for _, c := range stg.Children {
			if c.State == RunFailed || c.State == RunAbandoned {
				out = append(out, blockedByChild(StageStatus{
					Name: stg.Name, State: c.State, Children: []ChildStatus{c},
				}, ""))
			}
		}
	}
	return out
}

// startChildren starts the child runs that stage i of st lacks: those of the
// recorded items an earlier call did not reach, then those of the new items
// of p. An item of p that has not started takes the vars and context given. It
// adds to res the child of each item of p, and of every recorded item with no
// items given. Every child is checked before any is started, and the record
// holds the items with their run IDs before the first starts. One bad item of
// p starts nothing. A recorded item p does not give that cannot be started is
// returned in stuck, and the others go on.
func (s *Store) startChildren(sources HashSources, st *RunStatus, i int, p NextParams, now time.Time,
	res *NextResult,
) (stuck []string, err error) {
	stage := st.Run.Stages[i]
	fail := func(err error) ([]string, error) { return stuck, fmt.Errorf("stage %q: %w", stage.Name, err) }
	if p.Items != nil && len(p.Items) == 0 {
		if err := s.chooseNothing(st, i, p.DryRun, res); err != nil {
			return nil, err
		}
		return nil, nil
	}
	if p.Children.Pipelines == nil {
		return fail(errors.New("it starts pipelines, and no template store was given"))
	}
	call, err := s.itemsOfCall(stage, p.Items)
	if err != nil {
		return fail(err)
	}
	res.Warnings = append(res.Warnings, call.notes...)
	if len(call.added) > 0 && st.Stages[i].State == RunPassed {
		return fail(fmt.Errorf("it has passed, so it takes no new item: %s", itemName(call.added[0])))
	}
	notStarted := func(item RunItem, why string) string {
		remedy := "remove the cause"
		// A begun child keeps what it was started with.
		if begun, err := s.childBegun(item.Run); err == nil && !begun {
			remedy += ", or give the item again to replace its vars and context"
		}
		return fmt.Sprintf("stage %q: %s (run %s) is not started: %s; %s",
			stage.Name, itemName(item), item.Run, why, remedy)
	}
	var child *Pipeline
	var starts []childStart
	failed := map[string]bool{} // by run ID
	if len(call.added)+len(call.pending) > 0 {
		child, err = p.Children.Pipelines.Load(stage.Pipeline)
		switch {
		// A new item has no run ID without the template, so it cannot be recorded.
		case err != nil && len(call.added)+len(call.given) > 0:
			return fail(err)
		case err != nil:
			for _, item := range call.pending {
				stuck, failed[item.Run] = append(stuck, notStarted(item, err.Error())), true
			}
		default:
			if err := call.reserve(child, now); err != nil {
				return fail(err)
			}
			var given []RunItem
			for _, item := range append(slices.Clone(call.pending), call.added...) {
				if call.given[item.Run] {
					given = append(given, item)
				}
			}
			if err := checkItemVars(child, given); err != nil {
				return fail(err)
			}
			var refused []refusedItem
			if starts, refused, err = s.checkChildren(sources, &st.Run, child,
				append(slices.Clone(call.pending), call.added...), call.given, p, now); err != nil {
				return fail(err)
			}
			for _, r := range refused {
				stuck, failed[r.item.Run] = append(stuck, notStarted(r.item, r.why)), true
			}
		}
	}
	note := func(item RunItem, notes []string) {
		for _, n := range notes {
			res.Warnings = append(res.Warnings, itemName(item)+": "+n)
		}
	}
	// named adds to res the children of the call that keep says to.
	named := func(keep func(RunItem) bool) {
		for _, item := range call.asked {
			if failed[item.Run] || !keep(item) {
				continue
			}
			if p.DryRun && call.fresh[item.Run] {
				item.Run = "" // not reserved
			}
			res.Children = append(res.Children, childRun(stage.Name, item))
		}
	}
	all := func(RunItem) bool { return true }
	if p.DryRun {
		for _, c := range starts {
			note(c.item, c.notes)
		}
		named(all)
		return stuck, nil
	}
	if len(call.added)+len(call.corrected) > 0 {
		err := s.updateStage(st.ID, i, func(rs *RunStage) {
			for n := range rs.Items {
				if item, ok := call.corrected[rs.Items[n].Run]; ok {
					rs.Items[n] = item
				}
			}
			rs.Items = append(rs.Items, call.added...)
		})
		if err != nil {
			return fail(fmt.Errorf("recording the items: %w", err))
		}
	}
	done := map[string]bool{} // by run ID
	for _, c := range starts {
		var notes []string
		err := childReservedHook()
		if err == nil {
			notes, err = s.startChild(sources, st.ID, i, child, c, now)
		}
		switch {
		case err == nil:
			done[c.item.Run] = true
			note(c.item, notes)
		case call.given[c.item.Run]:
			named(func(item RunItem) bool { return item.Started || done[item.Run] })
			return fail(fmt.Errorf("%s (run %s): %w; run pipeline next again", itemName(c.item), c.item.Run, err))
		default:
			stuck, failed[c.item.Run] = append(stuck, notStarted(c.item, err.Error())), true
		}
	}
	named(all)
	return stuck, nil
}

// itemCall is the items of one call of next against those of the record.
type itemCall struct {
	asked     []RunItem // the items to name, in the order given
	added     []RunItem // new ones
	pending   []RunItem // recorded ones that have not started
	corrected map[string]RunItem
	given     map[string]bool // runs of the unstarted items the caller gave
	fresh     map[string]bool // runs reserved by this call
	notes     []string        // what redaction rewrote
}

// itemsOfCall sorts items into those the record of stage has and new ones. A
// recorded item given again takes the vars and context given, if no part of
// its child run is stored; else a note says they were not applied. A ticket
// alone changes nothing.
func (s *Store) itemsOfCall(stage RunStage, items []Item) (*itemCall, error) {
	call := &itemCall{corrected: map[string]RunItem{}, given: map[string]bool{}, fresh: map[string]bool{}}
	known := map[string]RunItem{}
	for _, item := range stage.Items {
		known[item.Ticket] = item
	}
	seen := map[string]int{}
	for n, given := range items {
		item, err := s.asRecorded(RunItem{Ticket: given.Ticket, Vars: given.Vars, Context: given.Context})
		if err != nil {
			return nil, err
		}
		// Redaction can make two tickets one, so compare what is stored.
		if first, ok := seen[item.Ticket]; ok {
			return nil, fmt.Errorf("items %d and %d are the same once redacted: %s", first, n+1, itemName(item))
		}
		seen[item.Ticket] = n + 1
		call.notes = append(call.notes, rewritten(given, item)...)
		had, ok := known[item.Ticket]
		if !ok {
			call.asked, call.added = append(call.asked, item), append(call.added, item)
			continue
		}
		begun := had.Started
		if !begun {
			if begun, err = s.childBegun(had.Run); err != nil {
				return nil, err
			}
			call.given[had.Run] = true
		}
		changes := (len(item.Vars) > 0 || item.Context != "") &&
			(!maps.Equal(had.Vars, item.Vars) || had.Context != item.Context)
		switch {
		case changes && begun:
			call.notes = append(call.notes, fmt.Sprintf("%s (run %s): the vars and context given were not applied: "+
				"part of its run is stored", itemName(had), had.Run))
		case changes:
			had.Vars, had.Context = item.Vars, item.Context
			known[had.Ticket], call.corrected[had.Run] = had, had
		}
		call.asked = append(call.asked, had)
	}
	if items == nil {
		call.asked = stage.Items
	}
	for _, item := range stage.Items {
		if !item.Started {
			call.pending = append(call.pending, known[item.Ticket])
		}
	}
	return call, nil
}

// rewritten says which parts of given the record holds redacted.
func rewritten(given Item, stored RunItem) []string {
	var parts []string
	if given.Ticket != stored.Ticket {
		parts = append(parts, "ticket")
	}
	if !maps.Equal(given.Vars, stored.Vars) {
		parts = append(parts, "vars")
	}
	if given.Context != stored.Context {
		parts = append(parts, "context")
	}
	if len(parts) == 0 {
		return nil
	}
	return []string{fmt.Sprintf("%s: redaction rewrote its %s; the run holds the redacted value",
		itemName(stored), strings.Join(parts, " and "))}
}

// reserve gives each new item the ID of its child run.
func (c *itemCall) reserve(child *Pipeline, now time.Time) error {
	for n := range c.added {
		id, err := generatePipelineID(child.Name, now)
		if err != nil {
			return err
		}
		c.added[n].Run, c.given[id], c.fresh[id] = id, true, true
		for a := range c.asked {
			if c.asked[a].Ticket == c.added[n].Ticket {
				c.asked[a].Run = id
			}
		}
	}
	return nil
}

// childBegun reports whether any part of the child run is stored.
func (s *Store) childBegun(run string) (bool, error) {
	recorded, err := s.hasRunRecord(run)
	if err != nil || recorded {
		return recorded, err
	}
	missions, unreadable, err := s.missionsOf(run)
	return len(missions)+len(unreadable) > 0, err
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
// else the run's only stage that starts pipelines. With several, the stage
// must be named: a list meant for one could pass another for good.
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
	case p.Stage == "" && len(all) > 1:
		// With none able to take items, name them all.
		names := make([]string, 0, len(all))
		what := "can take items now"
		if len(can) == 0 {
			can, what = all, "none can take new items now"
		}
		for _, i := range can {
			names = append(names, st.Stages[i].Name)
		}
		return 0, fmt.Errorf("several stages start pipelines; name one with %s; %s: %s",
			argName(p.ArgPrefix, "stage", "stage"), what, strings.Join(names, ", "))
	case len(can) == 1:
		return can[0], nil
	case len(all) > 0:
		return all[0], nil
	}
	return 0, fmt.Errorf("run %q has no stage that starts pipelines, so it takes no %s",
		st.ID, argName(p.ArgPrefix, "items", "items"))
}

// itemsNeeded is the refusal of a stage that starts pipelines and has no
// items: which template it starts and what to give. It names the stage to
// give when run has several that start pipelines.
func itemsNeeded(run Run, stage RunStage, p NextParams) error {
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
	starters := 0
	for _, rs := range run.Stages {
		if rs.Pipeline != "" {
			starters++
		}
	}
	how := "give them as items, a list"
	switch {
	case p.ArgPrefix == "--" && starters > 1:
		how = "give them with --stage " + stage.Name + " --items <file>, a YAML list"
	case p.ArgPrefix == "--":
		how = "give them with --items <file>, a YAML list"
	case starters > 1:
		how = "give them with stage " + stage.Name + ", as items, a list"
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

// refusedItem is an item whose child run did not pass the start checks.
type refusedItem struct {
	item RunItem
	why  string
}

// checkChildren expands child for each item and runs the checks a start runs,
// and that no two children claim the same files. An item whose child has its
// record already needs none of it. A refusal of an item the caller gave is an
// error; another is returned in refused.
func (s *Store) checkChildren(sources HashSources, parent *Run, child *Pipeline, items []RunItem,
	given map[string]bool, p NextParams, now time.Time,
) (out []childStart, refused []refusedItem, err error) {
	var bad []string
	for _, item := range items {
		start, err := s.checkChild(sources, parent, child, item, p, now)
		if err == nil {
			err = overlapsEarlier(start, out)
		}
		switch {
		case err == nil:
			out = append(out, start)
		case given[item.Run]:
			bad = append(bad, fmt.Sprintf("%s: %v", itemName(item), err))
		default:
			refused = append(refused, refusedItem{item: item, why: err.Error()})
		}
	}
	if len(bad) > 0 {
		return nil, nil, errors.New("nothing started:\n  - " + strings.Join(bad, "\n  - "))
	}
	return out, refused, nil
}

func (s *Store) checkChild(sources HashSources, parent *Run, child *Pipeline, item RunItem,
	p NextParams, now time.Time,
) (childStart, error) {
	recorded, err := s.hasRunRecord(item.Run)
	if err != nil {
		return childStart{}, err
	}
	if recorded {
		return childStart{item: item, recorded: true}, s.checkRecorded(parent, child, item.Run)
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
	out := childStart{item: item, contracts: contracts, in: RunInput{Vars: item.Vars, Parent: parent.ID, Context: context, Resumable: true}}
	if out.notes, err = CheckRun(s, child, contracts, out.in, now); err != nil {
		return childStart{}, err
	}
	// A call stopped before the child's record left missions, which the start
	// checks would refuse as another run's.
	var unreadable []string
	if out.stored, unreadable, err = s.missionsOf(item.Run); err != nil {
		return childStart{}, err
	}
	if _, err = stageMatches(child, contracts, out.stored, unreadable); err != nil {
		return childStart{}, err
	}
	if len(out.stored) == 0 {
		err = CheckPipelineMissions(s, sources, child, contracts, now)
	}
	return out, err
}

// checkRecorded refuses the record of run unless it is a child of parent from
// the template child.
func (s *Store) checkRecorded(parent *Run, child *Pipeline, run string) error {
	r, err := s.LoadRun(run)
	if err != nil {
		return err
	}
	if r.ParentRun != parent.ID || r.Pipeline != child.Name {
		return fmt.Errorf("run %s has a record with parent_run %q and pipeline %q, "+
			"not a child of run %s from pipeline %q", run, r.ParentRun, r.Pipeline, parent.ID, child.Name)
	}
	return nil
}

// stageMatches takes the stored missions of a child with no record as those of
// its first stages, and returns them by stage index. It refuses a mission that
// is no stage's: a second one for the stage would leave it open beside the run.
// An abandoned mission is not taken as a stage's.
func stageMatches(child *Pipeline, contracts, stored []*Contract, unreadable []string) (map[int]string, error) {
	left := slices.Clone(stored)
	left = slices.DeleteFunc(left, func(m *Contract) bool { return m.Status == StatusAbandoned })
	out := map[int]string{}
	for i, contract := range contracts {
		if child.Stages[i].InputsFrom != "" {
			continue
		}
		if n := slices.IndexFunc(left, func(m *Contract) bool {
			return m.Type == contract.Type && m.Worker == contract.Worker &&
				m.Evaluator.Handle == contract.Evaluator.Handle && slices.Equal(m.WriteSet, contract.WriteSet)
		}); n >= 0 {
			out[i] = left[n].MissionID
			left = slices.Delete(left, n, n+1)
		}
	}
	var extra []string
	for _, m := range left {
		extra = append(extra, "mission "+m.MissionID+" matches no stage")
	}
	for _, id := range unreadable {
		extra = append(extra, "mission "+id+" cannot be read")
	}
	if len(extra) > 0 {
		return nil, fmt.Errorf("its run has %s; abandon or repair before it is resumed", strings.Join(extra, ", "))
	}
	return out, nil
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

// missionsOf returns the stored missions of run, and the IDs of those that
// name it and cannot be read in full.
func (s *Store) missionsOf(run string) (out []*Contract, unreadable []string, err error) {
	scan, err := s.scanMissions()
	if err != nil {
		return nil, nil, err
	}
	for _, id := range scan.ids {
		if c := scan.contracts[id]; c.Pipeline == run {
			out = append(out, c)
		}
	}
	for _, id := range scan.unread {
		if s.namesRun(id, run) {
			unreadable = append(unreadable, id)
		}
	}
	return out, unreadable, nil
}

// namesRun reports whether the contract of mission id names run, reading that
// one field: the rest of the file may be what cannot be read.
func (s *Store) namesRun(id, run string) bool {
	path, err := s.contractPath(id)
	if err != nil || rejectSymlink(path) != nil {
		return false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var claim struct {
		Pipeline string `yaml:"pipeline"`
	}
	return yaml.Unmarshal(data, &claim) == nil && claim.Pipeline == run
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
// stopped in, and marks its item on the parent's record. It returns the notes
// of the start.
func (s *Store) startChild(sources HashSources, parent string, i int, child *Pipeline, c childStart, now time.Time,
) (notes []string, err error) {
	var r *Run
	switch {
	case c.recorded:
	case len(c.stored) == 0:
		r, err = StartRun(s, sources, child, c.contracts, c.in, now)
	default:
		r, err = s.finishRun(sources, child, c, now)
	}
	if err != nil {
		return nil, err
	}
	if r != nil {
		notes = r.Notes
	}
	return notes, s.updateStage(parent, i, func(rs *RunStage) {
		for n := range rs.Items {
			if rs.Items[n].Run == c.item.Run {
				rs.Items[n].Started = true
			}
		}
	})
}

// finishRun creates the first missions of a child that a stopped start did not
// reach, and writes its record.
func (s *Store) finishRun(sources HashSources, child *Pipeline, c childStart, now time.Time) (*Run, error) {
	r, err := checkedRun(s, child, c.contracts, c.in, now)
	if err != nil {
		return nil, err
	}
	stored, err := stageMatches(child, c.contracts, c.stored, nil)
	if err != nil {
		return nil, err
	}
	for i, contract := range c.contracts {
		if child.Stages[i].InputsFrom != "" {
			continue
		}
		if id, ok := stored[i]; ok {
			r.Stages[i].Missions = []string{id}
			continue
		}
		run := contract.Pipeline
		if err := s.ApplyServerFields(contract, now, sources); err != nil {
			return nil, fmt.Errorf("stage %q: %w", child.Stages[i].Name, err)
		}
		contract.Pipeline, contract.DependsOn = run, nil
		if err := s.Create(contract); err != nil {
			return nil, fmt.Errorf("stage %q: %w", child.Stages[i].Name, err)
		}
		r.Stages[i].Missions = []string{contract.MissionID}
	}
	return r, s.writeRun(r)
}

// varsText is the variables as one string, in key order.
func varsText(vars map[string]string) string {
	pairs := make([]string, 0, len(vars))
	for _, k := range slices.Sorted(maps.Keys(vars)) {
		pairs = append(pairs, fmt.Sprintf("%s=%q", k, vars[k]))
	}
	return strings.Join(pairs, " ")
}

// itemName is how a refusal names an item.
func itemName(item RunItem) string {
	return "item " + Printable(item.Ticket)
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
	// lacks says why there is no record to read: childAbsent or
	// childUnreadable, or empty when there is one.
	lacks string
}

const (
	childAbsent     = "absent"
	childUnreadable = "unreadable"
)

// childStatuses derives the child run of each item of stage. path is the runs
// that led to it. A child that is not here, or cannot be read, is unknown and
// named in problems, unless an earlier call has still to start it. Its files
// are another run's, so they do not stop this one.
func (s *Store) childStatuses(stage RunStage, scan *missionScan, path []string) (
	out []ChildStatus, problems []string,
) {
	for _, item := range stage.Items {
		child := ChildStatus{Ticket: item.Ticket, Run: item.Run, State: RunUnknown}
		unreadable := func(err error) {
			child.lacks = childUnreadable
			problems = append(problems, fmt.Sprintf("child run %s cannot be read: %v", item.Run, err))
		}
		recorded, err := s.hasRunRecord(item.Run)
		switch {
		case err != nil:
			unreadable(err)
		case !recorded && !item.Started:
			child.State = StageReady
		case !recorded:
			child.lacks = childAbsent
			problems = append(problems, fmt.Sprintf(
				"child run %s is not in this copy; it may not be published or fetched yet", item.Run))
		case slices.Contains(path, item.Run):
			unreadable(errors.New("it is a child of itself"))
		default:
			r, err := s.LoadRun(item.Run)
			if err != nil {
				unreadable(err)
				break
			}
			st, err := s.deriveUnder(r, scan, path)
			if err != nil {
				problems = append(problems, fmt.Sprintf("child run %s: %v", item.Run, err))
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
	return out, problems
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
	if slices.ContainsFunc(children, func(c ChildStatus) bool { return c.State != RunPassed }) {
		return RunUnknown
	}
	return RunPassed
}
