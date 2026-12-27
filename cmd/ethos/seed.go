package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/punt-labs/ethos/v4/internal/bundle"
	"github.com/punt-labs/ethos/v4/internal/layout"
	"github.com/punt-labs/ethos/v4/internal/seed"
	"github.com/spf13/cobra"
)

var seedForce bool

var seedCmd = &cobra.Command{
	Use:          "seed",
	Short:        "Deploy starter roles, talents, and skills to global directories",
	GroupID:      "admin",
	Args:         cobra.NoArgs,
	SilenceUsage: true,
	RunE:         runSeed,
}

func init() {
	seedCmd.Flags().BoolVar(&seedForce, "force", false, "Overwrite existing files")
	rootCmd.AddCommand(seedCmd)
}

func runSeed(cmd *cobra.Command, args []string) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("finding home directory: %w", err)
	}
	destRoot, err := layout.MachineRootFromHome(home)
	if err != nil {
		return fmt.Errorf("finding home directory: %w", err)
	}
	skillsRoot := filepath.Join(home, ".claude", "skills")

	// agentsRoot is repo-local, not under destRoot: the seeded review-checklist
	// agents (DES-070) are Claude Code subagent definitions that belong to
	// whichever repo `ethos seed` runs in. Outside a repo there is nowhere to
	// put them, so the category is skipped rather than guessed.
	loc := currentRoots()
	for _, err := range []error{loc.StoreErr, loc.EthosErr, loc.CheckoutErr} {
		if err != nil {
			return fmt.Errorf("seed: locating the repository: %w", err)
		}
	}
	// Config repair may ignore a malformed bundle/persona configuration, not an
	// explicit invalid recording policy. Inspect the loaded error, never reread
	// the config to decide which error this request saw.
	var policyErr *layout.ValidationError
	if errors.As(loc.ConfigErr, &policyErr) && policyErr.Field == "record" {
		return fmt.Errorf("seed: repository storage policy: %w", loc.ConfigErr)
	}
	if loc.ConfigErr == nil && loc.Config != nil {
		if _, err := loc.Config.RecordingMode(); err != nil {
			return fmt.Errorf("seed: repository storage policy: %w", err)
		}
	}
	repoRoot := loc.Checkout
	var agentsRoot, activeBundle, activeBundleDir string
	var options []seed.Option
	if repoRoot != "" {
		// Agent staging is mode-independent. Trusted physical roots remain
		// usable for this repair even when the config cannot be decoded; blame
		// grants no accidental full-mode publication permission.
		policy, err := layout.NewRepository(loc.Store, repoRoot, layout.RecordBlame)
		if err != nil {
			return fmt.Errorf("seed: repository storage policy: %w", err)
		}
		options = append(options, seed.WithRepositoryAgents(policy))
		agentsRoot = filepath.Join(repoRoot, ".claude", "agents")
		// activeBundle/activeBundleDir drive DES-073's bundle-scoped skill
		// deploy. bundle.ResolveActive is the SAME resolution the
		// generator uses for default_skills — resolving here too means a
		// repo-local (or global) bundle override gets ITS skills
		// deployed, not the embedded ones (Bugbot finding on PR #481). A
		// resolution error (malformed config, a malformed bundle) is not
		// fatal to seeding — it means no bundle-scoped skills land this
		// run — but it is said, never swallowed.
		if loc.ConfigErr != nil {
			fmt.Fprintf(os.Stderr, "ethos: seed: reading the repo config: %v; no bundle-scoped skills will be deployed\n", loc.ConfigErr)
		} else {
			name := ""
			if loc.Config != nil {
				name = loc.Config.ActiveBundle
			}
			if b, bErr := bundle.ResolveActiveFromConfig(loc.Store, destRoot, loc.Config); bErr == nil && b != nil {
				activeBundle = b.Name
				activeBundleDir = b.Path
			} else {
				// Fresh install: active_bundle is set in .punt-labs/ethos.yaml
				// but the bundle isn't on disk yet (nothing for
				// bundle.ResolveActive to find in either repo or global
				// scope) — this seed run is what's supposed to put it there.
				// Fall back to the config's bundle NAME with no resolved dir,
				// so SeedVersionWithBundleDir's embedded-fallback path
				// deploys the embedded skills for it instead of no-op'ing.
				// A copy that is on disk but cannot be loaded is its own
				// failure, reported as such and never as a missing bundle.
				unloadable := bErr != nil && !errors.Is(bErr, bundle.ErrActiveNotFound)
				switch {
				case unloadable && seed.ShipsBundle(name):
					fmt.Fprintf(os.Stderr, "ethos: seed: resolving the active bundle: %v; using the embedded skills for %q\n", bErr, name)
				case unloadable:
					fmt.Fprintf(os.Stderr, "ethos: seed: resolving the active bundle: %v; ethos does not ship %q, so no bundle-scoped skills will be deployed\n", bErr, name)
				}
				// Seed can put only a bundle it ships on disk. A config that
				// names any other bundle, with no copy to find, stays broken
				// after this run: pipeline and team commands refuse it.
				if !unloadable && name != "" && !seed.ShipsBundle(name) {
					fmt.Fprintf(os.Stderr, "ethos: seed: active_bundle %q is not on disk and ethos does not ship it; team and pipeline commands will fail until the bundle is installed or you run: ethos team activate foundation\n", name)
				}
				activeBundle = name
			}
		}
	}

	// resolveVersion, not the raw `version` var: `version` is only
	// non-empty when the Makefile's ldflags set it (main.go, ethos-vqbk),
	// and a `go install`-built binary should stamp its real module
	// version into the manifest it seeds, same as `ethos version` reports.
	result, err := seed.SeedVersionWithBundleDir(destRoot, skillsRoot, agentsRoot, activeBundle, activeBundleDir, resolveVersion(), seedForce, options...)
	if result != nil {
		// Printed whether or not the run errored: seed mutates files in
		// place as it goes, so an error partway through still leaves real
		// writes (deploys, repairs) on disk. Reporting only Errors on
		// failure hid exactly what happened to every other file — the
		// caller needs the full picture, not just the part that broke.
		printSeedResult(result)
	}
	if err != nil {
		if result != nil {
			for _, e := range result.Errors {
				fmt.Fprintf(os.Stderr, "  error: %s\n", e)
			}
		}
		return err
	}
	if len(result.Edited) > 0 {
		fmt.Printf("%d file(s) look locally edited and were left unchanged.\n",
			len(result.Edited))
	}
	return nil
}

// printSeedResult writes one line per file result plus a summary count.
// Called on both the success and the error path of runSeed (see the
// comment at its call site).
func printSeedResult(result *seed.Result) { fprintSeedResult(os.Stdout, result) }

func fprintSeedResult(w io.Writer, result *seed.Result) {
	for _, d := range result.Deployed {
		fmt.Fprintf(w, "  deployed:  %s\n", d)
	}
	for _, u := range result.Updated {
		fmt.Fprintf(w, "  updated:   %s\n", u)
	}
	for _, u := range result.Unchanged {
		fmt.Fprintf(w, "  unchanged: %s\n", u)
	}
	for _, s := range result.Skipped {
		// A reason means additiveMerge actually looked at this file and
		// declined for a specific cause — surfacing it closes the GH #525
		// shape one level down, where a bare "skipped (exists)" left no way
		// to tell "needs a hand-edit" from "seed is stuck".
		if reason, ok := result.SkipReasons[s]; ok {
			fmt.Fprintf(w, "  skipped (exists; beyond additive repair: %s): %s\n", reason, s)
			continue
		}
		fmt.Fprintf(w, "  skipped (exists): %s\n", s)
	}
	for _, e := range result.Edited {
		fmt.Fprintf(w, "  skipped (local edit): %s\n", e)
	}
	for _, rp := range result.Repaired {
		fmt.Fprintf(w, "  repaired (was empty): %s\n", rp)
	}
	for _, rp := range result.RepairedFields {
		fmt.Fprintf(w, "  repaired (missing fields added): %s\n", rp)
	}
	for _, rt := range result.Retired {
		fmt.Fprintf(w, "  removed (no longer shipped flat): %s\n", rt)
	}

	// The "wrote" count is every file seed put on disk this run: new, updated,
	// and repaired (either repair kind). Unchanged/skipped/edited files were
	// not written.
	repaired := len(result.Repaired) + len(result.RepairedFields)
	fmt.Fprintf(w, "\nSeeded %d files: %d new, %d updated, %d repaired, %d unchanged, %d skipped, %d local edit(s)\n",
		len(result.Deployed)+len(result.Updated)+repaired,
		len(result.Deployed), len(result.Updated), repaired,
		len(result.Unchanged), len(result.Skipped), len(result.Edited))
	if n := len(result.Retired); n > 0 {
		fmt.Fprintf(w, "%d removed\n", n)
	}
}
