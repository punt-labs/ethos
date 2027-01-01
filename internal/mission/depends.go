package mission

import (
	"errors"
	"fmt"
	"io/fs"
	"strings"
)

// errDependencyBlocked marks a refusal by the dependency guard, as opposed to
// a failure to read what the guard needs.
var errDependencyBlocked = errors.New("blocked by depends_on")

// blockedError is one refusal by the dependency guard. Its text is the whole
// message; it matches errDependencyBlocked.
type blockedError struct{ msg string }

func (e blockedError) Error() string        { return e.msg }
func (e blockedError) Is(target error) bool { return target == errDependencyBlocked }

// checkDependsOn refuses while any mission in c.DependsOn is unsatisfied,
// naming that mission, its state and the next command. AppendResult and Close
// call it, so a late stage cannot be finished ahead of the stages it takes
// input from.
//
// A dependency is satisfied when it closed with a pass, or when a mission
// that replaces it is satisfied. A mission closed with a pass when its status
// is closed and the result of its current round has verdict pass.
//
// Dependencies are read without their locks. Close and Abandon write the
// terminal contract before the event, and restore the old contract if the
// event append fails, so a read in between sees a state that is then undone.
// Taking the dependency's lock here would nest one mission lock inside
// another, which the lock order does not allow and which deadlocks two
// missions that depend on each other.
func (s *Store) checkDependsOn(c *Contract) error {
	for _, id := range c.DependsOn {
		why, err := s.unmet(c, id)
		if err != nil {
			return fmt.Errorf("mission %q: checking depends_on %q: %w", c.MissionID, id, err)
		}
		if why != "" {
			return blockedError{fmt.Sprintf("mission %q is blocked: depends_on %q %s", c.MissionID, id, why)}
		}
	}
	return nil
}

// unmet returns why c's dependency id is not satisfied and what to run next,
// or "" when it is satisfied.
func (s *Store) unmet(c *Contract, id string) (string, error) {
	abandonSelf := fmt.Sprintf("abandon this mission (ethos mission abandon %s --reason <why>) and dispatch it again", c.MissionID)
	dep, err := s.Load(id)
	if errors.Is(err, fs.ErrNotExist) {
		return "does not exist; " + abandonSelf + " with the right depends_on", nil
	}
	if err != nil {
		return "", err
	}
	state, err := s.unpassedState(dep)
	if err != nil || state == "" {
		return "", err
	}
	if dep.Status == StatusOpen {
		return state + "; " + finishHint(dep), nil
	}
	if dep.Pipeline == "" {
		return state + " and is not part of a pipeline run, so nothing can replace it; " +
			abandonSelf + " without that depends_on", nil
	}
	found, unread, err := s.replacements(dep.Pipeline)
	if err != nil {
		return "", err
	}
	last, err := s.standIn(dep, found, map[string]bool{})
	if err != nil || last == nil {
		return "", err
	}
	why := state
	command := ""
	lastState := state
	if last.MissionID != dep.MissionID {
		if lastState, err = s.unpassedState(last); err != nil {
			return "", err
		}
		why += fmt.Sprintf("; its replacement %q %s", last.MissionID, lastState)
	}
	if last.Status == StatusOpen {
		why += "; " + finishHint(last)
	} else {
		why += fmt.Sprintf("; dispatch a replacement: mission dispatch with pipeline %q and replaces %q",
			last.Pipeline, last.MissionID)
		command = replacementCommand(last.Pipeline, last)
	}
	if len(unread) > 0 {
		why += "; these mission files could not be read and were not searched: " + strings.Join(unread, ", ")
	}
	// Last, so that the line can be copied into a shell as it is.
	if command != "" {
		why += ", or on the command line:\n" + command
	}
	return why, nil
}

// standIn returns nil when dep, or a replacement in any chain from it, closed
// with a pass. Otherwise it returns the mission to act on: an open replacement
// when there is one, else the end of the newest chain, else dep itself. seen
// stops a chain that loops.
func (s *Store) standIn(dep *Contract, found map[string][]*Contract, seen map[string]bool) (*Contract, error) {
	seen[dep.MissionID] = true
	state, err := s.unpassedState(dep)
	if err != nil || state == "" {
		return nil, err
	}
	act := dep
	for _, r := range found[dep.MissionID] {
		if seen[r.MissionID] {
			continue
		}
		last, err := s.standIn(r, found, seen)
		if err != nil || last == nil {
			return nil, err
		}
		if act.Status != StatusOpen {
			act = last
		}
	}
	return act, nil
}

// replacements maps each replaced mission ID to the missions of pipeline run
// that name it in replaces, and returns the IDs whose contract could not be
// read.
//
// It reads every stored mission, because replaces points only from the
// replacement to its target and a finished contract is not rewritten. Two
// limits hold. It runs only for a dependency that has ended without a pass,
// so checking a passed or open one loads that mission alone. It considers only
// missions of run, the one Create holds a replacement to. An unreadable file
// cannot satisfy a dependency, so skipping it only refuses; its run is not
// known, so it is named whatever run it belongs to.
func (s *Store) replacements(run string) (found map[string][]*Contract, unread []string, err error) {
	ids, err := s.List()
	if err != nil {
		return nil, nil, fmt.Errorf("listing missions: %w", err)
	}
	found = make(map[string][]*Contract)
	for _, id := range ids {
		c, err := s.Load(id)
		if err != nil {
			unread = append(unread, id)
			continue
		}
		if c.Pipeline == run && c.Replaces != "" {
			found[c.Replaces] = append(found[c.Replaces], c)
		}
	}
	return found, unread, nil
}

// Replacement is a mission that names another in its replaces.
type Replacement struct {
	MissionID string `json:"mission_id"`
	Status    string `json:"status"`
	Verdict   string `json:"verdict,omitempty"`
}

// ReplacedBy returns the missions that replace c, and says in problem what
// kept the answer from being complete. Only a mission of a pipeline run that
// ended without a pass can have one; for any other it reads no other mission.
func (s *Store) ReplacedBy(c *Contract) (by []Replacement, problem string) {
	if c.Pipeline == "" || c.Status == StatusOpen {
		return nil, ""
	}
	if state, err := s.unpassedState(c); err != nil {
		return nil, err.Error()
	} else if state == "" {
		return nil, ""
	}
	found, unread, err := s.replacements(c.Pipeline)
	if err != nil {
		return nil, err.Error()
	}
	var problems []string
	for _, r := range found[c.MissionID] {
		rep := Replacement{MissionID: r.MissionID, Status: r.Status}
		results, err := s.LoadResults(r.MissionID)
		if err != nil {
			problems = append(problems, err.Error())
		}
		for _, res := range results {
			if res.Round == r.CurrentRound {
				rep.Verdict = res.Verdict
			}
		}
		by = append(by, rep)
	}
	if len(unread) > 0 {
		problems = append(problems, "these mission files could not be read and were not searched: "+strings.Join(unread, ", "))
	}
	return by, strings.Join(problems, "; ")
}

// checkReplaces refuses a contract whose replaces names anything but a mission
// of the same pipeline run that ended without a pass.
func (s *Store) checkReplaces(c *Contract) error {
	if c.Replaces == "" {
		return nil
	}
	target, err := s.Load(c.Replaces)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("replaces %q: no such mission", c.Replaces)
	}
	if err != nil {
		return fmt.Errorf("replaces %q: %w", c.Replaces, err)
	}
	if target.Pipeline == "" {
		return fmt.Errorf("replaces %q: it is not part of a pipeline run, so nothing can replace it", c.Replaces)
	}
	if target.Pipeline != c.Pipeline {
		return fmt.Errorf("replaces %q: it is in pipeline %q; a replacement joins the same run, so set pipeline to %q",
			c.Replaces, target.Pipeline, target.Pipeline)
	}
	if target.Status == StatusOpen {
		return fmt.Errorf("replaces %q: it is still open; finish it or run ethos mission abandon %s --reason <why> first",
			c.Replaces, c.Replaces)
	}
	state, err := s.unpassedState(target)
	if err != nil {
		return fmt.Errorf("replaces %q: %w", c.Replaces, err)
	}
	if state == "" {
		return fmt.Errorf("replaces %q: it closed with a pass, so there is nothing to replace", c.Replaces)
	}
	return nil
}

func finishHint(c *Contract) string {
	return "finish it first: submit its result, then run ethos mission close " + c.MissionID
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
