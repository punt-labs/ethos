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

// unstageDirtyPublications drops from the actual index the publication copies
// of the streams this run published that the guard would change. A release
// that did not sweep some field may have staged such a copy under a name this
// run no longer writes, so replacing by name is not enough.
//
// What the next commit publishes is decided from the index and HEAD by blob id,
// never from the work tree and never from git's rename guesses. For each chunk a
// stream writes, directly in its published directory:
//
//   - a blob the index shares with HEAD is HEAD's own, and is not this commit's;
//   - a staged blob that differs from HEAD's and that the guard would change is
//     new content. A path HEAD lacks is removed from the index; a path HEAD holds
//     goes back to HEAD's blob. A path of HEAD is never removed;
//   - HEAD's own blob, when the guard would change it, is an address already in
//     history: it is reported (inHistory) and left.
//
// Anything else is not an audit copy of this run: a teammate's chunk of another
// session, a legacy log.jsonl, an agent's artifacts/*.jsonl. The work-tree file
// of a dropped copy is deleted only while it still holds the bytes that were
// classified, so a local edit survives; the local archive keeps the original
// rows. Every dated directory of the stream is scanned, including one the index
// holds and neither the archive nor the work tree does: the index says.
func unstageDirtyPublications(ctx context.Context, p layout.Policy, archives []streamArchive, tx *audit.IndexTx, removals *[]fileRemoval, rejected *[]string) (unstaged, inHistory []string, err error) {
	checkout := tx.Checkout()
	// Every read and change below is made on tx's candidate index, with the
	// index lock held from the first of them: what is classified is what is
	// changed, and nothing else can stage in between. The lock is taken at the
	// first git call, so a stream with nothing to scan takes none.
	git := func(args ...string) ([]byte, error) {
		env, err := tx.Env()
		if err != nil {
			return nil, err
		}
		return gitenv.Run(gitenv.Spec{Git: "git", Dir: checkout, Env: env, Args: append([]string{"--literal-pathspecs"}, args...)})
	}
	hasHead, headChecked := false, false
	// A session that spans dated archive directories has a published directory
	// for each, and an older release may have staged a copy in any of them.
	type scan struct {
		entry streamArchive
		dir   string // slash path relative to the checkout
	}
	var scans []scan
	seenDir := map[string]bool{}
	add := func(e streamArchive, dir string) {
		k := e.stream.Key() + "\x00" + dir
		if !seenDir[k] {
			seenDir[k] = true
			scans = append(scans, scan{entry: e, dir: dir})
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
			return nil, nil, err
		}
		add(e, d)
		dirs, err := audit.StreamDirs(p, e.stream)
		if err != nil {
			return nil, nil, fmt.Errorf("listing the archive directories of %s: %w", e.stream.Key(), err)
		}
		for _, sd := range dirs {
			if r, err := filepath.Rel(audit.ArchiveRoot(p), sd); err == nil && filepath.IsLocal(r) && sd != e.dir {
				d, err := slashDir(sd)
				if err != nil {
					return nil, nil, err
				}
				add(streamArchive{stream: e.stream, dir: sd}, d)
			}
		}
		// An older release may have staged a copy under a date this checkout has
		// no directory for, in the archive or the work tree. The index says.
		if e.stream.Namespace != audit.MissionNS {
			sessions, err := slashDir(filepath.Dir(e.dir))
			if err != nil {
				return nil, nil, err
			}
			out, err := git("ls-files", "-z", "--", sessions)
			if err != nil {
				return nil, nil, fmt.Errorf("listing the staged audit copies of %s: %w", e.stream.Key(), err)
			}
			for _, rec := range strings.Split(string(out), "\x00") {
				if rec == "" {
					continue
				}
				if d := path.Dir(rec); path.Dir(d) == sessions && audit.SessionDirMatches(path.Base(d), e.stream.Session) {
					add(e, d)
				}
			}
		}
	}
	for _, sc := range scans {
		entry, dir := sc.entry, sc.dir
		if !headChecked {
			env, err := tx.Env()
			if err != nil {
				return unstaged, inHistory, err
			}
			if hasHead, err = headExists(env, checkout); err != nil {
				return unstaged, inHistory, err
			}
			headChecked = true
		}
		staged, err := listTree(git, dir, "ls-files", "-s", "-z")
		if err != nil {
			return unstaged, inHistory, err
		}
		head := map[string]treeEntry{}
		if hasHead {
			if head, err = listTree(git, dir, "ls-tree", "-r", "-z", "HEAD"); err != nil {
				return unstaged, inHistory, err
			}
		}
		names := make([]string, 0, len(staged))
		for name := range staged {
			if ownsChunk(entry.stream, dir, name) {
				names = append(names, name)
			}
		}
		sort.Strings(names)

		guard := LiveLineGuard(p, entry.stream.Namespace)
		dirtyBlob := func(blob string) ([]byte, bool, error) {
			if err := ctx.Err(); err != nil {
				return nil, false, err
			}
			b, err := git("cat-file", "blob", blob)
			if err != nil {
				return nil, false, fmt.Errorf("reading audit copy blob %s: %w", blob, err)
			}
			return b, copyHoldsChange(guard, b), nil
		}
		var dropped []string // staged, absent from HEAD
		classified := map[string][]byte{}
		for _, name := range names {
			se, he, inHead := staged[name], head[name], false
			if _, ok := head[name]; ok {
				inHead = true
			}
			if inHead && se.blob == he.blob {
				continue
			}
			b, dirty, err := dirtyBlob(se.blob)
			if err != nil {
				return unstaged, inHistory, err
			}
			if !dirty {
				continue
			}
			afterClassify()
			if !inHead {
				classified[name] = b
				dropped = append(dropped, name)
				continue
			}
			if _, err := git("update-index", "--cacheinfo", he.mode+","+he.blob+","+name); err != nil {
				return unstaged, inHistory, fmt.Errorf("restoring %s to its committed content: %w", name, err)
			}
			unstaged = append(unstaged, name)
			if _, headDirty, err := dirtyBlob(he.blob); err != nil {
				return unstaged, inHistory, err
			} else if headDirty {
				inHistory = append(inHistory, name)
			}
		}
		if len(dropped) == 0 {
			continue
		}
		// The staged copy may be the only place a row is kept: its work-tree file
		// can be gone and the archive may never have held it. Archive the rows
		// first, so dropping the copy loses none.
		for _, name := range dropped {
			refused, err := importStagedRows(p, entry, classified[name])
			if err != nil {
				return unstaged, inHistory, fmt.Errorf("keeping the rows of %s before it is unstaged: %w", name, err)
			}
			for _, r := range refused {
				*rejected = append(*rejected, name+": "+r)
			}
		}
		env, err := tx.Env()
		if err != nil {
			return unstaged, inHistory, err
		}
		if err := gitenv.UntrackPathsIn(ctx, checkout, env, dropped); err != nil {
			return unstaged, inHistory, fmt.Errorf("unstaging audit copies the guard would change: %w", err)
		}
		for _, name := range dropped {
			*removals = append(*removals, fileRemoval{name: name, body: classified[name]})
			unstaged = append(unstaged, name)
		}
	}
	return unstaged, inHistory, nil
}

// importStagedRows writes into the stream's local archive directory the rows of
// a staged copy that the archive does not already hold, original bytes
// included: the archive is private, and the guard applies to what is published
// from it. A timestamp the archive already holds keeps the archive's row: the
// audit identity is one payload per timestamp.
//
// A line the archive reader would refuse (no parseable ts, a duplicate JSON key,
// trailing data, or a second payload at a ts this copy already holds) is never
// written: one such line would fail every later read of the stream. It is
// returned in refused, named by position and digest and never quoted, so the
// caller can report it. The staged copy is dropped either way.
func importStagedRows(p layout.Policy, entry streamArchive, body []byte) (refused []string, err error) {
	archived, err := archivedTimestamps(p, entry)
	if err != nil {
		return nil, err
	}
	var missing []audit.Line
	held := map[int64][]byte{}
	n := 0
	for _, raw := range bytes.Split(body, []byte("\n")) {
		if len(bytes.TrimSpace(raw)) == 0 {
			continue
		}
		n++
		refuse := func(why string) {
			refused = append(refused, fmt.Sprintf("line %d (sha256 %.12x) %s", n, sha256.Sum256(raw), why))
		}
		var h struct {
			TS string `json:"ts"`
		}
		if err := json.Unmarshal(raw, &h); err != nil {
			refuse("is not a JSON object")
			continue
		}
		ts, err := audit.ParseLineTS(h.TS)
		if err != nil {
			refuse("has no parseable ts")
			continue
		}
		payload, err := audit.CanonicalPayload(raw)
		if err != nil {
			refuse(err.Error())
			continue
		}
		// One payload per timestamp: the archive's row at ts stands.
		if archived[ts] {
			continue
		}
		if prev, dup := held[ts]; dup {
			if !bytes.Equal(prev, payload) {
				refuse("repeats a ts with a different payload")
			}
			continue
		}
		held[ts] = payload
		missing = append(missing, audit.Line{TS: ts, Raw: append([]byte(nil), raw...)})
	}
	if len(missing) == 0 {
		return refused, nil
	}
	sort.SliceStable(missing, func(i, j int) bool { return missing[i].TS < missing[j].TS })
	if err := audit.InvalidateAppendFloor(p, entry.stream); err != nil {
		return refused, err
	}
	name := policyChunkName(entry.stream, missing[0].TS, missing[len(missing)-1].TS)
	return refused, audit.WriteLocalAtomic(p, filepath.Join(entry.dir, name), auditLinesBytes(missing))
}

// archivedTimestamps returns the timestamps of the rows in the stream's local
// archive chunks, in every archive directory of the stream. It reads the files
// themselves and does not cross-check them against the published tree, which is
// what the staged copy under import may disagree with.
func archivedTimestamps(p layout.Policy, entry streamArchive) (map[int64]bool, error) {
	dirs, err := audit.StreamDirs(p, entry.stream)
	if err != nil {
		return nil, fmt.Errorf("listing the archive directories of %s: %w", entry.stream.Key(), err)
	}
	seen := map[int64]bool{}
	for _, d := range append([]string{entry.dir}, dirs...) {
		files, err := os.ReadDir(d)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, f := range files {
			if f.IsDir() {
				continue
			}
			if _, kind := audit.Classify(f.Name(), entry.stream.Namespace); kind != audit.KindValid {
				continue
			}
			b, err := os.ReadFile(filepath.Join(d, f.Name()))
			if err != nil {
				return nil, err
			}
			for _, raw := range bytes.Split(b, []byte("\n")) {
				var h struct {
					TS string `json:"ts"`
				}
				if json.Unmarshal(raw, &h) != nil {
					continue
				}
				if ts, err := audit.ParseLineTS(h.TS); err == nil {
					seen[ts] = true
				}
			}
		}
	}
	return seen, nil
}

// commitIndex installs tx. It is a variable-free wrapper so a test can make the
// install fail after the unstage has run.
var commitIndex = func(tx *audit.IndexTx) error { return tx.Commit() }

// fileRemoval is a work-tree file of a copy dropped from the index, with the
// bytes that were classified. It is removed only after the index change is
// installed: a transaction that fails leaves the index as it was, and the file
// must then still be there.
type fileRemoval struct {
	name string
	body []byte
}

// removeDropped deletes each file whose bytes still equal what was classified,
// so a local edit survives.
func removeDropped(checkout string, removals []fileRemoval) error {
	for _, r := range removals {
		file := filepath.Join(checkout, filepath.FromSlash(r.name))
		if body, err := os.ReadFile(file); err == nil && bytes.Equal(body, r.body) {
			if err := os.Remove(file); err != nil && !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("removing unstaged audit copy %s: %w", r.name, err)
			}
		}
	}
	return nil
}

// refuseForeignStaging fails when the index holds, at file, something the seal
// did not put there and cannot account for. The seal writes and stages only
// over an entry that is absent, equal to HEAD's (mode and blob), exactly the
// bytes it would write as a regular file, or one the guard would change, which
// it replaces or drops. Anything else was staged by hand: the seal does not
// overwrite it and does not guess, it names the path and the command that
// unstages it.
//
// The seal checks twice: early, against the actual index, so a refusal costs
// nothing; and again with the index lock held, against the candidate it then
// stages into (see staging in sealPublication), so the entry cannot change
// between the check and the add.
func refuseForeignStaging(p layout.Policy, guard audit.LineGuard, file string, data []byte) error {
	env, err := gitenv.ActualIndexEnv()
	if err != nil {
		return err
	}
	return refuseForeignStagingIn(env, filepath.Dir(filepath.Dir(p.CheckoutRecordRoot())), guard, file, data)
}

// refuseForeignStagingIn is refuseForeignStaging against the index env selects.
func refuseForeignStagingIn(env []string, checkout string, guard audit.LineGuard, file string, data []byte) error {
	git := func(args ...string) ([]byte, error) {
		return gitenv.Run(gitenv.Spec{Git: "git", Dir: checkout, Env: env, Args: append([]string{"--literal-pathspecs"}, args...)})
	}
	rel, err := filepath.Rel(checkout, file)
	if err != nil {
		return err
	}
	name := filepath.ToSlash(rel)
	out, err := git("ls-files", "-s", "-z", "--", name)
	if err != nil {
		// An index git cannot read is reported by the staging that follows,
		// which also stages nothing, so there is nothing to overwrite.
		return nil
	}
	// "<mode> <blob> <stage>\t<name>", one record per stage. A path in a merge
	// conflict has stages 1 to 3, and staging the seal's copy would resolve it.
	for _, rec := range strings.Split(string(out), "\x00") {
		if meta, _, ok := strings.Cut(rec, "\t"); ok {
			if g := strings.Fields(meta); len(g) == 3 && g[2] != "0" {
				return fmt.Errorf("%s is in a merge conflict; resolve the merge conflict first, then commit again", name)
			}
		}
	}
	f := strings.Fields(string(out))
	if len(f) < 2 {
		return nil
	}
	mode, blob := f[0], f[1]
	refuse := fmt.Errorf("%s is staged with content the seal did not write; run `git restore --staged %s` and commit again", name, name)
	hasHead, err := headExists(env, checkout)
	if err != nil {
		return err
	}
	if hasHead {
		tree, err := git("ls-tree", "-z", "HEAD", "--", name)
		if err != nil {
			return fmt.Errorf("reading %s in HEAD: %w", name, err)
		}
		if h := strings.Fields(string(tree)); len(h) >= 3 && h[0] == mode && h[2] == blob {
			return nil
		}
	}
	if mode != "100644" {
		return refuse
	}
	b, err := git("cat-file", "blob", blob)
	if err != nil {
		return fmt.Errorf("reading staged audit copy %s: %w", name, err)
	}
	if bytes.Equal(b, data) || copyHoldsChange(guard, b) {
		return nil
	}
	return refuse
}

// committedRowKeys returns the key (timestamp and digest of the canonical
// payload) of every row of the stream's chunks that HEAD already holds (only the
// clean ones when guard is not nil), in the published directory of each of the
// stream's dated archive directories.
// Those rows are published: a new copy of them would put the same row in
// history twice. The index is not consulted: a different copy staged by hand at
// a path the seal writes is refused, not accounted for.
func committedRowKeys(ctx context.Context, p layout.Policy, s audit.Stream, guard audit.LineGuard, selected string) (map[string]bool, error) {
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
			// A copy holding a row the guard would change is the seal's to
			// replace or leave in history; its rows are not published clean.
			if guard != nil && copyHoldsChange(guard, b) {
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
			if head, err = committedRowKeys(ctx, p, s, nil, dir); err != nil {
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

// nameTaken reports whether file already holds, in the work tree or else in the
// index or HEAD, a copy with bytes other than data that the seal may not
// replace. A copy holding a row the guard would change is the seal's to replace
// and does not count.
func nameTaken(p layout.Policy, guard audit.LineGuard, file string, data []byte) (bool, error) {
	existing, err := os.ReadFile(file)
	switch {
	case err == nil:
		if bytes.Equal(existing, data) {
			return false, nil
		}
		replace, err := mayReplace(p, guard, file, existing, data)
		return !replace, err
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
	b, found, err := recordedCopy(env, checkout, filepath.ToSlash(rel))
	if err != nil || !found {
		return false, err
	}
	return !bytes.Equal(b, data) && !copyHoldsChange(guard, b), nil
}

// mayReplace reports whether the seal may replace the copy at file, whose bytes
// are existing, with data. The copy must hold a row the guard would change, and
// replacing it must lose nothing clean: when HEAD records a different copy at
// the path, every clean row of that copy has to be in data too. Otherwise the
// name is taken, and the rows go under names of their own.
func mayReplace(p layout.Policy, guard audit.LineGuard, file string, existing, data []byte) (bool, error) {
	if !copyHoldsChange(guard, existing) {
		return false, nil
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
	head, found, err := headCopy(env, checkout, filepath.ToSlash(rel))
	if err != nil || !found || bytes.Equal(head, data) {
		return err == nil, err
	}
	have := map[string]bool{}
	for _, raw := range bytes.Split(data, []byte("\n")) {
		if canon, err := audit.CanonicalPayload(raw); err == nil {
			have[string(canon)] = true
		}
	}
	for _, raw := range bytes.Split(head, []byte("\n")) {
		if len(bytes.TrimSpace(raw)) == 0 || guardChanges(guard, raw) {
			continue
		}
		canon, err := audit.CanonicalPayload(raw)
		if err != nil || !have[string(canon)] {
			return false, nil
		}
	}
	return true, nil
}

// headCopy returns the bytes HEAD records at name.
func headCopy(env []string, checkout, name string) ([]byte, bool, error) {
	hasHead, err := headExists(env, checkout)
	if err != nil || !hasHead {
		return nil, false, err
	}
	git := func(args ...string) ([]byte, error) {
		return gitenv.Run(gitenv.Spec{Git: "git", Dir: checkout, Env: env, Args: append([]string{"--literal-pathspecs"}, args...)})
	}
	tree, err := git("ls-tree", "-z", "HEAD", "--", name)
	if err != nil {
		return nil, false, fmt.Errorf("reading %s in HEAD: %w", name, err)
	}
	h := strings.Fields(string(tree))
	if len(h) < 3 {
		return nil, false, nil
	}
	b, err := git("cat-file", "blob", h[2])
	if err != nil {
		return nil, false, fmt.Errorf("reading %s in HEAD: %w", name, err)
	}
	return b, true, nil
}

// recordedCopy returns the bytes git records at name: the index entry, or
// else HEAD's.
func recordedCopy(env []string, checkout, name string) ([]byte, bool, error) {
	git := func(args ...string) ([]byte, error) {
		return gitenv.Run(gitenv.Spec{Git: "git", Dir: checkout, Env: env, Args: append([]string{"--literal-pathspecs"}, args...)})
	}
	blob := ""
	if out, err := git("ls-files", "-s", "-z", "--", name); err == nil {
		if f := strings.Fields(string(out)); len(f) >= 2 {
			blob = f[1]
		}
	}
	if blob == "" {
		hasHead, err := headExists(env, checkout)
		if err != nil {
			return nil, false, err
		}
		if !hasHead {
			return nil, false, nil
		}
		tree, err := git("ls-tree", "-z", "HEAD", "--", name)
		if err != nil {
			return nil, false, fmt.Errorf("reading %s in HEAD: %w", name, err)
		}
		if h := strings.Fields(string(tree)); len(h) >= 3 {
			blob = h[2]
		}
	}
	if blob == "" {
		return nil, false, nil
	}
	b, err := git("cat-file", "blob", blob)
	if err != nil {
		return nil, false, fmt.Errorf("reading recorded audit copy %s: %w", name, err)
	}
	return b, true, nil
}

// afterClassify runs between classifying a staged copy and changing its index
// entry. It is a test seam for a concurrent staging.
var afterClassify = func() {}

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
	args := append([]string{"--literal-pathspecs", "diff", "--cached", "--no-renames", "--name-only", "-z", "--diff-filter=M", "--"}, names...)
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

// ownsChunk reports whether name, a slash path relative to the checkout, is a
// chunk file that stream s writes directly in dir.
func ownsChunk(s audit.Stream, dir, name string) bool {
	if path.Dir(name) != dir {
		return false
	}
	cn, kind := audit.Classify(path.Base(name), s.Namespace)
	return kind == audit.KindValid && (s.Namespace == audit.SessionNS || cn.Session == s.Session)
}
