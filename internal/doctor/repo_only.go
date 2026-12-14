package doctor

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/punt-labs/ethos/v4/internal/enable"
	"github.com/punt-labs/ethos/v4/internal/gitenv"
	"github.com/punt-labs/ethos/v4/internal/identity"
	"github.com/punt-labs/ethos/v4/internal/layout"
	"github.com/punt-labs/ethos/v4/internal/resolve"
	"github.com/punt-labs/ethos/v4/internal/vendor"
)

// GitignoreRule is the pattern that keeps machine-local companions out of
// git. It is enable's canonical spelling, not a second one: enable, setup,
// and vendor write exactly this, and the remedy doctor prints must be the
// rule they write or an operator who follows the advice re-creates the
// narrow `.punt-labs/ethos/**/*.local.yaml` that one canonical rule
// replaced (#422).
//
// It is what doctor ADVISES; what doctor accepts is enable.LocalIgnored,
// which asks git whether the repo's own committed rules exclude every kind
// of machine-local file — so an equivalent spelling counts and a partial
// one does not.
const GitignoreRule = enable.LocalIgnoreRule

// CheckRepoSetComplete is the authoritative completeness gate for a repo
// running `resolution: repo-only` (DES-057 Part A).
//
// Every other surface is deliberately softer — session-start degrades so
// a live session is never bricked, live Load stays additive on
// extensions — which means an incomplete set can run for a long time
// while quietly resolving less than it should. This check is where that
// stops being invisible. It runs the same predicate `ethos vendor` runs
// on its own output, so a set vendor called complete and a set doctor
// calls complete are the same thing by construction.
//
// A repo in layered mode PASSes with "not applicable": the global
// fallback is expected to catch the tail there, so an incomplete repo
// layer is not a fault.
func CheckRepoSetComplete(s identity.IdentityStore, storeRoot string) Result {
	name := "Repo-only completeness"

	if storeRoot == "" {
		return Result{Name: name, Status: "PASS", Detail: "not in a repo"}
	}
	cfg, err := resolve.ConfigOf(storeRoot)
	return checkRepoSetCompleteFromConfig(s, storeRoot, cfg, err)
}

// checkRepoSetCompleteFromConfig preserves a failed snapshot instead of treating
// its nil configuration as the default layered policy.
func checkRepoSetCompleteFromConfig(s identity.IdentityStore, storeRoot string, cfg *resolve.RepoConfig, configErr error) Result {
	if storeRoot != "" && configErr != nil {
		return Result{Name: "Repo-only completeness", Status: "FAIL", Detail: configErr.Error()}
	}
	return CheckRepoOnlyFromConfig(s, storeRoot, cfg)
}

// CheckRepoOnlyFromConfig checks completeness using the request's validated
// configuration snapshot. It performs no configuration or root rediscovery.
func CheckRepoOnlyFromConfig(s identity.IdentityStore, storeRoot string, cfg *resolve.RepoConfig) Result {
	name := "Repo-only completeness"
	if storeRoot == "" {
		return Result{Name: name, Status: "PASS", Detail: "not in a repo"}
	}
	mode, err := resolve.ResolutionFromConfig(cfg)
	if err != nil {
		return Result{Name: name, Status: "FAIL", Detail: err.Error()}
	}
	if mode != resolve.ResolutionRepoOnly {
		return Result{Name: name, Status: "PASS", Detail: "resolution: layered — not applicable"}
	}

	// Check the layers the STORE reads, not a hardcoded
	// .punt-labs/ethos/. repo-only is legal with identities supplied
	// entirely by a repo-local bundle and no .punt-labs/ethos/ directory
	// at all; assuming that path failed a layout that resolves perfectly
	// at runtime (Bugbot, PR #410).
	roots := readRoots(s, storeRoot)
	if len(roots) == 0 {
		return Result{
			Name: name, Status: "FAIL",
			Detail: fmt.Sprintf("resolution: repo-only but neither %s nor an active repo-local bundle exists",
				filepath.Join(storeRoot, ".punt-labs", "ethos")),
		}
	}

	rep, err := vendor.Check(roots...)
	if err != nil {
		return Result{Name: name, Status: "FAIL", Detail: err.Error()}
	}
	if !rep.Complete() {
		// Name a command that actually runs. `ethos vendor --apply` with
		// no seeds exits "no identities selected"; the repair needs a seed
		// set, and the handles this repo already holds are exactly it
		// (Bugbot HIGH, PR #410).
		return Result{Name: name, Status: "FAIL",
			Detail: rep.Summary() + " — run `" + repairCommand(rep) + "` to complete the set"}
	}
	if rep.ExtUnverifiable {
		// Not a fault: a hand-authored set is legal. But the limit must be
		// visible, or a green check would imply a guarantee doctor cannot
		// make about extensions.
		return Result{Name: name, Status: "WARN", Detail: rep.Summary()}
	}
	return Result{Name: name, Status: "PASS", Detail: rep.Summary()}
}

// readRoots returns the layers repo-only resolution consults, in
// precedence order, skipping any that does not exist on disk.
//
// It asks the store, which already resolved the repo layer and the
// active bundle, rather than re-deriving the paths — a second derivation
// is a second chance to disagree with what resolution actually does. It
// falls back to the conventional path only for a store that cannot
// answer (a plain global store, in tests).
func readRoots(s identity.IdentityStore, storeRoot string) []string {
	var candidates []string
	if ls, ok := s.(*identity.LayeredStore); ok {
		candidates = []string{ls.RepoRoot(), ls.BundleRoot()}
	} else {
		candidates = []string{filepath.Join(storeRoot, ".punt-labs", "ethos")}
	}
	var roots []string
	for _, r := range candidates {
		if r == "" {
			continue
		}
		if info, err := os.Stat(r); err == nil && info.IsDir() {
			roots = append(roots, r)
		}
	}
	return roots
}

// repairCommand builds the `ethos vendor` invocation that completes this
// set. It seeds from the handles the set already holds, so re-running it
// re-walks the closure and fills whatever went missing. It falls back to
// `--all` when the set holds no readable identity to name — the only
// other seed source that needs no argument from the operator.
func repairCommand(rep *vendor.Report) string {
	if len(rep.Handles) == 0 {
		return "ethos vendor --all --apply"
	}
	return "ethos vendor " + strings.Join(rep.Handles, " ") + " --apply"
}

// CheckLocalExtNotTracked enforces DES-057 Part C's git boundary: the
// machine-local tree, as well as recognized misplaced legacy local files,
// must not reach git. The sole recommended ignore rule is .punt-labs/local/.
//
// Two failures, in the order that matters. A tracked `.local.*` file is a
// FAIL and says so first, because .gitignore does NOT untrack a file
// already in the index — adding the rule would leave the file committed
// and the repo looking clean. A missing rule alone is a WARN: nothing is
// exposed yet, but the next `ethos ext set --local` would be.
func CheckLocalExtNotTracked(repoRoot string) Result {
	name := "Local extension files"

	if repoRoot == "" {
		return Result{Name: name, Status: "PASS", Detail: "not in a repo"}
	}

	// A git failure means the check did not run. PASS would report that
	// `.local.*` tracking was verified when nothing was verified —
	// a false all-clear on secret-bearing files is the one answer this
	// check must never give.
	tracked, err := trackedLocalExt(repoRoot)
	if err != nil {
		return Result{Name: name, Status: "WARN", Detail: "could not verify: " + err.Error()}
	}
	if len(tracked) > 0 {
		return Result{Name: name, Status: "FAIL", Detail: fmt.Sprintf(
			"%s already tracked by git; gitignore does not untrack them",
			strings.Join(tracked, ", "))}
	}

	// Where ethos is off (opted out, never enabled, locally disabled) a missing
	// rule is not a problem to fix: the check must not push the user to change
	// a repository that declined (TED-23, TED-37). A tracked overlay above is a
	// leaked secret whatever the state, so it stays a FAIL.
	if state, serr := resolve.EffectiveEnablement(repoRoot); serr == nil && !state.Enabled {
		return Result{Name: name, Status: "PASS", Detail: "not enabled here"}
	}

	// One predicate, shared with enable/setup/vendor: doctor must not call a
	// repo protected that those commands would still write the rule into, or
	// the operator gets a green check and a stageable secret.
	ignored, err := enable.LocalIgnored(repoRoot)
	if err != nil {
		return Result{Name: name, Status: "WARN", Detail: "could not verify: " + err.Error()}
	}
	if !ignored {
		// A personal checkout keeps the rule in .git/info/exclude, which
		// protects this clone only; accept it where no shared marker decides.
		// A marker that cannot be read is not "no marker".
		shared, err := sharedMarker(repoRoot)
		if err != nil {
			return Result{Name: name, Status: "WARN", Detail: "could not verify: " + err.Error()}
		}
		if !shared {
			ignored, err = enable.LocalZoneExcluded(repoRoot)
			if err != nil {
				return Result{Name: name, Status: "WARN", Detail: "could not verify: " + err.Error()}
			}
		}
	}
	if !ignored {
		return Result{Name: name, Status: "WARN", Detail: fmt.Sprintf(
			"no .gitignore rule for %s; a local overlay written here would be tracked", GitignoreRule)}
	}
	return Result{Name: name, Status: "PASS", Detail: "ignored and untracked"}
}

// sharedMarker reports whether the committed project marker decides
// enablement for the checkout, so only a rule that travels with the repository
// counts as protection.
func sharedMarker(repoRoot string) (bool, error) {
	state, err := resolve.EffectiveEnablement(repoRoot)
	if err != nil {
		return false, err
	}
	return state.Enabled && state.DecidingFile == resolve.ProjectEnabledFile, nil
}

// trackedLocalExt lists the machine-local files under .punt-labs/ that git
// has in its index.
//
// NUL-delimited Git paths preserve spaces, newlines and non-ASCII spellings.
// Legacy .local.* paths remain faults, not reasons to widen the ignore rule.
func trackedLocalExt(repoRoot string) ([]string, error) {
	out, err := gitenv.OutputEnv(repoRoot, "git", nil, "ls-files",
		"-z", "--", ".punt-labs/")
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return nil, fmt.Errorf("could not ask git for tracked files: git not found on PATH")
		}
		return nil, fmt.Errorf("could not ask git for tracked files: %v", err)
	}
	var files []string
	for _, line := range strings.Split(string(out), "\x00") {
		if layout.TrackedLocal(line) {
			files = append(files, line)
		}
	}
	sort.Strings(files)
	return files, nil
}

// CheckExtCredentialNames runs the same name-only credential lint
// `ethos vendor` blocks on, advisory here.
//
// Vendor blocks because it is the command that puts bytes into git.
// Doctor only reports: it is a health check, and a repo whose extensions
// were authored before the lint existed should be told, not stopped.
func CheckExtCredentialNames(s identity.IdentityStore) Result {
	name := "Extension key names"

	if s == nil {
		return Result{Name: name, Status: "PASS", Detail: "no identity store"}
	}
	list, err := references(s).List()
	if err != nil {
		return Result{Name: name, Status: "WARN", Detail: fmt.Sprintf("not checked: could not list identities: %v", err)}
	}

	// A file the check could not read is not a pass: each is reported.
	var flagged []string
	unread := append([]string(nil), list.Warnings...)
	for _, id := range list.Identities {
		namespaces, err := s.ExtList(id.Handle)
		if err != nil {
			unread = append(unread, fmt.Sprintf("%s: %v", id.Handle, err))
			continue
		}
		for _, ns := range namespaces {
			// BASE keys only, never the merged view. The remedy this
			// check prints is "move it to <ns>.local.yaml"; reading the
			// merged view would keep flagging the key after the user did
			// exactly that, so following the advice would never clear the
			// warning and the check would become noise.
			keys, err := vendor.BaseExtKeys(filepath.Join(s.ExtDir(id.Handle), ns+".yaml"))
			if err != nil {
				unread = append(unread, fmt.Sprintf("%s %s: %v", id.Handle, ns, err))
				continue
			}
			for _, key := range keys {
				if vendor.Classify(key) == vendor.Block {
					flagged = append(flagged, fmt.Sprintf("%s %s/%s", id.Handle, ns, key))
				}
			}
		}
	}
	if len(flagged) == 0 && len(unread) == 0 {
		return Result{Name: name, Status: "PASS", Detail: "no credential-named keys"}
	}
	sort.Strings(flagged)
	sort.Strings(unread)
	var parts []string
	if len(flagged) > 0 {
		parts = append(parts, fmt.Sprintf(
			"overlay values present in the tracked base identity: %s; `ethos vendor` refuses them",
			strings.Join(flagged, ", ")))
	}
	if len(unread) > 0 {
		parts = append(parts, "not checked: "+strings.Join(unread, "; "))
	}
	return Result{Name: name, Status: "WARN", Detail: strings.Join(parts, "; ")}
}
