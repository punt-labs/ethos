package mission

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// PipelinePlan is the JSON of a pipeline start, one shape for the CLI and the
// MCP tool. Only the MCP tool sets Warnings; the CLI prints them on stderr.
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
// in their order, as they are stored under repoRoot: redacted as the contract
// writer redacts them. A list with no entries is [] in JSON, never null. It
// fails when a contract cannot be redacted.
func PlanPipeline(repoRoot string, stages []Stage, contracts []*Contract, dryRun bool) (PipelinePlan, error) {
	plan := PipelinePlan{DryRun: dryRun, Missions: make([]PlannedMission, len(contracts))}
	for i, c := range contracts {
		stored, err := asStored(repoRoot, c)
		if err != nil {
			made := ""
			if !dryRun {
				made = fmt.Sprintf("run %s was started, but its plan cannot be shown: ", c.Pipeline)
			}
			return PipelinePlan{}, fmt.Errorf("pipeline start: %sstage %q: %w", made, stages[i].Name, err)
		}
		plan.Pipeline, plan.Run = stored.Pipeline, stored.Pipeline
		plan.Missions[i] = PlannedMission{
			Stage:           stages[i].Name,
			ID:              stored.MissionID,
			Type:            stored.Type,
			DependsOn:       append([]string{}, stored.DependsOn...),
			Worker:          stored.Worker,
			Evaluator:       stored.Evaluator.Handle,
			WriteSet:        append([]string{}, stored.WriteSet...),
			SuccessCriteria: append([]string{}, stored.SuccessCriteria...),
			Context:         stored.Context,
			Ticket:          stored.Inputs.Ticket,
			BudgetMinutes:   stored.Budget.Minutes,
		}
	}
	return plan, nil
}

// asStored returns c as its contract file reads back.
func asStored(repoRoot string, c *Contract) (Contract, error) {
	var stored Contract
	data, _, err := RedactedYAMLNotify(repoRoot, *c)
	if err != nil {
		return stored, err
	}
	err = yaml.Unmarshal(data, &stored)
	return stored, err
}

// Depends is the depends_on cell of a stage's table row.
func (m PlannedMission) Depends() string {
	if len(m.DependsOn) == 0 {
		return "(none)"
	}
	return strings.Join(m.DependsOn, ", ")
}

// Details is what a dry run prints under the table: the context every stage
// shares, once, then a block for each stage with its own context.
func (p PipelinePlan) Details() string {
	shared, own := p.splitContext()
	var b strings.Builder
	if shared != "" {
		b.WriteString("context of every stage:\n")
		writeIndented(&b, "    ", "    ", shared)
		b.WriteByte('\n')
	}
	for i, m := range p.Missions {
		if i > 0 {
			b.WriteByte('\n')
		}
		m.writeBlock(&b, own[i], shared != "")
	}
	return b.String()
}

// splitContext splits off the trailing paragraphs that the context of every
// stage ends with, as --context does. One stage shares nothing.
func (p PipelinePlan) splitContext() (shared string, own []string) {
	own = make([]string, len(p.Missions))
	lines := make([][]string, len(p.Missions))
	for i, m := range p.Missions {
		own[i] = m.Context
		lines[i] = strings.Split(m.Context, "\n")
	}
	if len(lines) < 2 {
		return "", own
	}
	// line is the n-th line from the end of context i.
	line := func(i, n int) string { return lines[i][len(lines[i])-n] }
	n := 0
	for same := true; same; {
		for i := range lines {
			same = same && n < len(lines[i]) && line(i, n+1) == line(0, n+1)
		}
		if same {
			n++
		}
	}
	// The shared part starts a paragraph in every stage.
	starts := func(i int) bool { return n == len(lines[i]) || line(i, n+1) == "" }
	for i := 0; i < len(lines); i++ {
		for n > 0 && !starts(i) {
			n, i = n-1, 0
		}
	}
	if n == 0 {
		return "", own
	}
	shared = strings.Trim(strings.Join(lines[0][len(lines[0])-n:], "\n"), "\r\n")
	if strings.TrimSpace(shared) == "" {
		return "", own
	}
	for i := range lines {
		own[i] = strings.TrimRight(strings.Join(lines[i][:len(lines[i])-n], "\n"), "\r\n")
	}
	return shared, own
}

// writeBlock writes the stage's block with context as its own context. An
// unset field prints as "-", so that its absence is seen.
func (m PlannedMission) writeBlock(b *strings.Builder, context string, hasShared bool) {
	minutes := "-"
	if m.BudgetMinutes > 0 {
		minutes = fmt.Sprintf("%d minutes", m.BudgetMinutes)
	}
	fmt.Fprintf(b, "%s (%s)\n  worker: %s\n  evaluator: %s\n  ticket: %s\n  time box: %s\n",
		m.Stage, m.ID, PlanCell(m.Worker), PlanCell(m.Evaluator), PlanCell(m.Ticket), minutes)
	writeList(b, "write set", m.WriteSet)
	writeList(b, "success criteria", m.SuccessCriteria)
	switch {
	case strings.TrimSpace(context) != "":
		b.WriteString("  context:\n")
		writeIndented(b, "    ", "    ", context)
	case hasShared:
		b.WriteString("  context: only that of every stage\n")
	default:
		b.WriteString("  context: -\n")
	}
}

// PlanCell is a one-line value of a plan as printed: "-" when unset.
func PlanCell(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return Printable(s)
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

// planWidth is the column a plan's text is wrapped at.
const planWidth = 76

// writeIndented writes text with first before its first line and rest before
// each further one, wrapping long lines under their own indent. A trailing
// newline, as a YAML block has, is dropped. Tabs are expanded and the CR of a
// CRLF dropped, so that Printable does not quote ordinary text.
func writeIndented(b *strings.Builder, first, rest, text string) {
	indent := first
	for _, line := range strings.Split(strings.TrimRight(text, "\r\n"), "\n") {
		line = strings.ReplaceAll(strings.TrimSuffix(line, "\r"), "\t", "    ")
		if line == "" {
			b.WriteByte('\n')
			indent = rest
			continue
		}
		line = Printable(line)
		body := strings.TrimLeft(line, " ")
		lead := line[:len(line)-len(body)]
		hang := rest + lead
		if strings.HasPrefix(body, "- ") || strings.HasPrefix(body, "* ") {
			hang += "  "
		}
		for i, part := range wrap(body, planWidth-len(indent)-len(lead), planWidth-len(hang)) {
			if i == 0 {
				fmt.Fprintf(b, "%s%s%s\n", indent, lead, part)
			} else {
				fmt.Fprintf(b, "%s%s\n", hang, part)
			}
		}
		indent = rest
	}
}

// wrap breaks line at spaces into parts of at most first and then rest
// characters. A word longer than that, and a `quoted command`, stay whole.
func wrap(line string, first, rest int) []string {
	var words []string
	open := false
	for _, w := range strings.Split(line, " ") {
		if open {
			words[len(words)-1] += " " + w
		} else {
			words = append(words, w)
		}
		open = open != (strings.Count(w, "`")%2 == 1)
	}
	var parts []string
	part, width := words[0], first
	for _, w := range words[1:] {
		if w != "" && part != "" && utf8.RuneCountInString(part)+1+utf8.RuneCountInString(w) > width {
			parts = append(parts, strings.TrimRight(part, " "))
			part, width = w, rest
			continue
		}
		part += " " + w
	}
	return append(parts, part)
}
