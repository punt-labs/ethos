package main

import (
	"fmt"
	"time"

	"github.com/punt-labs/ethos/v4/internal/mission"
	"github.com/spf13/cobra"
)

var pipelineNextCmd = &cobra.Command{
	Use:   "next <run>",
	Short: "Create the missions of the stages that are ready",
	Long: `Create the mission of every stage of a run whose upstream stage has passed.
The contract comes from the plan in the run's record, not from the template.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runPipelineNext(args[0])
	},
}

func init() {
	pipelineCmd.AddCommand(pipelineNextCmd)
}

func runPipelineNext(run string) error {
	is := identityStore()
	sources, err := mission.NewLiveHashSources(is, layeredRoleStore(is), layeredTeamStore(is))
	if err != nil {
		return fmt.Errorf("pipeline next: %w", err)
	}
	ms := missionStoreForCreate()
	res, err := mission.NextStages(ms, sources, run, time.Now())
	if err != nil {
		return err
	}
	stages := make([]mission.Stage, len(res.Stages))
	for i, name := range res.Stages {
		stages[i] = mission.Stage{Name: name}
	}
	return printStartResult(ms.RepoRoot(), stages, res.Contracts, false)
}
