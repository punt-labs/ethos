package autorepair

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/punt-labs/ethos/v4/internal/gitenv"
	"github.com/punt-labs/ethos/v4/internal/layout"
	"github.com/punt-labs/ethos/v4/internal/repair"
)

const stepUntrackLocal = "untrack-local"

func init() {
	Register(Step{Name: stepUntrackLocal, Scope: ScopeRepository, Run: untrackLocal})
}

const recordTree = ".punt-labs/ethos/"

// untrackLocal stages the removal from the index of every tracked path that
// is machine-local: anything under .punt-labs/local/, any class-4 path, and
// record-tree trace that repair.Inventory calls obsolete. Files stay on disk.
func untrackLocal(ctx context.Context, env Env) (Outcome, error) {
	if err := env.Roots.CheckoutErr; err != nil {
		return Outcome{}, fmt.Errorf("locating the checkout for untrack-local: %w", err)
	}
	if !env.InRepository() || env.Roots.Checkout == "" {
		return Outcome{}, nil
	}
	checkout := env.Roots.Checkout
	if _, committing := os.LookupEnv("GIT_INDEX_FILE"); committing {
		// A commit is in progress and git has named its index: anything
		// staged now rides along in the user's commit. The deletions wait for
		// the next run outside a hook.
		logStep(env, "untrack-local", "deferred: a commit is in progress", nil, nil)
		return Outcome{Deferred: true}, nil
	}
	paths, residuals, deferred, err := untrackCandidates(ctx, env, checkout)
	if err != nil {
		return Outcome{}, fmt.Errorf("listing tracked local paths in %s: %w", checkout, err)
	}
	out := Outcome{Residuals: residuals, Deferred: deferred}
	if len(paths) == 0 {
		return out, nil
	}
	beforeUntrack()
	removed, refused, err := gitenv.UntrackPaths(ctx, checkout, paths)
	// Count and log what git removed on every path out, including a busy index
	// or an error after earlier batches already staged their deletions.
	out.Items = len(removed)
	if len(removed) > 0 {
		logStep(env, "untrack-local", "untracked", removed, nil)
	}
	for _, rel := range refused {
		out.Residuals = append(out.Residuals, stagedEditResidual(rel))
	}
	if len(refused) > 0 {
		logStep(env, "untrack-local", "kept: staged edits", refused, nil)
	}
	if errors.Is(err, gitenv.ErrIndexBusy) {
		logStep(env, "untrack-local", "deferred: index busy", nil, err)
		out.Deferred = true
		return out, nil
	}
	if err != nil {
		return out, fmt.Errorf("untracking local paths in %s: %w", checkout, err)
	}
	return out, nil
}

func logStep(env Env, step, action string, paths []string, err error) {
	if env.Log != nil {
		env.Log.Logf(step, action, paths, err)
	}
}

// untrackCandidates lists the indexed paths under .punt-labs/ that belong off
// the index, sorted. A path whose content could be read from neither the disk
// nor the index is a temporary condition: nothing proves it obsolete, so it
// stays tracked and the step reports deferred. A path whose publication status
// is permanently undecidable is a Residual; its reason carries only the
// repo-relative path and a fixed cause, the error goes to the redacting log.
func untrackCandidates(ctx context.Context, env Env, checkout string) (paths []string, residuals []Residual, deferred bool, err error) {
	// A personal checkout writes no shared record, so only the local zone is
	// ever removed from its index; the rest of .punt-labs is the team's.
	scope := ".punt-labs/"
	if env.Personal {
		scope = ".punt-labs/local/ethos"
	}
	genv, err := gitenv.ActualIndexEnv()
	if err != nil {
		return nil, nil, false, err
	}
	out, _, err := gitenv.Read(gitenv.Spec{Ctx: ctx, Git: "git", Dir: checkout, Env: genv,
		Args: []string{"ls-files", "-z", "--", scope}}, 0)
	if err != nil {
		return nil, nil, false, err
	}
	// repair.Obsolete trusts its root and checks only components below it, so a
	// link at .punt-labs or .punt-labs/ethos would let it read bytes outside the
	// repository. One fixed Residual; the .punt-labs/local/ paths need no read.
	linkedAt := ""
	linkChecks := []string{".punt-labs", ".punt-labs/ethos"}
	if env.Personal {
		linkChecks = nil
	}
	for _, c := range linkChecks {
		if fi, lerr := os.Lstat(filepath.Join(checkout, filepath.FromSlash(c))); lerr == nil && fi.Mode()&fs.ModeSymlink != 0 {
			linkedAt = c
			residuals = append(residuals, actionableResidual("untrack-local", c, "record tree is a symlink: "+c, "clears when "+c+" is a real directory, not a symlink"))
			break
		}
	}
	var candidates []string
	for _, rel := range strings.Split(string(out), "\x00") {
		if rel == "" {
			continue
		}
		if linkedAt != "" && strings.HasPrefix(rel, recordTree) {
			continue
		}
		blob := func() ([]byte, error) {
			// A non-blob entry (gitlink, mode 160000) has no content: reading
			// it fails the same way on every run, so it is not transient.
			ls, _, err := gitenv.Read(gitenv.Spec{Ctx: ctx, Git: "git", Dir: checkout, Env: genv,
				Args: []string{"ls-files", "-s", "-z", "--", rel}}, 0)
			if err != nil {
				return nil, err
			}
			if !strings.HasPrefix(string(ls), "100") && !strings.HasPrefix(string(ls), "120") {
				return nil, errNotFile
			}
			b, _, err := gitenv.Read(gitenv.Spec{Ctx: ctx, Git: "git", Dir: checkout, Env: genv,
				Args: []string{"cat-file", "blob", ":0:" + rel}}, 0)
			return b, err
		}
		untrack, err := shouldUntrack(env.Policy, rel, blob)
		if err != nil {
			logStep(env, "untrack-local", "undecided", []string{rel}, err)
			if errors.Is(err, errNotFile) {
				residuals = append(residuals, actionableResidual("untrack-local", rel, "tracked entry is not a file: "+rel, "clears when "+rel+" is a regular file or removed from the index"))
				continue
			}
			if errors.Is(err, repair.ErrNotRegular) {
				residuals = append(residuals, actionableResidual("untrack-local", rel, "tracked entry is not a regular file: "+rel, "clears when "+rel+" is a regular file or removed from the index"))
				continue
			}
			if errors.Is(err, fs.ErrNotExist) || errors.Is(err, errUnreadable) {
				deferred = true
				continue
			}
			residuals = append(residuals, actionableResidual("untrack-local", rel, "publication status unreadable: "+rel, "clears when git status succeeds in this repository"))
			continue
		}
		if untrack {
			candidates = append(candidates, rel)
		}
	}
	if env.Personal {
		for _, rel := range candidates {
			residuals = append(residuals, trackedLocalResidual(rel))
		}
		return nil, residuals, deferred, nil
	}
	only, herr := holdOnlyCopies(ctx, env, checkout, genv, candidates)
	if herr != nil {
		logStep(env, "untrack-local", "undecided", candidates, herr)
		return nil, residuals, true, nil
	}
	for _, rel := range candidates {
		if cause := only[rel]; cause != "" {
			residuals = append(residuals, heldResidual(rel, cause))
			continue
		}
		paths = append(paths, rel)
	}
	sort.Strings(paths)
	return paths, residuals, deferred, nil
}

// holdOnlyCopies reports, for each rel, whether the index blob differs from
// both HEAD's blob and the working file: removing the entry would drop the only
// copy of the staged edit. An entry equal to either is safe to remove. It costs
// a fixed number of git calls however many paths there are (ls-files, rev-parse,
// ls-tree, hash-object --stdin-paths) plus one per symlink, whose link text git
// hashes by itself. Any git failure is returned: the caller defers all of them.
func holdOnlyCopies(ctx context.Context, env Env, checkout string, genv []string, rels []string) (map[string]string, error) {
	only := make(map[string]string, len(rels))
	if len(rels) == 0 {
		return only, nil
	}
	read := func(stdin string, args ...string) ([]byte, error) {
		spec := gitenv.Spec{Ctx: ctx, Git: "git", Dir: checkout, Env: genv, Args: args}
		if stdin != "" {
			spec.Stdin = strings.NewReader(stdin)
		}
		out, _, err := gitenv.Read(spec, 0)
		return out, err
	}
	index := map[string]string{}
	head := map[string]string{}
	haveHead := false
	if _, herr := read("", "rev-parse", "--verify", "-q", "HEAD"); herr == nil {
		haveHead = true
	} else if !isExitOne(herr) {
		return nil, herr
	}
	for start := 0; start < len(rels); start += holdBatch {
		chunk := rels[start:min(start+holdBatch, len(rels))]
		pathspec := append([]string{"--"}, chunk...)
		lsOut, err := read("", append([]string{"--literal-pathspecs", "ls-files", "-s", "-z"}, pathspec...)...)
		if err != nil {
			return nil, err
		}
		maps.Copy(index, recordShas(lsOut, true))
		if haveHead {
			treeOut, terr := read("", append([]string{"--literal-pathspecs", "ls-tree", "-z", "HEAD"}, pathspec...)...)
			if terr != nil {
				return nil, terr
			}
			maps.Copy(head, recordShas(treeOut, false))
		}
	}
	realRoot, rerr := filepath.EvalSymlinks(checkout)
	if rerr != nil {
		return nil, rerr
	}
	var hashable, odd []string
	infos := map[string]os.FileInfo{}
	for _, rel := range rels {
		if index[rel] == "" || head[rel] == index[rel] {
			continue
		}
		if !parentInside(realRoot, checkout, rel) {
			logStep(env, "untrack-local", "undecided: working file's directory leaves the checkout", []string{rel}, nil)
			only[rel] = causeOutside
			continue
		}
		info, serr := os.Lstat(filepath.Join(checkout, filepath.FromSlash(rel)))
		if serr != nil && !errors.Is(serr, fs.ErrNotExist) {
			logStep(env, "untrack-local", "undecided: working file unreadable", []string{rel}, serr)
			only[rel] = causeUnreadable
			continue
		}
		if serr != nil {
			continue
		}
		infos[rel] = info
		if info.Mode().IsRegular() && strings.Contains(rel, "\n") {
			odd = append(odd, rel)
		} else if info.Mode().IsRegular() {
			hashable = append(hashable, rel)
		}
	}
	sums := map[string]string{}
	// --stdin-paths is line-oriented, so a name with a newline is given as an
	// argument, one call each.
	for _, rel := range odd {
		out, herr := read("", "hash-object", "--", rel)
		if herr != nil {
			return nil, herr
		}
		sums[rel] = strings.TrimSpace(string(out))
	}
	if len(hashable) > 0 {
		out, herr := read(strings.Join(hashable, "\n")+"\n", "hash-object", "--stdin-paths")
		if herr != nil {
			return nil, herr
		}
		lines := strings.Fields(string(out))
		if len(lines) != len(hashable) {
			return nil, fmt.Errorf("hash-object answered %d of %d paths", len(lines), len(hashable))
		}
		for i, rel := range hashable {
			sums[rel] = lines[i]
		}
	}
	for _, rel := range rels {
		idx := index[rel]
		if idx == "" || head[rel] == idx {
			continue
		}
		info, ok := infos[rel]
		if !ok {
			if only[rel] == "" {
				only[rel] = causeStaged // no working file: the index holds the only copy
			}
			continue
		}
		sum := sums[rel]
		if info.Mode()&os.ModeSymlink != 0 {
			// git stores a link as its text, not as the file it points at.
			text, lerr := os.Readlink(filepath.Join(checkout, filepath.FromSlash(rel)))
			if lerr != nil {
				logStep(env, "untrack-local", "undecided: link unreadable", []string{rel}, lerr)
				only[rel] = causeStaged
				continue
			}
			out, herr := read(text, "hash-object", "--stdin")
			if herr != nil {
				logStep(env, "untrack-local", "undecided: working file unhashable", []string{rel}, herr)
				only[rel] = causeStaged
				continue
			}
			sum = strings.TrimSpace(string(out))
		}
		if sum == "" || sum != idx {
			only[rel] = causeStaged
		}
	}
	return only, nil
}

// recordShas parses NUL-separated `ls-files -s -z` (index true: stage-0 lines)
// or `ls-tree -z` output into path to blob id.
func recordShas(out []byte, index bool) map[string]string {
	m := map[string]string{}
	for _, rec := range strings.Split(string(out), "\x00") {
		meta, path, ok := strings.Cut(rec, "\t")
		if !ok {
			continue
		}
		f := strings.Fields(meta)
		if index && len(f) == 3 && f[2] == "0" {
			m[path] = f[1]
		} else if !index && len(f) == 3 {
			m[path] = f[2]
		}
	}
	return m
}

// isExitOne reports whether err is a process exit with status 1, which
// rev-parse --verify -q uses for "no such object".
func isExitOne(err error) bool {
	var ee *exec.ExitError
	return errors.As(err, &ee) && ee.ExitCode() == 1
}

// errNotFile marks an index entry that is not a blob (a gitlink): permanent.
var errNotFile = errors.New("tracked entry is not a file")

// errUnreadable marks a tracked file readable from neither the disk nor the
// index: possibly a transient condition, so the step defers.
var errUnreadable = errors.New("content unreadable from disk and index")

// shouldUntrack decides for one tracked path. Record-tree trace is untracked
// exactly when repair.Obsolete says so; the answer is returned unchanged, so a
// published reflections aggregate, a session diagnostic, a full-consent log and
// a current mission's chunks stay tracked.
func shouldUntrack(p layout.Policy, rel string, blob func() ([]byte, error)) (bool, error) {
	if layout.Match(".punt-labs/ethos/missions/*/artifacts/**", rel) {
		return false, nil // agent-owned; no ethos code moves or exports them
	}
	if strings.HasPrefix(rel, layout.LocalPrefix) {
		// Only what ethos owns: another tool's tracked local file is its own.
		return strings.HasPrefix(rel, ethosLocalPrefix), nil
	}
	if class, _, ok := layout.Classify(rel); ok && class == layout.Never && (strings.HasPrefix(rel, recordTree) || isImportLockName(rel)) {
		return true, nil
	}
	if !strings.HasPrefix(rel, recordTree) {
		return false, nil
	}
	class, _, classified := layout.Classify(rel)
	if classified && class == layout.Trace {
		obsolete, err := repair.Obsolete(p, p.CheckoutRecordRoot(), strings.TrimPrefix(rel, recordTree), func() ([]byte, error) {
			b, err := blob()
			if errors.Is(err, errNotFile) {
				return nil, err
			}
			if err != nil {
				return nil, fmt.Errorf("%w: %w", errUnreadable, err)
			}
			return b, nil
		})
		return obsolete, err
	}
	return layout.MisplacedLocal(rel), nil
}

// beforeUntrack runs between choosing the entries and removing them; a test
// replaces it to stage content in that gap.
var beforeUntrack = func() {}

func stagedEditResidual(rel string) Residual {
	return actionableResidual("untrack-local", rel,
		"the index holds staged edits to "+rel+" that are in neither HEAD nor the working file",
		"clears when "+rel+" is committed, unstaged or removed from the index")
}

// ethosLocalPrefix is the part of the local zone ethos owns; other tools keep
// their own directories beside it.
const ethosLocalPrefix = ".punt-labs/local/ethos/"

func isImportLockName(rel string) bool {
	base := rel[strings.LastIndex(rel, "/")+1:]
	return strings.HasPrefix(base, ".") && strings.HasSuffix(base, ".punt-import.lock")
}

// trackedLocalResidual names a tracked file of the local zone that a personal
// checkout leaves alone: removing it from the index is a change the user makes.
func trackedLocalResidual(rel string) Residual {
	return actionableResidual("untrack-local", rel,
		"the index tracks machine-local "+rel+"; a personal checkout never changes the index",
		"leave it tracked, or untrack it from a checkout that shares the repository's record (full mode); a personal checkout never does")
}

// holdBatch bounds the paths given to one git call when the candidates are
// compared with the index and HEAD, as gitenv bounds removal.
var holdBatch = 256

// parentInside reports whether the directory holding rel resolves, through
// every link, to a place inside the checkout. A parent that is a link out of
// it would have git read and hash a file that is not the checkout's.
func parentInside(realRoot, checkout, rel string) bool {
	parent, err := filepath.EvalSymlinks(filepath.Dir(filepath.Join(checkout, filepath.FromSlash(rel))))
	if err != nil {
		return false
	}
	r, err := filepath.Rel(realRoot, parent)
	return err == nil && r != ".." && !strings.HasPrefix(r, ".."+string(filepath.Separator))
}

// Why holdOnlyCopies keeps an index entry.
const (
	causeStaged     = "staged"     // the index holds the only copy of an edit
	causeOutside    = "outside"    // the working file's directory leaves the checkout
	causeUnreadable = "unreadable" // the working file cannot be examined
)

// heldResidual names the real reason an entry was kept, so a symlinked record
// tree or an unreadable file is not reported as a staged edit.
func heldResidual(rel, cause string) Residual {
	switch cause {
	case causeOutside:
		return actionableResidual("untrack-local", rel,
			"the directory of "+rel+" leaves the checkout through a link, so the file was not examined",
			"clears when the directory is inside the checkout or "+rel+" is removed from the index")
	case causeUnreadable:
		return actionableResidual("untrack-local", rel,
			rel+" cannot be examined (permissions or a damaged path)",
			"clears when "+rel+" is readable, or removed from the index")
	}
	return stagedEditResidual(rel)
}
