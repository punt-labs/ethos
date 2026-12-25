package mission

import (
	"fmt"
	"strings"
	"time"
)

// PipelineParams are the caller's inputs to instantiating a pipeline.
type PipelineParams struct {
	Leader    string
	Worker    string // default worker; Stage.Worker overrides
	Evaluator string // default evaluator; Stage.Evaluator overrides
	ID        string // pipeline ID; generated when empty
	Vars      map[string]string

	// ArgPrefix is "--" when the inputs came from CLI flags and "" when
	// they came from MCP arguments. It only shapes error text.
	ArgPrefix string
}

// ExpandPipeline checks that every stage resolves a worker and an
// evaluator, then expands p into one unsaved contract per stage. Nothing
// is stored, so a failure here leaves no mission behind. The checks run
// first so the caller gets one clear error instead of a per-stage
// validation failure from deep inside Instantiate.
func ExpandPipeline(p *Pipeline, params PipelineParams, as *ArchetypeStore, now time.Time) ([]*Contract, error) {
	if err := CheckPipelineID(params.ArgPrefix, params.ID); err != nil {
		return nil, err
	}
	if err := unresolvedStages(p, params); err != nil {
		return nil, err
	}
	contracts, err := Instantiate(p, InstantiateOptions{
		PipelineID: params.ID,
		Vars:       params.Vars,
		Leader:     params.Leader,
		Evaluator:  params.Evaluator,
		Worker:     params.Worker,
		Now:        now,
		Archetypes: as,
	})
	if err != nil {
		return nil, fmt.Errorf("pipeline instantiate: %w", err)
	}
	return contracts, nil
}

// CheckPipelineID refuses a caller-supplied pipeline ID that is not a slug.
// An empty id is fine: one is generated. prefix is PipelineParams.ArgPrefix.
// The CLI calls it before parsing --var so the id error comes first.
func CheckPipelineID(prefix, id string) error {
	if id != "" && !PipelineIDValid(id) {
		return fmt.Errorf("%sid %q: must match ^[a-z0-9][a-z0-9-]*$ (max 128 chars)", prefix, id)
	}
	return nil
}

func unresolvedStages(p *Pipeline, params PipelineParams) error {
	var missing []string
	for _, stage := range p.Stages {
		if stage.Worker == "" && params.Worker == "" {
			missing = append(missing, fmt.Sprintf("stage %q has no worker (set stage.worker or pass %sworker)", stage.Name, params.ArgPrefix))
		}
		if stage.Evaluator == "" && params.Evaluator == "" {
			missing = append(missing, fmt.Sprintf("stage %q has no evaluator (set stage.evaluator or pass %sevaluator)", stage.Name, params.ArgPrefix))
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("pipeline %q: cannot resolve required fields:\n  - %s", p.Name, strings.Join(missing, "\n  - "))
	}
	return nil
}

// CreatePipelineMissions stores the contracts ExpandPipeline returned, in
// stage order, through the same create path as `mission create`: evaluator
// pinning, write-set overlap and archetype checks run per stage. Each
// stage's DependsOn is re-derived from InputsFrom once the upstream
// mission has its server-assigned ID. A failing stage leaves the earlier
// stages stored; Store.Create is the only gate that can fail after the
// expansion succeeded.
func CreatePipelineMissions(ms *Store, sources HashSources, p *Pipeline, contracts []*Contract, now time.Time) error {
	for i, c := range contracts {
		// ApplyServerFields overwrites MissionID, timestamps and hash, and
		// does not set Pipeline, so carry it across.
		pipeline := c.Pipeline
		if err := ms.ApplyServerFields(c, now, sources); err != nil {
			return fmt.Errorf("pipeline instantiate: stage %q: %w", p.Stages[i].Name, err)
		}
		c.Pipeline = pipeline

		c.DependsOn = nil
		if from := p.Stages[i].InputsFrom; from != "" {
			found := false
			for j := 0; j < i; j++ {
				if p.Stages[j].Name == from {
					c.DependsOn = []string{contracts[j].MissionID}
					found = true
					break
				}
			}
			if !found {
				return fmt.Errorf("pipeline instantiate: stage %q references unknown upstream stage %q via inputs_from",
					p.Stages[i].Name, from)
			}
		}

		if err := ms.Create(c); err != nil {
			return fmt.Errorf("pipeline instantiate: stage %q (mission %s): %w",
				p.Stages[i].Name, c.MissionID, err)
		}
	}
	return nil
}

// WriteSetNotes names every stage whose write_set grew during template
// expansion, which happens when a var value holds several paths
// (ethos-t2lb).
//
// Splitting is what makes a multi-path var work, but it also widens the
// claim: a stray space in `--var target="zz space/dir.md"` turns one
// intended file into two entries, one of them a whole-tree claim on `zz`
// that admission control enforces against every other mission. The
// instantiate summary shows mission IDs, not paths, so without a note the
// leader has no way to see it.
//
// A SHRINK is reported too, in its own words. Expansion refuses an entry
// that names no path, so a shorter list should be unreachable -- but
// "should be unreachable" is exactly what the silent-omission bug relied
// on (Bugbot on PR #415), and a count that drops without a word is how a
// narrowed write_set ships unnoticed.
func WriteSetNotes(stages []Stage, contracts []*Contract) []string {
	var notes []string
	for i, c := range contracts {
		if i >= len(stages) || c == nil {
			continue
		}
		before, after := len(stages[i].WriteSet), len(c.WriteSet)
		switch {
		case after > before:
			notes = append(notes, fmt.Sprintf(
				"pipeline instantiate: stage %q write_set expanded to %d entries: %s",
				stages[i].Name, after, QuoteEntries(c.WriteSet)))
		case after < before:
			notes = append(notes, fmt.Sprintf(
				"pipeline instantiate: stage %q write_set SHRANK from %d to %d entries: %s — "+
					"an entry named no path; report this, the contract claims less than the pipeline declares",
				stages[i].Name, before, after, QuoteEntries(c.WriteSet)))
		}
	}
	return notes
}
