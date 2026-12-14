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
	"sort"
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
	return pendingReported(p, s, "withheld", ts)
}

// pendingReported is pendingWithheld for any kind of row a seal reports once;
// each kind has its own record.
func pendingReported(p layout.Policy, s audit.Stream, kind string, ts []int64) ([]int64, *withheldCursor, error) {
	if len(ts) == 0 {
		return nil, nil, nil
	}
	cursorPath := filepath.Join(p.LocalRoot(), "cursors", fmt.Sprintf("%s-%x.json", kind, sha256.Sum256([]byte(s.Key()))))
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

// treeEntry is one file of the index or of HEAD: its git mode and blob id.
type treeEntry struct{ mode, blob string }

// refuseDirtyStaged fails, changing nothing, when the index stages at an audit
// path of a stream this run archived a copy that the guard would change and
// that HEAD does not already hold. The seal only adds to the index: such a copy
// is the user's (a release that did not sweep some field staged it, or a person
// did), so the seal does not unstage, replace or import it. It names each path
// with the command that unstages it, and the commit is blocked until they run.
//
// Every dated directory of the stream is scanned, including one that the index
// holds and neither the archive nor the work tree does: the index says. A path
// whose staged blob is HEAD's own is history, not this commit's, and never
// blocks; the rows of it that the guard would change are reported once by the
// seal as published before the current guard. A path in a merge conflict
// refuses too.
//
// The seal runs this twice. Before it archives anything, against the actual
// index (indexEnv), so a user sees the commands before any other refusal. And in
// the publication transaction, against tx's candidate index with the index lock
// held, so what is classified is what the commit then takes.
func refuseDirtyStaged(ctx context.Context, p layout.Policy, archives []streamArchive, indexEnv func() ([]string, error)) error {
	checkout := filepath.Dir(filepath.Dir(p.CheckoutRecordRoot()))
	git := func(args ...string) ([]byte, error) {
		env, err := indexEnv()
		if err != nil {
			return nil, err
		}
		return gitenv.Run(gitenv.Spec{Git: "git", Dir: checkout, Env: env, Args: append([]string{"--literal-pathspecs"}, args...)})
	}
	type scan struct {
		stream audit.Stream
		dir    string // slash path relative to the checkout
	}
	var scans []scan
	seenDir := map[string]bool{}
	add := func(s audit.Stream, dir string) {
		if k := s.Key() + "\x00" + dir; !seenDir[k] {
			seenDir[k] = true
			scans = append(scans, scan{stream: s, dir: dir})
		}
	}
	slashDir := func(d string) (string, error) {
		rel, err := filepath.Rel(audit.ArchiveRoot(p), d)
		if err != nil {
			return "", err
		}
		dirRel, err := filepath.Rel(checkout, filepath.Join(p.CheckoutRecordRoot(), rel))
		if err != nil {
			return "", err
		}
		return filepath.ToSlash(dirRel), nil
	}
	for _, e := range archives {
		d, err := slashDir(e.dir)
		if err != nil {
			return err
		}
		add(e.stream, d)
		dirs, err := audit.StreamDirs(p, e.stream)
		if err != nil {
			return fmt.Errorf("listing the archive directories of %s: %w", e.stream.Key(), err)
		}
		for _, sd := range dirs {
			if r, err := filepath.Rel(audit.ArchiveRoot(p), sd); err == nil && filepath.IsLocal(r) {
				d, err := slashDir(sd)
				if err != nil {
					return err
				}
				add(e.stream, d)
			}
		}
		if e.stream.Namespace == audit.MissionNS {
			continue
		}
		sessions, err := slashDir(filepath.Dir(e.dir))
		if err != nil {
			return err
		}
		out, err := git("ls-files", "-z", "--", sessions)
		if err != nil {
			return fmt.Errorf("listing the staged audit copies of %s: %w", e.stream.Key(), err)
		}
		for _, rec := range strings.Split(string(out), "\x00") {
			if rec == "" {
				continue
			}
			if d := path.Dir(rec); path.Dir(d) == sessions && audit.SessionDirMatches(path.Base(d), e.stream.Session) {
				add(e.stream, d)
			}
		}
	}
	env, err := indexEnv()
	if err != nil {
		return err
	}
	hasHead, err := headExists(env, checkout)
	if err != nil {
		return err
	}
	type blocked struct {
		name   string
		inHead bool
	}
	var found []blocked
	for _, sc := range scans {
		unmerged, err := git("ls-files", "-u", "-z", "--", sc.dir)
		if err != nil {
			return fmt.Errorf("listing unmerged audit copies under %s: %w", sc.dir, err)
		}
		for _, rec := range strings.Split(string(unmerged), "\x00") {
			if _, name, ok := strings.Cut(rec, "\t"); ok && ownsChunk(sc.stream, sc.dir, name) {
				return &stagedRefusal{fmt.Sprintf("%s is in a merge conflict; resolve the merge conflict first, then commit again", name)}
			}
		}
		staged, err := listTree(git, sc.dir, "ls-files", "-s", "-z")
		if err != nil {
			return err
		}
		head := map[string]treeEntry{}
		if hasHead {
			if head, err = listTree(git, sc.dir, "ls-tree", "-r", "-z", "HEAD"); err != nil {
				return err
			}
		}
		names := make([]string, 0, len(staged))
		for name := range staged {
			if ownsChunk(sc.stream, sc.dir, name) {
				names = append(names, name)
			}
		}
		sort.Strings(names)
		guard := LiveLineGuard(p, sc.stream.Namespace)
		for _, name := range names {
			he, inHead := head[name]
			if inHead && he.blob == staged[name].blob {
				continue
			}
			// A symlink or a gitlink is no copy of audit rows; it has no row to
			// read, and a gitlink's object is not in this repository.
			if m := staged[name].mode; m != "100644" && m != "100755" {
				continue
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			b, err := git("cat-file", "blob", staged[name].blob)
			if err != nil {
				return fmt.Errorf("reading staged audit copy %s: %w", name, err)
			}
			if copyHoldsChange(guard, b) {
				found = append(found, blocked{name: name, inHead: inHead})
			}
		}
	}
	if len(found) == 0 {
		return nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d staged audit copy(ies) hold content the current redaction would change; the commit is blocked and nothing was changed. Unstage them (the files stay in your work tree) and commit again:", len(found))
	for _, f := range found {
		if f.inHead {
			fmt.Fprintf(&b, "\n  git restore --staged %s", f.name)
		} else {
			fmt.Fprintf(&b, "\n  git rm --cached %s", f.name)
		}
	}
	return &stagedRefusal{b.String()}
}

// stagedRefusal is a refusal the user acts on, as opposed to a failure to read
// the index or HEAD.
type stagedRefusal struct{ msg string }

func (e *stagedRefusal) Error() string { return e.msg }

// commitIndex installs tx. It is a variable-free wrapper so a test can make the
// install fail after the checks have run.
var commitIndex = func(tx *audit.IndexTx) error { return tx.Commit() }

// refuseForeignStagingIn fails when file, a path the seal is about to stage, now
// holds in the index env selects, or in HEAD, anything but a regular file with
// exactly data, or is in a merge conflict. The seal decides before it stages
// that no name it writes is taken (nameTaken); this is the same decision made
// again with the index lock held, so an entry staged in between is never
// overwritten.
func refuseForeignStagingIn(env []string, checkout, file string, data []byte) error {
	rel, err := filepath.Rel(checkout, file)
	if err != nil {
		return err
	}
	name := filepath.ToSlash(rel)
	differs, err := recordedDiffers(env, checkout, name, data)
	if err != nil {
		return err
	}
	if differs {
		return fmt.Errorf("%s was staged with other content while the seal ran; the seal does not change an existing entry, so commit again", name)
	}
	return nil
}

// recordedDiffers reports whether the index env selects, or HEAD, holds at name
// anything but a regular file with exactly data. A path absent from both does
// not differ. A path in a merge conflict is an error: staging over it would
// resolve it.
func recordedDiffers(env []string, checkout, name string, data []byte) (bool, error) {
	git := func(args ...string) ([]byte, error) {
		return gitenv.Run(gitenv.Spec{Git: "git", Dir: checkout, Env: env, Args: append([]string{"--literal-pathspecs"}, args...)})
	}
	same := map[string]bool{} // blob id -> holds exactly data
	holds := func(e treeEntry) (bool, error) {
		if e.mode != "100644" {
			return false, nil
		}
		if v, ok := same[e.blob]; ok {
			return v, nil
		}
		b, err := git("cat-file", "blob", e.blob)
		if err != nil {
			return false, fmt.Errorf("reading recorded audit copy %s: %w", name, err)
		}
		same[e.blob] = bytes.Equal(b, data)
		return same[e.blob], nil
	}
	out, err := git("ls-files", "-s", "-z", "--", name)
	if err != nil {
		// An index git cannot read is reported by the staging that follows,
		// which also stages nothing, so there is nothing to overwrite.
		return false, nil
	}
	// "<mode> <blob> <stage>\t<name>", one record per stage. A path in a merge
	// conflict has stages 1 to 3, and staging the seal's copy would resolve it.
	var staged *treeEntry
	for _, rec := range strings.Split(string(out), "\x00") {
		meta, n, ok := strings.Cut(rec, "\t")
		if !ok || n != name {
			continue
		}
		f := strings.Fields(meta)
		if len(f) != 3 {
			continue
		}
		if f[2] != "0" {
			return false, fmt.Errorf("%s is in a merge conflict; resolve the merge conflict first, then commit again", name)
		}
		staged = &treeEntry{mode: f[0], blob: f[1]}
	}
	if staged != nil {
		ok, err := holds(*staged)
		if err != nil || !ok {
			return !ok, err
		}
	}
	hasHead, err := headExists(env, checkout)
	if err != nil || !hasHead {
		return false, err
	}
	tree, err := git("ls-tree", "-z", "HEAD", "--", name)
	if err != nil {
		return false, fmt.Errorf("reading %s in HEAD: %w", name, err)
	}
	if h := strings.Fields(string(tree)); len(h) >= 3 {
		ok, err := holds(treeEntry{mode: h[0], blob: h[2]})
		if err != nil || !ok {
			return !ok, err
		}
	}
	return false, nil
}

// committedRowKeys returns the key (timestamp and digest of the canonical
// payload) of every row of the stream's chunks that HEAD already holds, in the
// published directory of each of the stream's dated archive directories. A row
// of a clean copy is published: a new copy of it would put the same row in
// history twice. With a guard, a copy the guard would change is classed dirty,
// and want says which classes to read: clean copies, dirty ones, or (guard nil)
// all. The index is not consulted: a different copy staged by hand at a path the
// seal writes makes that name taken, not the rows published.
func committedRowKeys(ctx context.Context, p layout.Policy, s audit.Stream, guard audit.LineGuard, selected string, want func(dirty bool) bool) (map[string]bool, error) {
	keys := map[string]bool{}
	env, err := gitenv.ActualIndexEnv()
	if err != nil {
		return nil, err
	}
	checkout := filepath.Dir(filepath.Dir(p.CheckoutRecordRoot()))
	git := func(args ...string) ([]byte, error) {
		return gitenv.Run(gitenv.Spec{Git: "git", Dir: checkout, Env: env, Args: append([]string{"--literal-pathspecs"}, args...)})
	}
	hasHead, err := headExists(env, checkout)
	if err != nil {
		return nil, err
	}
	dirs, err := audit.StreamDirs(p, s)
	if err != nil {
		return nil, fmt.Errorf("listing the archive directories of %s: %w", s.Key(), err)
	}
	seenDir, seenBlob := map[string]bool{}, map[string]bool{}
	for _, d := range append([]string{selected}, dirs...) {
		r, err := filepath.Rel(audit.ArchiveRoot(p), d)
		if err != nil || !filepath.IsLocal(r) {
			continue
		}
		rel, err := filepath.Rel(checkout, filepath.Join(p.CheckoutRecordRoot(), r))
		if err != nil {
			return nil, err
		}
		dir := filepath.ToSlash(rel)
		if seenDir[dir] {
			continue
		}
		seenDir[dir] = true
		if !hasHead {
			continue
		}
		head, err := listTree(git, dir, "ls-tree", "-r", "-z", "HEAD")
		if err != nil {
			return nil, err
		}
		for name, e := range head {
			if !ownsChunk(s, dir, name) || seenBlob[e.blob] {
				continue
			}
			seenBlob[e.blob] = true
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			b, err := git("cat-file", "blob", e.blob)
			if err != nil {
				return nil, fmt.Errorf("reading committed audit copy %s: %w", name, err)
			}
			if !want(guard != nil && copyHoldsChange(guard, b)) {
				continue
			}
			for _, raw := range bytes.Split(b, []byte("\n")) {
				if k, ok := rowKey(raw); ok {
					keys[k] = true
				}
			}
		}
	}
	return keys, nil
}

// rowKey is the identity of a published row: its timestamp and the digest of its
// canonical payload. It reports false for a line that is not an audit row.
func rowKey(raw []byte) (string, bool) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return "", false
	}
	var h struct {
		TS string `json:"ts"`
	}
	if json.Unmarshal(raw, &h) != nil {
		return "", false
	}
	ts, err := audit.ParseLineTS(h.TS)
	if err != nil {
		return "", false
	}
	canon, err := audit.CanonicalPayload(raw)
	if err != nil {
		return "", false
	}
	return fmt.Sprintf("%d\x00%x", ts, sha256.Sum256(canon)), true
}

// withoutPublishedBeforeGuard removes from pending the rows that came from a
// published copy, that HEAD already holds, and that the current guard would
// change. They were published before the guard knew the field; they are history
// that the seal does not rewrite and must not be blocked by. It returns the
// timestamps it removed, for the seal to report once.
func withoutPublishedBeforeGuard(ctx context.Context, p layout.Policy, s audit.Stream, guard audit.LineGuard, dir string, pending []audit.Line) ([]audit.Line, []int64, error) {
	root := p.CheckoutRecordRoot() + string(filepath.Separator)
	var head map[string]bool
	var before []int64
	kept := make([]audit.Line, 0, len(pending))
	for _, l := range pending {
		if !strings.HasPrefix(l.Source, root) {
			kept = append(kept, l)
			continue
		}
		out, _, _ := guard(l.Raw)
		changed, err := payloadChanged(l, out)
		if err != nil {
			return nil, nil, err
		}
		if !changed {
			kept = append(kept, l)
			continue
		}
		if head == nil {
			if head, err = committedRowKeys(ctx, p, s, nil, dir, func(bool) bool { return true }); err != nil {
				return nil, nil, err
			}
		}
		if k, ok := rowKey(l.Raw); ok && head[k] {
			before = append(before, l.TS)
			continue
		}
		kept = append(kept, l)
	}
	return kept, before, nil
}

// withheldNameTaken is the reason a row is withheld when the only name it could
// be published under holds a different copy.
const withheldNameTaken = "name taken by a different published copy"

// nameTaken reports whether file already holds, in the work tree, the index or
// HEAD, anything but exactly data. The seal only adds: it never replaces or
// removes such a copy, whether it is clean or not, so the name is taken and the
// rows go under names of their own.
func nameTaken(p layout.Policy, file string, data []byte) (bool, error) {
	existing, err := os.ReadFile(file)
	switch {
	case err == nil:
		if !bytes.Equal(existing, data) {
			return true, nil
		}
	case !errors.Is(err, os.ErrNotExist):
		return false, fmt.Errorf("reading existing audit copy %s: %w", file, err)
	}
	env, err := gitenv.ActualIndexEnv()
	if err != nil {
		return false, err
	}
	checkout := filepath.Dir(filepath.Dir(p.CheckoutRecordRoot()))
	rel, err := filepath.Rel(checkout, file)
	if err != nil {
		return false, err
	}
	return recordedDiffers(env, checkout, filepath.ToSlash(rel), data)
}

// headExists reports whether the repository has a commit. An unborn branch has
// a HEAD that names nothing, and every staged path is then new.
func headExists(env []string, checkout string) (bool, error) {
	_, absent, err := gitenv.Read(gitenv.Spec{Git: "git", Dir: checkout, Env: env, Args: []string{"rev-parse", "--verify", "--quiet", "HEAD"}}, gitenv.AbsentUnset)
	if err != nil {
		return false, fmt.Errorf("checking for a HEAD commit: %w", err)
	}
	return !absent, nil
}

// listTree returns the files directly in dir, by slash path relative to the
// checkout, from a git listing (ls-files -s or ls-tree -r) of the index or
// HEAD. Only stage 0 of the index counts.
func listTree(git func(...string) ([]byte, error), dir string, args ...string) (map[string]treeEntry, error) {
	out, err := git(append(append([]string(nil), args...), "--", dir)...)
	if err != nil {
		return nil, fmt.Errorf("listing %s under %s: %w", args[0], dir, err)
	}
	m := map[string]treeEntry{}
	for _, rec := range strings.Split(string(out), "\x00") {
		meta, name, ok := strings.Cut(rec, "\t")
		if !ok || path.Dir(name) != dir {
			continue
		}
		f := strings.Fields(meta)
		switch {
		case args[0] == "ls-files" && len(f) == 3 && f[2] == "0":
			m[name] = treeEntry{mode: f[0], blob: f[1]}
		case args[0] == "ls-tree" && len(f) == 3 && f[1] == "blob":
			m[name] = treeEntry{mode: f[0], blob: f[2]}
		}
	}
	return m, nil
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
