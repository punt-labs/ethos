package mission

import (
	"fmt"
	"strings"
	"time"
)

// NextResult is what NextStages did.
type NextResult struct {
	Run    *Run
	Stages []string // the stages given a mission, in run order
	// Contracts are their missions, one for each name in Stages.
	Contracts []*Contract
}

// NextStages creates the mission of every stage of run id that has none and
// whose upstream stage has passed, from the plan in the run's record.
func NextStages(ms *Store, sources HashSources, id string, now time.Time) (*NextResult, error) {
	res := &NextResult{}
	// LoadRun first, so that an unknown run takes no lock.
	if _, err := ms.LoadRun(id); err != nil {
		return nil, fmt.Errorf("pipeline next: %w", err)
	}
	err := ms.withRunLock(id, func() error {
		st, err := ms.RunStatus(id)
		if err != nil {
			return err
		}
		r := &st.Run
		res.Run = r
		for i := range r.Stages {
			// st.Run.Stages is the record; st.Stages is its state.
			if st.Stages[i].State != StageReady {
				continue
			}
			c, err := ms.createPlanned(sources, r, i, decider(st, r.Stages[i].After), now)
			if err != nil {
				return fmt.Errorf("stage %q: %w", r.Stages[i].Name, err)
			}
			r.Stages[i].Missions = []string{c.MissionID}
			r.Stages[i].Plan = nil
			r.Revision++
			if err := ms.writeRun(r); err != nil {
				return fmt.Errorf("stage %q: recording mission %s: %w", r.Stages[i].Name, c.MissionID, err)
			}
			res.Stages = append(res.Stages, r.Stages[i].Name)
			res.Contracts = append(res.Contracts, c)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("pipeline next: %w", err)
	}
	return res, nil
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

// createPlanned stores the mission of stage i of r, which waits on upstream.
func (s *Store) createPlanned(sources HashSources, r *Run, i int, upstream string, now time.Time) (*Contract, error) {
	plan := r.Stages[i].Plan
	context := plan.Context
	if r.Context != "" {
		if context != "" {
			context += "\n\n"
		}
		context += r.Context
	}
	c := &Contract{
		Type:            plan.Type,
		Leader:          r.Leader,
		Worker:          plan.Worker,
		Evaluator:       Evaluator{Handle: plan.Evaluator},
		Inputs:          Inputs{Ticket: plan.Ticket},
		WriteSet:        plan.WriteSet,
		SuccessCriteria: plan.SuccessCriteria,
		Budget:          plan.Budget,
		CurrentRound:    1,
		Context:         context,
		Pipeline:        r.ID,
		DependsOn:       []string{upstream},
	}
	if err := s.ApplyServerFields(c, now, sources); err != nil {
		return nil, err
	}
	if err := s.Create(c); err != nil {
		return nil, fmt.Errorf("mission %s: %w", c.MissionID, err)
	}
	return c, nil
}
