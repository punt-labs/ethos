package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/punt-labs/ethos/v4/internal/bundle"
	"github.com/punt-labs/ethos/v4/internal/identity"
	"github.com/punt-labs/ethos/v4/internal/layout"
	"github.com/punt-labs/ethos/v4/internal/mission"
	"github.com/spf13/cobra"
)

// pipelineStore returns a PipelineStore over repo-local, active bundle,
// built-in and user-global templates: repo layer from repoLayerForStores,
// bundle from resolveBundleRoot, global from ~/.punt-labs/ethos.
func pipelineStore() *mission.PipelineStore {
	globalRoot, err := layout.MachineRoot()
	if err != nil {
		fmt.Fprintf(os.Stderr, "ethos: pipeline: cannot determine home directory: %v\n", err)
		exitProcess(1, err)
	}
	repoRoot := repoLayerForStores()
	bundleRoot := resolveBundleRoot()
	return mission.NewPipelineStoreWithBundle(repoRoot, bundleRoot, globalRoot)
}

// repoLayerForStores is the repository's .punt-labs/ethos for the type and
// template stores, whether or not the directory exists, or "" outside a
// repository. The stores read the repository's resolution through it: a
// repository with only a bundle may be repo-only.
func repoLayerForStores() string {
	root := storeRootForStores()
	if root == "" {
		return ""
	}
	return filepath.Join(root, ".punt-labs", "ethos")
}

// --- pipeline (bare command) ---

var pipelineCmd = &cobra.Command{
	Use:     "pipeline",
	Short:   "Run multi-stage work from templates",
	GroupID: "mission",
	Args:    cobra.NoArgs,
}

// --- pipeline list ---

var pipelineListCmd = &cobra.Command{
	Use:   "list",
	Short: "List available pipelines, or runs",
	Long: `List available pipelines.

Discovers pipeline YAML files from four layers: repo-local
(.punt-labs/ethos/pipelines/), the active bundle's pipelines/
directory, the templates built into this binary, and user-global
(~/.punt-labs/ethos/pipelines/). The first layer that has a name
wins, so the user-global layer supplies only names the binary does
not ship. Under resolution: repo-only it is not read.

A template's optional when (the situation it fits) and ends_with (the
deliverable a run ends in) print under its row.

A template that cannot be read is named on stderr and the exit status
is 1; the others are still printed.

With --runs, list the runs instead of the templates, each with its state.
A run started before ethos wrote run records is not listed.

Use --json for a machine-readable array of summaries.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		if pipelineListRuns {
			return runPipelineRuns()
		}
		return runPipelineList()
	},
}

// --- pipeline show ---

var pipelineShowCmd = &cobra.Command{
	Use:   "show <name>",
	Short: "Show pipeline details",
	Long: `Show pipeline details including all stages.

Accepts a pipeline name (the filename without .yaml extension).
In a repository, each worker_role and evaluator_role is followed by the
member of its team who fills it.
Use --json for the full pipeline object.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runPipelineShow(args[0])
	},
}

// --- pipeline status ---

var pipelineStatusCmd = &cobra.Command{
	Use:   "status <run>",
	Short: "Show a run's state and what each stage left",
	Long: `Show a run's state and what each stage left.

A run is one pipeline start. Its state is open, passed, failed,
abandoned or unknown, and so is each stage's. The state is read from the
missions each time; a mission that replaces a stage's mission counts for the
stage. A stage is unknown when a mission it depends on is not in this copy.

A finished stage shows its verdict. A passed stage also shows the pull
request and merge commit, when the default branch's history names the
stage's mission.

Use --json for machine-readable output.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runPipelineStatus(args[0])
	},
}

// --- pipeline start ---

var (
	pipelineStartVars      []string
	pipelineStartLeader    string
	pipelineStartEvaluator string
	pipelineStartWorker    string
	pipelineStartID        string
	pipelineStartDryRun    bool

	pipelineStartStageWorkers    []string
	pipelineStartStageEvaluators []string
	pipelineStartContext         string
	pipelineStartTicket          string
	pipelineStartBudgetMinutes   int
	pipelineStartParent          string
	pipelineListRuns             bool
)

var pipelineStartCmd = &cobra.Command{
	Use:   "start <name>",
	Short: "Generate mission contracts from a pipeline template",
	Long: `Generate mission contracts from a pipeline template.

Starts a run: expands {key} template variables in write_set, context
and success_criteria, creates the mission of each stage that takes no
input, usually one, and records a plan for each later stage. "ethos
pipeline next <run>" creates a later mission once the stage it waits on
has passed. Each mission carries the pipeline ID and depends_on wiring
from inputs_from declarations. With more than one mission, no spawn is
bound: run "ethos pipeline next <run> --stage <name>" before each spawn.

Every stage is checked before any mission is created: contract
validation, evaluator resolution, and write_set overlap with the
missions already open. A failure creates nothing and names the stage,
except that a later stage's overlap is only a warning.
Use --dry-run to run the same checks and preview contracts without
creating them. It prints a table with each stage's worker, evaluator and
dependencies, then the context every stage shares, then each stage's
ticket, time box, write_set, success criteria and own context; "-" marks
one that is not set. A real start prints the same table, without the rest.

A stage's worker is the first of these that is set, and its evaluator the
same way:
  1. --stage-worker stage=handle (--stage-evaluator)
  2. the stage's own worker (evaluator) in the template
  3. --worker (--evaluator)
  4. the member holding the stage's worker_role (evaluator_role) in the
     team named by team: in .punt-labs/ethos.yaml, else in the team with
     the active bundle's name; the first member listed wins

An unknown stage name is refused. A role with no member is refused, and so
is one identity as both worker and evaluator of a stage. A worker and
evaluator who share a role are refused. --context, --ticket and
--budget-minutes apply to every stage; --context is added after the
stage's own context.

Use --json for machine-readable output. Each mission carries stage, id,
type, depends_on, worker, evaluator, write_set, success_criteria, context,
ticket and budget_minutes, in a dry run and in a real start.

Example (check the seven stages of build, creating nothing):
  ethos pipeline start build --leader <leader> --ticket PL-1 --var feature=login --var target=internal/login --dry-run`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		for _, flag := range []string{"worker", "evaluator"} {
			if !cmd.Flags().Changed(flag) {
				continue
			}
			if err := mission.CheckGiven("--"+flag, cmd.Flags().Lookup(flag).Value.String()); err != nil {
				return fmt.Errorf("pipeline start: %w", err)
			}
		}
		return runPipelineStart(args[0])
	},
}

func init() {
	pipelineListCmd.Flags().BoolVar(&pipelineListRuns, "runs", false, "List runs instead of templates")
	pipelineStartCmd.Flags().StringArrayVar(&pipelineStartVars, "var", nil,
		"Template variable as key=value (repeatable)")
	pipelineStartCmd.Flags().StringVar(&pipelineStartLeader, "leader", "",
		"Leader handle for all stages (required)")
	_ = pipelineStartCmd.MarkFlagRequired("leader")
	pipelineStartCmd.Flags().StringVar(&pipelineStartEvaluator, "evaluator", "",
		"Evaluator for every stage with no handle of its own; wins over its role")
	pipelineStartCmd.Flags().StringVar(&pipelineStartWorker, "worker", "",
		"Worker for every stage with no handle of its own; wins over its role")
	pipelineStartCmd.Flags().StringVar(&pipelineStartID, "id", "",
		"Run ID (generated if omitted)")
	pipelineStartCmd.Flags().BoolVar(&pipelineStartDryRun, "dry-run", false,
		"Check every stage and print the contracts without saving")
	pipelineStartCmd.Flags().StringArrayVar(&pipelineStartStageWorkers, "stage-worker", nil,
		"Worker for one stage as stage=handle (repeatable); wins over everything else")
	pipelineStartCmd.Flags().StringArrayVar(&pipelineStartStageEvaluators, "stage-evaluator", nil,
		"Evaluator for one stage as stage=handle (repeatable); wins over everything else")
	pipelineStartCmd.Flags().StringVar(&pipelineStartContext, "context", "",
		"Context added to every stage, after the stage's own")
	pipelineStartCmd.Flags().StringVar(&pipelineStartTicket, "ticket", "",
		"Ticket every stage serves")
	pipelineStartCmd.Flags().IntVar(&pipelineStartBudgetMinutes, "budget-minutes", 0,
		"Time box in minutes for every stage (positive; recorded and shown, not enforced)")
	pipelineStartCmd.Flags().StringVar(&pipelineStartParent, "parent", "",
		"Run this run is part of")

	pipelineCmd.AddCommand(pipelineListCmd, pipelinePickCmd, pipelineShowCmd, pipelineStartCmd, pipelineStatusCmd)
	rootCmd.AddCommand(pipelineCmd)
}

// runPipelineList prints every template that loads. It then fails, naming
// each file that did not, so a short list is never read as a complete one.
func runPipelineList() error {
	ps := pipelineStore()
	// Names come back beside an error about a file List will not read.
	names, listErr := ps.List()
	if names == nil && listErr != nil {
		return fmt.Errorf("pipeline list: %w", listErr)
	}
	var loaded []*mission.Pipeline
	failed := []error{listErr}
	for _, name := range names {
		p, loadErr := ps.Load(name)
		if loadErr != nil {
			failed = append(failed, loadErr)
			continue
		}
		loaded = append(loaded, p)
	}
	if err := printPipelines(loaded); err != nil {
		return fmt.Errorf("pipeline list: %w", err)
	}
	if err := errors.Join(failed...); err != nil {
		return fmt.Errorf("pipeline list: %w", err)
	}
	return nil
}

// printPipelines writes the list as a table, or as JSON under --json.
func printPipelines(pipelines []*mission.Pipeline) error {
	if jsonOutput {
		type entry struct {
			Name        string `json:"name"`
			Description string `json:"description"`
			When        string `json:"when,omitempty"`
			EndsWith    string `json:"ends_with,omitempty"`
			Stages      int    `json:"stages"`
		}
		entries := []entry{}
		for _, p := range pipelines {
			entries = append(entries, entry{
				Name:        p.Name,
				Description: p.Description,
				When:        p.When,
				EndsWith:    p.EndsWith,
				Stages:      len(p.Stages),
			})
		}
		printJSON(entries)
		return nil
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintf(tw, "NAME\tSTAGES\tDESCRIPTION\n")
	for _, r := range pipelines {
		fmt.Fprintf(tw, "%s\t%d\t%s\n", r.Name, len(r.Stages), r.Description)
		// Empty leading cells put these under DESCRIPTION without
		// moving any column.
		if r.When != "" {
			fmt.Fprintf(tw, "\t\twhen: %s\n", r.When)
		}
		if r.EndsWith != "" {
			fmt.Fprintf(tw, "\t\tends_with: %s\n", r.EndsWith)
		}
	}
	return tw.Flush()
}

// teamBinding is the team that fills the roles of a template here.
func teamBinding(is identity.IdentityStore) mission.TeamBinding {
	r := currentRoots()
	if r.ConfigErr != nil {
		return mission.TeamBinding{Missing: fmt.Sprintf("the repository config cannot be read: %v", r.ConfigErr)}
	}
	if storeRootForStores() == "" {
		return mission.TeamBinding{Missing: mission.NoRepository}
	}
	var configTeam, bundleName string
	if r.Config != nil {
		configTeam = r.Config.Team
	}
	if b := activeBundle(); b != nil && b.Source != bundle.SourceLegacy {
		bundleName = b.Name
	}
	return mission.BindTeam(configTeam, bundleName, layeredTeamStore(is))
}

func runPipelineStart(name string) error {
	ps := pipelineStore()
	p, err := ps.Load(name)
	if err != nil {
		return fmt.Errorf("pipeline start: %w", err)
	}

	if err := mission.CheckPipelineID("--", pipelineStartID); err != nil {
		return err
	}

	vars, err := parseVarFlags(pipelineStartVars)
	if err != nil {
		return fmt.Errorf("pipeline start: %w", err)
	}
	stageWorkers, err := parseStageFlags("--stage-worker", pipelineStartStageWorkers)
	if err != nil {
		return fmt.Errorf("pipeline start: %w", err)
	}
	stageEvaluators, err := parseStageFlags("--stage-evaluator", pipelineStartStageEvaluators)
	if err != nil {
		return fmt.Errorf("pipeline start: %w", err)
	}

	globalRoot, err := layout.MachineRoot()
	if err != nil {
		return fmt.Errorf("pipeline start: cannot determine home directory: %w", err)
	}

	repoRoot := repoLayerForStores()
	as := mission.NewArchetypeStoreWithBundle(repoRoot, resolveBundleRoot(), globalRoot)

	is := identityStore()
	now := time.Now()
	contracts, err := mission.ExpandPipeline(p, mission.PipelineParams{
		Leader:    pipelineStartLeader,
		Worker:    pipelineStartWorker,
		Evaluator: pipelineStartEvaluator,
		ID:        pipelineStartID,
		Vars:      vars,
		ArgPrefix: "--",
		Team:      teamBinding(is),
		Exists:    is.Exists,

		StageWorkers:    stageWorkers,
		StageEvaluators: stageEvaluators,
		Context:         pipelineStartContext,
		Ticket:          pipelineStartTicket,
		BudgetMinutes:   pipelineStartBudgetMinutes,
	}, as, now)
	if err != nil {
		return err
	}
	warnWriteSetExpanded(p.Stages, contracts)
	for _, note := range append(mission.UnusedVarNotes(p, vars), mission.UntakenSettingNotes(p,
		pipelineStartWorker, pipelineStartEvaluator, pipelineStartBudgetMinutes)...) {
		fmt.Fprintf(os.Stderr, "ethos: %s\n", note)
	}

	// Check, and save, each contract via the create-path store.
	ms := missionStoreForCreate()
	sources, err := mission.NewLiveHashSources(is, layeredRoleStore(is), layeredTeamStore(is))
	if err != nil {
		return fmt.Errorf("pipeline start: %w", err)
	}
	in := mission.RunInput{Vars: vars, Parent: pipelineStartParent, Context: pipelineStartContext}
	if pipelineStartDryRun {
		notes, err := mission.CheckRun(ms, p, contracts, in, now)
		if err != nil {
			return err
		}
		for _, note := range notes {
			fmt.Fprintf(os.Stderr, "ethos: pipeline start: %s\n", note)
		}
		if err := mission.CheckPipelineMissions(ms, sources, p, contracts, now); err != nil {
			return err
		}
		return printStartResult(ms.RepoRoot(), p.Stages, contracts, true)
	}
	run, err := mission.StartRun(ms, sources, p, contracts, in, now)
	if err != nil {
		return err
	}
	for _, note := range run.Notes {
		fmt.Fprintf(os.Stderr, "ethos: pipeline start: %s\n", note)
	}
	if err := printStartResult(ms.RepoRoot(), p.Stages, contracts, false); err != nil {
		return err
	}
	var made []*mission.Contract
	for _, c := range contracts {
		if c.MissionID != "" {
			made = append(made, c)
		}
	}
	if len(made) == 1 {
		bindStage("start", made[0].MissionID, made[0].Worker, made[0].Leader)
	}
	return nil
}

// warnWriteSetExpanded prints mission.WriteSetNotes on stderr.
func warnWriteSetExpanded(stages []mission.Stage, contracts []*mission.Contract) {
	for _, note := range mission.WriteSetNotes(stages, contracts) {
		fmt.Fprintf(os.Stderr, "ethos: %s\n", note)
	}
}

// parseVarFlags parses --var key=value flags into a map.
func parseVarFlags(flags []string) (map[string]string, error) {
	vars := make(map[string]string, len(flags))
	for _, f := range flags {
		eq := strings.IndexByte(f, '=')
		if eq < 0 {
			return nil, fmt.Errorf("invalid --var %q: expected key=value", f)
		}
		key := f[:eq]
		val := f[eq+1:]
		if key == "" {
			return nil, fmt.Errorf("invalid --var %q: empty key", f)
		}
		vars[key] = val
	}
	return vars, nil
}

// parseStageFlags parses repeated stage=handle flags into a map. flag names
// the option in errors. A stage given twice is an error: one of the two
// would otherwise be dropped without a word.
func parseStageFlags(flag string, values []string) (map[string]string, error) {
	if len(values) == 0 {
		return nil, nil
	}
	out := make(map[string]string, len(values))
	for _, v := range values {
		stage, handle, ok := strings.Cut(v, "=")
		if !ok || stage == "" {
			return nil, fmt.Errorf("invalid %s %q: expected stage=handle", flag, v)
		}
		if _, dup := out[stage]; dup {
			return nil, fmt.Errorf("%s %q given twice", flag, stage)
		}
		out[stage] = handle
	}
	return out, nil
}

// printStartResult outputs the table or JSON for start. A dry run also prints
// each stage's worker and evaluator in the table and its contract under it.
// stages provides the stage names from the pipeline template.
func printStartResult(repoRoot string, stages []mission.Stage, contracts []*mission.Contract, dryRun bool) error {
	if len(contracts) == 0 {
		fmt.Println("No stages in pipeline.")
		return nil
	}

	plan, err := mission.PlanPipeline(repoRoot, stages, contracts, dryRun)
	if err != nil {
		return err
	}
	if jsonOutput {
		printJSON(plan)
		return nil
	}

	if dryRun {
		fmt.Printf("Dry run pipeline %s (mission IDs are placeholders, not allocated):\n", plan.Pipeline)
	} else {
		fmt.Printf("Created pipeline run %s:\n", plan.Pipeline)
	}

	if err := printPlanTable(plan); err != nil {
		return err
	}
	if !dryRun {
		if slices.ContainsFunc(plan.Missions, func(m mission.PlannedMission) bool { return m.After != "" }) {
			fmt.Printf("Make a later stage's mission when it is ready: ethos pipeline next %s\n", plan.Pipeline)
		}
		fmt.Printf("State of the run: ethos pipeline status %s\n", plan.Pipeline)
		return nil
	}
	fmt.Printf("\n%s", plan.Details())
	return nil
}

func printPlanTable(plan mission.PipelinePlan) error {
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintf(tw, "STAGE\tMISSION_ID\tTYPE\tWORKER\tEVALUATOR\tDEPENDS_ON\n")
	for _, m := range plan.Missions {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", m.Stage, m.Cell(), m.Kind(),
			mission.PlanCell(m.Worker), mission.PlanCell(m.Evaluator), m.Depends())
	}
	return tw.Flush()
}

func runPipelineShow(name string) error {
	ps := pipelineStore()
	p, err := ps.Load(name)
	if err != nil {
		return fmt.Errorf("pipeline show: %w", err)
	}
	binding := teamBinding(identityStore())
	shown := mission.Show(p, binding)
	if jsonOutput {
		printJSON(shown)
		return nil
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintf(tw, "Pipeline:\t%s\n", p.Name)
	fmt.Fprintf(tw, "Description:\t%s\n", p.Description)
	if p.When != "" {
		fmt.Fprintf(tw, "When:\t%s\n", p.When)
	}
	if p.EndsWith != "" {
		fmt.Fprintf(tw, "Ends with:\t%s\n", p.EndsWith)
	}
	fmt.Fprintf(tw, "Stages:\t%d\n", len(p.Stages))
	if shown.Team != "" {
		fmt.Fprintf(tw, "Team:\t%s\n", shown.Team)
	} else if shown.Missing != "" {
		fmt.Fprintf(tw, "Team:\t(%s)\n", shown.Missing)
	}
	if err := tw.Flush(); err != nil {
		return fmt.Errorf("pipeline show: %w", err)
	}
	if len(p.Stages) > 0 {
		fmt.Println()
		for i, s := range p.Stages {
			fmt.Printf("  %d. %s", i+1, s.Name)
			if s.Archetype != "" {
				fmt.Printf(" (%s)", s.Archetype)
			}
			if s.Pipeline != "" {
				fmt.Printf(" (starts pipeline %s, one run for each item)", s.Pipeline)
			}
			fmt.Println()
			if s.Description != "" {
				fmt.Printf("     %s\n", s.Description)
			}
			if s.Worker != "" {
				fmt.Printf("     worker: %s\n", s.Worker)
			}
			if s.WorkerRole != "" {
				fmt.Printf("     worker_role: %s\n", mission.RoleLine(s.WorkerRole, s.Worker, shown.RoleMembers[s.WorkerRole], shown.Team != ""))
			}
			if s.Evaluator != "" {
				fmt.Printf("     evaluator: %s\n", s.Evaluator)
			}
			if s.EvaluatorRole != "" {
				fmt.Printf("     evaluator_role: %s\n", mission.RoleLine(s.EvaluatorRole, s.Evaluator, shown.RoleMembers[s.EvaluatorRole], shown.Team != ""))
			}
			if s.InputsFrom != "" {
				fmt.Printf("     inputs_from: %s\n", s.InputsFrom)
			}
			if len(s.WriteSet) > 0 {
				fmt.Printf("     write_set:")
				for _, w := range s.WriteSet {
					fmt.Printf(" %s", w)
				}
				fmt.Println()
			}
		}
	}
	return nil
}

func runPipelineStatus(id string) error {
	st, err := missionStore().RunStatus(id)
	if err != nil {
		return fmt.Errorf("pipeline status: %w", err)
	}
	if jsonOutput {
		printJSON(st)
		return nil
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintf(tw, "Run:\t%s\n", st.ID)
	fmt.Fprintf(tw, "Pipeline:\t%s\n", st.Pipeline)
	fmt.Fprintf(tw, "State:\t%s\n", st.State)
	for _, row := range []struct{ label, value string }{
		{"Ticket", st.Ticket},
		{"Branch", st.Branch},
		{"Parent run", st.ParentRun},
		{"Leader", st.Leader},
		{"Started", st.CreatedAt},
	} {
		if row.value != "" {
			fmt.Fprintf(tw, "%s:\t%s\n", row.label, mission.Printable(row.value))
		}
	}
	keys := make([]string, 0, len(st.Vars))
	for k := range st.Vars {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(tw, "Var:\t%s=%s\n", mission.Printable(k), mission.Printable(st.Vars[k]))
	}
	if err := tw.Flush(); err != nil {
		return fmt.Errorf("pipeline status: %w", err)
	}
	fmt.Println()
	fmt.Fprintf(tw, "STAGE\tSTATE\tMISSION\tVERDICT\tPR\tMERGE_COMMIT\n")
	for _, s := range st.Stages {
		pr, commit := "-", "-"
		if s.PullRequest != 0 {
			pr = fmt.Sprintf("#%d", s.PullRequest)
		}
		if s.MergeCommit != "" {
			commit = s.MergeCommit[:min(12, len(s.MergeCommit))]
		}
		id := s.Mission
		switch {
		case len(s.Children) > 0:
			id = "(runs of " + s.Pipeline + ")"
		case s.NoItems:
			id = "(nothing chosen)"
		case s.After != "":
			id = "(after " + s.After + ")"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", s.Name, s.State, id, orDash(s.Verdict), pr, commit)
	}
	if err := tw.Flush(); err != nil {
		return fmt.Errorf("pipeline status: %w", err)
	}
	if err := printChildren(st); err != nil {
		return fmt.Errorf("pipeline status: %w", err)
	}
	if len(st.OtherMissions) > 0 {
		fmt.Println("\nMissions outside the stages:")
		fmt.Fprintf(tw, "MISSION\tSTATE\n")
		for _, m := range st.OtherMissions {
			fmt.Fprintf(tw, "%s\t%s\n", m.Mission, m.State)
		}
		if err := tw.Flush(); err != nil {
			return fmt.Errorf("pipeline status: %w", err)
		}
	}
	for _, p := range st.Problems {
		fmt.Fprintf(os.Stderr, "ethos: pipeline status: %s\n", p)
	}
	return nil
}

// printChildren prints the child runs of the stages that started pipelines.
func printChildren(st *mission.RunStatus) error {
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	header := false
	for _, s := range st.Stages {
		for _, c := range s.Children {
			if !header {
				header = true
				fmt.Fprintf(tw, "\nChild runs:\nSTAGE\tTICKET\tRUN\tSTATE\tAT\n")
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", s.Name, mission.PlanCell(c.Ticket), c.Run, c.State, orDash(c.Stage))
		}
	}
	return tw.Flush()
}

// runPipelineRuns prints every run that can be read. It then fails, naming
// each that cannot, so a short list is never read as a complete one.
func runPipelineRuns() error {
	runs, unread := missionStore().RunList()
	if runs == nil && unread != nil {
		return fmt.Errorf("pipeline list: %w", unread)
	}
	if jsonOutput {
		printJSON(runs)
	} else {
		tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintf(tw, "RUN\tPIPELINE\tSTATE\tTICKET\tBRANCH\n")
		for _, r := range runs {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", r.ID, mission.Printable(r.Pipeline), r.State, mission.Printable(orDash(r.Ticket)), mission.Printable(orDash(r.Branch)))
		}
		if err := tw.Flush(); err != nil {
			return fmt.Errorf("pipeline list: %w", err)
		}
		for _, r := range runs {
			for _, p := range r.Problems {
				fmt.Fprintf(os.Stderr, "ethos: pipeline list: run %s: %s\n", r.ID, p)
			}
		}
	}
	if unread != nil {
		// main prefixes the first line; each further line gets its own.
		return fmt.Errorf("pipeline list: %w", prefixedLines{unread, "ethos: pipeline list: "})
	}
	return nil
}

// prefixedLines is err with prefix on every line after the first.
type prefixedLines struct {
	err    error
	prefix string
}

func (p prefixedLines) Error() string {
	return strings.ReplaceAll(p.err.Error(), "\n", "\n"+p.prefix)
}

func (p prefixedLines) Unwrap() error { return p.err }

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
