package gitenv

import (
	"context"
	"errors"
	"fmt"
	"regexp"
)

// ErrIndexBusy reports that another git process holds the index lock.
var ErrIndexBusy = errors.New("git index is locked by another process")

// untrackBatch bounds the paths given to one git invocation.
var untrackBatch = 256

// indexLocked is git's own line when another process holds the index lock.
var indexLocked = regexp.MustCompile(`Unable to create '[^']*index\.lock': File exists`)

// refusedStaged is git's refusal to drop an index entry that holds staged
// content found in neither HEAD nor the working file.
var refusedStaged = regexp.MustCompile(`staged content different from both|changes staged in the index`)

// UntrackPaths stages the removal of paths, relative to the checkout at repo,
// from the actual committing index (ActualIndexEnv). Files stay on disk. A held
// index.lock yields an error wrapping ErrIndexBusy so a caller can try later.
//
// The removal is not forced: git compares each entry with HEAD and the working
// file under its own index lock, so a staging that lands after the caller
// looked is never discarded. Entries git refuses for that reason are returned
// in refused and stay in the index.
func UntrackPaths(ctx context.Context, repo string, paths []string) (removed, refused []string, err error) {
	env, err := ActualIndexEnv()
	if err != nil {
		return nil, nil, fmt.Errorf("selecting index to untrack from: %w", err)
	}
	return UntrackPathsIn(ctx, repo, env, paths)
}

// UntrackPathsIn is UntrackPaths against the index env selects, so a caller
// that holds its own transaction on a candidate index removes from that one.
func UntrackPathsIn(ctx context.Context, repo string, env []string, paths []string) (removed, refused []string, err error) {
	for len(paths) > 0 {
		if err := ctx.Err(); err != nil {
			return removed, refused, err
		}
		n := min(len(paths), untrackBatch)
		gone, kept, err := untrackBatchOf(ctx, repo, env, paths[:n])
		removed = append(removed, gone...)
		refused = append(refused, kept...)
		if err != nil {
			return removed, refused, err
		}
		afterUntrackBatch()
		paths = paths[n:]
	}
	return removed, refused, nil
}

// afterUntrackBatch is a test seam, called after each batch is removed.
var afterUntrackBatch = func() {}

// untrackBatchOf removes the batch in one git call. When git refuses the whole
// batch over staged content it retries path by path, because git removes
// nothing from a batch it refuses in part.
func untrackBatchOf(ctx context.Context, repo string, env, paths []string) (removed, refused []string, err error) {
	err = removeCached(ctx, repo, env, paths, false)
	if err == nil {
		return paths, nil, nil
	}
	if indexLocked.MatchString(err.Error()) {
		return nil, nil, fmt.Errorf("untracking %d path(s): %w", len(paths), errors.Join(ErrIndexBusy, err))
	}
	if !refusedStaged.MatchString(err.Error()) {
		return nil, nil, fmt.Errorf("untracking %d path(s): %w", len(paths), err)
	}
	for _, p := range paths {
		perr := removeCached(ctx, repo, env, []string{p}, false)
		switch {
		case perr == nil:
			removed = append(removed, p)
		case indexLocked.MatchString(perr.Error()):
			return removed, refused, fmt.Errorf("untracking %s: %w", p, errors.Join(ErrIndexBusy, perr))
		case refusedStaged.MatchString(perr.Error()):
			refused = append(refused, p)
		default:
			return removed, refused, fmt.Errorf("untracking %s: %w", p, perr)
		}
	}
	return removed, refused, nil
}

// removeCached stages the removal of paths from the index env selects. Paths
// are literal, not pathspecs: a file named audit-*.jsonl must not take its
// siblings with it. --cached never touches the work tree. force passes -f,
// which discards git's check for staged content found nowhere else.
func removeCached(ctx context.Context, dir string, env []string, paths []string, force bool) error {
	args := []string{"rm", "--cached", "-q"}
	if force {
		args = append(args, "-f")
	}
	args = append(args, "--")
	args = append(args, paths...)
	_, _, err := Read(Spec{Ctx: ctx, Git: "git", Dir: dir, Env: append(append([]string(nil), env...), "GIT_LITERAL_PATHSPECS=1"), Args: args}, 0)
	return err
}
