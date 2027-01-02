package main

import (
	"errors"
	"fmt"
	"os"
	"text/tabwriter"
	"time"

	"github.com/punt-labs/ethos/v4/internal/identity"
	"github.com/punt-labs/ethos/v4/internal/layout"
	"github.com/punt-labs/ethos/v4/internal/mission"
	"github.com/spf13/cobra"
)

var (
	pipelineNextParams                        mission.NextParams
	pipelineNextContext                       string
	pipelineNextWorker, pipelineNextEvaluator string
	pipelineNextMinutes                       int
	pipelineNextItems                         string
)

var pipelineNextCmd = &cobra.Command{
	Use:   "next <run>",
	Short: "Create the missions of the stages that are ready",
	Long: `Create the mission of every stage of a run whose upstream stage has passed.
The contract comes from the plan in the run's record, not from the template.
--write-set and --criteria replace the plan's; --context is added after it.
With no stage ready, the open missions are named and nothing is created.
A single mission whose worker is not the leader takes the next agent spawn.

A stage that starts pipelines takes --items, a file holding a YAML list of
ticket, vars and an optional context, and starts one child run for each. It
takes none of the mission flags. Every item needs a ticket. An item given again
names the run it has. A recorded item that cannot be started fails the command
after the rest is done.
An empty list, [], records that nothing was chosen and passes the stage.
Name the stage with --stage: a run with several such stages requires it. Each
has its own list in the result of the mission that chose the work. For deliver
of iterate, give [] only when that result says its list is empty. Its accept
list is a forecast: after deliver passes, check the tracker and give the stories
as they stand then, adding or removing from the list; give [] only when that
check finds none.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		p := pipelineNextParams
		p.ArgPrefix = "--"
		changed := cmd.Flags().Changed
		if changed("stage") && p.Stage == "" {
			return fmt.Errorf("pipeline next: --stage is empty; name a stage or leave it out")
		}
		if !changed("write-set") {
			p.WriteSet = nil
		} else if p.WriteSet == nil {
			p.WriteSet = []string{}
		}
		if !changed("criteria") {
			p.Criteria = nil
		}
		if changed("context") {
			p.Context = &pipelineNextContext
		}
		if changed("worker") {
			p.Worker = &pipelineNextWorker
		}
		if changed("evaluator") {
			p.Evaluator = &pipelineNextEvaluator
		}
		if changed("budget-minutes") {
			p.BudgetMinutes = &pipelineNextMinutes
		}
		if changed("items") {
			items, err := readItems(pipelineNextItems)
			if err != nil {
				return fmt.Errorf("pipeline next: %w", err)
			}
			p.Items = items
		}
		return runPipelineNext(args[0], p)
	},
}

func init() {
	f := pipelineNextCmd.Flags()
	f.StringVar(&pipelineNextParams.Stage, "stage", "", "create this stage's mission only")
	f.StringSliceVar(&pipelineNextParams.WriteSet, "write-set", nil, "files the stage may change, in place of the plan's")
	f.StringArrayVar(&pipelineNextParams.Criteria, "criteria", nil, "success criterion, in place of the plan's (repeatable)")
	f.StringVar(&pipelineNextContext, "context", "", "text added after the stage's context")
	f.StringVar(&pipelineNextWorker, "worker", "", "worker handle for the stage")
	f.StringVar(&pipelineNextEvaluator, "evaluator", "", "evaluator handle for the stage")
	f.IntVar(&pipelineNextMinutes, "budget-minutes", 0, "time box in minutes")
	f.StringVar(&pipelineNextItems, "items", "", "file of items, one child run each, for a stage that starts pipelines")
	f.BoolVar(&pipelineNextParams.DryRun, "dry-run", false, "show the missions without creating them")
	pipelineCmd.AddCommand(pipelineNextCmd)
}

// readItems reads the file --items names.
func readItems(path string) ([]mission.Item, error) {
	if path == "" {
		return nil, errors.New("--items is empty; name a file or leave it out")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("--items: %w", err)
	}
	return mission.ParseItems(data)
}

// childEnv is what next needs to start a child run, built as start builds it.
func childEnv(is identity.IdentityStore) (mission.ChildEnv, error) {
	global, err := layout.MachineRoot()
	if err != nil {
		return mission.ChildEnv{}, fmt.Errorf("cannot determine home directory: %w", err)
	}
	return mission.ChildEnv{
		Pipelines:  pipelineStore(),
		Archetypes: mission.NewArchetypeStoreWithBundle(repoLayerForStores(), resolveBundleRoot(), global),
		Team:       teamBinding(is),
		Exists:     is.Exists,
	}, nil
}

func runPipelineNext(run string, p mission.NextParams) error {
	is := identityStore()
	sources, err := mission.NewLiveHashSources(is, layeredRoleStore(is), layeredTeamStore(is))
	if err != nil {
		return fmt.Errorf("pipeline next: %w", err)
	}
	if p.Children, err = childEnv(is); err != nil {
		return fmt.Errorf("pipeline next: %w", err)
	}
	ms := missionStoreForCreate()
	// With an error, res still holds the missions made before it.
	res, failed := mission.NextStages(ms, sources, run, p, time.Now())
	if res == nil {
		return failed
	}
	plan, err := mission.NextPlan(ms.RepoRoot(), res, p.DryRun)
	if err != nil {
		return err
	}
	for _, w := range plan.Warnings {
		fmt.Fprintf(os.Stderr, "ethos: pipeline next: %s\n", w)
	}
	// A failure that did nothing has its warnings and its error to print.
	if failed != nil && len(res.Missions)+len(res.Children) == 0 {
		return failed
	}
	if jsonOutput {
		printJSON(plan)
	} else if err := printNext(plan); err != nil {
		return err
	}
	if !p.DryRun && len(res.Missions) == 1 {
		c := res.Missions[0].Contract
		bindStage("next", c.MissionID, c.Worker, c.Leader)
	}
	return failed
}

func printNext(plan mission.PipelinePlan) error {
	if plan.Message != "" {
		fmt.Println(plan.Message)
		return nil
	}
	switch {
	case plan.DryRun && plan.Placeholders():
		fmt.Printf("Dry run of pipeline next %s (mission IDs are placeholders, not allocated):\n", plan.Run)
	case plan.DryRun:
		fmt.Printf("Dry run of pipeline next %s:\n", plan.Run)
	default:
		fmt.Printf("Run %s:\n", plan.Run)
	}
	if len(plan.Missions) > 0 {
		if err := printPlanTable(plan); err != nil {
			return err
		}
	}
	for _, m := range plan.Missions {
		if m.Existing {
			fmt.Printf("Stage %s already has mission %s; worker %s.\n", m.Stage, m.ID, mission.PlanCell(m.Worker))
		}
	}
	if plan.DryRun && len(plan.Missions) > 0 {
		fmt.Printf("\n%s", plan.Details())
	}
	if len(plan.Children) > 0 {
		tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintf(tw, "STAGE\tTICKET\tCHILD_RUN\n")
		for _, c := range plan.Children {
			fmt.Fprintf(tw, "%s\t%s\t%s\n", c.Stage, mission.PlanCell(c.Ticket), orDash(c.Run))
		}
		if err := tw.Flush(); err != nil {
			return fmt.Errorf("pipeline next: %w", err)
		}
		for _, c := range plan.Children {
			if c.Run != "" {
				fmt.Printf("Go on with it: ethos pipeline next %s\n", c.Run)
			}
		}
	}
	return nil
}

// bindStage binds the next spawn to the stage's mission, as dispatch does. A
// mission the leader works has no spawn to bind.
func bindStage(verb, id, worker, leader string) {
	if worker == leader {
		return
	}
	session, _, err := resolveSessionContext()
	if err != nil || session == "" {
		cause := ""
		if err != nil && !errors.Is(err, errNoSession) {
			cause = ": " + err.Error()
		}
		fmt.Fprintf(os.Stderr, "ethos: pipeline %s: no session here, so no spawn is bound to mission %s; "+
			"run ethos mission claim %s in the session that spawns %s%s\n", verb, id, id, worker, cause)
		return
	}
	bindDispatchedMission("pipeline "+verb, id, worker)
}
