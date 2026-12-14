package autorepair

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/punt-labs/ethos/v4/internal/enable"
	"github.com/punt-labs/ethos/v4/internal/gitenv"
	"github.com/punt-labs/ethos/v4/internal/resolve"
)

// trackedSet is the set of repo-relative paths, under scopes, that the index
// or HEAD of the repository at dir tracks. A personal pass may change only
// paths that are untracked and ignored, so every write it makes asks this set
// first. An unreadable index or HEAD is an error: the answer is not "none".
func trackedSet(ctx context.Context, dir string, scopes ...string) (map[string]bool, error) {
	genv, err := gitenv.ActualIndexEnv()
	if err != nil {
		return nil, err
	}
	tracked := map[string]bool{}
	read := func(args ...string) error {
		out, _, rerr := gitenv.Read(gitenv.Spec{Ctx: ctx, Git: "git", Dir: dir, Env: genv, Args: args}, 0)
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
	if err := read(append([]string{"ls-files", "-z", "--"}, scopes...)...); err != nil {
		return nil, err
	}
	if _, _, herr := gitenv.Read(gitenv.Spec{Ctx: ctx, Git: "git", Dir: dir, Env: genv,
		Args: []string{"rev-parse", "--verify", "-q", "HEAD"}}, 0); herr == nil {
		if err := read(append([]string{"ls-tree", "-r", "-z", "--name-only", "HEAD", "--"}, scopes...)...); err != nil {
			return nil, err
		}
	} else if !isExitOne(herr) {
		return nil, herr
	}
	return tracked, nil
}

// pathTracked reports whether path (absolute) is in tracked, a set relative to
// dir, by either spelling of dir.
func pathTracked(tracked map[string]bool, dir, path string) bool {
	roots := []string{dir}
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		roots = append(roots, real)
	}
	for _, root := range roots {
		if rel, err := filepath.Rel(root, path); err == nil && tracked[filepath.ToSlash(rel)] {
			return true
		}
	}
	return false
}

// stampTracked reports whether git tracks the stamp at path. An unreadable
// index counts as tracked: a personal pass writes nothing it cannot prove
// untracked.
func stampTracked(ctx context.Context, roots resolve.Located, path string) bool {
	dir := roots.Store
	if dir == "" || roots.Err() != nil {
		return false // a stamp outside any repository is ethos's own
	}
	tracked, err := trackedSet(ctx, dir, ".punt-labs/local")
	if err != nil {
		return true
	}
	return pathTracked(tracked, dir, path)
}

// ServesRepository reports whether the engine runs the repository pass for
// roots: the store has a .punt-labs directory and a layout. It is the engine's
// own predicate; doctor asks it so it never expects a stamp the engine does not
// write.
func ServesRepository(roots resolve.Located) bool {
	r, _ := repositoryTarget(roots)
	return r != nil
}

// stampIgnored reports whether the stamp at path may be written by a personal
// pass: a stamp outside any repository is ethos's own, and one inside the
// repository's local zone must be proven ignored, or git add -A stages it. A
// question git cannot answer counts as not ignored.
func stampIgnored(ctx context.Context, roots resolve.Located, path string) bool {
	dir := roots.Store
	if dir == "" || roots.Err() != nil {
		return true
	}
	inside := false
	for _, root := range []string{dir, realPath(dir)} {
		if rel, err := filepath.Rel(root, path); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			inside = true
		}
	}
	if !inside {
		return true // the global store's stamp is ethos's own
	}
	ignored, err := enable.LocalZoneIgnored(ctx, dir)
	return err == nil && ignored
}

func realPath(p string) string {
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return real
	}
	return p
}
