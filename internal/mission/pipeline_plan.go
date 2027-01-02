package mission

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// PipelinePlan is the JSON of a pipeline start, one shape for the CLI and the
// MCP tool. The CLI also prints Warnings on stderr.
type PipelinePlan struct {
	Pipeline string           `json:"pipeline"`
	Run      string           `json:"run"` // the same ID, as status names it
	DryRun   bool             `json:"dry_run,omitempty"`
	Missions []PlannedMission `json:"missions"`
	// Children are the child runs next started or named.
	Children []ChildRun `json:"children,omitempty"`
	// Message is what next says when there is no mission to name.
	Message  string   `json:"message,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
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
	// Starts is the template a stage starts runs of, in place of a mission.
	Starts string `json:"starts,omitempty"`
	// After is the stage a stage start does not create waits on.
	After string `json:"after,omitempty"`
	// Existing is set by next for a mission it did not make.
	Existing bool `json:"existing,omitempty"`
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
			After:           stages[i].InputsFrom,
			Starts:          stages[i].Pipeline,
		}
		// A stage made later waits on a stage, not yet on a mission.
		if stages[i].InputsFrom != "" {
			plan.Missions[i].DependsOn = []string{}
		}
	}
	return plan, nil
}

// NextPlan describes what next did, in the shape of a start.
func NextPlan(repoRoot string, res *NextResult, dryRun bool) (PipelinePlan, error) {
	stages := make([]Stage, len(res.Missions))
	contracts := make([]*Contract, len(res.Missions))
	for i, m := range res.Missions {
		stages[i], contracts[i] = Stage{Name: m.Stage}, m.Contract
	}
	plan, err := PlanPipeline(repoRoot, stages, contracts, dryRun)
	if err != nil {
		return PipelinePlan{}, err
	}
	plan.Pipeline, plan.Run, plan.Message = res.Run.ID, res.Run.ID, res.Message
	plan.Warnings, plan.Children = res.Warnings, res.Children
	for i, m := range res.Missions {
		plan.Missions[i].Existing = m.Existing
	}
	return plan, nil
}

// Placeholders reports whether a dry run's plan holds a mission ID that was
// not allocated: any mission it would make.
func (p PipelinePlan) Placeholders() bool {
	return slices.ContainsFunc(p.Missions, func(m PlannedMission) bool { return !m.Existing })
}

// Cell is the mission cell of a stage's table row.
func (m PlannedMission) Cell() string {
	if m.After != "" {
		return "(after " + m.After + ")"
	}
	return m.ID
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

// Kind is the type cell of a stage's table row.
func (m PlannedMission) Kind() string {
	if m.Starts != "" {
		return "runs of " + m.Starts
	}
	return m.Type
}

// Depends is the depends_on cell of a stage's table row.
func (m PlannedMission) Depends() string {
	if m.After != "" {
		return m.After
	}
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

// splitContext splits off the trailing paragraphs that every context ends
// with. A stage that starts pipelines has no context and is not compared.
func (p PipelinePlan) splitContext() (shared string, own []string) {
	own = make([]string, len(p.Missions))
	var paras [][]string
	var compared []int
	for i, m := range p.Missions {
		own[i] = m.Context
		if m.Starts == "" {
			paras = append(paras, strings.Split(m.Context, "\n\n"))
			compared = append(compared, i)
		}
	}
	if len(paras) < 2 {
		return "", own
	}
	// back is the paragraph n from the end of context i.
	back := func(i, n int) string { return strings.Trim(paras[i][len(paras[i])-1-n], "\r\n") }
	n := 0
common:
	for ; n < len(paras[0]); n++ {
		for i := range paras {
			if n >= len(paras[i]) || back(i, n) != back(0, n) {
				break common
			}
		}
	}
	shared = strings.Trim(strings.Join(paras[0][len(paras[0])-n:], "\n\n"), "\r\n")
	if strings.TrimSpace(shared) == "" {
		return "", own
	}
	for i := range paras {
		own[compared[i]] = strings.TrimRight(strings.Join(paras[i][:len(paras[i])-n], "\n\n"), "\r\n")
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
	if m.Starts != "" {
		fmt.Fprintf(b, "%s (made by pipeline next, after %s)\n  starts: pipeline %s, one run for each item\n",
			m.Stage, m.After, m.Starts)
		return
	}
	head := m.ID
	if m.After != "" {
		head = "made by pipeline next, after " + m.After
	}
	fmt.Fprintf(b, "%s (%s)\n  worker: %s\n  evaluator: %s\n  ticket: %s\n  time box: %s\n",
		m.Stage, head, PlanCell(m.Worker), PlanCell(m.Evaluator), PlanCell(m.Ticket), minutes)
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

// listItem matches the start of a bulleted or numbered line.
var listItem = regexp.MustCompile(`^([-*]|[0-9]+[.)]) `)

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
		item := listItem.MatchString(body)
		if item {
			hang += "  "
		}
		parts := []string{body}
		// An indented line that is no list item is a command or code to paste.
		if item || len(lead) < 4 {
			parts = wrap(body, planWidth-len(indent)-len(lead), planWidth-len(hang))
		}
		for i, part := range parts {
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
// characters. A word longer than that stays whole, and so do the words from a
// backtick to the one that closes it. A backtick with none after it is text.
func wrap(line string, first, rest int) []string {
	var words []string
	open, seen, ticks := false, 0, strings.Count(line, "`")
	for _, w := range strings.Split(line, " ") {
		if open {
			words[len(words)-1] += " " + w
		} else {
			words = append(words, w)
		}
		seen += strings.Count(w, "`")
		open = seen%2 == 1 && seen < ticks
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
