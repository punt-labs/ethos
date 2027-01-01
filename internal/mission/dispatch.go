package mission

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Defaults for the dispatch fields a caller may leave unset. The CLI flags
// and the MCP method both use them, so the two surfaces mint the same
// contract from the same input.
const (
	DefaultDispatchType   = "implement"
	DefaultDispatchBudget = 2
)

// DispatchSpec is the flag-sized description of one mission: enough to
// build a contract without writing YAML. `ethos mission dispatch` and the
// mission tool's dispatch method both fill one in and call Dispatch.
type DispatchSpec struct {
	Leader      string
	Worker      string
	Evaluator   string
	WriteSet    []string
	ExtractInto []string
	Criteria    []string
	Context     string
	Type        string
	Ticket      string
	Budget      int

	// BudgetMinutes is the optional time box; zero leaves it unset.
	BudgetMinutes int

	// Pipeline is the ID of a pipeline run this mission joins, such as a
	// successor to a failed stage. A mission with a run's ID does not
	// conflict with that run's open missions, as its own stages do not.
	Pipeline string

	// DependsOn lists the IDs of missions this one waits on.
	DependsOn []string

	// Replaces is the ID of an ended mission of the same run that this one
	// stands in for. Create checks the target.
	Replaces string
}

// Validate reports the first required field the spec lacks. The CLI checks
// its flags before it gets here, so these messages serve the MCP surface.
func (d DispatchSpec) Validate() error {
	switch {
	case strings.TrimSpace(d.Worker) == "":
		return fmt.Errorf("worker is required")
	case strings.TrimSpace(d.Evaluator) == "":
		return fmt.Errorf("evaluator is required")
	// A replacement of a stage that claims no files gives no write set; the
	// contract's archetype decides whether that is allowed.
	case len(d.WriteSet) == 0 && d.Replaces == "":
		return fmt.Errorf("write_set is required")
	case len(d.Criteria) == 0:
		return fmt.Errorf("criteria is required")
	}
	if d.BudgetMinutes < 0 {
		return fmt.Errorf("budget_minutes %d must be positive", d.BudgetMinutes)
	}
	if d.Pipeline != "" && !PipelineIDValid(d.Pipeline) {
		return fmt.Errorf("pipeline %q: must match ^[a-z0-9][a-z0-9-]*$ (max %d chars)", d.Pipeline, maxPipelineIDLen)
	}
	for _, id := range d.DependsOn {
		if !IsMissionID(id) {
			return fmt.Errorf("depends_on %q: must be a mission ID like m-YYYY-MM-DD-NNN", id)
		}
	}
	if d.Type != "" {
		if err := checkFileName("type", d.Type); err != nil {
			return err
		}
	}
	return nil
}

// Contract is the unsaved contract the spec describes. Server-controlled
// fields (ID, status, timestamps, evaluator pin) are left for Dispatch.
// An empty type means none was given. The budget is taken as given: the
// CLI flag and the MCP argument default it to DefaultDispatchBudget when
// it is left out, so a zero here was asked for and validation refuses it.
func (d DispatchSpec) Contract() Contract {
	if d.Type == "" {
		d.Type = DefaultDispatchType
	}
	return Contract{
		Leader:          d.Leader,
		Worker:          d.Worker,
		Evaluator:       Evaluator{Handle: d.Evaluator},
		WriteSet:        d.WriteSet,
		ExtractInto:     d.ExtractInto,
		SuccessCriteria: append([]string{}, d.Criteria...),
		Context:         d.Context,
		Type:            d.Type,
		Inputs:          Inputs{Ticket: d.Ticket},
		Budget:          Budget{Rounds: d.Budget, ReflectionAfterEach: true, Minutes: d.BudgetMinutes},
		Pipeline:        d.Pipeline,
		DependsOn:       append([]string(nil), d.DependsOn...),
		Replaces:        d.Replaces,
	}
}

// Dispatch builds the contract for spec and runs it through the same
// creation path as `mission create`: evaluator pinning, write-set overlap
// check and archetype validation. It returns the stored contract.
func Dispatch(ms *Store, sources HashSources, spec DispatchSpec, now time.Time) (*Contract, error) {
	c := spec.Contract()
	if err := checkJoins(ms, spec); err != nil {
		return nil, err
	}
	// A replacement stands in the run under the leader of what it replaces. A
	// target that does not load is left for Create to refuse.
	if spec.Replaces != "" {
		if target, err := ms.Load(spec.Replaces); err == nil {
			c.Leader = target.Leader
		}
	}
	if err := ms.ApplyServerFields(&c, now, sources); err != nil {
		return nil, err
	}
	if err := ms.Create(&c); err != nil {
		return nil, err
	}
	return &c, nil
}

// checkJoins refuses a spec whose pipeline names no run and a spec whose
// depends_on names a mission that does not exist. A pipeline ID carries an
// overlap exemption, so a typo in it would take the exemption from a run
// that is not there. Run before an ID is allocated, it burns none.
func checkJoins(ms *Store, spec DispatchSpec) error {
	if spec.Pipeline == "" && len(spec.DependsOn) == 0 {
		return nil
	}
	ids, runs, err := ms.stored()
	if err != nil {
		return err
	}
	if spec.Pipeline != "" && !runs[spec.Pipeline] {
		return fmt.Errorf("pipeline %q: no stored mission carries it, so there is no run to join", spec.Pipeline)
	}
	for _, id := range spec.DependsOn {
		if !ids[id] {
			return fmt.Errorf("depends_on %q: no such mission", id)
		}
	}
	return nil
}

// SplitPaths splits each value with SplitPathList, the way the CLI splits a
// --write-set or --extract-into value, and returns the entries with one note
// per value that split. field names the argument in the note. A value that
// names no path is kept as it is, so the contract validator refuses it
// instead of the split narrowing the claim without a word.
func SplitPaths(field string, values []string) (entries, notes []string) {
	for _, v := range values {
		parts := SplitPathList(v)
		if len(parts) == 0 {
			entries = append(entries, v)
			continue
		}
		if len(parts) > 1 {
			notes = append(notes, fmt.Sprintf("%s split into %d entries: %s", field, len(parts), QuoteEntries(parts)))
		}
		entries = append(entries, parts...)
	}
	return entries, notes
}

// QuoteEntries renders a path list so a split is visible. Joining on a
// space reproduced the operator's input verbatim -- `zz space/dir.md`
// reported `zz space/dir.md`, which reads as the single path they meant
// rather than the two they got (rsc on PR #415).
func QuoteEntries(entries []string) string {
	quoted := make([]string, len(entries))
	for i, e := range entries {
		quoted[i] = strconv.Quote(e)
	}
	return strings.Join(quoted, ", ")
}
