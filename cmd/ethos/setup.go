package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/punt-labs/ethos/v4/internal/attribute"
	"github.com/punt-labs/ethos/v4/internal/bundle"
	"github.com/punt-labs/ethos/v4/internal/enable"
	"github.com/punt-labs/ethos/v4/internal/hook"
	"github.com/punt-labs/ethos/v4/internal/identity"
	"github.com/punt-labs/ethos/v4/internal/layout"
	"github.com/punt-labs/ethos/v4/internal/resolve"
	"github.com/punt-labs/ethos/v4/internal/role"
	"github.com/punt-labs/ethos/v4/internal/team"
	"github.com/spf13/cobra"
	"golang.org/x/term"
	"gopkg.in/yaml.v3"
)

var (
	setupBundle string
	setupSolo   bool
	setupFile   string
)

var setupCmd = &cobra.Command{
	Use:   "setup",
	Short: "Set up ethos identities and team for the current repo",
	Long: `Set up ethos identities and team for the current repo.

Setup reads starter content from the global directories.`,
	GroupID:      "admin",
	Args:         cobra.NoArgs,
	SilenceUsage: true,
	Example: `  ethos setup                           # interactive wizard
  ethos setup --solo                    # identity only, no team
  ethos setup --file config.yaml        # non-interactive, from file`,
	RunE: func(cmd *cobra.Command, args []string) error {
		return runSetup(cmd)
	},
}

func init() {
	setupCmd.Flags().StringVar(&setupBundle, "bundle", "foundation", "Team bundle to activate")
	setupCmd.Flags().BoolVar(&setupSolo, "solo", false, "Identity only, no team bundle")
	setupCmd.Flags().StringVarP(&setupFile, "file", "f", "", "Create identities from a YAML file (non-interactive)")
	rootCmd.AddCommand(setupCmd)
}

// setupConfig holds the user's answers, whether from interactive prompts
// or from --file.
type setupConfig struct {
	Name         string `yaml:"name"`
	Handle       string `yaml:"handle"`
	Email        string `yaml:"email"`
	GitHub       string `yaml:"github"`
	WritingStyle string `yaml:"writing_style"`
	Bundle       string `yaml:"bundle"`
	Solo         bool   `yaml:"solo"`
}

// setupResult tracks what was created for --json output.
type setupResult struct {
	HumanIdentity   string   `json:"human_identity"`
	AgentIdentity   string   `json:"agent_identity"`
	RepoConfig      string   `json:"repo_config,omitempty"`
	Bundle          string   `json:"bundle,omitempty"`
	AgentFiles      []string `json:"agent_files,omitempty"`
	AgentFilesError string   `json:"agent_files_error,omitempty"`
	Skipped         []string `json:"skipped"`
}

func runSetup(cmd *cobra.Command) error {
	var cfg setupConfig
	errw := cmd.ErrOrStderr()

	if setupFile != "" {
		data, err := os.ReadFile(setupFile)
		if err != nil {
			return fmt.Errorf("setup: reading %s: %w", setupFile, err)
		}
		if err := yaml.Unmarshal(data, &cfg); err != nil {
			return fmt.Errorf("setup: parsing %s: %w", setupFile, err)
		}
		// CLI flags override file values.
		if setupSolo {
			cfg.Solo = true
		}
		if cmd.Flags().Changed("bundle") {
			cfg.Bundle = setupBundle
		}
		if cfg.Bundle == "" && !cfg.Solo {
			cfg.Bundle = "foundation"
		}
	} else {
		// Interactive mode requires a TTY.
		if !isTTY(os.Stdin) {
			fmt.Fprintln(errw, "ethos: setup requires a terminal (use --file for non-interactive mode)")
			return usageError{}
		}
		var err error
		cfg, err = setupInteractive(cmd)
		if err != nil {
			return err
		}
		cfg.Solo = setupSolo
		if !cfg.Solo {
			cfg.Bundle = setupBundle
		}
	}

	// Fast-fail on the required name before any I/O. Handle format and
	// kind are validated by identity.Validate at Save time (below), the
	// single source of structural validation shared with `ethos create`.
	if cfg.Name == "" {
		return fmt.Errorf("setup: name is required")
	}
	if cfg.Handle == "" {
		cfg.Handle = slugify(cfg.Name)
	}

	// Locate the checkout and the shared store BEFORE any write, applying
	// both refusals, so a refusal leaves no identity behind.
	loc := currentRoots().Located
	repoRoot, storeRoot, err := setupRoots(loc)
	if err != nil {
		return err
	}
	if err := loc.Err(); err != nil {
		return fmt.Errorf("setup: locating the repository: %w", err)
	}
	// Setup owns only this copy. Advance it after successful writes, never by
	// rediscovering roots or adopting another writer's configuration mid-run.
	privateConfig := resolve.RepoConfig{}
	if loc.Config != nil {
		privateConfig = *loc.Config
	}
	loc.Config = &privateConfig

	// Default the human's email to git user.email when unspecified. This is
	// what makes the created identity resolvable out of the box: resolve.Resolve
	// matches git user.email against the identity's email field. Without it, a
	// fresh setup yields an identity nothing can resolve, and whoami and
	// session start fail on a clean machine.
	//
	// Trim first so the guard is authoritative: a whitespace-only email from
	// --file is non-empty but unresolvable — it must fall to the git default
	// (then the hard-fail), not persist blank.
	cfg.Email = strings.TrimSpace(cfg.Email)
	if cfg.Email == "" {
		email, err := resolve.GitConfig(repoRoot, "user.email")
		if err != nil {
			return fmt.Errorf("setup: no email in --file, and reading git user.email failed: %w", err)
		}
		cfg.Email = email
	}
	if cfg.Email == "" {
		return fmt.Errorf("setup: no email — set git user.email or pass email: in --file")
	}

	// Without --bundle, a re-run keeps the active bundle (see Bundle
	// activation below), so the active bundle is the one every check before
	// the first write validates — not the "foundation" default.
	if !cfg.Solo && repoRoot != "" && !cmd.Flags().Changed("bundle") {
		current := privateConfig.ActiveBundle
		if current != "" {
			cfg.Bundle = current
		}
	}

	// Validate the leadership assignment BEFORE any write, so a bad handle or
	// a malformed bundle team fails with nothing persisted (no identity, no
	// repo config, no bundle activation). The handle-collision check is cheap
	// and unconditional — "claude" is reserved for the COO agent. The
	// incomplete-pair check is a read-only load of the target bundle's team.
	if err := precheckLeadership(&cfg, storeRoot); err != nil {
		return fmt.Errorf("setup: %w", err)
	}

	globalRoot, err := layout.MachineRoot()
	if err != nil {
		return fmt.Errorf("setup: %w", err)
	}
	store := identity.NewStore(globalRoot)
	cfg.GitHub = strings.TrimSpace(cfg.GitHub)
	if !store.Exists(cfg.Handle) {
		if err := refuseSecondOwner(store, cfg); err != nil {
			return err
		}
	}

	// The bundle must exist before anything is written: finding out afterwards
	// leaves an identity and a repo config behind a failed setup.
	var bundles []bundle.Bundle
	if !cfg.Solo && repoRoot != "" {
		if bundles, err = findBundle(storeRoot, globalRoot, cfg.Bundle); err != nil {
			return err
		}
	}

	result := &setupResult{
		HumanIdentity: cfg.Handle,
		AgentIdentity: "claude",
	}

	// --- Human identity ---
	if store.Exists(cfg.Handle) {
		fmt.Fprintf(errw, "skipped: identity %q already exists\n", cfg.Handle)
		result.Skipped = append(result.Skipped, "human_identity")
	} else {
		human := &identity.Identity{
			Name:         cfg.Name,
			Handle:       cfg.Handle,
			Kind:         "human",
			Email:        cfg.Email,
			GitHub:       cfg.GitHub,
			WritingStyle: cfg.WritingStyle,
			Personality:  "principal-engineer",
		}
		if err := human.Validate(); err != nil {
			return fmt.Errorf("setup: creating human identity: %w", err)
		}
		if err := store.Save(human); err != nil {
			return setupSaveError("human", human, globalRoot, err)
		}
		fmt.Fprintf(errw, "created: identity %q\n", cfg.Handle)
	}

	// --- Agent identity ---
	agentStyle := cfg.WritingStyle
	if agentStyle == "" {
		agentStyle = "concise-quantified"
	}
	if store.Exists("claude") {
		fmt.Fprintf(errw, "skipped: identity %q already exists\n", "claude")
		result.Skipped = append(result.Skipped, "agent_identity")
	} else {
		agent := &identity.Identity{
			Name:         "Claude",
			Handle:       "claude",
			Kind:         "agent",
			WritingStyle: agentStyle,
			Personality:  "principal-engineer",
			Talents:      []string{"engineering"},
		}
		if err := agent.Validate(); err != nil {
			return fmt.Errorf("setup: creating agent identity: %w", err)
		}
		if err := store.Save(agent); err != nil {
			return setupSaveError("agent", agent, globalRoot, err)
		}
		fmt.Fprintf(errw, "created: identity %q\n", "claude")
	}

	// --- Repo config and bundle ---
	if repoRoot == "" {
		fmt.Fprintln(errw, "ethos: setup: not in a git repository (identities created, skipping repo config and team)")
		if result.Skipped == nil {
			result.Skipped = []string{}
		}
		if jsonOutput {
			if err := writeJSON(cmd.OutOrStdout(), result); err != nil {
				return fmt.Errorf("setup: writing JSON output: %w", err)
			}
		} else {
			printSetupTable(cmd.OutOrStdout(), result)
		}
		return nil
	}

	// Protect both captured roots, including solo setup. The shared store owns
	// private overlays and trace even when setup runs in a linked checkout.
	if added, err := ensureLocalZonesIgnored(loc); err != nil {
		return fmt.Errorf("setup: %w", err)
	} else if added {
		fmt.Fprintf(errw, "added: .gitignore rule %s\n", enable.LocalIgnoreRule)
	}

	// The repo config, bundle, team, and default-agent selection all resolve
	// from the SHARED store (storeRoot) — the tree every reader uses (team
	// activate, resolveBundleRoot, the SessionStart persona, doctor) — so
	// setup's writes are visible to them. Only the "in a git repo" guard above
	// and the .claude/agents destination below stay on the checkout (repoRoot).
	// In a linked worktree these differ; on a plain checkout or first run they
	// coincide, so this is a no-op there.

	// Legacy submodule check (the shared .punt-labs/ethos submodule). No
	// migration command exists — the resolver falls back to two-layer
	// behavior (repo + global) whenever active_bundle is unset, so the
	// legacy layout keeps working with no action required (DES-051).
	if hasLegacySubmodule(storeRoot) {
		fmt.Fprintln(errw, "ethos: setup: legacy submodule detected at .punt-labs/ethos/")
		fmt.Fprintln(errw, "No action needed -- the legacy layout keeps working unchanged.")
	}

	// Write repo config to the store, merging with any existing values.
	configPath := filepath.Join(storeRoot, ".punt-labs", "ethos.yaml")
	result.RepoConfig = ".punt-labs/ethos.yaml"

	addedAgent, err := mergeRepoConfigAgent(storeRoot, loc.Config)
	if err != nil {
		return fmt.Errorf("setup: writing repo config: %w", err)
	}
	if addedAgent {
		privateConfig.Agent = "claude"
	}
	fmt.Fprintf(errw, "wrote: %s\n", configPath)

	// --- Bundle activation ---
	if cfg.Solo {
		if result.Skipped == nil {
			result.Skipped = []string{}
		}
		if jsonOutput {
			if err := writeJSON(cmd.OutOrStdout(), result); err != nil {
				return fmt.Errorf("setup: writing JSON output: %w", err)
			}
		} else {
			printSetupTable(cmd.OutOrStdout(), result)
		}
		return nil
	}

	// Check if already active. If --bundle wasn't explicit and a bundle
	// is already active, keep the existing one.
	current := privateConfig.ActiveBundle
	team := privateConfig.Team
	teamNamesBundle := bundleNameExists(bundles, team)
	switch {
	case current != "" && !cmd.Flags().Changed("bundle"):
		fmt.Fprintf(errw, "skipped: bundle %q already active (use --bundle to switch)\n", current)
		result.Skipped = append(result.Skipped, "bundle")
		cfg.Bundle = current
		if err := ensureTeamKey(errw, storeRoot, cfg.Bundle, team, teamNamesBundle); err != nil {
			return err
		}
		if team == "" {
			privateConfig.Team = cfg.Bundle
		}
	case current == cfg.Bundle:
		fmt.Fprintf(errw, "skipped: bundle %q already active\n", cfg.Bundle)
		result.Skipped = append(result.Skipped, "bundle")
		if err := ensureTeamKey(errw, storeRoot, cfg.Bundle, team, teamNamesBundle); err != nil {
			return err
		}
		if team == "" {
			privateConfig.Team = cfg.Bundle
		}
	default:
		// Write team FIRST so active_bundle — the idempotency sentinel the
		// skip branches above key off — lands last. If the run is
		// interrupted between the two writes, the next setup sees no
		// active_bundle, takes this branch again, and self-heals.
		if err := setConfigKey(storeRoot, "team", cfg.Bundle); err != nil {
			return fmt.Errorf("setup: setting team: %w", err)
		}
		privateConfig.Team = cfg.Bundle
		if err := setConfigKey(storeRoot, "active_bundle", cfg.Bundle); err != nil {
			return fmt.Errorf("setup: activating bundle: %w", err)
		}
		privateConfig.ActiveBundle = cfg.Bundle
		fmt.Fprintf(errw, "activated: bundle %q\n", cfg.Bundle)
	}
	result.Bundle = cfg.Bundle
	var selected *bundle.Bundle
	for i := range bundles {
		if bundles[i].Source != bundle.SourceLegacy && bundles[i].Name == cfg.Bundle {
			selected = &bundles[i]
			break
		}
	}
	if selected == nil {
		return fmt.Errorf("setup: selected bundle %q is unavailable", cfg.Bundle)
	}
	// The leadership write creates the repository team store. Include that
	// intended destination in the private snapshot even on a fresh setup.
	loc.Ethos = filepath.Join(storeRoot, ".punt-labs", "ethos")
	is, err := selectionIdentityStore(loc, selected)
	if err != nil {
		return fmt.Errorf("setup: constructing selected stores: %w", err)
	}
	rs := layeredRoleStore(is)

	// --- Assign CEO/COO leadership ---
	// The default org shape is human=CEO (apex), claude=COO; specialists
	// report to the COO. The bundle team ships the graph with placeholder
	// ceo/coo seats — bind them to the real identities so the activated
	// team resolves against real members.
	if err := assignLeadershipTeam(errw, storeRoot, selected.Path, cfg.Bundle, cfg.Handle, is, rs); err != nil {
		return fmt.Errorf("setup: assigning CEO/COO team: %w", err)
	}

	// --- Generate agent files ---
	ts := layeredTeamStore(is)
	// Config/team selection from the store; agent files into the checkout
	// (.claude/agents is per-checkout, matching session_start + agent_installer).
	plan, planErr := hook.PlanGeneratedAgentFilesFromConfig(loc.Config, selected.Manifest.DefaultSkills, hook.AgentIdentities(is), ts, rs)
	policy, err := loc.Layout()
	if err != nil {
		return fmt.Errorf("setup: constructing agent storage: %w", err)
	}
	if err := errors.Join(planErr, hook.ApplyAgentPlan(policy, plan)); err != nil {
		return fmt.Errorf("setup: generating agent files: %w", err)
	}

	// List generated agent files. Generation already succeeded above; if
	// the enumeration read fails, record an explicit marker so --json does
	// not imply nothing was generated.
	agentsDir := filepath.Join(repoRoot, ".claude", "agents")
	entries, err := os.ReadDir(agentsDir)
	if err != nil && !os.IsNotExist(err) {
		msg := fmt.Sprintf("reading agent files: %v", err)
		fmt.Fprintf(errw, "ethos: setup: %s\n", msg)
		result.AgentFilesError = msg
	}
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".md") {
			result.AgentFiles = append(result.AgentFiles, filepath.Join(".claude", "agents", e.Name()))
		}
	}

	if result.Skipped == nil {
		result.Skipped = []string{}
	}
	if jsonOutput {
		if err := writeJSON(cmd.OutOrStdout(), result); err != nil {
			return fmt.Errorf("setup: writing JSON output: %w", err)
		}
	} else {
		printSetupTable(cmd.OutOrStdout(), result)
	}
	return nil
}

// refuseSecondOwner fails when an identity other than cfg's already carries
// cfg's email or GitHub handle. Callers are resolved by those two fields, so a
// second owner makes every later whoami ambiguous.
func refuseSecondOwner(store identity.IdentityStore, cfg setupConfig) error {
	for _, f := range []struct{ field, noun, value string }{
		{"email", "email", cfg.Email},
		{"github", "GitHub handle", cfg.GitHub},
	} {
		owner, err := store.FindBy(f.field, f.value)
		if err != nil {
			return fmt.Errorf("setup: looking up %s %q: %w", f.noun, f.value, err)
		}
		if owner != nil && owner.Handle != cfg.Handle {
			return fmt.Errorf("setup: %s %q already belongs to identity %q; use handle %q or a different %s",
				f.noun, f.value, owner.Handle, owner.Handle, f.noun)
		}
	}
	return nil
}

// assignLeadershipTeam writes a repo-local team that binds the human
// identity to the ceo seat and the claude agent to the coo seat. The
// collaboration graph — every specialist reporting to the coo, the coo
// reporting to the ceo — comes straight from the active bundle's team;
// setup only rebinds the two leadership seats from the bundle's
// placeholders to the real identities. The repo-local team wins over the
// bundle layer, so `ethos team show` and the persona hooks resolve
// human=ceo, claude=coo.
//
// Idempotent: a second run finds the team already present and leaves it
// untouched. A bundle whose team ships no ceo or coo seat is left as-is —
// nothing is rebound and no repo team is written. bundleRoot is the active
// bundle's path (empty for legacy/no-bundle, in which case this is a no-op).
func assignLeadershipTeam(errw io.Writer, storeRoot, bundleRoot, bundleName, humanHandle string, identities identity.IdentityStore, roles *role.LayeredStore) error {
	if bundleRoot == "" {
		return nil // legacy or no bundle — nothing to bind
	}

	src, err := team.NewStore(bundleRoot).Load(bundleName)
	if err != nil {
		if errors.Is(err, team.ErrNotFound) {
			return nil // bundle ships no team — nothing to bind
		}
		return fmt.Errorf("loading bundle team %q: %w", bundleName, err)
	}

	ethosRoot := filepath.Join(storeRoot, ".punt-labs", "ethos")
	repoStore := team.NewStore(ethosRoot)
	if repoStore.Exists(bundleName) {
		fmt.Fprintf(errw, "skipped: team %q already assigned\n", bundleName)
		return nil
	}

	rebound, err := rebindLeadershipSeats(src, humanHandle, cooIdentity)
	if err != nil {
		return err
	}
	if !rebound {
		return nil // bundle team has no leadership seats to rebind
	}

	if err := repoStore.Save(src, identities.Exists, roles.Exists); err != nil {
		return fmt.Errorf("writing team %q: %w", bundleName, err)
	}
	fmt.Fprintf(errw, "assigned: %s=ceo, %s=coo on team %q\n", humanHandle, cooIdentity, bundleName)
	return nil
}

// selectionIdentityStore builds all leadership validation layers from one
// explicit choice, including the intended post-write configuration on activate.
// It must not consult currentRoots: that remains the immutable entry snapshot.
func selectionIdentityStore(loc resolve.Located, selected *bundle.Bundle) (identity.IdentityStore, error) {
	if err := loc.StoreFailure(); err != nil {
		return nil, err
	}
	mode, err := resolve.ResolutionFromConfig(loc.Config)
	if err != nil {
		return nil, err
	}
	bundleRoot := ""
	if selected != nil {
		bundleRoot = selected.Path
	}
	repoOnly := mode == resolve.ResolutionRepoOnly
	if repoOnly {
		if err := bundle.VerifyRepoOnly(loc.Ethos, bundleRoot, selected); err != nil {
			return nil, err
		}
	}
	return newIdentityStore(loc.Ethos, bundleRoot, repoOnly, loc)
}

// cooIdentity is the agent handle setup always binds to the coo seat — the
// operational lead is claude org-wide.
const cooIdentity = "claude"

// precheckLeadership validates the CEO/COO assignment before setup writes
// anything, so an illegal rebind fails with nothing persisted. It rejects a
// handle reserved for the COO agent (unconditional and cheap), and — for a
// non-solo setup whose target bundle team loads read-only — an incomplete
// leadership pair. Bundle-not-found and team-load issues are left to the
// authoritative activation path; this fails only on a definitively illegal
// rebind.
func precheckLeadership(cfg *setupConfig, storeRoot string) error {
	if cfg.Handle == cooIdentity {
		return fmt.Errorf("handle %q is reserved for the COO agent; choose a different handle", cfg.Handle)
	}
	if cfg.Solo {
		return nil
	}
	bundleRoot := bundleRootByName(storeRoot, defaultGlobalRoot(), cfg.Bundle)
	if bundleRoot == "" {
		return nil // not in a repo, or bundle unresolved — validated later
	}
	src, err := team.NewStore(bundleRoot).Load(cfg.Bundle)
	if err != nil {
		return nil // team-load issues surface on the activation path
	}
	_, err = validateLeadership(src, cfg.Handle, cooIdentity)
	return err
}

// bundleRootByName resolves the filesystem path of the non-legacy bundle
// named name, or "" if none matches (or bundles cannot be listed). It is a
// read-only lookup used to validate a bundle's leadership team before any
// write; the authoritative not-found error is raised on the activation path.
func bundleRootByName(storeRoot, globalRoot, name string) string {
	if storeRoot == "" || name == "" {
		return ""
	}
	bundles, err := bundle.List(storeRoot, globalRoot)
	if err != nil {
		return ""
	}
	for i := range bundles {
		if bundles[i].Source == bundle.SourceLegacy {
			continue
		}
		if bundles[i].Name == name {
			return bundles[i].Path
		}
	}
	return ""
}

// validateLeadership reports whether t carries a leadership pair that can be
// rebound to humanHandle/cooHandle, without mutating t. Two degenerate shapes
// are errors: a team with only one of the two seats (the graph promises a
// ceo↔coo pair), and a humanHandle equal to cooHandle (CEO and COO would
// collapse onto one identity). hasSeats is false when the team carries no
// leadership seats at all — a legitimate no-op, not an error. Callers use
// this to fail before any write when the rebind is illegal.
func validateLeadership(t *team.Team, humanHandle, cooHandle string) (hasSeats bool, err error) {
	hasCeo, hasCoo := false, false
	for _, m := range t.Members {
		switch m.Role {
		case "ceo":
			hasCeo = true
		case "coo":
			hasCoo = true
		}
	}
	if !hasCeo && !hasCoo {
		return false, nil
	}
	if hasCeo != hasCoo {
		return false, fmt.Errorf("team %q has an incomplete leadership pair (ceo=%t, coo=%t); a CEO/COO team needs both seats", t.Name, hasCeo, hasCoo)
	}
	if humanHandle == cooHandle {
		return false, fmt.Errorf("human handle %q collides with the COO seat; CEO and COO must be distinct identities", humanHandle)
	}
	return true, nil
}

// rebindLeadershipSeats rebinds t's ceo seat to humanHandle and its coo seat
// to cooHandle in place, and reports whether t carried a leadership pair to
// rebind. It validates via validateLeadership first, so an incomplete pair or
// a handle collision is rejected before any mutation.
func rebindLeadershipSeats(t *team.Team, humanHandle, cooHandle string) (bool, error) {
	hasSeats, err := validateLeadership(t, humanHandle, cooHandle)
	if err != nil || !hasSeats {
		return false, err
	}
	for i := range t.Members {
		switch t.Members[i].Role {
		case "ceo":
			t.Members[i].Identity = humanHandle
		case "coo":
			t.Members[i].Identity = cooHandle
		}
	}
	return true, nil
}

// setupInteractive runs the wizard, reading from stdin and writing prompts
// to stderr.
func setupInteractive(cmd *cobra.Command) (setupConfig, error) {
	reader := bufio.NewReader(os.Stdin)
	errw := cmd.ErrOrStderr()
	var cfg setupConfig

	// Prompt 1: Name (required).
	fmt.Fprint(errw, "Your name: ")
	name, _ := reader.ReadString('\n')
	name = strings.TrimSpace(name)
	if name == "" {
		return cfg, fmt.Errorf("setup: name is required")
	}
	cfg.Name = name

	// Prompt 2: Handle (default: slugified name).
	defaultHandle := slugify(name)
	fmt.Fprintf(errw, "Handle [%s]: ", defaultHandle)
	handle, _ := reader.ReadString('\n')
	handle = strings.TrimSpace(handle)
	if handle == "" {
		handle = defaultHandle
	}
	cfg.Handle = handle

	// Prompt 3: Email (default: git user.email). The created identity must
	// carry an email so it resolves by git email; runSetup hard-fails if this
	// stays empty and git user.email is unset.
	var defaultEmail string
	checkout, err := currentRoots().checkoutForGit()
	if err == nil {
		defaultEmail, err = resolve.GitConfig(checkout, "user.email")
	}
	if err != nil {
		fmt.Fprintf(errw, "ethos: setup: no email default: %v\n", err)
	}
	if defaultEmail != "" {
		fmt.Fprintf(errw, "Email [%s]: ", defaultEmail)
	} else {
		fmt.Fprint(errw, "Email: ")
	}
	email, _ := reader.ReadString('\n')
	email = strings.TrimSpace(email)
	if email == "" {
		email = defaultEmail
	}
	cfg.Email = email

	// Prompt 4: GitHub handle (optional).
	fmt.Fprint(errw, "GitHub handle (optional): ")
	gh, _ := reader.ReadString('\n')
	cfg.GitHub = strings.TrimSpace(gh)

	// Prompt 5: Working style (from global store).
	styles := writingStyleMenu(errw)
	if len(styles) > 0 {
		fmt.Fprintln(errw, "Working style:")
		for i, a := range styles {
			fmt.Fprintf(errw, "  %d. %s\n", i+1, a.Slug)
		}
		fmt.Fprintln(errw, "  (enter to skip)")
		fmt.Fprint(errw, "Choice: ")
		choice, _ := reader.ReadString('\n')
		choice = strings.TrimSpace(choice)
		if choice != "" {
			cfg.WritingStyle = resolveStyleChoice(choice, styles)
		}
	}

	return cfg, nil
}

// writingStyleMenu loads the writing-style choices for the wizard,
// surfacing — not swallowing — any load error or per-entry warning to
// errw. A user who sees no styles must be able to tell an empty store
// from one that failed to read. Returns nil when the menu is unavailable.
func writingStyleMenu(errw io.Writer) []*attribute.Attribute {
	globalRoot, err := layout.MachineRoot()
	if err != nil {
		fmt.Fprintf(errw, "ethos: setup: cannot locate home directory, skipping style prompt: %v\n", err)
		return nil
	}
	result, err := attribute.NewStore(globalRoot, attribute.WritingStyles).List()
	if err != nil {
		fmt.Fprintf(errw, "ethos: setup: cannot list writing styles, skipping style prompt: %v\n", err)
		return nil
	}
	for _, w := range result.Warnings {
		fmt.Fprintf(errw, "ethos: warning: %s\n", w)
	}
	return result.Attributes
}

// resolveStyleChoice resolves a numeric index or slug to a writing style slug.
func resolveStyleChoice(choice string, attrs []*attribute.Attribute) string {
	// Try numeric.
	idx := 0
	if _, err := fmt.Sscanf(choice, "%d", &idx); err == nil && idx >= 1 && idx <= len(attrs) {
		return attrs[idx-1].Slug
	}
	// Treat as slug.
	return choice
}

// mergeRepoConfig writes .punt-labs/ethos.yaml, merging with any existing
// content. Existing keys are never overwritten.
func mergeRepoConfig(repoRoot string) error {
	cfg, err := resolve.ConfigOf(repoRoot)
	if err != nil {
		return err
	}
	_, err = mergeRepoConfigAgent(repoRoot, cfg)
	return err
}

// mergeRepoConfigAgent reports whether this operation added agent: claude.
// A new canonical file must carry the captured selection: it takes precedence
// over a supported legacy config, which must not disappear on the next request.
// The caller advances its private snapshot only for a successful write.
func mergeRepoConfigAgent(repoRoot string, captured *resolve.RepoConfig) (bool, error) {
	path := filepath.Join(repoRoot, ".punt-labs", "ethos.yaml")

	// Ensure parent dir exists.
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return false, fmt.Errorf("creating config dir: %w", err)
	}

	intended := resolve.RepoConfig{}
	if captured != nil {
		intended = *captured
	}
	addedAgent := intended.Agent == ""
	if addedAgent {
		intended.Agent = "claude"
	}
	// Selection comes from captured, not from a replacement config installed
	// during setup. The existing-file path below checks key presence only.
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		data, err := yaml.Marshal(intended)
		if err != nil {
			return false, fmt.Errorf("encoding captured config: %w", err)
		}
		policy, err := layout.NewRepository(repoRoot, repoRoot, layout.RecordBlame)
		if err != nil {
			return false, fmt.Errorf("config layout: %w", err)
		}
		if err := writeConfigFile(path, string(data), policy); err != nil {
			return false, err
		}
		return addedAgent, nil
	}
	if err != nil {
		return false, fmt.Errorf("checking %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return false, fmt.Errorf("config is not a regular file: %s", path)
	}

	if !addedAgent {
		return false, nil
	}
	// Insert only: an explicit empty agent disables the default and is not an
	// absent key. Do not adopt any value read here into the operation snapshot.
	// Encode this same document, preserving unrelated keys and comments, rather
	// than checking presence and then having setConfigKey reread another file.
	data, err := os.ReadFile(path)
	if err != nil {
		return false, fmt.Errorf("reading %s: %w", path, err)
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return false, fmt.Errorf("parsing %s: %w", path, err)
	}
	if doc.Kind == 0 {
		doc = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}}
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return false, fmt.Errorf("config is not a mapping: %s", path)
	}
	mapping := doc.Content[0]
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == "agent" {
			return false, nil
		}
	}
	if err := applyKey(mapping, "agent", "claude"); err != nil {
		return false, err
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return false, fmt.Errorf("encoding config: %w", err)
	}
	if err := enc.Close(); err != nil {
		return false, fmt.Errorf("encoding config: %w", err)
	}
	policy, err := layout.NewRepository(repoRoot, repoRoot, layout.RecordBlame)
	if err != nil {
		return false, fmt.Errorf("config layout: %w", err)
	}
	if err := writeConfigFile(path, buf.String(), policy); err != nil {
		return false, err
	}
	return true, nil
}

// ensureTeamKey repairs an ABSENT team key. active_bundle is the
// idempotency sentinel setup keys off, but an interrupted activation or an
// `ethos team bundle use` can leave the team key absent — SessionStart then
// injects no team context with no other signal. A team key that merely
// DIFFERS from the active bundle is left untouched: no schema requires
// team == active_bundle, so a repo-local team may diverge deliberately. A
// mismatch is surfaced as a warning, not overwritten.
//
// teamNamesBundle reports whether the divergent team value is itself a known
// bundle. If so, the divergence may be a half-finished switch (team-first
// ordering leaves team=NEW / active_bundle=OLD after an interrupted switch),
// and setup cannot know the intended direction — so the warning offers both
// remedies. Otherwise (a custom team) it offers the single align-to-active
// remedy.
func ensureTeamKey(errw io.Writer, repoRoot, bundle, currentTeam string, teamNamesBundle bool) error {
	switch {
	case bundle == "" || currentTeam == bundle:
		return nil
	case currentTeam == "":
		if err := setConfigKey(repoRoot, "team", bundle); err != nil {
			return fmt.Errorf("setup: repairing team key: %w", err)
		}
		fmt.Fprintf(errw, "repaired: team %q (was missing)\n", bundle)
	case teamNamesBundle:
		fmt.Fprintf(errw, "ethos: warning: team %q differs from active bundle %q — run \"ethos team activate %s\" to align to the active bundle, or \"ethos team activate %s\" to complete a switch to it\n",
			currentTeam, bundle, bundle, currentTeam)
	default:
		fmt.Fprintf(errw, "ethos: warning: team %q differs from active bundle %q — if this is unintended, run \"ethos team activate %s\"\n",
			currentTeam, bundle, bundle)
	}
	return nil
}

// bundleNameExists reports whether name matches a non-legacy bundle.
func bundleNameExists(bundles []bundle.Bundle, name string) bool {
	if name == "" {
		return false
	}
	for i := range bundles {
		if bundles[i].Source == bundle.SourceLegacy {
			continue
		}
		if bundles[i].Name == name {
			return true
		}
	}
	return false
}

// setupSaveError translates a Store.Save failure into an actionable
// setup error. When the failure is a missing attribute reference — the
// case where setup ran before seed — it names the missing slug and the
// remedy. Other failures (structural, already-exists) pass through with
// context.
func setupSaveError(kind string, id *identity.Identity, globalRoot string, err error) error {
	var ve *identity.ValidationError
	if errors.As(err, &ve) {
		if slug := missingRefSlug(ve, id, globalRoot); slug != "" {
			return fmt.Errorf("setup: identity %q references %s %q, which is not installed",
				id.Handle, refNoun(ve.Field), slug)
		}
	}
	return fmt.Errorf("setup: creating %s identity: %w", kind, err)
}

// missingRefSlug returns the referenced slug that failed validation
// because it is absent from the global store. It returns "" when the
// failure is not a missing-attribute case (e.g. a malformed slug), so
// the caller falls back to the underlying error.
func missingRefSlug(ve *identity.ValidationError, id *identity.Identity, globalRoot string) string {
	switch ve.Field {
	case "personality":
		return missingSlug(globalRoot, attribute.Personalities, id.Personality)
	case "writing_style":
		return missingSlug(globalRoot, attribute.WritingStyles, id.WritingStyle)
	case "talents":
		for _, s := range id.Talents {
			if m := missingSlug(globalRoot, attribute.Talents, s); m != "" {
				return m
			}
		}
	}
	return ""
}

// missingSlug returns slug if it is a well-formed slug that does not
// exist in the given store, otherwise "".
func missingSlug(root string, kind attribute.Kind, slug string) string {
	if slug == "" || attribute.ValidateSlug(slug) != nil {
		return ""
	}
	if attribute.NewStore(root, kind).Exists(slug) {
		return ""
	}
	return slug
}

// refNoun maps an identity attribute field to a human-readable noun.
func refNoun(field string) string {
	switch field {
	case "writing_style":
		return "writing style"
	case "talents":
		return "talent"
	default:
		return field
	}
}

// isTTY reports whether f is connected to a terminal.
func isTTY(f *os.File) bool {
	return term.IsTerminal(int(f.Fd()))
}

// hasLegacySubmodule checks if .punt-labs/ethos/ exists as a directory
// and has a .gitmodules entry pointing to it.
func hasLegacySubmodule(repoRoot string) bool {
	dir := filepath.Join(repoRoot, ".punt-labs", "ethos")
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return false
	}
	url, err := legacySubmoduleURL(repoRoot)
	return err == nil && url != ""
}

// usageError is returned for exit-code-2 conditions (no TTY, bad flags).
// A zero value carries no message: the command has already explained
// itself and main() prints nothing more. A non-empty msg is printed by
// main(), for callers that reject a flag and have nothing else to say.
type usageError struct{ msg string }

func (e usageError) Error() string { return e.msg }

// printSetupTable prints a summary table of created items (non-JSON mode).
func printSetupTable(w io.Writer, result *setupResult) {
	headers := []string{"ITEM", "STATUS"}
	var rows [][]string
	humanStatus := "created"
	if contains(result.Skipped, "human_identity") {
		humanStatus = "skipped (exists)"
	}
	rows = append(rows, []string{"human identity: " + result.HumanIdentity, humanStatus})

	agentStatus := "created"
	if contains(result.Skipped, "agent_identity") {
		agentStatus = "skipped (exists)"
	}
	rows = append(rows, []string{"agent identity: " + result.AgentIdentity, agentStatus})

	if result.RepoConfig != "" {
		rows = append(rows, []string{"repo config: " + result.RepoConfig, "wrote"})
	}
	if result.Bundle != "" {
		bundleStatus := "activated"
		if contains(result.Skipped, "bundle") {
			bundleStatus = "skipped (active)"
		}
		rows = append(rows, []string{"bundle: " + result.Bundle, bundleStatus})
	}
	for _, f := range result.AgentFiles {
		rows = append(rows, []string{"agent file: " + f, "generated"})
	}
	fmt.Fprintln(w, hook.FormatTable(headers, rows))
}

func contains(ss []string, s string) bool {
	for _, v := range ss {
		if v == s {
			return true
		}
	}
	return false
}

// findBundle lists the bundles visible from storeRoot and globalRoot and
// returns them, or an error when none is installed (the seed is missing) or
// none is named name.
func findBundle(storeRoot, globalRoot, name string) ([]bundle.Bundle, error) {
	bundles, err := bundle.List(storeRoot, globalRoot)
	if err != nil {
		return nil, fmt.Errorf("setup: listing bundles: %w", err)
	}
	installed := false
	for _, b := range bundles {
		if b.Source == bundle.SourceLegacy {
			continue
		}
		installed = true
		if b.Name == name {
			return bundles, nil
		}
	}
	if !installed {
		return nil, fmt.Errorf("setup: no bundles installed")
	}
	return nil, fmt.Errorf("setup: bundle %q not found; available bundles:\n%s", name, listBundleNames(bundles))
}

// setupRoots returns the checkout and the shared store setup writes to.
// Both are empty outside a repository. Any other failure to locate either —
// a refused ETHOS_REPO_ROOT, a .git that cannot be read — is an error: setup
// must not degrade to no-repo mode.
func setupRoots(r resolve.Located) (repoRoot, storeRoot string, err error) {
	if r.Checkout == "" {
		// A set-but-refused override must FAIL LOUD, not silently skip repo
		// config and report success (#370 F-A).
		if override, set := resolve.RepoRootOverride(); set {
			return "", "", fmt.Errorf("setup: ETHOS_REPO_ROOT=%q was refused (not an "+
				"existing directory); unset it or point it at a repo", override)
		}
		if r.CheckoutErr != nil {
			return "", "", fmt.Errorf("setup: locating the repository: %w", r.CheckoutErr)
		}
		return "", "", nil
	}
	// setup writes to the store, so it refuses a store ethos cannot read: a
	// dangling .punt-labs or .punt-labs/ethos symlink, an unreadable config.
	if err := r.StoreFailure(); err != nil {
		return "", "", fmt.Errorf("setup: locating the store: %w", err)
	}
	return r.Checkout, r.Store, nil
}
