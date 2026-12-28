package main

import (
	"fmt"
	"os"
	"text/tabwriter"

	"github.com/punt-labs/ethos/v4/internal/enable"
	"github.com/punt-labs/ethos/v4/internal/layout"
	"github.com/spf13/cobra"
)

var pipelinePickCmd = &cobra.Command{
	Use:   "pick",
	Short: "Show which pipeline fits which situation",
	Long: `Show which pipeline fits which situation.

Prints one row per template that states a when line, sorted by pipeline
name, from the same layers as list. A template without a when line has
no row; list shows it. A template that cannot be read is an error,
because a table without it would be incomplete.

Use --json for an array of {"when", "pipeline"} objects.

Example:
  ethos pipeline pick
  ethos pipeline start build --leader <leader> --worker <worker> --evaluator <evaluator> --ticket PL-1 --var feature=login --var target=internal/login --dry-run`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		return runPipelinePick()
	},
}

func runPipelinePick() error {
	globalRoot, err := layout.MachineRoot()
	if err != nil {
		return fmt.Errorf("pipeline pick: cannot determine home directory: %w", err)
	}
	rows, err := enable.PipelineRows(repoLayerForStores(), resolveBundleRoot(), globalRoot)
	if err != nil {
		return fmt.Errorf("pipeline pick: %w", err)
	}
	if jsonOutput {
		printJSON(rows)
		return nil
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintf(tw, "SITUATION\tPIPELINE\n")
	for _, r := range rows {
		fmt.Fprintf(tw, "%s\t%s\n", r.When, r.Pipeline)
	}
	return tw.Flush()
}
