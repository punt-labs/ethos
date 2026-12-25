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
}

// Validate reports the first required field the spec lacks. The CLI checks
// its flags before it gets here, so these messages serve the MCP surface.
func (d DispatchSpec) Validate() error {
	switch {
	case strings.TrimSpace(d.Worker) == "":
		return fmt.Errorf("worker is required")
	case strings.TrimSpace(d.Evaluator) == "":
		return fmt.Errorf("evaluator is required")
	case len(d.WriteSet) == 0:
		return fmt.Errorf("write_set is required")
	case len(d.Criteria) == 0:
		return fmt.Errorf("criteria is required")
	case d.Type != "" && !ArchetypeNameValid(d.Type):
		return fmt.Errorf("type %q: must match ^[a-z0-9][a-z0-9_-]*$", d.Type)
	}
	return nil
}

// Contract is the unsaved contract the spec describes. Server-controlled
// fields (ID, status, timestamps, evaluator pin) are left for Dispatch.
func (d DispatchSpec) Contract() Contract {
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
		Budget:          Budget{Rounds: d.Budget, ReflectionAfterEach: true},
	}
}

// Dispatch builds the contract for spec and runs it through the same
// creation path as `mission create`: evaluator pinning, write-set overlap
// check and archetype validation. It returns the stored contract.
func Dispatch(ms *Store, sources HashSources, spec DispatchSpec, now time.Time) (*Contract, error) {
	c := spec.Contract()
	if err := ms.ApplyServerFields(&c, now, sources); err != nil {
		return nil, err
	}
	if err := ms.Create(&c); err != nil {
		return nil, err
	}
	return &c, nil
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
