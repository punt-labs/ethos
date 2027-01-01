package main

import (
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/punt-labs/ethos/v4/internal/mission"
	"github.com/spf13/cobra"
)

var (
	pipelineNextParams                        mission.NextParams
	pipelineNextContext                       string
	pipelineNextWorker, pipelineNextEvaluator string
	pipelineNextMinutes                       int
)

var pipelineNextCmd = &cobra.Command{
	Use:   "next <run>",
	Short: "Create the missions of the stages that are ready",
	Long: `Create the mission of every stage of a run whose upstream stage has passed.
The contract comes from the plan in the run's record, not from the template.
--write-set and --criteria replace the plan's; --context is added after it.
With no stage ready, the open missions are named and nothing is created.
A single mission whose worker is not the leader takes the next agent spawn.`,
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
	f.BoolVar(&pipelineNextParams.DryRun, "dry-run", false, "show the missions without creating them")
	pipelineCmd.AddCommand(pipelineNextCmd)
}

func runPipelineNext(run string, p mission.NextParams) error {
	is := identityStore()
	sources, err := mission.NewLiveHashSources(is, layeredRoleStore(is), layeredTeamStore(is))
	if err != nil {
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
	if err := printPlanTable(plan); err != nil {
		return err
	}
	for _, m := range plan.Missions {
		if m.Existing {
			fmt.Printf("Stage %s already has mission %s; worker %s.\n", m.Stage, m.ID, mission.PlanCell(m.Worker))
		}
	}
	if plan.DryRun {
		fmt.Printf("\n%s", plan.Details())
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
