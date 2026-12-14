package autorepair

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/punt-labs/ethos/v4/internal/claudemd"
	"github.com/punt-labs/ethos/v4/internal/enable"
	"github.com/punt-labs/ethos/v4/internal/layout"
	"github.com/punt-labs/ethos/v4/internal/redact"
)

const (
	stepGitignore = "gitignore"
	// stepGitignoreRewrite is the last step: it rewrites the legacy .gitignore
	// block, which is what keeps an unmarked checkout in the repair, so it waits
	// for every earlier step (see runSteps).
	stepGitignoreRewrite = "gitignore-rewrite"
)

func init() {
	Register(Step{Name: stepGitignore, Scope: ScopeRepository, Run: runGitignore})
	Register(Step{Name: stepGitignoreRewrite, Scope: ScopeRepository, Run: runGitignoreRewrite})
}

// runGitignore is the early half: it refreshes the git hooks (a stale seal
// section can block every commit and must not wait on anything, ethos-fdmx) and
// makes git ignore the local zone through .git/info/exclude. In personal mode
// Items counts the exclude files written; in full mode it counts none.
func runGitignore(ctx context.Context, env Env) (Outcome, error) {
	var out Outcome
	if ctx.Err() != nil {
		out.Deferred = true
		return out, nil
	}
	if env.Personal {
		return excludeLocalZone(ctx, env)
	}
	// refreshHookSections logs its own failure. A failed refresh must not stop
	// the .gitignore conversion, but the hooks it left in place are residuals
	// of this step too.
	hooks, _ := refreshHookSections(ctx, env, stepGitignore)
	out.Residuals = append(out.Residuals, hooks.Residuals...)
	// The protective part runs now, whatever the later steps do: git must ignore
	// the local zone before any of them writes there. It adds no tracked file;
	// the shared .gitignore rule is written by the last step.
	zone, err := excludeLocalZone(ctx, env)
	// The exclude file is bookkeeping here, not part of the conversion: Items
	// keeps counting the tracked .gitignore files the last step writes. A
	// failed exclude write is a residual, not a step error: the shared
	// .gitignore rule is the protection in full mode, and an error here would
	// block the rewrite and the stamp on every run.
	out.Residuals = append(out.Residuals, zone.Residuals...)
	out.Deferred = zone.Deferred
	if err != nil {
		out.Residuals = append(out.Residuals, actionableResidual(stepGitignore, "local-zone-exclude",
			"the local zone could not be excluded in .git/info/exclude: "+err.Error(),
			"fix the permissions of .git/info/exclude and its directory, then run any ethos command"))
	}
	return out, nil
}

// runGitignoreRewrite replaces the former managed .gitignore block with the
// single machine-local rule and deletes a line that ignores the sessions
// record directory. It runs last and only when every earlier step is done: the
// block it removes is what keeps an unmarked checkout in the repair. Items
// counts .gitignore files written. A file ethos cannot rewrite leaves a
// residual with the cause.
func runGitignoreRewrite(ctx context.Context, env Env) (Outcome, error) {
	var out Outcome
	if ctx.Err() != nil {
		out.Deferred = true
		return out, nil
	}
	if env.Personal {
		return out, nil
	}
	checkout, err := env.CheckoutRoot()
	if err != nil {
		return out, fmt.Errorf("locating the checkout for the .gitignore repair: %w", err)
	}
	store, err := env.StoreRoot()
	if err != nil {
		return out, fmt.Errorf("locating the store for the .gitignore repair: %w", err)
	}
	// The checkout goes last: its legacy block is what makes the next command
	// retry, so it must outlive a failure in the store.
	var roots []string
	if store != "" && store != checkout {
		roots = append(roots, store)
	}
	roots = append(roots, checkout)
	for _, root := range roots {
		if root == "" {
			continue
		}
		path := filepath.Join(root, ".gitignore")
		changed, kept, err := enable.RepairGitignore(root, env.Policy)
		if r, ok := durabilityResidual(root, path, err); ok {
			out.Residuals = append(out.Residuals, r)
			err = nil
		}
		for _, k := range kept {
			out.Residuals = append(out.Residuals, actionableResidual(stepGitignoreRewrite, k.Pattern+": "+relTo(root, k.Path),
				"the pattern still ignores another tool's local file; left in place so the file stays untracked",
				"clears when the pattern "+k.Pattern+" is no longer in "+relTo(root, path)))
		}
		if changed {
			out.Items++
			env.Log.Logf(stepGitignoreRewrite, "rewrite", []string{path}, err)
		}
		if err != nil {
			return out, fmt.Errorf("repairing %s: %w", path, err)
		}
		removed, err := deleteSessionsIgnore(path)
		if err != nil {
			env.Log.Logf(stepGitignoreRewrite, "delete-sessions-ignore", []string{path}, err)
			out.Residuals = append(out.Residuals, actionableResidual(stepGitignoreRewrite, relTo(root, path)+": sessions ignore",
				fmt.Sprintf("%s ignores the sessions record directory, which holds tracked records, and ethos could not rewrite it: %v", relTo(root, path), redact.Prose(err.Error())),
				"clears when "+relTo(root, path)+" no longer ignores .punt-labs/ethos/sessions"))
			continue
		}
		if removed > 0 {
			out.Items++
			env.Log.Logf(stepGitignoreRewrite, "delete-sessions-ignore", []string{path}, nil)
		}
	}
	return out, nil
}

// excludeLocalZone is the personal-checkout form of the step: no tracked file
// is written; .git/info/exclude (the git directory worktrees share) carries
// the local-zone rule instead. Items counts exclude files written.
func excludeLocalZone(ctx context.Context, env Env) (Outcome, error) {
	var out Outcome
	checkout, err := env.CheckoutRoot()
	if err != nil {
		return out, fmt.Errorf("locating the checkout for the local-zone exclude: %w", err)
	}
	store, err := env.StoreRoot()
	if err != nil {
		return out, fmt.Errorf("locating the store for the local-zone exclude: %w", err)
	}
	z, err := excludeZoneIn(ctx, checkout, store, env.Policy, env.Log)
	out.Items, out.Residuals, out.Deferred = z.items, z.residuals, z.deferred
	return out, err
}

// zoneResult is what excludeZoneIn did: exclude files written, conditions it
// could not fix, and whether a held lock made it skip a checkout for this run.
type zoneResult struct {
	items     int
	residuals []Residual
	deferred  bool
}

// excludeZoneIn makes git ignore the local zone in the checkout and, when it
// differs, the store checkout that owns the local files, and logs each write.
// A rule that a .gitignore negation defeats is a residual, not an error, and is
// never appended again. A held exclude lock defers the checkout to the next run
// once ctx ends.
func excludeZoneIn(ctx context.Context, checkout, store string, p layout.Policy, log Logger) (zoneResult, error) {
	roots := []string{checkout}
	if store != "" && store != checkout {
		roots = append(roots, store)
	}
	var z zoneResult
	var errs []error
	for _, root := range roots {
		changed, err := enable.ExcludeLocalZone(ctx, root, p)
		if changed || err != nil {
			log.Logf(stepGitignore, "exclude-local-zone", []string{root}, err)
		}
		if changed {
			z.items++
		}
		var defeated *enable.DefeatedError
		switch {
		case errors.As(err, &defeated):
			z.residuals = append(z.residuals, actionableResidual(stepGitignore, "local-zone",
				"the local zone is tracked because "+defeated.By+" un-ignores it",
				"remove that negation; "+defeated.Rule+" is already in .git/info/exclude"))
		case errors.Is(err, claudemd.ErrLockBusy), stoppedByBudget(ctx, err):
			z.deferred = true
		case err != nil:
			errs = append(errs, fmt.Errorf("excluding the local zone in %s: %w", root, err))
		}
	}
	return z, errors.Join(errs...)
}

// isSessionsIgnore reports whether line, without its line ending, is one of
// the three exact spellings that ignore the tracked sessions record directory.
func isSessionsIgnore(line string) bool {
	switch strings.TrimRight(line, "\r\n") {
	case ".punt-labs/ethos/sessions", ".punt-labs/ethos/sessions/", ".punt-labs/ethos/sessions/**":
		return true
	}
	return false
}

// deleteSessionsIgnore removes every exact sessions-ignore line from the
// .gitignore at path and returns how many it removed. Every other byte is kept:
// the file is rewritten whole, through a staging file in its own directory, with
// its mode. An absent file has nothing to remove; a file that is not a regular
// file is not ethos's to rewrite.
func deleteSessionsIgnore(path string) (int, error) {
	fi, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("reading %s: %w", filepath.Base(path), err)
	}
	if !fi.Mode().IsRegular() {
		return 0, fmt.Errorf("%s is not a regular file", filepath.Base(path))
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, fmt.Errorf("reading %s: %w", filepath.Base(path), err)
	}
	var kept strings.Builder
	removed := 0
	for _, line := range strings.SplitAfter(string(b), "\n") {
		if isSessionsIgnore(line) {
			removed++
			continue
		}
		kept.WriteString(line)
	}
	if removed == 0 {
		return 0, nil
	}
	f, err := os.CreateTemp(filepath.Dir(path), layout.DotTempPattern(filepath.Base(path)))
	if err != nil {
		return 0, fmt.Errorf("staging %s: %w", filepath.Base(path), err)
	}
	tmp := f.Name()
	_, werr := f.WriteString(kept.String())
	cerr := f.Close()
	if err := firstErr(werr, cerr, os.Chmod(tmp, fi.Mode().Perm())); err != nil {
		_ = os.Remove(tmp)
		return 0, fmt.Errorf("writing %s: %w", filepath.Base(path), err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return 0, fmt.Errorf("installing %s: %w", filepath.Base(path), err)
	}
	return removed, nil
}

// relTo is path relative to root, so a residual names the file without the
// machine's directory layout; the full path goes to the log. A path outside
// root is reduced to its base name.
func relTo(root, path string) string {
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return filepath.Base(path)
	}
	return filepath.ToSlash(rel)
}

// durabilityResidual turns a directory-sync failure after a successful install
// into a residual: the file is written, so the pass and its stamp stand, and
// the next recheck confirms the sync again.
func durabilityResidual(root, path string, err error) (Residual, bool) {
	var durable *layout.InstallDurabilityError
	if !errors.As(err, &durable) {
		return Residual{}, false
	}
	rel := relTo(root, path)
	return actionableResidual(stepGitignoreRewrite, rel+": durability",
		fmt.Sprintf("%s was written but syncing its directory failed: %v", rel, redact.Prose(err.Error())),
		"check the disk, then run `ethos doctor`; it confirms the sync again"), true
}
