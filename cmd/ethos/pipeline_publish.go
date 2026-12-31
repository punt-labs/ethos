package main

import (
	"fmt"

	"github.com/spf13/cobra"
)

func newPipelinePublishCommand() *cobra.Command {
	var flags publishFlags
	cmd := &cobra.Command{
		Use:   "publish <run>",
		Short: "Publish every ended mission of a run and its run record",
		Long: `Publish every ended mission of a run, replacements and missions outside the
stages included, with the run record. It takes no list of ids. It works as
mission publish does, and takes the same --base. Missions still open are named
and left out. Publishing a run again after committing an earlier publication
adds a new manifest; use --base origin/main to cover the whole branch.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ended, open, err := missionStore().RunMissions(args[0])
			if err != nil {
				return fmt.Errorf("pipeline publish: %w", err)
			}
			if len(ended) == 0 {
				return fmt.Errorf("pipeline publish: run %q has no ended mission to publish; close one first: ethos mission close <id>", args[0])
			}
			return publishMissions(cmd, ended, flags, open)
		},
	}
	flags.add(cmd)
	return cmd
}

func init() {
	pipelineCmd.AddCommand(newPipelinePublishCommand())
	// Like mission publish, it reads and writes a repository store.
	storeUses["ethos pipeline publish"] = storeRefuses
}
