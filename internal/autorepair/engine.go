package autorepair

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/punt-labs/ethos/v4/internal/diagnostic"
	"github.com/punt-labs/ethos/v4/internal/gitenv"
	"github.com/punt-labs/ethos/v4/internal/layout"
	"github.com/punt-labs/ethos/v4/internal/redact"
	"github.com/punt-labs/ethos/v4/internal/resolve"
)

// BinaryVersion is recorded in the stamp and the log. The command sets it
// once, at process start, before any Ensure; nothing writes it afterwards,
// so the MCP server's concurrent tool calls only read it.
var BinaryVersion = "dev"

// Result is what one Ensure did. Items sums the conversions of the steps
// that finished; an errored, deferred or abandoned step's count is discarded
// because its work is not known to be complete. Residuals are the permanent
// conditions finished steps recorded; they never produce a line.
type Result struct {
	Items     int
	Repaired  bool
	Residuals []Residual
	// Deferred is true when a held lock made Ensure skip work until the next run.
	Deferred bool
}

// Line is the one diagnostic line a repair earns, or "" when nothing was
// repaired.
func (r Result) Line() string {
	if !r.Repaired {
		return ""
	}
	return fmt.Sprintf("ethos: upgraded storage (%d items; see ~/.punt-labs/ethos/logs/ethos.log)", r.Items)
}

// options is Ensure's dependency set; the tests replace the steps and the
// budgets.
type options struct {
	ethos        string
	now          func() time.Time
	stepBudget   time.Duration
	ensureBudget time.Duration
	lockWait     time.Duration
	steps        []Step
	order        []string
	// recheck makes a pass over current stamps re-run the steps that own a
	// residual a person can act on, so the residual clears once they have.
	recheck  bool
	logger   *slog.Logger
	personal bool
	// noRepository skips the repository pass: ethos is off here, so it writes
	// nothing into the repository (TED-23, TED-37).
	noRepository bool
}

func (options) globalLockPath(global string) string { return globalLockPath(global) }

func defaultOptions() options {
	return options{
		ethos:        BinaryVersion,
		now:          time.Now,
		stepBudget:   StepBudget,
		ensureBudget: EnsureBudget,
		lockWait:     LockWait,
		steps:        Steps,
		order:        StepOrder,
	}
}

type personalCheckoutKey struct{}

// WithPersonalCheckout makes storage repair write no tracked file: the local
// zone is excluded through .git/info/exclude, not .gitignore.
func WithPersonalCheckout(ctx context.Context) context.Context {
	return context.WithValue(ctx, personalCheckoutKey{}, true)
}

// applyPersonal reads the personal mark from ctx. The steps still run: the
// gitignore step writes the local-zone rule to .git/info/exclude instead of
// .gitignore, and untrack-local reports the tracked local-zone files and
// changes nothing (a personal checkout never alters the index).
func (o *options) applyPersonal(ctx context.Context) {
	o.personal, _ = ctx.Value(personalCheckoutKey{}).(bool)
	o.noRepository, _ = ctx.Value(noRepositoryKey{}).(bool)
}

type noRepositoryKey struct{}

// WithoutRepository marks ctx so Ensure runs only the global pass: no stamp,
// step, exclude or .gitignore write happens in the repository. A command calls
// it where ethos is off or opted out, or where the marker cannot be read.
func WithoutRepository(ctx context.Context) context.Context {
	return context.WithValue(ctx, noRepositoryKey{}, true)
}

// guardZone keeps the local zone ignored in a personal checkout whatever the
// layout stamp says: a personal stamp written by an earlier release records no
// exclude rule, and the stamp fast path would never write one. It costs one
// `git check-ignore` and returns how many exclude files it wrote.
func (o options) guardZone(ctx context.Context, roots resolve.Located) zoneResult {
	if !o.personal || roots.Err() != nil || roots.Checkout == "" {
		return zoneResult{}
	}
	r, policy := repositoryTarget(roots)
	if r == nil {
		return zoneResult{}
	}
	log := newFileLog(roots.Store, roots.Checkout, o.ethos, o.logger)
	// A command's context has no deadline, so bound the guard here: a held
	// exclude lock must not hang the command.
	if o.stepBudget > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, o.stepBudget)
		defer cancel()
	}
	z, err := excludeZoneIn(ctx, roots.Checkout, roots.Store, policy, log)
	if err != nil {
		z.residuals = append(z.residuals, actionableResidual(stepGitignore, "local-zone-exclude",
			"the local zone could not be excluded: "+err.Error(),
			"fix the permissions of .git/info/exclude and its directory, then run any ethos command"))
	}
	if z.deferred {
		log.Logf(stepGitignore, "exclude-local-zone deferred: exclude lock is held", nil, nil)
	}
	return z
}

// guardTracked runs untrack-local when the index holds a file of the local zone.
// A personal stamp written by a release that skipped the step is current, so
// the stamp fast path never runs it, and an ignore rule does not untrack. It
// costs one `git ls-files` when nothing is tracked there.
func (o options) guardTracked(ctx context.Context, roots resolve.Located, global string) Outcome {
	if !o.personal || roots.Err() != nil || roots.Checkout == "" {
		return Outcome{}
	}
	r, _ := repositoryTarget(roots)
	if r == nil {
		return Outcome{}
	}
	if o.stepBudget > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, o.stepBudget)
		defer cancel()
	}
	env, err := hookEnv(roots, global, o)
	if err != nil {
		newFileLog(roots.Store, roots.Checkout, o.ethos, o.logger).Logf("untrack-local", "guard could not build its environment", nil, err)
		return Outcome{Residuals: []Residual{actionableResidual("untrack-local", "guard-env",
			"the tracked-file check did not run: "+redact.Prose(err.Error()),
			"fix the cause (the home directory must be known), then run any ethos command")}}
	}
	env.Personal = true // the guard runs only in a personal checkout
	tracked, terr := tracksLocalZone(ctx, roots.Checkout)
	if terr != nil {
		logStep(env, "untrack-local", "guard could not list the index", nil, terr)
		if stoppedByBudget(ctx, terr) {
			return Outcome{Deferred: true}
		}
		return Outcome{Residuals: []Residual{actionableResidual("untrack-local", "guard-index",
			"the tracked-file check could not read the index: "+redact.Prose(terr.Error()),
			"fix the cause, then run any ethos command")}}
	}
	if !tracked {
		return Outcome{}
	}
	out, err := untrackLocal(ctx, env)
	if err != nil {
		if stoppedByBudget(ctx, err) {
			logStep(env, "untrack-local", "deferred: guard budget spent", nil, err)
			out.Deferred = true
			return out
		}
		logStep(env, "untrack-local", "guard failed", nil, err)
		out.Residuals = append(out.Residuals, actionableResidual("untrack-local", "local-zone-tracked",
			"files under the local zone are tracked and could not be untracked: "+err.Error(),
			"run any ethos command again; check that .git/index is writable"))
	}
	return out
}

// tracksLocalZone reports whether the actual index lists a path under
// .punt-labs/local. A failed read is returned: a spent budget defers the guard.
func tracksLocalZone(ctx context.Context, checkout string) (bool, error) {
	genv, err := gitenv.ActualIndexEnv()
	if err != nil {
		return false, err
	}
	out, _, err := gitenv.Read(gitenv.Spec{Ctx: ctx, Git: "git", Dir: checkout, Env: genv,
		Args: []string{"ls-files", "-z", "--", ".punt-labs/local/ethos"}}, 0)
	if err != nil {
		return false, err
	}
	return len(out) > 0, nil
}

// withGuard folds the personal zone guard into an Ensure result.
func (o options) withGuard(ctx context.Context, roots resolve.Located, global string, res Result, err error) (Result, error) {
	if roots.Err() != nil {
		return res, err
	}
	release, busy, lerr := o.guardLocks(roots, global)
	if lerr != nil {
		if roots.Err() == nil {
			newFileLog(roots.Store, roots.Checkout, o.ethos, o.logger).Logf("engine", "guard-lock", nil, lerr)
		}
		res.Residuals = append(res.Residuals, actionableResidual(stepGitignore, "guard-lock",
			"cannot take the repair lock: "+redact.Prose(lerr.Error()),
			"fix the permissions of the machine-local zone (.punt-labs/local), then run any ethos command"))
		return res, err
	}
	if busy {
		res.Deferred = true
		return res, err
	} else if release != nil {
		defer release()
	}
	z := o.guardZone(ctx, roots)
	if z.items > 0 {
		res.Items += z.items
		res.Repaired = true
	}
	for _, add := range z.residuals {
		if !hasResidual(res.Residuals, add) {
			res.Residuals = append(res.Residuals, add)
		}
	}
	u := o.guardTracked(ctx, roots, global)
	if u.Items > 0 {
		res.Items += u.Items
		res.Repaired = true
	}
	for _, add := range u.Residuals {
		if !hasResidual(res.Residuals, add) {
			res.Residuals = append(res.Residuals, add)
		}
	}
	res.Deferred = res.Deferred || u.Deferred
	res.Deferred = res.Deferred || z.deferred
	return res, err
}

// Ensure brings the global store and, in a repository that has used ethos,
// the repository store to the current layout. Current stamps cost two stats
// and two small reads. Otherwise it runs the registered steps in StepOrder
// under the repair locks. A repair problem is logged and left for the next
// entry; it never fails the caller, so the error is always nil.
//
// The global and repository repair locks belong to the Ensure until every
// goroutine it started has returned, an abandoned step's included: an
// abandoned step keeps the Env it was given, so the repository must stay
// locked while it runs, up to the Ensure budget. After that the command stops
// waiting, logs the abandoned step and returns; the step goroutine keeps its
// step lock until it finishes, which is what stops the next run starting it
// again, and the process exit ends it. The first abandonment also ends the
// pass: no later step runs, since the abandoned one may hold inner locks the
// next would contend for.
func Ensure(ctx context.Context, roots resolve.Located, global string) (Result, error) {
	o := defaultOptions()
	o.logger = diagnostic.FromContext(ctx)
	o.applyPersonal(ctx)
	if o.noRepository {
		roots = resolve.Located{}
	}
	res, err := ensure(ctx, roots, global, o)
	if !repairSupported {
		return res, err
	}
	return o.withGuard(ctx, roots, global, res, err)
}

// EnsureUnbounded is Ensure with no step or pass budget: every step runs to
// completion, so one call finishes a conversion that Ensure would spread over
// many runs. Only `ethos doctor` calls it (operator ruling 2026-11-11).
func EnsureUnbounded(ctx context.Context, roots resolve.Located, global string) (Result, error) {
	o := defaultOptions()
	o.logger = diagnostic.FromContext(ctx)
	o.stepBudget = unbounded
	o.ensureBudget = unbounded
	o.recheck = true
	o.applyPersonal(ctx)
	if o.noRepository {
		roots = resolve.Located{}
	}
	res, err := ensure(ctx, roots, global, o)
	if !repairSupported {
		return res, err
	}
	return o.withGuard(ctx, roots, global, res, err)
}

// unbounded stands in for "no budget": context.WithTimeout accepts it and the
// deadline never arrives in practice.
const unbounded = 100 * 365 * 24 * time.Hour

// CheapPass runs the named steps now, whatever the stamps say, and never
// writes a stamp. It is the only supported entry for the per-event
// conversions DES-084 names; a hook does not build its own pass, Env, log or
// summary line. Session start calls CheapPass(ctx, []string{"sessions"}, env)
// and appends Result.Line() to the session-start note: the design has exactly
// one "upgraded storage" line. Pre-commit calls it with "live-tails" and
// "hook-sections" (untrack-local is not a commit-time step: it stages
// record-tree deletions, which must not ride along in the user's commit).
// The env comes from HookEnv.
//
// It takes the global repair lock without waiting and skips the pass when the
// lock is busy, takes the repository repair lock the same way (a busy
// repository lock hides the repository from the steps), builds the Env the way
// Ensure does from env.Roots and env.Global, runs only the named steps that
// are registered, in StepOrder, logs under the lock, and returns Ensure's
// Result shape. A name no unit registers is skipped, not an error.
func CheapPass(ctx context.Context, names []string, env Env) (Result, error) {
	o := defaultOptions()
	o.logger = diagnostic.FromContext(ctx)
	return cheapPass(ctx, names, env.Roots, env.Global, o)
}

// HookEnv is the Env a hook passes to CheapPass: the same one Ensure builds
// before it decides what to show a step, with the located roots and policy
// (zero unless a repository that has used ethos was located cleanly), the
// global root, the clock and the repair log. It writes nothing. A step sees
// the repository only inside CheapPass, under the repository repair lock.
func HookEnv(roots resolve.Located, global string, loggers ...*slog.Logger) (Env, error) {
	o := defaultOptions()
	if len(loggers) > 0 {
		o.logger = loggers[0]
	}
	return hookEnv(roots, global, o)
}

func hookEnv(roots resolve.Located, global string, o options) (Env, error) {
	if global == "" {
		return Env{}, errors.New("building the hook environment: no global store root")
	}
	r, policy := repositoryTarget(roots)
	var store, checkout string
	if roots.Err() == nil {
		store, checkout = roots.Store, roots.Checkout
	}
	env := Env{Global: global, Now: o.now(), Log: newFileLog(store, checkout, o.ethos, o.logger)}
	if r != nil {
		env.Roots, env.Policy = roots, policy
	}
	return env, nil
}

// target is one store Ensure converts: its stamp, what is already recorded,
// and what this run learns.
type target struct {
	path     string
	fullPath string // only set when a personal pass can reuse a full stamp
	ensure   func(dir string) error
	needed   bool
	blocked  bool // a step errored, deferred, was abandoned or is not registered
	items    int
	residual []Residual
	// prior is the current stamp being rechecked: its residuals of steps the
	// pass does not re-run are kept.
	prior *Stamp
	rerun []string // steps owning a residual that is not settled
}

// refresh reads the stamp: a stat first, the file only when it is present.
func (t *target) refresh() {
	if t.fullPath != "" {
		if s, err := ReadStamp(t.fullPath); err == nil && s.Current() {
			t.needed = false
			return
		}
	}
	if _, err := os.Lstat(t.path); err != nil {
		t.needed = true
		return
	}
	s, err := ReadStamp(t.path)
	t.needed = err != nil || !s.Current()
}

// repositoryTarget is the repository store behind roots, or nil outside a
// repository and in a repository that never used ethos (no .punt-labs
// directory): Ensure leaves such a repository byte-identical, so a stray
// `ethos whoami` there creates nothing for `git add -A` to pick up.
func repositoryTarget(roots resolve.Located) (*target, layout.Policy) {
	if roots.Store == "" {
		return nil, layout.Policy{}
	}
	info, err := os.Stat(filepath.Join(roots.Store, ".punt-labs"))
	if err != nil || !info.IsDir() {
		return nil, layout.Policy{}
	}
	p, err := roots.Layout()
	if err != nil {
		return nil, layout.Policy{}
	}
	return &target{path: RepositoryStampPath(p), ensure: func(d string) error { return layout.EnsureLocalDir(p, d) }}, p
}

func ensure(ctx context.Context, roots resolve.Located, global string, o options) (res Result, err error) {
	if !repairSupported || global == "" || ctx.Err() != nil {
		return Result{}, nil
	}
	var log *FileLog
	defer func() {
		// Nothing in the repair may fail the command that triggered it.
		if p := recover(); p != nil {
			if log != nil {
				log.Logf("engine", "panic", nil, fmt.Errorf("%v", p))
			}
			res, err = Result{}, nil
		}
	}()
	g := &target{path: GlobalStampPath(global), ensure: mkdirPrivate}
	r, policy := repositoryTarget(roots)
	targets := []*target{g}
	if r != nil {
		if o.personal {
			r.fullPath, r.path = r.path, PersonalRepositoryStampPath(policy)
		}
		targets = append(targets, r)
	}
	for _, t := range targets {
		t.refresh()
	}
	// recheckSteps marks targets needed; its step list is recomputed under the lock.
	_ = recheckSteps(o, targets)
	if !g.needed && (r == nil || !r.needed) {
		return Result{}, nil
	}
	missing := unregistered(o)
	if len(missing) > 0 && !anyRegisteredServes(o, g, r) {
		// Nothing this binary carries would run, and the stamps stay unwritten
		// until a binary that carries every step runs: there is nothing to
		// lock or log. The stores are left byte-identical.
		return Result{}, nil
	}

	release, lerr := acquire(o.globalLockPath(global), o.lockWait)
	if lerr != nil {
		// Busy, or the lock file cannot be made: the holder is converting, or
		// the next entry will. The caller continues.
		return Result{}, nil
	}
	defer release()
	for _, t := range targets {
		t.refresh() // another process may have finished while we waited
	}
	only := recheckSteps(o, targets)
	if !g.needed && (r == nil || !r.needed) {
		return Result{}, nil
	}

	log = openLog(roots, o.ethos, o.logger)
	if r != nil && r.needed {
		// A step is shown the repository only while this Ensure holds its
		// lock; a busy lock drops the repository pass.
		if rel, rerr := repositoryLock(policy, o.lockWait); rerr != nil {
			log.Logf("engine", "defer-repository", nil, rerr)
			r.needed = false
		} else {
			defer rel()
		}
	}
	if !g.needed && (r == nil || !r.needed) {
		return Result{}, nil
	}

	if len(missing) > 0 {
		// Unknown scope, so every needed stamp is withheld; one line names
		// the set so the log does not grow by one line per name per command.
		log.Logf("engine", "defer", nil, fmt.Errorf("%w: %s", errUnregistered, strings.Join(missing, ", ")))
		block(serves(ScopeBoth, g, r))
	}
	env := Env{Global: global, Now: o.now(), Log: log, Personal: o.personal}
	var live liveSteps
	defer live.wait(log, time.Now().Add(o.ensureBudget)) // registered last, so it runs before either lock is released
	res = runSteps(ctx, env, roots, policy, o, log, g, r, only, &live)
	for _, t := range targets {
		if !t.needed || t.blocked {
			continue
		}
		s := Stamp{
			Version:    LayoutVersion,
			Ethos:      o.ethos,
			RepairedAt: env.Now.UTC().Format(time.RFC3339),
			Items:      t.items,
			Residual:   t.residual,
		}
		if t.prior != nil && only != nil {
			s.Items += t.prior.Items
			s.Residual = mergePrior(o, t, g, r, only, s.Residual)
		}
		if o.personal && stampTracked(ctx, roots, t.path) {
			log.Logf("engine", "stamp-tracked", []string{t.path}, nil)
			res.Residuals = append(res.Residuals, actionableResidual("engine", "stamp-tracked",
				"git tracks the layout stamp, which a personal checkout never changes; the stamp was not written",
				"untrack it from a checkout that shares the repository record (full mode), or remove it from the repository"))
			continue
		}
		if o.personal && !stampIgnored(ctx, roots, t.path) {
			// The defeat is already a residual (step gitignore, local-zone); the
			// stamp is withheld so the next command looks again.
			log.Logf("engine", "stamp-not-ignored", []string{t.path}, nil)
			continue
		}
		if werr := WriteStamp(t.path, s, t.ensure); werr != nil {
			log.Logf("engine", "write-stamp", []string{t.path}, werr)
		}
	}
	return res, nil
}

func cheapPass(ctx context.Context, names []string, roots resolve.Located, global string, o options) (res Result, err error) {
	if !repairSupported || global == "" || len(names) == 0 || ctx.Err() != nil {
		return Result{}, nil
	}
	var log *FileLog
	defer func() {
		if p := recover(); p != nil {
			if log != nil {
				log.Logf("engine", "panic", nil, fmt.Errorf("%v", p))
			}
			res, err = Result{}, nil
		}
	}()
	// Every located store is served; the targets only carry scope here, no
	// stamp is read or written.
	g := &target{needed: true}
	r, policy := repositoryTarget(roots)
	if r != nil {
		r.needed = true
	}
	if !namedStepServes(names, o, g, r) {
		// Nothing named would run: take no lock and leave no file, as Ensure
		// does when no registered step serves a needed target.
		return Result{}, nil
	}
	release, lerr := acquire(o.globalLockPath(global), 0)
	if lerr != nil {
		return Result{}, nil // a hook never waits on a repair
	}
	defer release()

	log = openLog(roots, o.ethos, o.logger)
	if r != nil {
		r.needed = true
		if rel, rerr := repositoryLock(policy, 0); rerr != nil {
			log.Logf("engine", "defer-repository", nil, rerr)
			r.needed = false
		} else {
			defer rel()
		}
	}
	env := Env{Global: global, Now: o.now(), Log: log}
	only := names
	var live liveSteps
	defer live.wait(log, time.Now().Add(o.ensureBudget)) // registered last, so it runs before either lock is released
	return runSteps(ctx, env, roots, policy, o, log, g, r, only, &live), nil
}

// openLog opens the repair log tagged with the roots. A repository whose
// location carries an error is not served (repositoryTarget returns nil for
// it); the failure is written to the log so the skip is visible, not read as
// "no repository".
func openLog(roots resolve.Located, ethos string, logger *slog.Logger) *FileLog {
	log := newFileLog(roots.Store, roots.Checkout, ethos, logger)
	if err := roots.Err(); err != nil {
		log.Logf("engine", "skip-repository", nil, err)
	}
	return log
}

// errBudget marks a step stopped by its own budget or Ensure's; the step is
// deferred, not failed, and the next entry resumes it.
var errBudget = errors.New("budget exceeded")

// errUnregistered marks StepOrder names no unit has registered in this
// binary: their conversions have not run, so the stamps stay unwritten until
// a binary that carries them runs.
var errUnregistered = errors.New("steps not registered in this binary")

// unregistered is the StepOrder names with no registered step, in order.
func unregistered(o options) []string {
	var out []string
	for _, name := range o.order {
		if !slices.ContainsFunc(o.steps, func(s Step) bool { return s.Name == name }) {
			out = append(out, name)
		}
	}
	return out
}

// namedStepServes reports whether a registered step in o.order, one of names,
// would run against a needed target.
func namedStepServes(names []string, o options, g, r *target) bool {
	for _, name := range o.order {
		if !slices.Contains(names, name) {
			continue
		}
		i := slices.IndexFunc(o.steps, func(s Step) bool { return s.Name == name })
		if i >= 0 && len(serves(o.steps[i].Scope, g, r)) > 0 {
			return true
		}
	}
	return false
}

// anyRegisteredServes reports whether a registered step in o.order would run
// against a needed target.
func anyRegisteredServes(o options, g, r *target) bool {
	for _, name := range o.order {
		i := slices.IndexFunc(o.steps, func(s Step) bool { return s.Name == name })
		if i >= 0 && len(serves(o.steps[i].Scope, g, r)) > 0 {
			return true
		}
	}
	return false
}

// runSteps runs the registered steps in o.order, each against the targets
// its scope names. With only non-nil, just the named steps run (a cheap
// pass). A name with no registered step is skipped here; ensure has already
// withheld the stamps for it. A step that errors, defers, runs out of time or
// is abandoned blocks the stamps it serves and contributes nothing to the
// result; later steps still run, except after an abandoned step: the pass
// stops there.
func runSteps(ctx context.Context, base Env, roots resolve.Located, policy layout.Policy, o options, log *FileLog, g, r *target, only []string, live *liveSteps) (res Result) {
	ctx, cancel := context.WithTimeout(ctx, o.ensureBudget)
	defer cancel()
	for _, name := range o.order {
		if only != nil && !slices.Contains(only, name) {
			continue
		}
		i := slices.IndexFunc(o.steps, func(s Step) bool { return s.Name == name })
		if i < 0 {
			continue
		}
		s := o.steps[i]
		served := serves(s.Scope, g, r)
		if len(served) == 0 {
			continue
		}
		if ctx.Err() != nil {
			log.Logf(s.Name, "defer", nil, fmt.Errorf("ensure %w: %w", errBudget, ctx.Err()))
			block(served)
			continue
		}
		if s.Name == stepGitignoreRewrite && !o.personal && anyBlocked(g, r) {
			// The managed block this step rewrites is what keeps an unmarked
			// checkout in the repair: leave it until every earlier step is done,
			// whichever target that step serves.
			log.Logf(s.Name, "defer", nil, errors.New("an earlier step is blocked, deferred or failed; the legacy block stays until the pass completes"))
			block(served)
			continue
		}
		if o.personal && s.Scope == ScopeRepository && !personalSteps[s.Name] {
			log.Logf(s.Name, "skip", nil, errors.New("personal checkout: the step writes outside machine-local storage"))
			continue
		}
		env := base
		if r != nil && r.needed && s.Scope != ScopeGlobal && (!o.personal || personalSteps[s.Name]) {
			// r.needed is true only while this pass holds the repository lock.
			env.Roots, env.Policy = roots, policy
		}
		out, err := runStep(ctx, env, o.stepBudget, s, stepLockPath(base.Global, s.Name), live)
		switch {
		case errors.Is(err, errAbandoned):
			log.Logf(s.Name, "defer", nil, err)
			log.Logf(s.Name, "stop", nil, fmt.Errorf("pass stopped after abandoned step %s", s.Name))
			// The steps after this one are skipped, so every target the pass
			// could serve stays unstamped, not just this step's.
			block(serves(ScopeBoth, g, r))
			res.Repaired = res.Items > 0
			return res
		case errors.Is(err, errInFlight):
			log.Logf(s.Name, "defer", nil, err)
			block(served)
			continue
		case errors.Is(err, errBudget):
			log.Logf(s.Name, "defer", nil, err)
			block(served)
			continue
		case err != nil:
			log.Logf(s.Name, "error", nil, err)
			block(served)
			continue
		case out.Deferred:
			log.Logf(s.Name, "defer", nil, nil)
			block(served)
			continue
		}
		for _, t := range served {
			t.items += out.Items
		}
		for _, rs := range out.Residuals {
			if rs.Class == "" {
				// A step built a residual outside settledResidual and
				// actionableResidual. Never record it as settled.
				log.Logf(s.Name, "unclassed-residual", nil, fmt.Errorf("residual %q has no class; recorded as actionable", rs.ID))
				rs.Class = ClassActionable
			}
			if rs.Class == ClassActionable && rs.Action == "" {
				// Constructors forbid this; a step that got here built the
				// residual by hand. Doctor must still name an action.
				log.Logf(s.Name, "defect", nil, fmt.Errorf("actionable residual %q has no action", rs.ID))
				rs.Action = rs.EffectiveAction()
			}
			if t := residualTarget(rs, served, r); t != nil {
				t.residual = append(t.residual, rs)
			}
		}
		res.Items += out.Items
		res.Residuals = append(res.Residuals, out.Residuals...)
		log.Logf(s.Name, "ran", nil, nil)
	}
	res.Repaired = res.Items > 0
	return res
}

// serves returns the needed targets a step of the given scope converts. The
// first is where its residuals are recorded.
func serves(sc Scope, g, r *target) []*target {
	var out []*target
	if (sc == ScopeGlobal || sc == ScopeBoth) && g.needed {
		out = append(out, g)
	}
	if (sc == ScopeRepository || sc == ScopeBoth) && r != nil && r.needed {
		out = append(out, r)
	}
	return out
}

func anyBlocked(ts ...*target) bool {
	return slices.ContainsFunc(ts, func(t *target) bool { return t != nil && t.blocked })
}

func block(ts []*target) {
	for _, t := range ts {
		t.blocked = true
	}
}

// errAbandoned marks a step still running after its budget; it is an errBudget.
var errAbandoned = fmt.Errorf("abandoned: %w", errBudget)

// liveSteps tracks the goroutines runStep started, so the Ensure that owns the
// repair locks can hold them until every one has returned.
type liveSteps struct {
	wg        sync.WaitGroup
	mu        sync.Mutex // guards abandoned: step goroutines read it
	abandoned string
}

func (l *liveSteps) abandon(name string) {
	l.mu.Lock()
	l.abandoned = name
	l.mu.Unlock()
}

func (l *liveSteps) isAbandoned(name string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.abandoned == name
}

// wait blocks until every started step has returned or the deadline passes. A
// step still running at the deadline is left to finish on its own: it keeps its
// step lock, which is what keeps the next run from starting it twice, and the
// process exit ends it. The abandonment is logged once.
func (l *liveSteps) wait(log *FileLog, deadline time.Time) {
	l.mu.Lock()
	name := l.abandoned
	l.mu.Unlock()
	if name != "" {
		log.Logf(name, "wait", nil, fmt.Errorf("waiting for abandoned step %s", name))
	}
	done := make(chan struct{})
	go func() {
		l.wg.Wait()
		close(done)
	}()
	t := time.NewTimer(time.Until(deadline))
	defer t.Stop()
	select {
	case <-done:
	case <-t.C:
		if name == "" {
			name = "a step"
		}
		log.Logf(name, "abandon", nil, fmt.Errorf("abandoned step still running: %s", name))
	}
}

type stepResult struct {
	out Outcome
	err error
}

// errInFlight marks a step whose previous run, abandoned at its budget, has
// not returned: starting it again would run two instances at once.
var errInFlight = errors.New("previous run still in flight")

// stepLockPath is the lock a step's run holds from start until its goroutine
// returns, even when Ensure has abandoned it. It sits beside the global repair
// lock, so another process sees an abandoned step as a busy lock too, and the
// kernel frees it if the process dies.
func stepLockPath(global, name string) string {
	return filepath.Join(global, "locks", "step-"+name+".lock")
}

// runStep runs s with the per-step budget in its own goroutine. A step that
// ignores its ctx is abandoned at the deadline: runStep returns errBudget,
// the goroutine finishes whenever it finishes, and its result goes nowhere.
// The step's lock is held until the goroutine returns, so runStep returns
// errInFlight, without starting s, while an earlier run is still going. A
// panic in a step is an error: no step can fail the command that triggered
// the repair.
func runStep(ctx context.Context, env Env, budget time.Duration, s Step, lockPath string, live *liveSteps) (Outcome, error) {
	release, err := acquire(lockPath, 0)
	if errors.Is(err, errBusy) {
		return Outcome{}, fmt.Errorf("step %s: %w", s.Name, errInFlight)
	}
	if err != nil {
		return Outcome{}, fmt.Errorf("step %s: %w", s.Name, err)
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	ch := make(chan stepResult, 1) // buffered: an abandoned step's send never blocks
	live.wg.Add(1)
	go func() {
		defer live.wg.Done() // after release: the step lock goes first
		defer release()
		var res stepResult
		func() {
			defer func() {
				if p := recover(); p != nil {
					res = stepResult{err: fmt.Errorf("step %s panicked: %v", s.Name, p)}
				}
			}()
			res.out, res.err = s.Run(ctx, env)
		}()
		ch <- res
		// Nobody reads an abandoned step's result, so its failure is logged here.
		if res.err != nil && live.isAbandoned(s.Name) {
			env.Log.Logf(s.Name, "late", nil, fmt.Errorf("late result for abandoned step %s: %w", s.Name, res.err))
		}
	}()
	select {
	case r := <-ch:
		if r.err == nil && ctx.Err() != nil {
			// It returned, but after its time: its work is not known complete.
			return Outcome{}, fmt.Errorf("step %s: %s %w", s.Name, budget, errBudget)
		}
		return r.out, r.err
	case <-ctx.Done():
		live.abandon(s.Name)
		return Outcome{}, fmt.Errorf("step %s: %s %w", s.Name, budget, errAbandoned)
	}
}

// repositoryLock takes p.LockPath("autorepair", "repository"), inside the
// global lock.
func repositoryLock(p layout.Policy, wait time.Duration) (func(), error) {
	path, err := p.LockPath("autorepair", "repository")
	if err != nil {
		return nil, fmt.Errorf("naming the repository repair lock: %w", err)
	}
	if err := layout.EnsureLocalDir(p, filepath.Dir(path)); err != nil {
		return nil, fmt.Errorf("creating the repository repair lock directory: %w", err)
	}
	return acquire(path, wait)
}

// residualTarget is the stamp a residual belongs to, or nil when this pass
// serves no stamp of its scope. A residual that names its Scope goes only to
// that store's stamp. One that does not goes to the repository's when the step
// ran for it, else to the first target served; a step that runs for one store
// has only that store to name.
func residualTarget(rs Residual, served []*target, r *target) *target {
	if rs.Scope == ScopeRepository || rs.Scope == ScopeGlobal {
		for _, t := range served {
			if (rs.Scope == ScopeRepository) == (t == r) {
				return t
			}
		}
		return nil
	}
	// A recheck can serve both stamps; the stamp that already held this very
	// condition keeps it rather than it moving to the other store.
	for _, t := range served {
		if t.prior != nil && slices.ContainsFunc(t.prior.Residual, func(p Residual) bool { return p.Step == rs.Step && p.ID == rs.ID }) {
			return t
		}
	}
	for _, t := range served {
		if t == r {
			return t
		}
	}
	return served[0]
}

// mergePrior is the residuals a recheck of t writes: what the re-run steps
// found, then each earlier residual of t unless t was actually rechecked for
// its step (the step is registered here, was run, and its scope serves t). A
// step that did not run, is not carried by this binary, or ran only for the
// other store still owns its residual.
func mergePrior(o options, t *target, g, r *target, only []string, found []Residual) []Residual {
	out := slices.Clone(found)
	for _, p := range t.prior.Residual {
		i := slices.IndexFunc(o.steps, func(s Step) bool { return s.Name == p.Step })
		if i >= 0 && slices.Contains(only, p.Step) && slices.Contains(serves(o.steps[i].Scope, g, r), t) {
			continue
		}
		out = append(out, p)
	}
	return out
}

// recheckSteps, when o.recheck is set and every target that needs a pass is a
// current stamp with a residual a person can act on, marks those targets
// needed and returns the steps that own the residuals. Otherwise it returns
// nil and the pass is the ordinary one. A stamp that is missing or old gets a
// full pass, which replaces its residuals.
func recheckSteps(o options, targets []*target) []string {
	if !o.recheck {
		return nil
	}
	var steps []string
	var cands []*target
	for _, t := range targets {
		if t.needed {
			if t.prior == nil {
				return nil // a full pass is already due
			}
			cands = append(cands, t)
			steps = append(steps, t.rerun...)
			continue
		}
		s, err := ReadStamp(t.path)
		// A stamp from a newer binary is not this binary's to rewrite.
		if err != nil || !s.Current() || s.Version > LayoutVersion {
			continue
		}
		var own []string
		for _, rs := range s.Residual {
			if rs.EffectiveClass() == ClassSettled && !rs.needsReevaluation() {
				continue
			}
			// Only a step this binary carries can be re-run; the others keep
			// their residual as it is.
			carried := slices.ContainsFunc(o.steps, func(st Step) bool { return st.Name == rs.Step })
			if carried && !slices.Contains(own, rs.Step) {
				own = append(own, rs.Step)
			}
		}
		if len(own) == 0 {
			continue
		}
		t.needed, t.prior, t.rerun = true, &s, own
		cands = append(cands, t)
		steps = append(steps, own...)
	}
	if len(cands) == 0 {
		return nil
	}
	return steps
}

// hasResidual reports whether rs already holds a residual for the same step and id.
func hasResidual(rs []Residual, r Residual) bool {
	for _, have := range rs {
		if have.Step == r.Step && have.ID == r.ID {
			return true
		}
	}
	return false
}

// Mode names how much of the repository pass ctx asks for: "full", "personal"
// or "none". For tests and diagnostics.
func Mode(ctx context.Context) string {
	var o options
	o.applyPersonal(ctx)
	switch {
	case o.noRepository:
		return "none"
	case o.personal:
		return "personal"
	}
	return "full"
}

// stoppedByBudget reports whether err came from a spent or cancelled context
// or a git that hit its bound: a temporary condition, so the guard defers.
func stoppedByBudget(ctx context.Context, err error) bool {
	return ctx.Err() != nil || errors.Is(err, gitenv.ErrTimeout) || errors.Is(err, context.DeadlineExceeded)
}

// repairSupported is supported, a variable so a test can drive the platform
// where repair is a no-op (Windows).
var repairSupported = supported

// personalSteps are the repository steps a personal checkout runs: the three
// that write only .git/info/exclude and machine-local files (overlays moves the
// untracked *.local.yaml credentials into the local zone and never touches the
// index). Every
// other repository step writes the shared tree, the index or the hooks, so a
// personal pass leaves it; a step of both scopes then sees no repository.
var personalSteps = map[string]bool{stepGitignore: true, stepUntrackLocal: true, stepOverlays: true}

// guardLocks takes the locks the pass takes, global then repository, for the
// personal guard that writes the exclude file and the index. busy is true when
// another process holds one: the guard waits for the next command, as the pass
// does. Where there is no guard to run it takes nothing.
func (o options) guardLocks(roots resolve.Located, global string) (release func(), busy bool, failure error) {
	if err := roots.Err(); err != nil {
		return nil, false, err // the engine logged the located failure
	}
	if !o.personal || global == "" || roots.Checkout == "" {
		return nil, false, nil
	}
	r, policy := repositoryTarget(roots)
	if r == nil {
		return nil, false, nil
	}
	relGlobal, err := acquire(o.globalLockPath(global), o.lockWait)
	if err != nil && !errors.Is(err, errBusy) {
		return nil, false, err
	}
	if err != nil {
		return nil, true, nil
	}
	relRepo, err := repositoryLock(policy, o.lockWait)
	if err != nil && !errors.Is(err, errBusy) {
		relGlobal()
		return nil, false, err
	}
	if err != nil {
		relGlobal()
		return nil, true, nil
	}
	return func() { relRepo(); relGlobal() }, false, nil
}
