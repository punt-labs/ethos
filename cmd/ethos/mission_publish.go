package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/punt-labs/ethos/v4/internal/gitenv"
	"github.com/punt-labs/ethos/v4/internal/hook"
	"github.com/punt-labs/ethos/v4/internal/layout"
	"github.com/punt-labs/ethos/v4/internal/mission"
	"github.com/punt-labs/ethos/v4/internal/provenance"
)

// publishFlags are what a publication command takes beside its missions.
type publishFlags struct {
	base string
	adrs []string
}

func (f *publishFlags) add(cmd *cobra.Command) {
	cmd.Flags().StringVar(&f.base, "base", "HEAD^", "Ancestor base reference for branch line-association evidence")
	cmd.Flags().StringSliceVar(&f.adrs, "adr", nil, "Additional explicit ADR IDs (comma-separated or repeated); linked ADRs are automatic")
}

func newMissionPublishCommand() *cobra.Command {
	var flags publishFlags
	cmd := &cobra.Command{
		Use:   "publish <id>...",
		Short: "Publish complete selected blame records into this checkout and its actual index",
		Long: `Snapshot repository mission contracts (including inline round decisions), all results,
delegations, shared corrections, linked/explicit ADRs and selected summary rows.
Exclude forensic trace. Preserve unrelated checkout and staged files. Refuse
divergent selected targets or source/index blob differences. Failures may leave
reported checkout copies, but never partly install the actual index.

Commit the publication, then use ethos provenance message <head> to generate a
squash body. Pass it to gh pr merge --squash --match-head-commit SHA --body-file
GENERATED. Fetch the actual merge commit and run ethos provenance verify <mergeSHA>.
Ethos makes no remote calls and does not report merge success itself.`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return publishMissions(cmd, args, flags, nil)
		},
	}
	flags.add(cmd)
	return cmd
}

// publishMissions publishes the missions ids and prints the receipt. open are
// missions left out because they have not ended; they are named with it.
func publishMissions(cmd *cobra.Command, ids []string, flags publishFlags, open []string) error {
	roots := currentRoots()
	policy, err := roots.Located.Layout()
	if err != nil {
		return fmt.Errorf("publish: %w", err)
	}
	env, err := gitenv.ActualIndexEnv()
	if err != nil {
		return err
	}
	globalRoot, err := layout.MachineRoot()
	if err != nil {
		return fmt.Errorf("publish: home directory: %w", err)
	}
	store := mission.NewRepositoryStore(policy, globalRoot).
		WithArchetypeStore(hook.ArchetypeStore(roots.storeRoot(), globalRoot))
	snapshot, err := store.SnapshotSelection(cmd.Context(), ids, flags.adrs)
	if err != nil {
		return err
	}
	publisher := provenance.Publisher{Policy: policy, Repository: provenance.Repository{Root: roots.Checkout, Env: env}}
	receipt, publishErr := publisher.Publish(cmd.Context(), snapshot, flags.base)
	if jsonOutput {
		result := struct {
			Receipt provenance.Receipt `json:"receipt"`
			Open    []string           `json:"missions_open,omitempty"`
			Error   string             `json:"error,omitempty"`
		}{Receipt: receipt, Open: open}
		if publishErr != nil {
			result.Error = publishErr.Error()
		}
		if err := json.NewEncoder(cmd.OutOrStdout()).Encode(result); err != nil {
			return errors.Join(publishErr, err)
		}
		return publishErr
	}
	var out strings.Builder
	fmt.Fprintf(&out, "Manifest: %s\nActual index installed: %t\nIndex crash durability: %s\nCheckout files copied: %d\n",
		receipt.Manifest, receipt.IndexInstalled, receipt.Durability, len(receipt.Copied))
	for _, path := range receipt.Replaced {
		fmt.Fprintf(&out, "Replaced uncommitted manifest: %s\n", path)
	}
	for _, id := range receipt.RunsWithoutRecord {
		fmt.Fprintf(&out, "Run without a record: %s (its missions are published without one)\n", id)
	}
	for _, run := range receipt.NotCarried {
		fmt.Fprintf(&out, "Run %s: not in this publication or HEAD: %s\n", run.Run, strings.Join(run.Missions, ", "))
	}
	if len(receipt.Unread) > 0 {
		fmt.Fprintf(&out, "Unreadable missions, which may belong to these runs: %s\n", strings.Join(receipt.Unread, ", "))
	}
	if len(open) > 0 {
		fmt.Fprintf(&out, "Still open, not published: %s\n", strings.Join(open, ", "))
	}
	for _, path := range receipt.Copied {
		fmt.Fprintln(&out, path)
	}
	if _, err := fmt.Fprint(cmd.OutOrStdout(), out.String()); err != nil {
		return errors.Join(publishErr, err)
	}
	return publishErr
}

func init() { missionCmd.AddCommand(newMissionPublishCommand()) }
