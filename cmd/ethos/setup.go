package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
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
	"github.com/punt-labs/ethos/v4/internal/vendor"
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

Setup reads starter content from the global directories and copies the
team, its identities and their attributes into .punt-labs/ethos/. Commit
that directory, email addresses included: a clone then resolves on its own.
With --solo it copies the two identities only. Extension files stay in
the home directory. Setup never replaces the team the repository config
names unless you pass --bundle. Setup writes nothing into a submodule at
.punt-labs/ethos.`,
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
	setupCmd.Flags().StringVar(&setupBundle, "bundle", "foundation", "Bundle whose team is copied into the repository")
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

	// A configured team is the user's: only --bundle replaces it. Setup copies
	// it from the repository or from the bundle of the same name. With neither,
	// setup copies the identities alone. With no team configured, an active
	// bundle, set by "ethos team activate", is the choice.
	ethosRoot := ""
	if storeRoot != "" {
		ethosRoot = filepath.Join(storeRoot, ".punt-labs", "ethos")
	}
	// A legacy submodule at .punt-labs/ethos is another repository, so setup
	// writes no team and no copy into it: identities and repo config only.
	legacy := false
	if repoRoot != "" {
		if legacy, err = hasLegacySubmodule(storeRoot); err != nil {
			return fmt.Errorf("setup: %w", err)
		}
	}
	if legacy {
		cfg.Solo = true
	}
	mode, err := resolve.ResolutionFromConfig(loc.Config)
	if err != nil {
		return fmt.Errorf("setup: %w", err)
	}
	repoOnly := mode == resolve.ResolutionRepoOnly
	chosen := cmd.Flags().Changed("bundle")
	hasTeam := false
	if !cfg.Solo && repoRoot != "" {
		switch t := privateConfig.Team; {
		case chosen:
			hasTeam = t == cfg.Bundle && team.NewStore(ethosRoot).Exists(t)
		case t != "" && team.NewStore(ethosRoot).Exists(t):
			cfg.Bundle, hasTeam = t, true
		case t != "":
			root, err := bundleRootByName(storeRoot, defaultGlobalRoot(), t)
			if err != nil {
				return fmt.Errorf("setup: %w", err)
			}
			if root == "" {
				fmt.Fprintf(errw, "ethos: warning: team %q in .punt-labs/ethos.yaml is not in the repository and no bundle has that name; keeping it and copying the identities only — run \"ethos setup --bundle <name>\" to replace it\n", t)
				cfg.Solo = true
			}
			cfg.Bundle = t
		case privateConfig.ActiveBundle != "":
			cfg.Bundle = privateConfig.ActiveBundle
		}
	}

	// From here to the first write setup decides what it can refuse: a second
	// owner of an email or GitHub handle, an unreadable manifest, bundle or
	// team, what repo-only cannot take from the home, and a copy that would
	// not resolve. A refusal writes nothing. An I/O failure after that leaves
	// a partial copy, which the next run completes.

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

	// A new team's bundle must exist before anything is written: finding out
	// afterwards leaves an identity and a repo config behind a failed setup. A
	// team the repository already holds needs a bundle only when --bundle or
	// active_bundle names one, or when an earlier copy stopped part way.
	bundleName := cfg.Bundle
	if hasTeam && !chosen {
		bundleName = privateConfig.ActiveBundle
		if bundleName == "" && !repoOnly {
			held, err := holdsTeam(ethosRoot, cfg.Bundle)
			if err != nil {
				return fmt.Errorf("setup: %w", err)
			}
			if !held {
				bundleName = cfg.Bundle
			}
		}
	}
	var selected *bundle.Bundle
	var bundlePath string
	if !cfg.Solo && repoRoot != "" && bundleName != "" {
		selected, err = findBundle(storeRoot, globalRoot, bundleName)
		var missing missingBundleError
		switch {
		case hasTeam && errors.As(err, &missing):
			fmt.Fprintf(errw, "ethos: warning: %v\n", err)
		case err != nil:
			return err
		default:
			bundlePath = selected.Path
			_, err := team.NewStore(bundlePath).Load(cfg.Bundle)
			switch {
			case errors.Is(err, team.ErrNotFound):
				if !hasTeam && !team.NewStore(ethosRoot).Exists(cfg.Bundle) {
					return fmt.Errorf("setup: bundle %q ships no team %q to copy into the repository", cfg.Bundle, cfg.Bundle)
				}
			case err != nil:
				return fmt.Errorf("setup: bundle %q: %w", bundleName, err)
			}
		}
	}
	// The repository takes the copy unless it is another repository's.
	copying := repoRoot != "" && !legacy
	if repoOnly && copying {
		if err := bundle.VerifyRepoOnly(ethosRoot, bundlePath, selected); err != nil {
			return fmt.Errorf("setup: %w", err)
		}
	}
	current := privateConfig.ActiveBundle
	currentInRepo := true
	if current != "" && !cfg.Solo && repoRoot != "" {
		if currentInRepo, err = bundleInRepo(storeRoot, globalRoot, current); err != nil {
			return fmt.Errorf("setup: %w", err)
		}
	}

	cfg.GitHub = strings.TrimSpace(cfg.GitHub)
	ids, err := planIdentities(cfg, identityLayers{
		repo: ethosRoot, bundle: bundlePath, home: globalRoot,
		repoOnly: repoOnly, copying: copying,
	})
	if err != nil {
		return err
	}

	var copyTeam string
	if !cfg.Solo {
		copyTeam = cfg.Bundle
	}
	var repoSet repoCopy
	if copying {
		// The writes below create the repository team store. Include that
		// intended destination in the private snapshot even on a fresh setup.
		loc.Ethos = ethosRoot
		repoSet = repoCopy{
			loc: loc, storeRoot: storeRoot, bundleRoot: bundlePath, team: copyTeam,
			repoOnly: repoOnly, handles: []string{cfg.Handle, cooIdentity},
		}
		if err := repoSet.check(ids.adds); err != nil {
			return err
		}
	}

	result := &setupResult{
		HumanIdentity: cfg.Handle,
		AgentIdentity: cooIdentity,
	}
	for _, p := range []struct{ kind, handle string }{{"human", cfg.Handle}, {"agent", cooIdentity}} {
		id, ok := ids.create[p.handle]
		if !ok {
			fmt.Fprintf(errw, "skipped: identity %q already exists\n", p.handle)
			result.Skipped = append(result.Skipped, p.kind+"_identity")
			continue
		}
		if err := ids.refs.SaveGlobal(id); err != nil {
			return fmt.Errorf("setup: creating %s identity: %w", p.kind, err)
		}
		fmt.Fprintf(errw, "created: identity %q\n", p.handle)
	}
	for _, d := range ids.kept {
		fmt.Fprintf(errw, "kept: %s\n", d)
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

	// No migration command exists — the resolver falls back to two-layer
	// behavior (repo + global) whenever active_bundle is unset, so the
	// legacy layout keeps working with no action required (DES-051).
	if legacy {
		fmt.Fprintln(errw, "ethos: setup: legacy submodule detected at .punt-labs/ethos/")
		fmt.Fprintln(errw, "No action needed -- the legacy layout keeps working unchanged.")
		fmt.Fprintln(errw, "skipped: copying into .punt-labs/ethos -- it is a submodule, which belongs to another repository")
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

	// Under repo-only the copy takes nothing from the home, so the developer's
	// own identity goes in first.
	if repoOnly && copying {
		if err := repoSet.addIdentity(ids.adds[cfg.Handle]); err != nil {
			return err
		}
	}

	// --- Solo: the two identities are the whole set ---
	if cfg.Solo {
		if copying {
			if err := repoSet.run(errw); err != nil {
				return err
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

	// --- Team ---
	if hasTeam {
		fmt.Fprintf(errw, "skipped: team %q already in the repository (use --bundle to switch)\n", cfg.Bundle)
		result.Skipped = append(result.Skipped, "bundle")
	}
	if old := privateConfig.Team; old != cfg.Bundle {
		if err := setConfigKey(storeRoot, "team", cfg.Bundle); err != nil {
			return fmt.Errorf("setup: setting team: %w", err)
		}
		if old != "" {
			fmt.Fprintf(errw, "replaced: team %q with %q\n", old, cfg.Bundle)
		}
		privateConfig.Team = cfg.Bundle
	}
	result.Bundle = cfg.Bundle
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
	if !hasTeam {
		if err := assignLeadershipTeam(errw, storeRoot, bundlePath, cfg.Bundle, cfg.Handle, is, rs); err != nil {
			return fmt.Errorf("setup: assigning CEO/COO team: %w", err)
		}
	}

	// --- Copy the team into the repository ---
	if err := repoSet.run(errw); err != nil {
		return err
	}

	// A bundle's default_skills apply only while it is the active bundle, so
	// generate what every later session and doctor will generate.
	var skills []string
	if !currentInRepo {
		fmt.Fprintf(errw, "ethos: warning: active bundle %q is not in the repository, so a clone cannot resolve it — run \"ethos team deactivate\"\n", current)
	}
	if selected != nil {
		switch defaults := selected.Manifest.DefaultSkills; {
		case selected.Name == current:
			skills = defaults
		case len(defaults) > 0:
			fmt.Fprintf(errw, "ethos: warning: bundle %q default_skills (%s) are not applied: they take effect only while it is the active bundle\n",
				selected.Name, strings.Join(defaults, ", "))
		}
	}

	// --- Generate agent files ---
	ts := layeredTeamStore(is)
	// Config/team selection from the store; agent files into the checkout
	// (.claude/agents is per-checkout, matching session_start + agent_installer).
	plan, planErr := hook.PlanGeneratedAgentFilesFromConfig(loc.Config, skills, hook.AgentIdentities(is), ts, rs)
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

// identityLayers names where setup's identities and their attributes come
// from. copying is false when the repository takes no copy.
type identityLayers struct {
	repo, bundle, home string // ethos roots; repo and bundle may be empty
	repoOnly, copying  bool
}

// identityPlan is what setup decided about the developer and agent identities.
type identityPlan struct {
	refs   *identity.LayeredStore        // resolves references: repository, bundle, then home
	create map[string]*identity.Identity // new, saved in the home
	adds   map[string]*identity.Identity // the repository does not hold them yet
	kept   []string                      // how the developer's stored identity differs from the answers
}

// differences names, by field, where stored differs from the answers given. A
// question left unanswered differs from nothing.
func differences(stored, answers *identity.Identity) []string {
	var out []string
	for _, f := range []struct{ field, stored, answer string }{
		{"name", stored.Name, answers.Name},
		{"email", stored.Email, answers.Email},
		{"github", stored.GitHub, answers.GitHub},
		{"writing_style", stored.WritingStyle, answers.WritingStyle},
	} {
		if f.answer != "" && !identity.SameFieldValue(f.field, f.stored, f.answer) {
			out = append(out, fmt.Sprintf("identity %q has %s %q, not %q", stored.Handle, f.field, f.stored, f.answer))
		}
	}
	return out
}

// planIdentities decides, without writing, which of the two identities setup
// creates and which the repository lacks, and refuses what a later step or a
// later whoami would fail on.
func planIdentities(cfg setupConfig, l identityLayers) (identityPlan, error) {
	home := identity.NewStore(l.home)
	var repo, shared *identity.Store
	if l.repo != "" {
		repo = identity.NewStore(l.repo)
	}
	if l.bundle != "" {
		shared = identity.NewStore(l.bundle)
	}
	plan := identityPlan{
		refs:   identity.NewLayeredStoreWithBundle(repo, shared, home, l.repoOnly),
		create: map[string]*identity.Identity{},
		adds:   map[string]*identity.Identity{},
	}
	held := func(h string) bool {
		return (repo != nil && repo.Exists(h)) || (shared != nil && shared.Exists(h))
	}
	if l.repoOnly && l.copying && !held(cooIdentity) {
		return plan, fmt.Errorf("setup: resolution: repo-only takes no agent identity from the home, and the repository lacks %s",
			filepath.Join(l.repo, "identities", cooIdentity+".yaml"))
	}

	style := cfg.WritingStyle
	if style == "" {
		style = "concise-quantified"
	}
	for _, want := range []struct {
		kind string
		id   identity.Identity
	}{
		{"human", identity.Identity{
			Name: cfg.Name, Handle: cfg.Handle, Kind: "human", Email: cfg.Email,
			GitHub: cfg.GitHub, WritingStyle: cfg.WritingStyle, Personality: "principal-engineer",
		}},
		{"agent", identity.Identity{
			Name: "Claude", Handle: cooIdentity, Kind: "agent", WritingStyle: style,
			Personality: "principal-engineer", Talents: []string{"engineering"},
		}},
	} {
		h := want.id.Handle
		if held(h) {
			if want.kind == "human" {
				stored, err := plan.refs.Load(h, identity.Reference(true), identity.WithoutMigration())
				if err != nil {
					return plan, fmt.Errorf("setup: loading identity %q: %w", h, err)
				}
				plan.kept = differences(stored, &want.id)
			}
			continue
		}
		id := &want.id
		if home.Exists(h) {
			var err error
			if id, err = home.Load(h, identity.Reference(true), identity.WithoutMigration()); err != nil {
				return plan, fmt.Errorf("setup: loading identity %q: %w", h, err)
			}
			if l.repoOnly && l.copying {
				if err := plan.refs.ValidateRefs(id); err != nil {
					return plan, repoOnlyRefError(h, err)
				}
			}
			if want.kind == "human" {
				plan.kept = differences(id, &want.id)
			}
			// The repository's own identities decide: they are what every
			// clone resolves.
			if want.kind == "human" && l.copying {
				clone := identity.NewLayeredStoreWithBundle(repo, shared, home, true)
				if err := refuseSecondOwner(clone, h, id.Email, id.GitHub); err != nil {
					return plan, err
				}
			}
		} else {
			if want.kind == "human" {
				// The team copy brings the bundle's identities into the repository.
				known := identity.NewLayeredStoreWithBundle(repo, shared, home, false)
				if err := refuseSecondOwner(known, h, id.Email, id.GitHub); err != nil {
					return plan, err
				}
			}
			if err := id.Validate(); err != nil {
				return plan, fmt.Errorf("setup: creating %s identity: %w", want.kind, err)
			}
			if err := plan.refs.ValidateRefs(id); err != nil {
				if l.repoOnly && l.copying {
					return plan, repoOnlyRefError(h, err)
				}
				return plan, setupSaveError(want.kind, id, []string{l.repo, l.bundle, l.home}, err)
			}
			plan.create[h] = id
		}
		plan.adds[h] = id
	}
	return plan, nil
}

// repoOnlyRefError reports an attribute that handle names and the repository
// lacks: under repo-only the home does not supply it.
func repoOnlyRefError(handle string, err error) error {
	return fmt.Errorf("setup: identity %q: resolution: repo-only takes no attribute from the home: %w -- fix the cause, then run \"ethos setup\" again", handle, err)
}

// refuseSecondOwner fails when an identity other than handle's already carries
// email or github. Callers are resolved by those two fields, so a second owner
// makes every later whoami ambiguous.
func refuseSecondOwner(store identity.IdentityStore, handle, email, github string) error {
	all, err := store.List()
	if err != nil {
		return fmt.Errorf("setup: looking up email and GitHub handle owners: %w", err)
	}
	for _, id := range all.Identities {
		if id.Handle == handle {
			continue
		}
		for _, f := range []struct{ field, noun, value, owned string }{
			{"email", "email", email, id.Email},
			{"github", "GitHub handle", github, id.GitHub},
		} {
			if f.value != "" && identity.SameFieldValue(f.field, f.value, f.owned) {
				return fmt.Errorf("setup: %s %q already belongs to identity %q; use handle %q or a different %s",
					f.noun, f.value, id.Handle, id.Handle, f.noun)
			}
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
	bundleRoot, err := bundleRootByName(storeRoot, defaultGlobalRoot(), cfg.Bundle)
	if err != nil {
		return err
	}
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
// named name, or "" if none matches. It is a read-only lookup used before any
// write; the authoritative not-found error is raised on the activation path.
func bundleRootByName(storeRoot, globalRoot, name string) (string, error) {
	if storeRoot == "" || name == "" {
		return "", nil
	}
	bundles, err := bundle.List(storeRoot, globalRoot)
	if err != nil {
		return "", fmt.Errorf("listing bundles: %w", err)
	}
	for i := range bundles {
		if bundles[i].Source == bundle.SourceLegacy {
			continue
		}
		if bundles[i].Name == name {
			return bundles[i].Path, nil
		}
	}
	return "", nil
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

// mergeRepoConfigAgent writes .punt-labs/ethos.yaml, merging with any existing
// content; existing keys are never overwritten. It reports whether this
// operation added agent: claude.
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

// repoCopy vendors the team's members, the named identities and everything
// they reference into the repository, so a clone resolves them with nothing in
// the home folder. It reads teams from the repository and the bundle only: a
// team in the home folder is not this repository's. Under repo-only the
// developer's identity is all it takes from the home.
type repoCopy struct {
	loc              resolve.Located
	storeRoot        string
	bundleRoot, team string
	repoOnly         bool
	handles          []string
}

func (c repoCopy) ethosRoot() string {
	return filepath.Join(c.storeRoot, ".punt-labs", "ethos")
}

// check fails, writing nothing, where run would refuse the set. adds are the
// identities the repository will hold by then.
func (c repoCopy) check(adds map[string]*identity.Identity) error {
	_, err := c.vendor(adds, false)
	return c.wrap(err)
}

// run copies the set.
func (c repoCopy) run(errw io.Writer) error {
	plan, err := c.vendor(nil, true)
	if err != nil {
		return c.wrap(err)
	}
	fmt.Fprintf(errw, "copied: %d identities into %s — commit this directory\n", len(plan.Identities), c.ethosRoot())
	for _, gap := range plan.Gaps {
		fmt.Fprintf(errw, "ethos: warning: .punt-labs/ethos/%s\n", gap)
	}
	return nil
}

func (c repoCopy) wrap(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("setup: copying into the repository: %w -- fix the cause, then run \"ethos setup\" again", err)
}

func (c repoCopy) vendor(adds map[string]*identity.Identity, apply bool) (*vendor.Plan, error) {
	ethosRoot := c.ethosRoot()
	is, err := newIdentityStore(ethosRoot, c.bundleRoot, c.repoOnly, c.loc)
	if err != nil {
		return nil, fmt.Errorf("constructing source stores: %w", err)
	}
	// Vendor refuses a link between the checkout root and the destination, so
	// the root itself must be named by its real path.
	resolved, err := filepath.EvalSymlinks(c.storeRoot)
	if err != nil {
		return nil, fmt.Errorf("resolving %s: %w", c.storeRoot, err)
	}
	roots := vendorRoots(is)
	if c.repoOnly {
		roots = []string{ethosRoot, c.bundleRoot}
	}
	checks, checkRoots, err := vendorChecks(roots)
	if err != nil {
		return nil, fmt.Errorf("reading the project checks: %w", err)
	}
	adding := make([]string, 0, len(adds))
	for h := range adds {
		adding = append(adding, h)
	}
	v, err := vendor.New(vendor.Sources{
		Checks:             checks,
		ProjectChecksRoots: checkRoots,
		Roots:              roots,
		Identities:         pendingIdentities{IdentityStore: is, adds: adds},
		Roles:              layeredRoleStore(is),
		Teams:              team.NewLayeredStoreWithBundle(ethosRoot, c.bundleRoot, is.Root(), true),
	}, vendor.Options{
		Handles:      c.handles,
		Team:         c.team,
		Dest:         filepath.Join(resolved, ".punt-labs", "ethos"),
		DestBoundary: resolved,
		Apply:        apply,
		GuardChecks:  true,
		// Extension files are machine-local and are never committed.
		SkipExt:      true,
		KeepManifest: true,
		CheckSources: true,
		Adding:       adding,
	})
	if err != nil {
		return nil, err
	}
	return v.Run()
}

// addIdentity writes id, when the repository lacks it, through the repository
// store. A nil id is one the repository already holds.
func (c repoCopy) addIdentity(id *identity.Identity) error {
	if id == nil {
		return nil
	}
	policy, err := c.loc.Layout()
	if err != nil {
		return c.wrap(fmt.Errorf("constructing identity storage policy: %w", err))
	}
	repo := identity.NewStore(c.ethosRoot(), identity.RepositoryPolicy(policy))
	var shared *identity.Store
	if c.bundleRoot != "" {
		shared = identity.NewStore(c.bundleRoot)
	}
	_, statErr := os.Lstat(repo.ExtDir(id.Handle))
	if err := identity.NewLayeredStoreWithBundle(repo, shared, globalStore(), true).Save(id); err != nil {
		return c.wrap(fmt.Errorf("identity %q: %w", id.Handle, err))
	}
	// Save makes an extension directory, and setup copies no extensions. A
	// directory that was there before, or that something has filled since,
	// stays.
	if errors.Is(statErr, fs.ErrNotExist) {
		_ = os.Remove(repo.ExtDir(id.Handle))
	}
	return nil
}

// pendingIdentities answers for the identities setup has decided to add and
// not yet written. It reads the rest without migrating them.
type pendingIdentities struct {
	identity.IdentityStore
	adds map[string]*identity.Identity
}

func (p pendingIdentities) Load(handle string, opts ...identity.LoadOption) (*identity.Identity, error) {
	if id, ok := p.adds[handle]; ok {
		return id, nil
	}
	return p.IdentityStore.Load(handle, append(opts, identity.WithoutMigration())...)
}

// holdsTeam reports whether the repository carries team name with every
// member identity and role it names. A copy that stopped part way does not.
func holdsTeam(ethosRoot, name string) (bool, error) {
	t, err := team.NewStore(ethosRoot).Load(name)
	if errors.Is(err, team.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	for _, m := range t.Members {
		for _, rel := range []string{
			filepath.Join("identities", m.Identity+".yaml"),
			filepath.Join("roles", m.Role+".yaml"),
		} {
			_, err := os.Stat(filepath.Join(ethosRoot, rel))
			if errors.Is(err, fs.ErrNotExist) {
				return false, nil
			}
			if err != nil {
				return false, fmt.Errorf("checking team %q: %w", name, err)
			}
		}
	}
	return true, nil
}

// bundleInRepo reports whether name is a bundle the repository itself carries.
func bundleInRepo(storeRoot, globalRoot, name string) (bool, error) {
	bundles, err := bundle.List(storeRoot, globalRoot)
	if err != nil {
		return false, fmt.Errorf("listing bundles: %w", err)
	}
	for _, b := range bundles {
		if b.Name == name {
			return b.Source != bundle.SourceGlobal, nil
		}
	}
	return false, nil
}

// setupSaveError translates a Store.Save failure into an actionable
// setup error. When the failure is a missing attribute reference — the
// case where setup ran before seed — it names the missing slug and the
// remedy. Other failures (structural, already-exists) pass through with
// context.
func setupSaveError(kind string, id *identity.Identity, roots []string, err error) error {
	var ve *identity.ValidationError
	if errors.As(err, &ve) {
		if slug := missingRefSlug(ve, id, roots); slug != "" {
			return fmt.Errorf("setup: identity %q references %s %q, which is not installed",
				id.Handle, refNoun(ve.Field), slug)
		}
	}
	return fmt.Errorf("setup: creating %s identity: %w", kind, err)
}

// missingRefSlug returns the referenced slug that failed validation
// because no root holds it. It returns "" when the failure is not a
// missing-attribute case (e.g. a malformed slug), so the caller falls back to
// the underlying error.
func missingRefSlug(ve *identity.ValidationError, id *identity.Identity, roots []string) string {
	switch ve.Field {
	case "personality":
		return missingSlug(roots, attribute.Personalities, id.Personality)
	case "writing_style":
		return missingSlug(roots, attribute.WritingStyles, id.WritingStyle)
	case "talents":
		for _, s := range id.Talents {
			if m := missingSlug(roots, attribute.Talents, s); m != "" {
				return m
			}
		}
	}
	return ""
}

// missingSlug returns slug if it is a well-formed slug that no root holds,
// otherwise "".
func missingSlug(roots []string, kind attribute.Kind, slug string) string {
	if slug == "" || attribute.ValidateSlug(slug) != nil {
		return ""
	}
	for _, root := range roots {
		if root != "" && attribute.NewStore(root, kind).Exists(slug) {
			return ""
		}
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

// hasLegacySubmodule reports whether .gitmodules names .punt-labs/ethos,
// whether or not the directory is there. It fails when .gitmodules cannot be
// read.
func hasLegacySubmodule(repoRoot string) (bool, error) {
	_, found, err := submoduleEntry(repoRoot)
	return found, err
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
		bundleStatus := "copied"
		if contains(result.Skipped, "bundle") {
			bundleStatus = "skipped (exists)"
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

// missingBundleError says no installed bundle has the name asked for.
type missingBundleError struct{ msg string }

func (e missingBundleError) Error() string { return e.msg }

// findBundle returns the installed bundle named name. It fails with a
// missingBundleError when none is installed or none has that name, and with
// another error when bundles cannot be listed or the named one cannot be read.
func findBundle(storeRoot, globalRoot, name string) (*bundle.Bundle, error) {
	bundles, err := bundle.List(storeRoot, globalRoot)
	if err != nil {
		return nil, fmt.Errorf("setup: listing bundles: %w", err)
	}
	installed := false
	for i, b := range bundles {
		if b.Source == bundle.SourceLegacy {
			continue
		}
		installed = true
		if b.Name == name {
			return &bundles[i], nil
		}
	}
	// List skips a bundle it cannot load; say why rather than "not found".
	if bundle.ValidName.MatchString(name) {
		for _, dir := range []string{
			filepath.Join(storeRoot, ".punt-labs", "ethos-bundles", name),
			filepath.Join(globalRoot, "bundles", name),
		} {
			if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if _, err := bundle.LoadBundle(dir); err != nil {
				return nil, fmt.Errorf("setup: bundle %q: %w", name, err)
			}
		}
	}
	if !installed {
		return nil, missingBundleError{"setup: no bundles installed"}
	}
	return nil, missingBundleError{fmt.Sprintf("setup: bundle %q not found; available bundles:\n%s", name, listBundleNames(bundles))}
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
