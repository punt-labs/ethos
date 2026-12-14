package autorepair

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/punt-labs/ethos/v4/internal/enable"
	"github.com/punt-labs/ethos/v4/internal/gitenv"
	"github.com/punt-labs/ethos/v4/internal/redact"
	"github.com/punt-labs/ethos/v4/internal/resolve"
)

// LiveResiduals reads what the repository is like now and writes nothing: the
// conditions the guard after every pass would report, so doctor shows them
// whatever a current stamp recorded. It reports a local zone git does not
// ignore and local-zone files the index tracks. Where ethos is off, or the
// checkout is not a git repository, there is nothing to check.
func LiveResiduals(ctx context.Context, roots resolve.Located) []Residual {
	if roots.Err() != nil {
		return nil // the located failure has its own doctor row
	}
	checkout := roots.Checkout
	if checkout == "" {
		return nil
	}
	if _, err := os.Lstat(filepath.Join(checkout, ".git")); err != nil {
		return nil
	}
	if !ServesRepository(roots) {
		return nil // the engine runs no repository pass here
	}
	mode, merr := RepairModeFor(checkout)
	if merr != nil || mode == RepairOff {
		return nil
	}
	var out []Residual
	seen := map[string]bool{}
	for _, root := range []string{checkout, roots.Store} {
		if root == "" || seen[root] {
			continue
		}
		seen[root] = true
		out = append(out, liveZone(ctx, root, mode == RepairPersonal)...)
	}
	out = append(out, liveTracked(ctx, checkout, roots.Store)...)
	return out
}

// liveZone asks the rule the mode relies on: repository-owned ignore rules for a
// shared checkout, any rule (.git/info/exclude included) for a personal one.
func liveZone(ctx context.Context, root string, personal bool) []Residual {
	ignored, err := enable.LocalIgnored(root)
	if personal {
		ignored, err = enable.LocalZoneIgnored(ctx, root)
	}
	switch {
	case err != nil:
		return []Residual{actionableResidual(stepGitignore, "local-zone",
			"cannot tell whether git ignores the local zone: "+redact.Prose(err.Error()),
			"fix the cause, then run any ethos command")}
	case !ignored:
		return []Residual{actionableResidual(stepGitignore, "local-zone",
			"the local zone is not ignored by git, so its files can be staged",
			"remove the rule that un-ignores .punt-labs/local/ in a .gitignore")}
	}
	return nil
}

// liveTracked counts the machine-local files any of the given worktrees'
// indexes track. A linked worktree has its own index, so the invoking checkout
// and the shared store are both read, and a path both track counts once.
func liveTracked(ctx context.Context, dirs ...string) []Residual {
	genv, err := gitenv.ActualIndexEnv()
	if err != nil {
		return []Residual{actionableResidual(stepUntrackLocal, "index",
			"cannot read the index: "+redact.Prose(err.Error()), "fix the cause, then run any ethos command")}
	}
	paths := map[string]bool{}
	seen := map[string]bool{}
	for _, dir := range dirs {
		if dir == "" || seen[dir] {
			continue
		}
		seen[dir] = true
		out, _, err := gitenv.Read(gitenv.Spec{Ctx: ctx, Git: "git", Dir: dir, Env: genv,
			Args: []string{"ls-files", "-z", "--", ".punt-labs/local/ethos"}}, 0)
		if err != nil {
			return []Residual{actionableResidual(stepUntrackLocal, "index",
				"cannot list the index: "+redact.Prose(err.Error()), "fix the cause, then run any ethos command")}
		}
		for _, p := range strings.Split(string(out), "\x00") {
			if p != "" {
				paths[p] = true
			}
		}
	}
	if len(paths) == 0 {
		return nil
	}
	return []Residual{actionableResidual(stepUntrackLocal, "index",
		fmt.Sprintf("the index tracks %d machine-local file(s) under .punt-labs/local/ethos/", len(paths)),
		"commit their removal from the index, or keep them tracked on purpose")}
}
