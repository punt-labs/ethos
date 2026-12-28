package mission

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"sort"

	"gopkg.in/yaml.v3"
)

// checkDependsOn refuses while any mission in c.DependsOn has not closed with
// a pass, naming that mission and its state. AppendResult and Close call it, so
// a late stage cannot be finished ahead of the stages it takes input from.
//
// A mission closed with a pass when its status is closed and the result of its
// current round has verdict pass. Both are final, so reading a dependency
// without its lock cannot turn a refusal into a wrong acceptance.
//
// An abandoned dependency is satisfied by its replacement. The replacements of
// a mission are read from its slot: the missions with the same non-empty
// pipeline and the same depends_on set, in creation order. The slot is a
// succession when every member but the first was created after its predecessor
// was abandoned; its last member then stands for every earlier one. Two members
// that were open at the same time are sibling stages, which no contract field
// tells apart from a replacement, so nothing stands in for either.
func (s *Store) checkDependsOn(c *Contract) error {
	for _, id := range c.DependsOn {
		if err := s.checkDependency(id); err != nil {
			return fmt.Errorf("mission %q is blocked: %w", c.MissionID, err)
		}
	}
	return nil
}

func (s *Store) checkDependency(id string) error {
	dep, err := s.Load(id)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("depends_on %q: no such mission", id)
	}
	if err != nil {
		return fmt.Errorf("depends_on %q: %w", id, err)
	}
	if dep.Status != StatusAbandoned {
		state, err := s.unpassedState(dep)
		if err != nil {
			return fmt.Errorf("depends_on %q: %w", id, err)
		}
		if state != "" {
			return fmt.Errorf("depends_on %q %s; it must close with a pass first", id, state)
		}
		return nil
	}
	last, err := s.replacement(dep)
	if err != nil {
		return fmt.Errorf("depends_on %q is abandoned: finding its replacement: %w", id, err)
	}
	if last == nil {
		return fmt.Errorf("depends_on %q is abandoned and has no replacement", id)
	}
	state, err := s.unpassedState(last)
	if err != nil {
		return fmt.Errorf("depends_on %q is abandoned: replacement %q: %w", id, last.MissionID, err)
	}
	if state != "" {
		return fmt.Errorf("depends_on %q is abandoned and its replacement %q %s", id, last.MissionID, state)
	}
	return nil
}

// unpassedState describes why c has not closed with a pass, or returns ""
// when it has.
func (s *Store) unpassedState(c *Contract) (string, error) {
	if c.Status != StatusClosed {
		return "is " + c.Status, nil
	}
	results, err := s.LoadResults(c.MissionID)
	if err != nil {
		return "", err
	}
	for _, r := range results {
		if r.Round != c.CurrentRound {
			continue
		}
		if r.Verdict != VerdictPass {
			return "is closed with verdict " + r.Verdict, nil
		}
		return "", nil
	}
	return fmt.Sprintf("is closed with no result for round %d", c.CurrentRound), nil
}

// replacement returns the mission standing for the abandoned dep, or nil when
// dep has none. See checkDependsOn for the rule.
func (s *Store) replacement(dep *Contract) (*Contract, error) {
	if dep.Pipeline == "" {
		return nil, nil
	}
	slot, err := s.slot(dep)
	if err != nil {
		return nil, err
	}
	for i := 1; i < len(slot); i++ {
		prev, next := slot[i-1], slot[i]
		// Timestamps are RFC 3339 UTC to the second, so they compare as
		// strings. The stages of one pipeline start share CreatedAt, which
		// the second test excludes even when one is abandoned at once.
		if prev.Status != StatusAbandoned || next.CreatedAt < prev.ClosedAt || next.CreatedAt == prev.CreatedAt {
			return nil, nil
		}
	}
	if len(slot) == 0 || slot[len(slot)-1].MissionID == dep.MissionID {
		return nil, nil
	}
	// Load validates the contract the slot scan only decoded.
	return s.Load(slot[len(slot)-1].MissionID)
}

// slot returns the missions sharing dep's pipeline and depends_on set, oldest
// first. It decodes leniently, so an old contract elsewhere in the store does
// not block the scan, and fails on one it cannot parse, which might be a
// sibling stage.
func (s *Store) slot(dep *Contract) ([]*Contract, error) {
	ids, err := s.List()
	if err != nil {
		return nil, fmt.Errorf("listing missions: %w", err)
	}
	want := sortedIDs(dep.DependsOn)
	var slot []*Contract
	for _, id := range ids {
		path, err := s.contractPath(id)
		if err != nil {
			return nil, err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("reading mission %q: %w", id, err)
		}
		var c Contract
		if err := yaml.Unmarshal(data, &c); err != nil {
			return nil, fmt.Errorf("parsing mission %q: %w", id, err)
		}
		if c.Pipeline == dep.Pipeline && slices.Equal(sortedIDs(c.DependsOn), want) {
			slot = append(slot, &c)
		}
	}
	sort.Slice(slot, func(i, j int) bool {
		if slot[i].CreatedAt != slot[j].CreatedAt {
			return slot[i].CreatedAt < slot[j].CreatedAt
		}
		return slot[i].MissionID < slot[j].MissionID
	})
	return slot, nil
}

func sortedIDs(ids []string) []string {
	out := slices.Clone(ids)
	slices.Sort(out)
	return out
}
