package autorepair

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/punt-labs/ethos/v4/internal/gitenv"
	"github.com/punt-labs/ethos/v4/internal/identity"
)

const stepOverlays = "overlays"

func init() {
	Register(Step{Name: stepOverlays, Scope: ScopeRepository, Run: runOverlays})
}

// runOverlays moves repository identity overlays from their pre-DES-079
// location beside the identity to the local zone. A destination that already
// exists wins and the old copy is deleted. Only paths are logged, never values.
func runOverlays(ctx context.Context, env Env) (Outcome, error) {
	if err := ctx.Err(); err != nil {
		return Outcome{Deferred: true}, nil
	}
	if !env.InRepository() {
		return Outcome{}, nil
	}
	// The move puts credentials in the local zone: prove git ignores it in this
	// pass first, and leave the legacy copy where it is until it does.
	zone, zerr := excludeLocalZone(ctx, env)
	if zerr != nil || zone.Deferred || len(zone.Residuals) > 0 {
		out := Outcome{Deferred: zone.Deferred}
		if !zone.Deferred {
			why := "the local zone is not ignored by git"
			if zerr != nil {
				why += ": " + zerr.Error()
			}
			out.Residuals = append(out.Residuals, actionableResidual(stepOverlays, "local-zone",
				"legacy overlays stay where they are: "+why, "clears once git ignores .punt-labs/local/"))
		}
		return out, nil
	}
	s := identity.NewStore(env.Policy.RecordRoot(), identity.RepositoryPolicy(env.Policy))
	keep, kerr := trackedOverlayGuard(ctx, env)
	if kerr != nil {
		return Outcome{}, fmt.Errorf("checking which overlays git tracks: %w", kerr)
	}
	s.LeaveLegacyOverlaysWhere(keep)
	moves, residuals, busy, err := s.RelocateLegacyOverlays()
	for _, m := range moves {
		action := "move"
		switch {
		case m.Replaced:
			action = "replace-empty"
		case m.Kept:
			action = "delete-superseded"
		}
		env.Log.Logf("overlays", action, []string{m.Legacy, m.Local}, nil)
		for _, k := range m.Dropped {
			env.Log.Logf("overlays", "drop-superseded", []string{m.Handle + "/" + m.Namespace + "/" + k}, nil)
		}
	}
	out := Outcome{Items: len(moves), Deferred: busy}
	for _, r := range residuals {
		env.Log.Logf("overlays", "residual", []string{r.ID}, errors.New(r.Reason))
		out.Residuals = append(out.Residuals, actionableResidual("overlays", r.ID, storeRel(repoStore(env), r.Reason), seeLogAction))
	}
	if err != nil {
		env.Log.Logf("overlays", "relocate", nil, err)
		var pub *identity.PublicationError
		if errors.As(err, &pub) {
			// The change applied; durability is the only open question.
			return out, nil
		}
		return out, fmt.Errorf("relocating identity overlays: %w", err)
	}
	return out, nil
}

// trackedOverlayGuard returns the predicate a personal pass hands the overlay
// store: a legacy overlay that the index or HEAD tracks is part of the shared
// tree, so it is left in place and reported, never moved or deleted.
func trackedOverlayGuard(ctx context.Context, env Env) (func(legacy, local string) string, error) {
	checkout, err := env.StoreRoot() // the overlays and the index that tracks them are the store's
	if err != nil {
		return nil, err
	}
	genv, err := gitenv.ActualIndexEnv()
	if err != nil {
		return nil, err
	}
	tracked := map[string]bool{}
	read := func(args ...string) error {
		out, _, rerr := gitenv.Read(gitenv.Spec{Ctx: ctx, Git: "git", Dir: checkout, Env: genv, Args: args}, 0)
		if rerr != nil {
			return rerr
		}
		for _, p := range strings.Split(string(out), "\x00") {
			if p != "" {
				tracked[p] = true
			}
		}
		return nil
	}
	scopes := []string{".punt-labs/local/ethos/identities"}
	if env.Personal {
		// Only a personal checkout leaves a tracked source alone: in full mode
		// the shared record is the pass's to change.
		scopes = append(scopes, ".punt-labs/ethos/identities")
	}
	if err := read(append([]string{"ls-files", "-z", "--"}, scopes...)...); err != nil {
		return nil, err
	}
	if _, _, herr := gitenv.Read(gitenv.Spec{Ctx: ctx, Git: "git", Dir: checkout, Env: genv,
		Args: []string{"rev-parse", "--verify", "-q", "HEAD"}}, 0); herr == nil {
		if err := read(append([]string{"ls-tree", "-r", "-z", "--name-only", "HEAD", "--"}, scopes...)...); err != nil {
			return nil, err
		}
	} else if !isExitOne(herr) {
		return nil, herr
	}
	realCheckout, err := filepath.EvalSymlinks(checkout)
	if err != nil {
		return nil, err
	}
	check := func(path string) string {
		for _, root := range []string{checkout, realCheckout} {
			rel, rerr := filepath.Rel(root, path)
			if rerr == nil && tracked[filepath.ToSlash(rel)] {
				return "git tracks " + filepath.ToSlash(rel) + ", which the move would change; leave it, or untrack it from a checkout that shares the repository record (full mode)"
			}
		}
		return ""
	}
	return func(legacy, local string) string {
		if why := check(local); why != "" {
			return why
		}
		if env.Personal {
			return check(legacy)
		}
		return ""
	}, nil
}
