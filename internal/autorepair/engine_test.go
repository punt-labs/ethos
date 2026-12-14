package autorepair

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/claudemd"
	"github.com/punt-labs/ethos/v4/internal/resolve"
)

// rig is a global store and, optionally, a repository, with fake steps.
type rig struct {
	t      *testing.T
	global string
	store  string
	roots  resolve.Located
	opts   options
	ran    []string
	mu     sync.Mutex
}

// newRig builds a rig. inRepo adds a repository that has used ethos (it has a
// .punt-labs directory); newPlainRepoRig adds one that never has.
func newRig(t *testing.T, inRepo bool) *rig {
	t.Helper()
	r := &rig{t: t, global: filepath.Join(physicalTemp(t), "global")}
	if inRepo {
		r.store = physicalTemp(t)
		r.roots = resolve.Located{Store: r.store, Checkout: r.store}
		require.NoError(t, os.MkdirAll(filepath.Join(r.store, ".punt-labs"), 0o755))
	}
	r.opts = options{
		logger:       captureRepairLog(r.global),
		ethos:        "v5.0.0",
		now:          func() time.Time { return time.Date(2026, 11, 9, 10, 0, 0, 0, time.UTC) },
		stepBudget:   2 * time.Second,
		ensureBudget: 10 * time.Second,
		lockWait:     2 * time.Second,
	}
	return r
}

// step registers a fake step that records its name and returns out, err.
func (r *rig) step(name string, scope Scope, out Outcome, err error) {
	r.opts.steps = append(r.opts.steps, Step{Name: name, Scope: scope,
		Run: func(context.Context, Env) (Outcome, error) {
			r.mu.Lock()
			r.ran = append(r.ran, name)
			r.mu.Unlock()
			return out, err
		}})
	r.opts.order = append(r.opts.order, name)
}

func (r *rig) ensure() Result {
	r.t.Helper()
	res, err := ensure(context.Background(), r.roots, r.global, r.opts)
	require.NoError(r.t, err)
	return res
}

func (r *rig) globalStamp() (Stamp, error) { return ReadStamp(GlobalStampPath(r.global)) }

func (r *rig) repoStamp() (Stamp, error) {
	return ReadStamp(filepath.Join(r.store, ".punt-labs", "local", "ethos", StampName))
}

func TestEnsureRunsStepsInStepOrder(t *testing.T) {
	r := newRig(t, false)
	// Registration order differs from StepOrder.
	r.opts.order = []string{"a", "b", "c"}
	for _, n := range []string{"c", "a", "b"} {
		r.step(n, ScopeGlobal, Outcome{}, nil)
	}
	r.opts.order = []string{"a", "b", "c"}
	r.ensure()
	assert.Equal(t, []string{"a", "b", "c"}, r.ran)
}

func TestEnsureWritesStampsAndIsIdempotent(t *testing.T) {
	r := newRig(t, true)
	r.step("one", ScopeBoth, Outcome{Items: 3}, nil)
	res := r.ensure()
	assert.Equal(t, 3, res.Items)
	assert.True(t, res.Repaired)

	g, err := r.globalStamp()
	require.NoError(t, err)
	assert.Equal(t, LayoutVersion, g.Version)
	assert.Equal(t, "v5.0.0", g.Ethos)
	assert.Equal(t, "2026-11-09T10:00:00Z", g.RepairedAt)
	assert.Equal(t, 3, g.Items)
	rs, err := r.repoStamp()
	require.NoError(t, err)
	assert.True(t, rs.Current())

	repoStampPath := filepath.Join(r.store, ".punt-labs", "local", "ethos", StampName)
	gi, err := os.Stat(GlobalStampPath(r.global))
	require.NoError(t, err)
	ri, err := os.Stat(repoStampPath)
	require.NoError(t, err)
	gBytes, err := os.ReadFile(GlobalStampPath(r.global))
	require.NoError(t, err)
	rBytes, err := os.ReadFile(repoStampPath)
	require.NoError(t, err)
	logBefore, err := os.ReadFile(LogPath(r.global))
	require.NoError(t, err)

	res = r.ensure()
	assert.Equal(t, Result{}, res)
	assert.Equal(t, []string{"one"}, r.ran, "a current stamp runs no step")
	gi2, err := os.Stat(GlobalStampPath(r.global))
	require.NoError(t, err)
	assert.Equal(t, gi.ModTime(), gi2.ModTime(), "global stamp untouched")
	ri2, err := os.Stat(repoStampPath)
	require.NoError(t, err)
	assert.Equal(t, ri.ModTime(), ri2.ModTime(), "repository stamp untouched")
	gBytes2, err := os.ReadFile(GlobalStampPath(r.global))
	require.NoError(t, err)
	assert.Equal(t, string(gBytes), string(gBytes2), "global stamp bytes unchanged")
	rBytes2, err := os.ReadFile(repoStampPath)
	require.NoError(t, err)
	assert.Equal(t, string(rBytes), string(rBytes2), "repository stamp bytes unchanged")
	logAfter, err := os.ReadFile(LogPath(r.global))
	require.NoError(t, err)
	assert.Equal(t, string(logBefore), string(logAfter), "no log line on the fast path")
}

// A personal stamp written before the exclude rule existed is current, yet the
// rule must still be written: the stamp says nothing about git's state.
func TestEnsurePersonalWritesTheExcludeWhateverTheStampSays(t *testing.T) {
	r := newRig(t, true)
	gitIn(t, r.store, "init", "-q", "-b", "main")
	ctx := WithPersonalCheckout(t.Context())
	first, err := Ensure(ctx, r.roots, r.global)
	require.NoError(t, err)
	policy, err := r.roots.Layout()
	require.NoError(t, err)
	s, err := ReadStamp(PersonalRepositoryStampPath(policy))
	require.NoError(t, err)
	require.True(t, s.Current(), "the personal stamp is current")
	exclude := filepath.Join(r.store, ".git", "info", "exclude")
	require.NoError(t, os.WriteFile(exclude, nil, 0o644)) // the rule an old stamp never recorded
	_ = first

	res, err := Ensure(ctx, r.roots, r.global)
	require.NoError(t, err)
	data, rerr := os.ReadFile(exclude)
	require.NoError(t, rerr)
	assert.Contains(t, string(data), "/.punt-labs/local/")
	assert.True(t, res.Repaired, "the write is counted so it is logged")
	assert.NotEmpty(t, res.Line())
}

func TestEnsurePersonalStampDoesNotSatisfyFullRepair(t *testing.T) {
	r := newRig(t, true)
	gitIn(t, r.store, "init", "-q", "-b", "main")
	tracked := ".punt-labs/local/ethos/staged.txt"
	trackedPath := filepath.Join(r.store, tracked)
	require.NoError(t, os.MkdirAll(filepath.Dir(trackedPath), 0o755))
	require.NoError(t, os.WriteFile(trackedPath, []byte("committed\n"), 0o600))
	gitIn(t, r.store, "add", "-f", "--", tracked)
	gitIn(t, r.store, "-c", "commit.gpgsign=false", "commit", "-q", "-m", "fixture")
	require.NoError(t, os.WriteFile(trackedPath, []byte("staged\n"), 0o600))
	gitIn(t, r.store, "add", "--", tracked)
	require.NoError(t, os.WriteFile(trackedPath, []byte("working\n"), 0o600))
	index := gitIn(t, r.store, "ls-files", "--stage", "--", tracked)
	require.NotEmpty(t, index)
	policy, err := r.roots.Layout()
	require.NoError(t, err)
	personal := PersonalRepositoryStampPath(policy)
	gitignore := filepath.Join(r.store, ".gitignore")
	ctx := WithPersonalCheckout(t.Context())

	_, err = Ensure(ctx, r.roots, r.global)
	require.NoError(t, err)
	s, err := ReadStamp(personal)
	require.NoError(t, err)
	require.True(t, s.Current())
	require.NoFileExists(t, RepositoryStampPath(policy))
	require.NoFileExists(t, gitignore)
	// The staged edit is in neither HEAD nor the working file, so untrack-local
	// keeps the entry; the file keeps its bytes and the local zone is excluded
	// without a .gitignore.
	assert.Equal(t, index, gitIn(t, r.store, "ls-files", "--stage", "--", tracked))
	data, rerr := os.ReadFile(trackedPath)
	require.NoError(t, rerr)
	assert.Equal(t, "working\n", string(data))
	exclude, rerr := os.ReadFile(filepath.Join(r.store, ".git", "info", "exclude"))
	require.NoError(t, rerr)
	assert.Contains(t, string(exclude), "/.punt-labs/local/")

	_, err = Ensure(t.Context(), r.roots, r.global)
	require.NoError(t, err)
	s, err = r.repoStamp()
	require.NoError(t, err)
	require.True(t, s.Current())
	require.FileExists(t, gitignore)
	assert.Equal(t, index, gitIn(t, r.store, "ls-files", "--stage", "--", tracked))

	require.NoError(t, os.Remove(personal))
	result, err := Ensure(ctx, r.roots, r.global)
	require.NoError(t, err)
	// The guard still sees the staged-only entry in the index and reports it.
	assert.Zero(t, result.Items)
	assert.False(t, result.Repaired)
	require.Len(t, result.Residuals, 1)
	assert.Equal(t, "untrack-local", result.Residuals[0].Step)
	require.NoFileExists(t, personal)
}

// With no step registered nothing has been converted, so nothing may be
// stamped current: a stamp written now would make Ensure take the fast path
// forever once the real steps land. Nothing has run either, so there is
// nothing to log or lock: two runs leave both stores byte-identical and print
// nothing. (A test that hashes a fake HOME around a read-only command relies
// on this.)
func TestEnsureZeroStepsWritesNoStamp(t *testing.T) {
	r := newRig(t, true)
	r.opts.order = []string{"a", "b"}
	require.NoError(t, os.MkdirAll(r.global, 0o700))
	before := treeOf(t, r.global)
	repoBefore := treeOf(t, r.store)
	for range 2 {
		res := r.ensure()
		assert.Equal(t, "", res.Line())
		assert.False(t, res.Repaired)
		_, err := r.globalStamp()
		assert.ErrorIs(t, err, os.ErrNotExist, "global stamp")
		_, err = r.repoStamp()
		assert.ErrorIs(t, err, os.ErrNotExist, "repository stamp")
	}
	assert.Equal(t, before, treeOf(t, r.global), "the global store is untouched: no log, no lock")
	assert.Equal(t, repoBefore, treeOf(t, r.store), "the repository is untouched")
}

// treeOf lists every path under root, relative, for before/after checks.
func treeOf(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	require.NoError(t, filepath.WalkDir(root, func(p string, _ os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		out = append(out, rel)
		return nil
	}))
	return out
}

// A StepOrder name with no registration is a step that has not run: it
// blocks the stamps it would serve. The engine cannot know its scope, so it
// blocks both. Registered steps still run, and the missing set is logged
// once per Ensure, not once per name.
func TestEnsureUnregisteredOrderNameBlocksStamps(t *testing.T) {
	r := newRig(t, true)
	r.step("present", ScopeBoth, Outcome{Items: 1}, nil)
	r.opts.order = append(r.opts.order, "absent", "also-absent")
	res := r.ensure()
	assert.Equal(t, []string{"present"}, r.ran)
	assert.Equal(t, 1, res.Items)
	_, err := r.globalStamp()
	assert.ErrorIs(t, err, os.ErrNotExist)
	_, err = r.repoStamp()
	assert.ErrorIs(t, err, os.ErrNotExist)
	var deferred []map[string]any
	for _, l := range readLog(t, LogPath(r.global)) {
		if l["action"] == "defer" {
			deferred = append(deferred, l)
		}
	}
	require.Len(t, deferred, 1, "one line for the missing set")
	assert.Equal(t, "engine", deferred[0]["step"])
	assert.Equal(t, "*errors.errorString", deferred[0]["error_type"])
	assert.NotContains(t, deferred[0], "error")
}

// A git repository that never used ethos has no .punt-labs directory. Ensure
// leaves it byte-identical: no stamp, no lock, no local zone, so `git add -A`
// there has nothing of ours to commit.
func TestEnsurePlainRepositoryIsLeftUntouched(t *testing.T) {
	r := newRig(t, false)
	r.store = physicalTemp(t)
	r.roots = resolve.Located{Store: r.store, Checkout: r.store}
	require.NoError(t, os.WriteFile(filepath.Join(r.store, "README"), []byte("x"), 0o644))
	r.step("both", ScopeBoth, Outcome{Items: 1}, nil)
	r.step("repo", ScopeRepository, Outcome{Items: 1}, nil)

	r.ensure()
	entries, err := os.ReadDir(r.store)
	require.NoError(t, err)
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	assert.Equal(t, []string{"README"}, names, "nothing was created in the repository")
	assert.Equal(t, []string{"both"}, r.ran, "the repository scope was not served")
	g, err := r.globalStamp()
	require.NoError(t, err)
	assert.True(t, g.Current(), "the global pass still runs")
}

// In a plain repository the ScopeBoth step that does run must not be told it
// is in a repository, or it would touch what the engine chose to leave alone.
func TestEnsurePlainRepositoryIsNotShownToSteps(t *testing.T) {
	r := newRig(t, false)
	r.store = physicalTemp(t)
	r.roots = resolve.Located{Store: r.store, Checkout: r.store}
	var got Env
	r.opts.steps = []Step{{Name: "both", Scope: ScopeBoth, Run: func(_ context.Context, e Env) (Outcome, error) {
		got = e
		return Outcome{}, nil
	}}}
	r.opts.order = []string{"both"}
	r.ensure()
	assert.False(t, got.InRepository())
	assert.Equal(t, "", got.Roots.Store, "the unserved repository's roots are withheld")
	assert.Equal(t, "", got.Policy.LocalRoot())
}

// A repository whose location carries an error is not served either, and the
// skip is recorded in the log rather than silently treated as "no repository".
func TestEnsureLocateFailureSkipsRepositoryAndLogsIt(t *testing.T) {
	r := newRig(t, true)
	r.roots.StoreErr = errors.New("dangling store symlink")
	r.step("repo", ScopeRepository, Outcome{Items: 1}, nil)
	r.step("glob", ScopeGlobal, Outcome{Items: 1}, nil)
	r.ensure()
	assert.Equal(t, []string{"glob"}, r.ran)
	_, err := r.repoStamp()
	assert.ErrorIs(t, err, os.ErrNotExist)
	raw, err := os.ReadFile(LogPath(r.global))
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"action":"skip-repository"`)
	assert.Contains(t, string(raw), `"error_type":"*errors.errorString"`)
}

// A step that ignores its deadline is abandoned at the budget: the stamp is
// blocked, the pass stops (no later step runs), the step's late result is
// discarded, and Ensure returns only once the step has, because it owns the
// locks until then.
func TestEnsureStepIgnoringDeadlineIsAbandoned(t *testing.T) {
	r := newRig(t, false)
	r.opts.stepBudget = 50 * time.Millisecond
	release := make(chan struct{})
	finished := make(chan struct{})
	r.opts.steps = []Step{{Name: "hang", Scope: ScopeGlobal,
		Run: func(context.Context, Env) (Outcome, error) {
			<-release // ignores ctx entirely
			close(finished)
			return Outcome{Items: 7}, nil
		}}}
	r.opts.order = []string{"hang"}
	r.step("after", ScopeGlobal, Outcome{}, nil)

	done := make(chan Result, 1)
	go func() { done <- r.ensure() }()
	select {
	case <-done:
		t.Fatal("Ensure returned while the abandoned step still ran")
	case <-time.After(300 * time.Millisecond):
	}
	close(release)
	select {
	case res := <-done:
		assert.Equal(t, 0, res.Items, "the abandoned step's items are discarded")
		assert.False(t, res.Repaired)
	case <-time.After(5 * time.Second):
		t.Fatal("Ensure did not return after the abandoned step did")
	}
	assert.Empty(t, r.ran, "no step runs after an abandoned one")
	_, err := r.globalStamp()
	assert.ErrorIs(t, err, os.ErrNotExist)
	raw, err := os.ReadFile(LogPath(r.global))
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"step":"hang"`)
	assert.Contains(t, string(raw), `"action":"defer"`)
	assert.Contains(t, string(raw), `"action":"wait"`)
	assert.Contains(t, string(raw), `"action":"stop"`)
	<-finished
}

// Items from a step that errored or deferred are not conversions: they do not
// set Repaired, do not count, and the step is not logged as "ran".
func TestEnsureCountsOnlyFinishedSteps(t *testing.T) {
	r := newRig(t, false)
	r.step("errored", ScopeGlobal, Outcome{Items: 3}, errors.New("boom"))
	r.step("deferred", ScopeGlobal, Outcome{Items: 2, Deferred: true}, nil)
	r.step("ok", ScopeGlobal, Outcome{Items: 1}, nil)
	res := r.ensure()
	assert.Equal(t, 1, res.Items)
	assert.True(t, res.Repaired)

	lines := readLog(t, LogPath(r.global))
	ran := map[string]bool{}
	for _, l := range lines {
		if l["action"] == "ran" {
			ran[l["step"].(string)] = true
		}
	}
	assert.Equal(t, map[string]bool{"ok": true}, ran, `"ran" is logged only on success`)

	r2 := newRig(t, false)
	r2.step("deferred", ScopeGlobal, Outcome{Items: 2, Deferred: true}, nil)
	res = r2.ensure()
	assert.Equal(t, Result{}, res, "a deferred step alone repairs nothing")
}

// A panic outside any step (in the engine itself) never fails the caller.
func TestEnsureRecoversFromEnginePanic(t *testing.T) {
	r := newRig(t, false)
	r.step("s", ScopeGlobal, Outcome{Items: 1}, nil)
	r.opts.now = func() time.Time { panic("clock") }
	var res Result
	var err error
	assert.NotPanics(t, func() { res, err = ensure(context.Background(), r.roots, r.global, r.opts) })
	assert.NoError(t, err)
	assert.Equal(t, Result{}, res)
	_, serr := r.globalStamp()
	assert.ErrorIs(t, serr, os.ErrNotExist)
}

func TestEnsureDeferredStepLeavesNoStamp(t *testing.T) {
	r := newRig(t, false)
	r.step("busy", ScopeGlobal, Outcome{Deferred: true, Items: 1}, nil)
	res := r.ensure()
	assert.Equal(t, 0, res.Items, "a deferred step's count is not a conversion")
	_, err := r.globalStamp()
	assert.ErrorIs(t, err, os.ErrNotExist)

	// The next entry resumes: the step runs again.
	r.ensure()
	assert.Equal(t, []string{"busy", "busy"}, r.ran)
}

func TestEnsureStepErrorAndPanicLeaveNoStamp(t *testing.T) {
	for name, run := range map[string]func(context.Context, Env) (Outcome, error){
		"error": func(context.Context, Env) (Outcome, error) { return Outcome{}, errors.New("boom") },
		"panic": func(context.Context, Env) (Outcome, error) { panic("boom") },
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, false)
			r.opts.steps = []Step{{Name: "bad", Scope: ScopeGlobal, Run: run}}
			r.opts.order = []string{"bad"}
			r.step("after", ScopeGlobal, Outcome{}, nil)
			res := r.ensure() // must not fail the caller
			assert.Equal(t, "", res.Line())
			assert.Equal(t, []string{"after"}, r.ran, "later steps still run")
			_, err := r.globalStamp()
			assert.ErrorIs(t, err, os.ErrNotExist)
			raw, err := os.ReadFile(LogPath(r.global))
			require.NoError(t, err)
			assert.Contains(t, string(raw), `"step":"bad"`)
			assert.Contains(t, string(raw), `"action":"error"`)
			assert.Contains(t, string(raw), `"error_type":"*errors.errorString"`)
		})
	}
}

func TestEnsureStepPastBudgetIsLoggedAndLeavesNoStamp(t *testing.T) {
	r := newRig(t, false)
	r.opts.stepBudget = 30 * time.Millisecond
	r.opts.steps = []Step{{Name: "slow", Scope: ScopeGlobal,
		Run: func(ctx context.Context, _ Env) (Outcome, error) {
			<-ctx.Done()
			return Outcome{Items: 2}, nil // ignores that it ran out of time
		}}}
	r.opts.order = []string{"slow"}
	res := r.ensure()
	assert.Equal(t, 0, res.Items, "work past the budget is not known complete")
	_, err := r.globalStamp()
	assert.ErrorIs(t, err, os.ErrNotExist)
	raw, err := os.ReadFile(LogPath(r.global))
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"action":"defer"`)
}

func TestEnsureTotalBudgetStopsRemainingSteps(t *testing.T) {
	r := newRig(t, false)
	r.opts.ensureBudget = 30 * time.Millisecond
	r.opts.steps = []Step{{Name: "slow", Scope: ScopeGlobal,
		Run: func(ctx context.Context, _ Env) (Outcome, error) {
			<-ctx.Done()
			return Outcome{}, nil
		}}}
	r.opts.order = []string{"slow"}
	r.step("later", ScopeGlobal, Outcome{}, nil)
	r.ensure()
	assert.Empty(t, r.ran, "no step starts after the total budget")
	_, err := r.globalStamp()
	assert.ErrorIs(t, err, os.ErrNotExist)
}

func TestEnsureConcurrentCallsConvertOnce(t *testing.T) {
	r := newRig(t, true)
	var runs atomic.Int32
	r.opts.steps = []Step{{Name: "once", Scope: ScopeBoth,
		Run: func(context.Context, Env) (Outcome, error) {
			runs.Add(1)
			time.Sleep(150 * time.Millisecond)
			return Outcome{Items: 1}, nil
		}}}
	r.opts.order = []string{"once"}

	var wg sync.WaitGroup
	results := make([]Result, 4)
	for i := range results {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := ensure(context.Background(), r.roots, r.global, r.opts)
			assert.NoError(t, err)
			results[i] = res
		}()
	}
	wg.Wait()
	assert.EqualValues(t, 1, runs.Load(), "one conversion")
	repaired := 0
	for _, res := range results {
		if res.Repaired {
			repaired++
		}
	}
	assert.Equal(t, 1, repaired)
	g, err := r.globalStamp()
	require.NoError(t, err)
	assert.True(t, g.Current())
	rs, err := r.repoStamp()
	require.NoError(t, err)
	assert.True(t, rs.Current())
}

func TestEnsureBusyLockContinuesWithoutFailing(t *testing.T) {
	r := newRig(t, false)
	r.opts.lockWait = 50 * time.Millisecond
	r.step("s", ScopeGlobal, Outcome{Items: 1}, nil)

	release, err := acquire(r.opts.globalLockPath(r.global), time.Second)
	require.NoError(t, err)
	defer release()

	res := r.ensure()
	assert.Equal(t, Result{}, res)
	assert.Empty(t, r.ran)
	_, err = r.globalStamp()
	assert.ErrorIs(t, err, os.ErrNotExist)
}

func TestEnsureHigherVersionIsCurrent(t *testing.T) {
	r := newRig(t, true)
	r.step("s", ScopeBoth, Outcome{Items: 1}, nil)
	require.NoError(t, WriteStamp(GlobalStampPath(r.global), Stamp{Version: 6}, func(d string) error { return os.MkdirAll(d, 0o700) }))
	repoDir := filepath.Join(r.store, ".punt-labs", "local", "ethos")
	require.NoError(t, WriteStamp(filepath.Join(repoDir, StampName), Stamp{Version: 6}, func(d string) error { return os.MkdirAll(d, 0o700) }))

	res := r.ensure()
	assert.Equal(t, Result{}, res)
	assert.Empty(t, r.ran, "a stamp from a newer binary is never converted backward")
	g, err := r.globalStamp()
	require.NoError(t, err)
	assert.Equal(t, 6, g.Version, "the newer stamp is not overwritten")
}

func TestEnsureCorruptStampIsRepaired(t *testing.T) {
	r := newRig(t, false)
	r.step("s", ScopeGlobal, Outcome{Items: 1}, nil)
	require.NoError(t, os.MkdirAll(r.global, 0o700))
	require.NoError(t, os.WriteFile(GlobalStampPath(r.global), []byte("version: ["), 0o600))
	r.ensure()
	assert.Equal(t, []string{"s"}, r.ran)
	g, err := r.globalStamp()
	require.NoError(t, err)
	assert.True(t, g.Current())
}

func TestEnsureRepositoryScopeSkippedOutsideRepository(t *testing.T) {
	r := newRig(t, false)
	r.step("repo", ScopeRepository, Outcome{Items: 5}, nil)
	r.step("glob", ScopeGlobal, Outcome{Items: 1}, nil)
	res := r.ensure()
	assert.Equal(t, []string{"glob"}, r.ran)
	assert.Equal(t, 1, res.Items)
}

func TestEnsureScopesStampsIndependently(t *testing.T) {
	r := newRig(t, true)
	r.step("g", ScopeGlobal, Outcome{}, nil)
	r.step("r", ScopeRepository, Outcome{Deferred: true}, nil)
	r.ensure()
	g, err := r.globalStamp()
	require.NoError(t, err)
	assert.True(t, g.Current(), "the global stamp does not wait for a repository step")
	_, err = r.repoStamp()
	assert.ErrorIs(t, err, os.ErrNotExist)

	r.ran = nil
	r.ensure()
	assert.Equal(t, []string{"r"}, r.ran, "the current global stamp skips global steps")
}

func TestEnsureRecordsResidualsInStamp(t *testing.T) {
	r := newRig(t, true)
	res1 := settledResidual("round-decisions", "m-1", "incomplete history")
	res2 := actionableResidual("global-audit", "s-1", "unreadable", "fix it")
	r.step("round-decisions", ScopeRepository, Outcome{Residuals: []Residual{res1}}, nil)
	r.step("global-audit", ScopeGlobal, Outcome{Residuals: []Residual{res2}}, nil)
	res := r.ensure()
	assert.Equal(t, "", res.Line(), "a residual never produces a line")
	assert.Equal(t, []Residual{res1, res2}, res.Residuals)
	rs, err := r.repoStamp()
	require.NoError(t, err)
	assert.Equal(t, []Residual{res1}, rs.Residual)
	g, err := r.globalStamp()
	require.NoError(t, err)
	assert.Equal(t, []Residual{res2}, g.Residual)

	r.ensure()
	assert.Equal(t, []string{"round-decisions", "global-audit"}, r.ran, "a recorded residual is not retried")
}

func TestEnsureStepSeesEnvironment(t *testing.T) {
	r := newRig(t, true)
	var got Env
	r.opts.steps = []Step{{Name: "env", Scope: ScopeBoth, Run: func(_ context.Context, e Env) (Outcome, error) {
		got = e
		e.Log.Logf("env", "probe", []string{"/x"}, nil)
		return Outcome{}, nil
	}}}
	r.opts.order = []string{"env"}
	r.ensure()
	assert.True(t, got.InRepository())
	assert.Equal(t, r.store, got.Roots.Store)
	assert.Equal(t, r.global, got.Global)
	assert.Equal(t, r.store, filepath.Dir(filepath.Dir(filepath.Dir(got.Policy.LocalRoot()))))
	assert.False(t, got.Now.IsZero())
	raw, err := os.ReadFile(LogPath(r.global))
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"action":"probe"`)
}

func TestResultLine(t *testing.T) {
	assert.Equal(t, "", Result{}.Line())
	assert.Equal(t, "", Result{Items: 0}.Line())
	assert.Equal(t, "ethos: upgraded storage (3 items; see ~/.punt-labs/ethos/logs/ethos.log)",
		Result{Items: 3, Repaired: true}.Line())
	assert.Equal(t, "ethos: upgraded storage (1 items; see ~/.punt-labs/ethos/logs/ethos.log)",
		Result{Items: 1, Repaired: true}.Line())
}

func TestEnsureNoGlobalRootIsNoop(t *testing.T) {
	res, err := Ensure(context.Background(), resolve.Located{}, "")
	require.NoError(t, err)
	assert.Equal(t, Result{}, res)
}

// TestRegisteredStepsAreInStepOrder keeps the real registry and StepOrder
// consistent. A name in StepOrder with no registration is logged, not failed,
// so step units can land independently; a registered step that is not in
// StepOrder, or one registered twice, fails.
func TestRegisteredStepsAreInStepOrder(t *testing.T) {
	order := map[string]bool{}
	for _, n := range StepOrder {
		assert.False(t, order[n], "StepOrder names %q twice", n)
		order[n] = true
	}
	registered := map[string]int{}
	for _, s := range Steps {
		registered[s.Name]++
		assert.True(t, order[s.Name], "step %q is registered but not in StepOrder", s.Name)
		assert.NotNil(t, s.Run, "step %q has no Run", s.Name)
		assert.Contains(t, []Scope{ScopeGlobal, ScopeRepository, ScopeBoth}, s.Scope, "step %q has no scope", s.Name)
	}
	for n, c := range registered {
		assert.Equal(t, 1, c, "step %q is registered %d times", n, c)
	}
	for _, n := range StepOrder {
		if registered[n] == 0 {
			t.Logf("StepOrder names %q, which no unit has registered yet", n)
		}
	}
}

// EnsureUnbounded lifts both budgets and changes nothing else: a step that
// outlives Ensure's step budget is abandoned there and runs to completion
// here, with the stamp landing in one pass.
func TestEnsureUnboundedFinishesAStepEnsureAbandons(t *testing.T) {
	r := newRig(t, true)
	r.opts.stepBudget = 50 * time.Millisecond
	r.opts.ensureBudget = 200 * time.Millisecond
	r.opts.steps = append(r.opts.steps, Step{Name: "slow", Scope: ScopeBoth,
		Run: func(ctx context.Context, _ Env) (Outcome, error) {
			select {
			case <-time.After(150 * time.Millisecond):
				return Outcome{Items: 1}, nil
			case <-ctx.Done():
				return Outcome{}, ctx.Err()
			}
		}})
	r.opts.order = append(r.opts.order, "slow")

	res, err := ensure(context.Background(), r.roots, r.global, r.opts)
	require.NoError(t, err)
	assert.False(t, res.Repaired, "under the step budget the slow step is abandoned")
	assert.NoFileExists(t, filepath.Join(r.global, "layout.yaml"), "no stamp after an abandoned step")

	bounded := defaultOptions()
	unboundedOpts := r.opts
	unboundedOpts.stepBudget, unboundedOpts.ensureBudget = unbounded, unbounded
	assert.Equal(t, StepBudget, bounded.stepBudget, "Ensure keeps the step budget")
	assert.Equal(t, EnsureBudget, bounded.ensureBudget, "Ensure keeps the pass budget")
	res, err = ensure(context.Background(), r.roots, r.global, unboundedOpts)
	require.NoError(t, err)
	assert.True(t, res.Repaired, "with no budget the slow step finishes")
	assert.Equal(t, 1, res.Items)
	assert.FileExists(t, filepath.Join(r.global, "layout.yaml"), "the stamp lands in one pass")
}

// A held exclude lock (vox, quarry, biff append to the same file) must not hang
// a command: the guard waits for the context, skips, and says so.
func TestEnsurePersonalDefersTheExcludeGuardWhenItsLockIsHeld(t *testing.T) {
	r := newRig(t, true)
	gitIn(t, r.store, "init", "-q", "-b", "main")
	ctx := WithPersonalCheckout(t.Context())
	_, err := Ensure(ctx, r.roots, r.global)
	require.NoError(t, err)
	exclude := filepath.Join(r.store, ".git", "info", "exclude")
	require.NoError(t, os.WriteFile(exclude, nil, 0o644))

	held, release := make(chan struct{}), make(chan struct{})
	go func() {
		_ = claudemd.WithLock(exclude, func() error {
			close(held)
			<-release
			return nil
		})
	}()
	<-held
	defer close(release)

	short, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	res, err := Ensure(short, r.roots, r.global)
	require.NoError(t, err)
	assert.Less(t, time.Since(start), time.Second)
	assert.True(t, res.Deferred, "the skipped guard is reported")
	data, rerr := os.ReadFile(exclude)
	require.NoError(t, rerr)
	assert.NotContains(t, string(data), "/.punt-labs/local/")
}

// A negation in .gitignore outranks info/exclude: three commands leave one rule
// and a residual that names the negation.
func TestEnsurePersonalReportsADefeatedExcludeOnce(t *testing.T) {
	r := newRig(t, true)
	gitIn(t, r.store, "init", "-q", "-b", "main")
	require.NoError(t, os.WriteFile(filepath.Join(r.store, ".gitignore"), []byte("!.punt-labs/local/\n"), 0o644))
	ctx := WithPersonalCheckout(t.Context())
	var res Result
	for i := range 3 {
		var err error
		res, err = Ensure(ctx, r.roots, r.global)
		require.NoError(t, err)
		if i > 0 {
			assert.False(t, res.Repaired, "run %d wrote nothing, so it reports nothing", i+1)
			assert.Empty(t, res.Line(), "run %d", i+1)
		}
		n := 0
		for _, rs := range res.Residuals {
			if rs.Step == stepGitignore && rs.ID == "local-zone" {
				n++
			}
		}
		assert.Equal(t, 1, n, "run %d reports the defeat once", i+1)
	}
	data, err := os.ReadFile(filepath.Join(r.store, ".git", "info", "exclude"))
	require.NoError(t, err)
	assert.Equal(t, 1, strings.Count(string(data), "/.punt-labs/local/\n"), string(data))
	require.NotEmpty(t, res.Residuals)
	assert.Contains(t, res.Residuals[len(res.Residuals)-1].Reason, "!.punt-labs/local/")
}

// A personal stamp written by a release that skipped untrack-local is current,
// so the stamp fast path never runs the step; an ignore rule does not untrack.
// The guard that runs after the fast path lists the zone in the index and
// untracks what it finds.
func TestEnsureCurrentPersonalStampReportsTheTrackedLocalZone(t *testing.T) {
	r := newRig(t, true)
	gitIn(t, r.store, "init", "-q", "-b", "main")
	ctx := WithPersonalCheckout(t.Context())
	_, err := Ensure(ctx, r.roots, r.global)
	require.NoError(t, err)
	policy, err := r.roots.Layout()
	require.NoError(t, err)
	s, err := ReadStamp(PersonalRepositoryStampPath(policy))
	require.NoError(t, err)
	require.True(t, s.Current(), "the stamp is current before the file is tracked")

	tracked := ".punt-labs/local/ethos/runtime.txt"
	path := filepath.Join(r.store, tracked)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte("runtime\n"), 0o600))
	gitIn(t, r.store, "add", "-f", "--", tracked)
	gitIn(t, r.store, "-c", "commit.gpgsign=false", "commit", "-q", "-m", "fixture")
	require.NotEmpty(t, gitIn(t, r.store, "ls-files", "--", tracked))

	res, err := Ensure(ctx, r.roots, r.global)
	require.NoError(t, err)
	assert.NotEmpty(t, gitIn(t, r.store, "ls-files", "--", tracked), "a personal checkout never changes the index")
	assert.FileExists(t, path, "the file stays on disk")
	require.Len(t, res.Residuals, 1)
	assert.Contains(t, res.Residuals[0].Action, "leave it tracked")
}

// The legacy .gitignore block is what keeps an unmarked checkout in the
// repository repair (cmd/ethos repairContext). Rewriting it ends that, so the
// gitignore step runs last and only when no earlier step is pending: a step
// that defers leaves the block, and the next command resumes the conversion.
func TestGitignoreStepWaitsForEveryEarlierStep(t *testing.T) {
	assert.Equal(t, stepGitignoreRewrite, StepOrder[len(StepOrder)-1], "the block is rewritten last")

	for _, tc := range []struct {
		name string
		out  Outcome
		want []string
	}{
		{"an earlier step defers", Outcome{Deferred: true}, []string{"config-file"}},
		{"every earlier step finished", Outcome{}, []string{"config-file", stepGitignoreRewrite}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t, true)
			r.step("config-file", ScopeRepository, tc.out, nil)
			r.step(stepGitignoreRewrite, ScopeRepository, Outcome{}, nil)
			r.ensure()
			assert.Equal(t, tc.want, r.ran)
		})
	}
}

// A step that fails must not leave the local zone stageable: adding the
// protective rule runs early whatever the other steps do. Only the legacy
// block's rewrite waits for them.
func TestFailingHookRefreshStillIgnoresTheLocalZone(t *testing.T) {
	r := newRig(t, true)
	gitIn(t, r.store, "init", "-q", "-b", "main")
	require.NoError(t, os.MkdirAll(filepath.Join(r.store, ".git", "hooks", "pre-commit"), 0o755), "a hook path that is a directory")
	require.NoError(t, os.MkdirAll(filepath.Join(r.store, ".punt-labs", "ethos"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(r.store, ".punt-labs", "ethos", "enabled"), nil, 0o644))
	probe := ".punt-labs/local/ethos/probe.txt"
	require.NoError(t, os.MkdirAll(filepath.Join(r.store, filepath.Dir(probe)), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(r.store, probe), []byte("x\n"), 0o600))
	require.Contains(t, gitIn(t, r.store, "status", "--porcelain", "--untracked-files=all"), probe, "stageable before the repair")

	_, err := Ensure(t.Context(), r.roots, r.global)
	require.NoError(t, err)

	assert.NotContains(t, gitIn(t, r.store, "status", "--porcelain", "--untracked-files=all"), probe, "the local zone is ignored after Ensure")
}

// A failed sessions-ignore removal belongs to the rewrite step. A recheck (what
// doctor runs) reruns the step that owns a residual, so the early gitignore
// step succeeding must not clear it: the rewrite is what has to be retried.
func TestSessionsIgnoreResidualSurvivesARecheckOfTheEarlyStep(t *testing.T) {
	r := newRig(t, true)
	gitIn(t, r.store, "init", "-q", "-b", "main")
	path := filepath.Join(r.store, ".gitignore")
	require.NoError(t, os.WriteFile(path, []byte(singleRuleBlock+".punt-labs/ethos/sessions/\n"), 0o644))
	require.NoError(t, os.Chmod(r.store, 0o555), "the rewrite cannot stage beside .gitignore")
	t.Cleanup(func() { _ = os.Chmod(r.store, 0o755) })
	if f, err := os.CreateTemp(r.store, "probe"); err == nil {
		_ = f.Close()
		_ = os.Remove(f.Name())
		t.Skip("directory permissions are not enforced")
	}
	policy, err := r.roots.Layout()
	require.NoError(t, err)

	_, err = Ensure(t.Context(), r.roots, r.global)
	require.NoError(t, err)
	s, err := ReadStamp(RepositoryStampPath(policy))
	require.NoError(t, err)
	require.True(t, hasSessionsResidual(s.Residual), "the failed removal is recorded: %v", s.Residual)

	_, err = EnsureUnbounded(t.Context(), r.roots, r.global)
	require.NoError(t, err)
	s, err = ReadStamp(RepositoryStampPath(policy))
	require.NoError(t, err)
	assert.True(t, hasSessionsResidual(s.Residual), "the recheck did not clear it: %v", s.Residual)
}

func hasSessionsResidual(rs []Residual) bool {
	return slices.ContainsFunc(rs, func(r Residual) bool {
		return r.Step == stepGitignoreRewrite && strings.HasSuffix(r.ID, ": sessions ignore")
	})
}

// A stamp written by the previous release (layout 5) records the
// sessions-ignore residual under step "gitignore", which no longer produces it.
// A recheck that reran only that step would drop the residual silently while
// .gitignore still ignores the sessions directory. The layout version changed
// with the step split, so the old stamp gets a full pass and the residual
// comes back under its new owner.
func TestOldReleaseStampGetsAFullPassAndKeepsTheSessionsResidual(t *testing.T) {
	r := newRig(t, true)
	gitIn(t, r.store, "init", "-q", "-b", "main")
	path := filepath.Join(r.store, ".gitignore")
	require.NoError(t, os.WriteFile(path, []byte(singleRuleBlock+".punt-labs/ethos/sessions/\n"), 0o644))
	require.NoError(t, os.Chmod(r.store, 0o555))
	t.Cleanup(func() { _ = os.Chmod(r.store, 0o755) })
	if f, err := os.CreateTemp(r.store, "probe"); err == nil {
		_ = f.Close()
		_ = os.Remove(f.Name())
		t.Skip("directory permissions are not enforced")
	}
	policy, err := r.roots.Layout()
	require.NoError(t, err)
	stampPath := RepositoryStampPath(policy)
	mk := func(d string) error { return os.MkdirAll(d, 0o700) }

	// What the previous release left: layout 5, the residual under "gitignore".
	old := Stamp{Version: 5, Residual: []Residual{actionableResidual(stepGitignore, ".gitignore: sessions ignore",
		"the sessions directory is ignored", "remove the ignore line")}}
	require.NoError(t, WriteStamp(stampPath, old, mk))
	require.NoError(t, WriteStamp(GlobalStampPath(r.global), Stamp{Version: LayoutVersion}, mk))

	_, err = EnsureUnbounded(t.Context(), r.roots, r.global)
	require.NoError(t, err)
	s, err := ReadStamp(stampPath)
	require.NoError(t, err)
	assert.Equal(t, LayoutVersion, s.Version)
	assert.True(t, hasSessionsResidual(s.Residual), "the residual is back under gitignore-rewrite: %v", s.Residual)
}

// In full mode the shared .gitignore rule is the protection, so a failed write
// of .git/info/exclude is a residual, not a step error: the stamp still lands
// instead of the whole repair repeating forever.
func TestUnwritableExcludeIsAResidualInFullMode(t *testing.T) {
	r := newRig(t, true)
	gitIn(t, r.store, "init", "-q", "-b", "main")
	info := filepath.Join(r.store, ".git", "info")
	require.NoError(t, os.MkdirAll(info, 0o755))
	require.NoError(t, os.Chmod(info, 0o555))
	t.Cleanup(func() { _ = os.Chmod(info, 0o755) })
	if f, err := os.CreateTemp(info, "probe"); err == nil {
		_ = f.Close()
		_ = os.Remove(f.Name())
		t.Skip("directory permissions are not enforced")
	}
	policy, err := r.roots.Layout()
	require.NoError(t, err)

	_, err = Ensure(t.Context(), r.roots, r.global)
	require.NoError(t, err)
	s, err := ReadStamp(RepositoryStampPath(policy))
	require.NoError(t, err, "the stamp is written")
	assert.True(t, s.Current())
	assert.True(t, slices.ContainsFunc(s.Residual, func(rs Residual) bool {
		return rs.Step == stepGitignore && rs.ID == "local-zone-exclude" && strings.Contains(rs.Reason, "exclude")
	}), "the residual names the exclude: %v", s.Residual)
	data, rerr := os.ReadFile(filepath.Join(r.store, ".gitignore"))
	require.NoError(t, rerr)
	assert.Contains(t, string(data), ".punt-labs/local/", "the shared rule is still written")
}

// The rewrite waits for every earlier step whatever target it serves: a failing
// global-only step also keeps the legacy block in place.
func TestGitignoreRewriteWaitsForAFailingGlobalStep(t *testing.T) {
	r := newRig(t, true)
	r.step("global-x", ScopeGlobal, Outcome{}, errors.New("boom"))
	r.step(stepGitignoreRewrite, ScopeRepository, Outcome{}, nil)
	r.ensure()
	assert.Equal(t, []string{"global-x"}, r.ran, "the rewrite did not run")
}

// The personal guard writes the exclude file and the index, so it takes the
// repository repair lock like the pass does. While another process holds it,
// Ensure defers the guard instead of writing around that process.
func TestPersonalGuardDefersWhileTheRepairLockIsHeld(t *testing.T) {
	r := newRig(t, true)
	gitIn(t, r.store, "init", "-q", "-b", "main")
	rel := ".punt-labs/local/ethos/state.txt"
	require.NoError(t, os.MkdirAll(filepath.Join(r.store, filepath.Dir(rel)), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(r.store, rel), []byte("x\n"), 0o600))
	gitIn(t, r.store, "add", "-f", "--", rel)
	index := gitIn(t, r.store, "ls-files", "-s")
	policy, err := r.roots.Layout()
	require.NoError(t, err)
	release, err := repositoryLock(policy, time.Second)
	require.NoError(t, err)
	defer release()

	res, err := Ensure(WithPersonalCheckout(t.Context()), r.roots, r.global)
	require.NoError(t, err)
	assert.True(t, res.Deferred, "the guard waits for the lock holder")
	assert.Equal(t, index, gitIn(t, r.store, "ls-files", "-s"), "the index is unchanged")
	_, serr := os.Stat(filepath.Join(r.store, ".git", "info", "exclude"))
	if serr == nil {
		data, rerr := os.ReadFile(filepath.Join(r.store, ".git", "info", "exclude"))
		require.NoError(t, rerr)
		assert.NotContains(t, string(data), ".punt-labs/local/", "no exclude rule was written")
	}
}

// An unwritable .git/info/exclude is bookkeeping in full mode: the shared
// .gitignore rule is the protection, and that rule is what the rewrite
// installs. The residual must not keep the legacy block, or the rewrite that
// would fix the protection never runs.
func TestGitignoreRewriteRunsDespiteAnUnwritableExclude(t *testing.T) {
	r := newRig(t, true)
	require.NoError(t, os.WriteFile(filepath.Join(r.store, ".gitignore"), []byte("# ethos runtime (never track) — DES-058 live zone + mission locks\n.punt-labs/**/local/**\n"), 0o644))
	r.opts.steps = append(r.opts.steps, Step{Name: stepGitignore, Scope: ScopeRepository,
		Run: func(context.Context, Env) (Outcome, error) {
			return Outcome{Residuals: []Residual{actionableResidual(stepGitignore, "local-zone-exclude",
				"the local zone could not be excluded in .git/info/exclude", "fix the permissions")}}, nil
		}})
	r.opts.order = append(r.opts.order, stepGitignore)
	r.step(stepGitignoreRewrite, ScopeRepository, Outcome{}, nil)
	r.ensure()
	assert.Contains(t, r.ran, stepGitignoreRewrite)
}

// A residual that lasts (a hook section skipped because it is tracked, say) is
// recorded in the stamp and shown by doctor; it does not hold the legacy block.
// Holding it would keep the full pass running on every command forever. Only a
// step that is blocked, deferred or failed holds the rewrite.
func TestGitignoreRewriteDoesNotWaitForALastingResidual(t *testing.T) {
	r := newRig(t, true)
	require.NoError(t, os.WriteFile(filepath.Join(r.store, ".gitignore"), []byte("# ethos runtime (never track) — DES-058 live zone + mission locks\n.punt-labs/**/local/**\n"), 0o644))
	r.opts.steps = append(r.opts.steps, Step{Name: "hook-sections", Scope: ScopeRepository,
		Run: func(context.Context, Env) (Outcome, error) {
			return Outcome{Residuals: []Residual{actionableResidual("hook-sections", "skipped-tracked", "the hook is tracked and was left", "untrack it yourself")}}, nil
		}})
	r.opts.order = append(r.opts.order, "hook-sections")
	r.step(stepGitignoreRewrite, ScopeRepository, Outcome{}, nil)
	r.ensure()
	assert.Contains(t, r.ran, stepGitignoreRewrite, "the rewrite runs although a residual is pending")
	stamp, err := r.repoStamp()
	require.NoError(t, err, "the stamp is written")
	require.Len(t, stamp.Residual, 1, "the residual is in the stamp, where doctor reads it")
	assert.Equal(t, "skipped-tracked", stamp.Residual[0].ID)

	r.ran = nil
	r.ensure()
	assert.Empty(t, r.ran, "the next command finds the stamp current and runs nothing")
}

// A lock the guard cannot take for a reason other than "held" is a residual
// that names the cause, not a silent deferral.
func TestPersonalGuardReportsAnUnusableLock(t *testing.T) {
	r := newRig(t, true)
	gitIn(t, r.store, "init", "-q", "-b", "main")
	local := filepath.Join(r.store, ".punt-labs", "local")
	require.NoError(t, os.RemoveAll(local))
	require.NoError(t, os.WriteFile(local, []byte("not a directory\n"), 0o644))

	res, err := Ensure(WithPersonalCheckout(t.Context()), r.roots, r.global)
	require.NoError(t, err)
	var found bool
	for _, rs := range res.Residuals {
		if strings.Contains(rs.Reason, "cannot take the repair lock") {
			found = true
		}
	}
	assert.True(t, found, "residuals: %+v", res.Residuals)
}

// A personal pass writes its layout stamp only where the stamp's directory is
// proven ignored: a negation in .gitignore that defeats the exclude leaves the
// stamp withheld, as git add -A would stage it. The global stamp is unaffected.
func TestEnsurePersonalWithholdsTheStampWhereTheLocalZoneIsNotIgnored(t *testing.T) {
	r := newRig(t, true)
	gitIn(t, r.store, "init", "-q", "-b", "main")
	require.NoError(t, os.WriteFile(filepath.Join(r.store, ".gitignore"), []byte("!.punt-labs/local/\n"), 0o644))
	res, err := Ensure(WithPersonalCheckout(t.Context()), r.roots, r.global)
	require.NoError(t, err)
	policy, perr := r.roots.Layout()
	require.NoError(t, perr)
	assert.NoFileExists(t, PersonalRepositoryStampPath(policy), "the stamp was written where git would stage it")
	assert.FileExists(t, GlobalStampPath(r.global), "the global pass still stamps")
	var withheld bool
	for _, rs := range res.Residuals {
		withheld = withheld || rs.ID == "local-zone"
	}
	assert.True(t, withheld, "the defeat stays reported: %+v", res.Residuals)
}
