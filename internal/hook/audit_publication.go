package hook

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/punt-labs/ethos/v4/internal/audit"
	"github.com/punt-labs/ethos/v4/internal/gitenv"
	"github.com/punt-labs/ethos/v4/internal/layout"
)

// sealDiag receives the seal's one-line diagnostics that are not part of a
// SealResult. Tests replace it.
var sealDiag io.Writer = os.Stderr

// withheldCursor is the saved record of the withheld rows of one stream, with
// the rows a seal found added to it. It is written only when a caller has shown
// those rows (SealResult.Acknowledge).
type withheldCursor struct {
	policy layout.Policy
	path   string
	known  []int64
}

func (c withheldCursor) save() error {
	b, err := json.Marshal(c.known)
	if err != nil {
		return fmt.Errorf("encoding withheld-row record: %w", err)
	}
	if err := audit.ReplaceLocalFile(c.policy, c.path, b); err != nil {
		return fmt.Errorf("saving withheld-row record %s: %w", c.path, err)
	}
	return nil
}

// pendingWithheld returns the timestamps in ts that no earlier caller has shown,
// and the cursor that records them once a caller has. It writes nothing, so a
// caller that discards the result leaves the rows to be reported again.
func pendingWithheld(p layout.Policy, s audit.Stream, ts []int64) ([]int64, *withheldCursor, error) {
	if len(ts) == 0 {
		return nil, nil, nil
	}
	cursorPath := filepath.Join(p.LocalRoot(), "cursors", fmt.Sprintf("withheld-%x.json", sha256.Sum256([]byte(s.Key()))))
	var known []int64
	raw, err := os.ReadFile(cursorPath)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, nil, fmt.Errorf("reading withheld-row record %s: %w", cursorPath, err)
	default:
		if err := json.Unmarshal(raw, &known); err != nil {
			// A damaged record only means the rows are reported again.
			fmt.Fprintf(sealDiag, "ethos: audit seal: withheld-row record %s is damaged (%v); it is reset and its rows are reported again\n", cursorPath, err)
			known = nil
		}
	}
	seen := make(map[int64]bool, len(known))
	for _, t := range known {
		seen[t] = true
	}
	var fresh []int64
	for _, t := range ts {
		if !seen[t] {
			seen[t] = true
			known = append(known, t)
			fresh = append(fresh, t)
		}
	}
	if len(fresh) == 0 {
		return nil, nil, nil
	}
	return fresh, &withheldCursor{policy: p, path: cursorPath, known: known}, nil
}

// unstageDirtyPublications drops from the actual index the publication copies
// of the streams this run published that the guard would change. A release
// that did not sweep some field may have staged such a copy under a name this
// run no longer writes, so replacing by name is not enough.
//
// It touches only a path that is staged and absent from HEAD, directly in a
// stream's published directory, under a chunk name that stream writes. Anything
// else is not an audit copy of this run: a teammate's committed chunk, a legacy
// log.jsonl, an agent's artifacts/*.jsonl. A staged change to a chunk that is
// in HEAD is reported (inHistory) and left. A dropped copy's work-tree file is
// deleted only while it still holds the bytes that were classified, so a local
// edit survives; the local archive keeps the original rows.
func unstageDirtyPublications(ctx context.Context, p layout.Policy, archives []streamArchive) (unstaged, inHistory []string, err error) {
	checkout := filepath.Dir(filepath.Dir(p.CheckoutRecordRoot()))
	env, err := gitenv.ActualIndexEnv()
	if err != nil {
		return nil, nil, err
	}
	git := func(args ...string) ([]byte, error) {
		return gitenv.Run(gitenv.Spec{Git: "git", Dir: checkout, Env: env, Args: append([]string{"--literal-pathspecs"}, args...)})
	}
	for _, entry := range archives {
		rel, err := filepath.Rel(audit.ArchiveRoot(p), entry.dir)
		if err != nil {
			return unstaged, inHistory, err
		}
		dirRel, err := filepath.Rel(checkout, filepath.Join(p.CheckoutRecordRoot(), rel))
		if err != nil {
			return unstaged, inHistory, err
		}
		dir := filepath.ToSlash(dirRel)
		// A directory with no copy of this stream's chunks has nothing staged to
		// examine, and git is not consulted for it.
		if !holdsOwnedChunk(entry.stream, dir, filepath.Join(checkout, dirRel)) {
			continue
		}
		guard := LiveLineGuard(p, entry.stream.Namespace)
		dirtyCopy := func(name string) ([]byte, bool, error) {
			if !ownsChunk(entry.stream, dir, name) {
				return nil, false, nil
			}
			blob, err := git("cat-file", "blob", ":0:"+name)
			if err != nil {
				return nil, false, fmt.Errorf("reading staged audit copy %s: %w", name, err)
			}
			if err := ctx.Err(); err != nil {
				return nil, false, err
			}
			return blob, copyHoldsChange(guard, blob), nil
		}
		added, err := stagedNames(git, "A", dir)
		if err != nil {
			return unstaged, inHistory, err
		}
		blobs := map[string][]byte{}
		var dirty []string
		for _, name := range added {
			blob, isDirty, err := dirtyCopy(name)
			if err != nil {
				return unstaged, inHistory, err
			}
			if isDirty {
				blobs[name] = blob
				dirty = append(dirty, name)
			}
		}
		modified, err := stagedNames(git, "M", dir)
		if err != nil {
			return unstaged, inHistory, err
		}
		for _, name := range modified {
			if _, isDirty, err := dirtyCopy(name); err != nil {
				return unstaged, inHistory, err
			} else if isDirty {
				inHistory = append(inHistory, name)
			}
		}
		if len(dirty) == 0 {
			continue
		}
		if err := gitenv.UntrackPaths(ctx, checkout, dirty); err != nil {
			return unstaged, inHistory, fmt.Errorf("unstaging audit copies the guard would change: %w", err)
		}
		for _, name := range dirty {
			file := filepath.Join(checkout, filepath.FromSlash(name))
			if body, err := os.ReadFile(file); err == nil && bytes.Equal(body, blobs[name]) {
				if err := os.Remove(file); err != nil && !errors.Is(err, os.ErrNotExist) {
					return unstaged, inHistory, fmt.Errorf("removing unstaged audit copy %s: %w", name, err)
				}
			}
			unstaged = append(unstaged, name)
		}
	}
	return unstaged, inHistory, nil
}

// committedAmong returns the names, slash paths relative to the checkout, that
// HEAD already holds and the index now changes: a replaced copy that was
// committed shows as modified against HEAD, one that was not as added.
func committedAmong(checkout string, names []string) ([]string, error) {
	if len(names) == 0 {
		return nil, nil
	}
	env, err := gitenv.ActualIndexEnv()
	if err != nil {
		return nil, err
	}
	args := append([]string{"--literal-pathspecs", "diff", "--cached", "--name-only", "-z", "--diff-filter=M", "--"}, names...)
	out, err := gitenv.Run(gitenv.Spec{Git: "git", Dir: checkout, Env: env, Args: args})
	if err != nil {
		return nil, fmt.Errorf("checking which replaced audit copies are committed: %w", err)
	}
	var held []string
	for _, n := range strings.Split(string(out), "\x00") {
		if n != "" {
			held = append(held, n)
		}
	}
	return held, nil
}

// stagedNames lists the paths under dir whose staged state differs from HEAD in
// the way filter names (git's --diff-filter letters: A added, M modified).
func stagedNames(git func(...string) ([]byte, error), filter, dir string) ([]string, error) {
	out, err := git("diff", "--cached", "--name-only", "-z", "--diff-filter="+filter, "--", dir)
	if err != nil {
		return nil, fmt.Errorf("listing staged audit copies under %s: %w", dir, err)
	}
	var names []string
	for _, n := range strings.Split(string(out), "\x00") {
		if n != "" {
			names = append(names, n)
		}
	}
	return names, nil
}

// holdsOwnedChunk reports whether the work-tree directory has a chunk file that
// stream s writes in the slash directory dir.
func holdsOwnedChunk(s audit.Stream, dir, abs string) bool {
	entries, err := os.ReadDir(abs)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if !e.IsDir() && ownsChunk(s, dir, path.Join(dir, e.Name())) {
			return true
		}
	}
	return false
}

// ownsChunk reports whether name, a slash path relative to the checkout, is a
// chunk file that stream s writes directly in dir.
func ownsChunk(s audit.Stream, dir, name string) bool {
	if path.Dir(name) != dir {
		return false
	}
	cn, kind := audit.Classify(path.Base(name), s.Namespace)
	return kind == audit.KindValid && (s.Namespace == audit.SessionNS || cn.Session == s.Session)
}
