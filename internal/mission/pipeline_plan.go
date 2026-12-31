package mission

import (
	"fmt"
	"strings"
)

// PipelinePlan is the JSON of a pipeline start, the same from the CLI and the
// MCP tool.
type PipelinePlan struct {
	Pipeline string           `json:"pipeline"`
	Run      string           `json:"run"` // the same ID, as status names it
	DryRun   bool             `json:"dry_run,omitempty"`
	Missions []PlannedMission `json:"missions"`
	Warnings []string         `json:"warnings,omitempty"`
}

// PlannedMission is one stage's contract, as a dry run plans it or a start
// stored it. An unset ticket, context or time box is empty or zero.
type PlannedMission struct {
	Stage           string   `json:"stage"`
	ID              string   `json:"id"`
	Type            string   `json:"type"`
	DependsOn       []string `json:"depends_on"`
	Worker          string   `json:"worker"`
	Evaluator       string   `json:"evaluator"`
	WriteSet        []string `json:"write_set"`
	SuccessCriteria []string `json:"success_criteria"`
	Context         string   `json:"context"`
	Ticket          string   `json:"ticket"`
	BudgetMinutes   int      `json:"budget_minutes"`
}

// PlanPipeline describes the contracts of a start of stages, one per stage and
// in their order. A list with no entries is [] in JSON, never null.
func PlanPipeline(stages []Stage, contracts []*Contract, dryRun bool) PipelinePlan {
	plan := PipelinePlan{DryRun: dryRun, Missions: make([]PlannedMission, len(contracts))}
	for i, c := range contracts {
		plan.Pipeline, plan.Run = c.Pipeline, c.Pipeline
		plan.Missions[i] = PlannedMission{
			Stage:           stages[i].Name,
			ID:              c.MissionID,
			Type:            c.Type,
			DependsOn:       append([]string{}, c.DependsOn...),
			Worker:          c.Worker,
			Evaluator:       c.Evaluator.Handle,
			WriteSet:        append([]string{}, c.WriteSet...),
			SuccessCriteria: append([]string{}, c.SuccessCriteria...),
			Context:         c.Context,
			Ticket:          c.Inputs.Ticket,
			BudgetMinutes:   c.Budget.Minutes,
		}
	}
	return plan
}

// Depends is the depends_on cell of a stage's table row.
func (m PlannedMission) Depends() string {
	if len(m.DependsOn) == 0 {
		return "(none)"
	}
	return strings.Join(m.DependsOn, ", ")
}

// Details is the block a dry run prints for the stage under the table. An
// unset field prints as "-", so that its absence is seen.
func (m PlannedMission) Details() string {
	var b strings.Builder
	minutes := "-"
	if m.BudgetMinutes > 0 {
		minutes = fmt.Sprintf("%d minutes", m.BudgetMinutes)
	}
	ticket := "-"
	if m.Ticket != "" {
		ticket = Printable(m.Ticket)
	}
	fmt.Fprintf(&b, "%s (%s)\n  worker: %s\n  evaluator: %s\n  ticket: %s\n  time box: %s\n",
		m.Stage, m.ID, Printable(m.Worker), Printable(m.Evaluator), ticket, minutes)
	writeList(&b, "write set", m.WriteSet)
	writeList(&b, "success criteria", m.SuccessCriteria)
	if m.Context == "" {
		b.WriteString("  context: -\n")
		return b.String()
	}
	b.WriteString("  context:\n")
	writeIndented(&b, "    ", "    ", m.Context)
	return b.String()
}

func writeList(b *strings.Builder, label string, items []string) {
	if len(items) == 0 {
		fmt.Fprintf(b, "  %s: -\n", label)
		return
	}
	fmt.Fprintf(b, "  %s:\n", label)
	for _, item := range items {
		writeIndented(b, "    - ", "      ", item)
	}
}

// writeIndented writes text with first before its first line and rest before
// each further one. A trailing newline, as a YAML block has, is dropped.
func writeIndented(b *strings.Builder, first, rest, text string) {
	indent := first
	for _, line := range strings.Split(strings.TrimRight(text, "\n"), "\n") {
		if line == "" {
			b.WriteByte('\n')
		} else {
			fmt.Fprintf(b, "%s%s\n", indent, Printable(line))
		}
		indent = rest
	}
}
