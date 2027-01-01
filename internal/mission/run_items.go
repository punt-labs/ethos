package mission

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"strings"
	"time"
)

// Item is one piece of work a pipeline stage starts a child run for.
type Item struct {
	Ticket  string            `yaml:"ticket,omitempty" json:"ticket,omitempty" redact:"path"`
	Vars    map[string]string `yaml:"vars,omitempty" json:"vars,omitempty"`
	Context string            `yaml:"context,omitempty" json:"context,omitempty"`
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
	Run    string `json:"run"`
}

// childStart is a child run checked and ready to be started.
type childStart struct {
	item      RunItem
	contracts []*Contract
	in        RunInput
}

// nextItems starts one child run for each item, for the pipeline stage of st.
// Every child is checked before any is started, and the record holds the items
// with their run IDs before the first starts.
func (s *Store) nextItems(sources HashSources, st *RunStatus, p NextParams, now time.Time) (*NextResult, error) {
	i := slices.IndexFunc(st.Run.Stages, func(rs RunStage) bool {
		return rs.Pipeline != "" && (p.Stage == "" || rs.Name == p.Stage)
	})
	if i < 0 {
		return nil, fmt.Errorf("%s: run %q has no stage that starts pipelines under that name",
			argName(p.ArgPrefix, "items", "items"), st.ID)
	}
	stage := st.Run.Stages[i]
	if st.Stages[i].State == StageWaiting {
		return nil, s.waiting(st, st.Stages[i], "")
	}
	if p.Children.Pipelines == nil {
		return nil, fmt.Errorf("stage %q starts pipelines, and no template store was given", stage.Name)
	}
	child, err := p.Children.Pipelines.Load(stage.Pipeline)
	if err != nil {
		return nil, fmt.Errorf("stage %q: %w", stage.Name, err)
	}
	var added []RunItem
	for _, item := range p.Items {
		id, err := generatePipelineID(child.Name, now)
		if err != nil {
			return nil, fmt.Errorf("stage %q: %w", stage.Name, err)
		}
		added = append(added, RunItem{Ticket: item.Ticket, Vars: item.Vars, Context: item.Context, Run: id})
	}
	starts, err := s.checkChildren(sources, &st.Run, child, added, p, now)
	if err != nil {
		return nil, fmt.Errorf("stage %q: %w", stage.Name, err)
	}
	res := &NextResult{Run: &st.Run}
	if p.DryRun {
		for _, c := range starts {
			res.Children = append(res.Children, ChildRun{Stage: stage.Name, Ticket: c.item.Ticket})
		}
		return res, nil
	}
	err = s.updateStage(st.ID, i, func(rs *RunStage) { rs.Items = append(rs.Items, added...) })
	if err != nil {
		return nil, fmt.Errorf("stage %q: recording the items: %w", stage.Name, err)
	}
	for _, c := range starts {
		if err := s.startChild(sources, st.ID, i, child, c, now); err != nil {
			return res, fmt.Errorf("stage %q: %s: %w", stage.Name, itemName(c.item), err)
		}
		res.Children = append(res.Children, ChildRun{Stage: stage.Name, Ticket: c.item.Ticket, Run: c.item.Run})
	}
	return res, nil
}

// checkChildren expands child for each item and runs the checks a start runs,
// and that no two children claim the same files.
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
	in := RunInput{Vars: item.Vars, Parent: parent.ID, Context: context}
	if _, err := CheckRun(s, child, contracts, in, now); err != nil {
		return childStart{}, err
	}
	if err := CheckPipelineMissions(s, sources, child, contracts, now); err != nil {
		return childStart{}, err
	}
	return childStart{item: item, contracts: contracts, in: in}, nil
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

// startChild starts the child run of c and marks its item on the parent's
// record.
func (s *Store) startChild(sources HashSources, parent string, i int, child *Pipeline, c childStart, now time.Time) error {
	if _, err := s.LoadRun(c.item.Run); err != nil {
		path, _, _, _ := s.encodeRun(&Run{ID: c.item.Run})
		if _, statErr := publicationRead(path); !errors.Is(statErr, fs.ErrNotExist) {
			return err
		}
		if _, err := StartRun(s, sources, child, c.contracts, c.in, now); err != nil {
			return err
		}
	}
	return s.updateStage(parent, i, func(rs *RunStage) {
		for n := range rs.Items {
			if rs.Items[n].Run == c.item.Run {
				rs.Items[n].Started = true
			}
		}
	})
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
