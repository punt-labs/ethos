package hook

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/punt-labs/ethos/v4/internal/audit"
	"github.com/punt-labs/ethos/v4/internal/gitenv"
	"github.com/punt-labs/ethos/v4/internal/layout"
)

// withheldCursor is the saved record of the withheld rows of one stream, with
// the rows a seal found added to it. It is written only when a caller has shown
// those rows (SealResult.Acknowledge).
type withheldCursor struct {
	policy layout.Policy
	stream audit.Stream
	path   string
	known  []int64
}

// save writes the record. The snapshot in c may be old: another seal can have
// saved rows since it was read, so under the stream lock the file is read again
// and the two are merged, never replaced.
func (c withheldCursor) save() error {
	return audit.WithStreamLock(c.policy, c.stream, func() error {
		known := c.known
		raw, err := os.ReadFile(c.path)
		switch {
		case errors.Is(err, os.ErrNotExist):
		case err != nil:
			return fmt.Errorf("reading withheld-row record %s: %w", c.path, err)
		default:
			var saved []int64
			// A damaged record holds nothing worth keeping; c.known replaces it.
			if json.Unmarshal(raw, &saved) == nil {
				seen := make(map[int64]bool, len(known))
				for _, ts := range known {
					seen[ts] = true
				}
				for _, ts := range saved {
					if !seen[ts] {
						known = append(known, ts)
					}
				}
			}
		}
		b, err := json.Marshal(known)
		if err != nil {
			return fmt.Errorf("encoding withheld-row record: %w", err)
		}
		if err := audit.ReplaceLocalFile(c.policy, c.path, b); err != nil {
			return fmt.Errorf("saving withheld-row record %s: %w", c.path, err)
		}
		return nil
	})
}

// pendingWithheld returns the timestamps in ts that no earlier caller has shown,
// and the cursor that records them once a caller has. It writes nothing, so a
// caller that discards the result leaves the rows to be reported again.
func pendingWithheld(p layout.Policy, s audit.Stream, ts []int64) ([]int64, *withheldCursor, error) {
	return pendingReported(p, s, "withheld", ts, nil)
}

// pendingOrWarn is pendingReported for a seal that must go on without its
// record: a record it cannot read is a warning naming the path, every row is
// reported, and none is recorded, so the rows are reported again next time. A
// record never blocks a commit.
//
// warn receives each warning, which the seal puts in SealResult.Warnings: a
// caller with no terminal (an MCP tool) still shows it.
func pendingOrWarn(p layout.Policy, s audit.Stream, kind string, ts []int64, warn func(string)) ([]int64, *withheldCursor) {
	fresh, cursor, err := pendingReported(p, s, kind, ts, warn)
	if err != nil {
		if warn != nil {
			warn(fmt.Sprintf("%v; its rows are reported again at the next seal", err))
		}
		return ts, nil
	}
	return fresh, cursor
}

// pendingReported is pendingWithheld for any kind of row a seal reports once;
// each kind has its own record. A damaged record is reset and reported to warn,
// which may be nil.
func pendingReported(p layout.Policy, s audit.Stream, kind string, ts []int64, warn func(string)) ([]int64, *withheldCursor, error) {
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
			if warn != nil {
				warn(fmt.Sprintf("withheld-row record %s is damaged (%v); it is reset and its rows are reported again", cursorPath, err))
			}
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
	return fresh, &withheldCursor{policy: p, stream: s, path: cursorPath, known: known}, nil
}

// treeEntry is one file of the index or of HEAD: its git mode and blob id.
type treeEntry struct{ mode, blob string }

// regularMode reports whether a git mode is a regular file, with or without the
// executable bit. The scan and the name check judge the same set: a symlink or a
// gitlink is no copy of audit rows.
func regularMode(mode string) bool { return mode == "100644" || mode == "100755" }

// refuseDirtyStaged fails, changing nothing, when the index stages at an audit
// path (a session or mission chunk) a copy that the guard would change and that
// HEAD does not already hold. The seal only adds to the index: such a copy is the
// user's (a release that did not sweep some field staged it, or a person did), so
// the seal does not unstage, replace or import it. It names each path with the
// command that unstages it, and the commit is blocked until they run.
//
// The scan reads the index, not the file system: one `git ls-files -s` over the
// audit roots, one `git ls-tree` of HEAD, and one `git cat-file --batch` for
// every candidate blob, so it costs the same number of git processes for one
// stream or a thousand, and finds a stream that only the index holds. A path
// whose staged blob is HEAD's own is history, not this commit's, and never
// blocks; the rows of it that the guard would change are reported once by the
// seal as published before the current guard. A path in a merge conflict
// refuses too.
//
// The seal runs this twice. Before it archives anything, against the actual
// index (indexEnv), so a user sees the commands before any other refusal. And in
// the publication transaction, against tx's candidate index with the index lock
// held, so what is classified is what the commit then takes.
func refuseDirtyStaged(ctx context.Context, p layout.Policy, indexEnv func() ([]string, error)) error {
	checkout := filepath.Dir(filepath.Dir(p.CheckoutRecordRoot()))
	env, err := indexEnv()
	if err != nil {
		// A busy index lock, a rev-parse timeout or a failure to read the index
		// is not "git cannot read the index": it is returned as it is.
		return err
	}
	run := func(stdin io.Reader, args ...string) ([]byte, error) {
		return gitRun(gitenv.Spec{Git: "git", Dir: checkout, Env: env, Args: append([]string{"--literal-pathspecs"}, args...), Stdin: stdin})
	}
	rel, err := filepath.Rel(checkout, p.CheckoutRecordRoot())
	if err != nil {
		return err
	}
	root := filepath.ToSlash(rel)
	roots := []string{root + "/sessions", root + "/missions"}
	// One listing of the index under the audit roots names every staged copy of
	// every stream, whether or not the archive or the work tree knows it.
	out, err := run(nil, append([]string{"ls-files", "-s", "-z", "--"}, roots...)...)
	if err != nil {
		return listFailure("listing the staged audit copies", err)
	}
	staged := map[string]treeEntry{}
	for _, rec := range strings.Split(string(out), "\x00") {
		meta, name, ok := strings.Cut(rec, "\t")
		if !ok {
			continue
		}
		if _, kind := auditCopyKind(root, name); kind == notAudit {
			continue
		}
		f := strings.Fields(meta)
		if len(f) != 3 {
			continue
		}
		if f[2] != "0" {
			conflict := escapeControl(name) + " is in a merge conflict"
			return &stagedRefusal{
				msg:     conflict + "; resolve the merge conflict first, then commit again",
				skipped: conflict + "; nothing was published",
			}
		}
		staged[name] = treeEntry{mode: f[0], blob: f[1]}
	}
	hasHead, err := headExists(env, checkout)
	if err != nil {
		return err
	}
	head := map[string]treeEntry{}
	if hasHead && len(staged) > 0 {
		tree, err := run(nil, append([]string{"ls-tree", "-r", "-z", "HEAD", "--"}, roots...)...)
		if err != nil {
			return fmt.Errorf("listing the committed audit copies: %w", err)
		}
		for _, rec := range strings.Split(string(tree), "\x00") {
			meta, name, ok := strings.Cut(rec, "\t")
			if f := strings.Fields(meta); ok && len(f) == 3 && f[1] == "blob" {
				head[name] = treeEntry{mode: f[0], blob: f[2]}
			}
		}
	}
	var names []string
	for name, e := range staged {
		// A blob HEAD shares is history. A symlink or a gitlink is no copy of
		// audit rows, and a gitlink's object is not in this repository.
		if he, ok := head[name]; ok && he.blob == e.blob || !regularMode(e.mode) {
			continue
		}
		names = append(names, name)
	}
	sort.Strings(names)
	var found []string
	malformed := map[string]bool{}             // of found: the paths blocked for their name
	nameOnly, changing, disagreeing := 0, 0, 0 // of found: blocked for their name; for content the guard would change; for a row the archive contradicts
	if len(names) > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		// Each blob is judged as it arrives and then forgotten, so memory holds
		// one blob however many copies are staged. A blob can serve a session and
		// a mission path, and each namespace has its own guard.
		type verdict struct {
			blob string
			ns   audit.Namespace
		}
		var blobs []string
		need := map[string][]audit.Namespace{}
		// A copy that holds a row at an archived timestamp with another payload is
		// refused too, whatever the guard says: once committed, the archive and
		// the copy disagree on that row and every reader rejects the stream.
		archive := newArchiveDigests(p, root)
		type nameCheck struct {
			name   string
			stream audit.Stream
			local  rowDigests
		}
		checks := map[string][]nameCheck{}
		wanted := map[string]bool{} // stream keys whose HEAD rows are evidence
		for _, name := range names {
			ns, kind := auditCopyKind(root, name)
			if kind != scanContent {
				continue
			}
			b := staged[name].blob
			if _, ok := need[b]; !ok {
				blobs = append(blobs, b)
			}
			if !slices.Contains(need[b], ns) {
				need[b] = append(need[b], ns)
			}
			if st, ok := archive.owner(name); ok {
				d, err := archive.local(st)
				if err != nil {
					return fmt.Errorf("reading the archive for %s: %w", escapeControl(name), err)
				}
				checks[b] = append(checks[b], nameCheck{name, st, d})
				wanted[st.Key()] = true
			}
		}
		// HEAD's rows of each such stream, read in one pass over the blobs of its
		// chunks that HEAD holds: the rows are shared history whether or not any
		// listing or archive here knows the stream, and the work tree is no evidence.
		headRows := map[string]rowDigests{}
		if len(wanted) > 0 {
			var headBlobs []string
			owners := map[string][]string{} // blob -> stream keys
			for name := range head {
				if _, kind := auditCopyKind(root, name); kind != scanContent {
					continue
				}
				st, ok := archive.owner(name)
				if !ok || !wanted[st.Key()] {
					continue
				}
				b := head[name].blob
				if _, seen := owners[b]; !seen {
					headBlobs = append(headBlobs, b)
				}
				if !slices.Contains(owners[b], st.Key()) {
					owners[b] = append(owners[b], st.Key())
				}
			}
			sort.Strings(headBlobs)
			if len(headBlobs) > 0 {
				err := scanBlobs(func(stdin io.Reader, stdout io.Writer, args ...string) error {
					_, err := gitRun(gitenv.Spec{Git: "git", Dir: checkout, Env: env, Args: append([]string{"--literal-pathspecs"}, args...), Stdin: stdin, Stdout: stdout})
					return err
				}, headBlobs, func(blob string, body io.Reader) error {
					if err := ctx.Err(); err != nil {
						return err
					}
					return eachRow(body, func(raw []byte) (bool, error) {
						if ts, digest, ok := rowTSDigest(raw); ok {
							for _, key := range owners[blob] {
								if headRows[key] == nil {
									headRows[key] = rowDigests{}
								}
								headRows[key].add(ts, digest)
							}
						}
						return false, nil
					})
				})
				if err != nil {
					return fmt.Errorf("reading the committed audit copies: %w", err)
				}
			}
		}
		guards := map[audit.Namespace]audit.LineGuard{}
		dirty := map[verdict]bool{}
		disagree := map[string]bool{}
		var err error
		if len(blobs) > 0 {
			err = scanBlobs(func(stdin io.Reader, stdout io.Writer, args ...string) error {
				_, err := gitRun(gitenv.Spec{Git: "git", Dir: checkout, Env: env, Args: append([]string{"--literal-pathspecs"}, args...), Stdin: stdin, Stdout: stdout})
				return err
			}, blobs, func(blob string, body io.Reader) error {
				if err := ctx.Err(); err != nil {
					return err
				}
				nss := need[blob]
				for _, ns := range nss {
					if _, ok := guards[ns]; !ok {
						guards[ns] = LiveLineGuard(p, ns)
					}
				}
				// One pass over the body serves every verdict it feeds, and ends as
				// soon as each is decided: a namespace has found a row it would
				// change, and a name against an archive has found a disagreeing row.
				return eachRow(body, func(raw []byte) (bool, error) {
					decided := true
					for _, ns := range nss {
						k := verdict{blob, ns}
						if dirty[k] {
							continue
						}
						if guardChanges(guards[ns], raw) {
							dirty[k] = true
							continue
						}
						decided = false
					}
					for _, c := range checks[blob] {
						if disagree[c.name] {
							continue
						}
						if ts, digest, ok := rowTSDigest(raw); ok && (evidence{c.local, headRows[c.stream.Key()]}).disagrees(ts, digest) {
							disagree[c.name] = true
							continue
						}
						decided = false
					}
					return decided, nil
				})
			})
		}
		if err != nil {
			return fmt.Errorf("reading the staged audit copies: %w", err)
		}
		for _, name := range names {
			ns, kind := auditCopyKind(root, name)
			switch {
			case kind == unrecognised:
				// Its content was never scanned, so it is not "content the redaction
				// would change": it blocks for its name.
				found = append(found, name)
				malformed[name] = true
				nameOnly++
			case dirty[verdict{staged[name].blob, ns}] || disagree[name]:
				found = append(found, name)
				if dirty[verdict{staged[name].blob, ns}] {
					changing++
				}
				if disagree[name] {
					disagreeing++
				}
			}
		}
	}
	if len(found) == 0 {
		return nil
	}
	var b strings.Builder
	// Unstaging drops the entry and leaves only a loose object that git collects.
	// When the work-tree file is gone or differs, that object holds the only copy
	// of the staged bytes, so the advice first writes it to a local file, and the
	// unstage of that path is chained after the save with &&: if the save fails,
	// pasting the block must not drop the only reference.
	//
	// A malformed name needs more: discovery rejects it wherever it sits in the
	// audit tree, so a work-tree file that keeps it makes the next commit fail
	// too. The advice moves that file into the same local directory, after
	// checking that it still holds the bytes it was hashed with.
	//
	// With `git commit -a`, --include or a path list, git stages into a temporary
	// index and discards it when the hook refuses: unstaging there changes nothing,
	// and a retry stages the same work-tree edit again. The entry came from the
	// work-tree file, so the advice moves that file out of the audit tree and
	// restores the tracked version.
	target, err := indexTargetOf(run, checkout)
	if err != nil {
		return err
	}
	tempIndex := target.temporary
	// The advice acts on the index that survives the commit, wherever the user
	// pastes it: an index the user chose is named explicitly.
	idx := ""
	if target.survivor != "" {
		idx = "GIT_INDEX_FILE=" + shellWord(target.survivor) + " "
	}
	var realBlobs map[string]string
	if tempIndex {
		if realBlobs, err = realIndexBlobs(checkout, found, target.survivor); err != nil {
			return err
		}
	}
	var saveDir string
	moved := false
	fromTree := map[string]bool{} // of found: the paths the work-tree file is moved out for
	saves := make(map[string]string, len(found))
	clearTree := map[string]bool{} // of found: tracked paths whose differing work-tree file is moved out
	unread := map[string]error{}   // of found: the work-tree files that could not be read
	for _, f := range found {
		work, onDisk, werr := workTreeBlob(run, checkout, f)
		if werr != nil {
			// Unreadable, so treated as absent: the staged bytes are saved first.
			unread[f] = werr
		}
		// Only an entry the real index lacks came from the work tree. One it holds
		// (staged earlier, not named on an --include command line) survives the
		// discarded temporary index, so it is unstaged like any staged copy.
		real := realBlobs[f]
		fromTree[f] = onDisk && tempIndex && real != staged[f].blob
		// A tracked path whose work-tree file differs from HEAD's keeps that file in
		// the record tree after the unstage, where the next seal finds it contradicting
		// the archive. It is moved out and HEAD's version restored.
		if he, tracked := head[f]; onDisk && !fromTree[f] && tracked && work != he.blob {
			clearTree[f] = true
		}
		move := onDisk && (malformed[f] || fromTree[f] || clearTree[f])
		atRisk := !onDisk || work != staged[f].blob
		if fromTree[f] {
			atRisk = false // the work-tree file is moved, not dropped, so its bytes are kept
		}
		// The next commit -a replaces what the real index holds at f with the work
		// tree's, so an earlier staged version that HEAD lacks is saved first.
		earlier := ""
		if fromTree[f] && real != "" && head[f].blob != real {
			earlier = real
		}
		if !move && !atRisk && earlier == "" {
			continue
		}
		if saveDir == "" {
			saveDir = filepath.Join(p.LocalRoot(), "staged-copies")
			fmt.Fprintf(&b, "\n  mkdir -p %s", shellWord(saveDir))
		}
		var pre string
		if earlier != "" {
			pre += fmt.Sprintf("git cat-file blob %s > %s && ", earlier, shellWord(filepath.Join(saveDir, earlier+".jsonl")))
		}
		if atRisk {
			// .jsonl: the workspace scrubber reads only known extensions, and audit
			// chunks are JSON lines.
			pre += fmt.Sprintf("git cat-file blob %s > %s && ", staged[f].blob, shellWord(filepath.Join(saveDir, staged[f].blob+".jsonl")))
		}
		if move {
			abs := shellWord(filepath.Join(checkout, filepath.FromSlash(f)))
			pre += fmt.Sprintf(`test "$(git hash-object --no-filters -- %s)" = %s && mv -- %s %s && `,
				abs, work, abs, shellWord(filepath.Join(saveDir, work+".worktree.jsonl")))
			moved = true
		}
		saves[f] = pre
	}
	for _, f := range found {
		if err, ok := unread[f]; ok {
			fmt.Fprintf(&b, "\n  # could not read the work-tree file %s (%s); its bytes were not checked, so the staged blob is saved first", escapeControl(f), escapeControl(err.Error()))
		}
		if fromTree[f] {
			// The entry is in git's temporary index, so only the work-tree file can
			// be changed: put the tracked version back, if there is one.
			restore := ""
			if _, tracked := head[f]; tracked {
				restore = fmt.Sprintf("git restore --source=HEAD --worktree -- %s", shellWord(":(top,literal)"+f))
			}
			// The real index is checked first, for the blob it held when the refusal
			// was made, or for no entry at all: a version staged since has not been
			// saved, and a later commit -a would overwrite it.
			realGuard := fmt.Sprintf(`test "$(%sgit rev-parse --verify -q %s)" = %s && `, idx, shellWord(":0:"+f), shellWord(realBlobs[f]))
			fmt.Fprintf(&b, "\n  %s%s", realGuard+strings.TrimSuffix(saves[f]+restore, " && "), skippedNote(f))
			continue
		}
		// git reads a path argument as a pathspec, where * ? [ match other paths;
		// :(top,literal) names exactly this one, from the checkout root, wherever the user runs it.
		// restore --staged unstages a path HEAD lacks as well, and works when the
		// work-tree file was edited after staging, where `git rm --cached` refuses.
		// It cannot resolve an unborn HEAD, so a repository with no commit gets
		// the forced removal from the index, which has no such limit.
		// The line starts with a check that the index still holds the blob that was
		// scanned, before any file is saved or moved: a newer version staged since
		// the diagnostic has not been saved, and unstaging by path would drop it.
		guard := fmt.Sprintf(`test "$(%sgit rev-parse --verify -q %s)" = %s && `, idx, shellWord(":0:"+f), staged[f].blob)
		if hasHead {
			again := ""
			if clearTree[f] {
				again = fmt.Sprintf(" && git restore --source=HEAD --worktree -- %s", shellWord(":(top,literal)"+f))
			}
			fmt.Fprintf(&b, "\n  %s%s%sgit restore --staged -- %s%s%s", guard, saves[f], idx, shellWord(":(top,literal)"+f), again, skippedNote(f))
		} else {
			fmt.Fprintf(&b, "\n  %s%s%sgit rm --cached -f -- %s%s", guard, saves[f], idx, shellWord(":(top,literal)"+f), skippedNote(f)) // msgguard: allow a commit blocked on a user-staged copy the seal must not change; git restore cannot unstage before the first commit
		}
	}
	var reasons []string
	if changing > 0 {
		reasons = append(reasons, fmt.Sprintf("%d staged audit copy(ies) hold content the current redaction would change", changing))
	}
	if disagreeing > 0 {
		reasons = append(reasons, fmt.Sprintf("%d staged audit copy(ies) disagree with the archive about a row (same timestamp, different payload)", disagreeing))
	}
	if nameOnly > 0 {
		reasons = append(reasons, fmt.Sprintf("%d staged path(s) named like an audit chunk but not one (its content is not scanned)", nameOnly))
	}
	what := strings.Join(reasons, "; ")
	unstage := "Unstage them (the files stay in your work tree)"
	if saveDir != "" {
		// A work-tree file is missing or differs, so "the files stay" would be
		// false for it: say what the first commands do instead.
		unstage = "Unstage them (the first commands keep the staged bytes that no work-tree file holds)"
	}
	if moved {
		unstage = "Unstage them, and move each malformed-named work-tree file out of the audit tree, where the next commit would reject it (the commands keep every byte)"
	}
	if anyTrue(clearTree) {
		unstage = "Unstage them, and move each work-tree copy of a tracked path that differs from HEAD out of the audit tree, restoring HEAD's version, where it would contradict the archive at the next commit (the commands keep every byte)"
	}
	if anyTrue(fromTree) {
		unstage = "This commit stages from a temporary index (commit -a, --include or a path list), so unstaging changes nothing and a retry stages the same work-tree edit again. " +
			"The work-tree file holds the refused content: move it out of the audit tree and restore the tracked version (the commands keep every byte), or stage the intended paths and commit without -a"
	}
	if tempIndex {
		// A new path (HEAD lacks it) has one index entry, and unstaging it leaves
		// git no way to name it: a path list that still names it is rejected.
		var fresh []string
		for _, f := range found {
			if _, tracked := head[f]; !tracked && !fromTree[f] {
				fresh = append(fresh, escapeControl(f))
			}
		}
		if len(fresh) > 0 {
			unstage += ". If the commit names paths (a path list or -i), drop " + strings.Join(fresh, ", ") +
				" from that path list: once it is unstaged git no longer knows the path (its bytes stay in the work tree)"
		}
	}
	return &stagedRefusal{
		msg:     fmt.Sprintf("%s; the commit is blocked and the index was not changed. %s and commit again:%s", what, unstage, b.String()),
		skipped: fmt.Sprintf("%s; nothing was published and the index was not changed. %s:%s", what, unstage, b.String()),
	}
}

// skippedNote ends an advice line whose commands are chained with &&, so that a
// failed check says which path it left alone, and still fails, instead of
// stopping silently.
func skippedNote(path string) string {
	return " || { echo " + audit.ShellQuote("skipped "+escapeControl(path)+": it changed since the check; run the commit again for new advice") + " >&2; false; }"
}

// realIndexBlobs returns the blob id the index that survives the commit holds at
// each of names, stage 0; a name it does not hold is absent. That index is the
// repository's own, or survivor when the user chose one. One git process
// answers for every name.
func realIndexBlobs(checkout string, names []string, survivor string) (map[string]string, error) {
	env := gitenv.Parsed()
	if survivor != "" {
		env = gitenv.WithIndex(env, survivor)
	}
	out, err := gitRun(gitenv.Spec{Git: "git", Dir: checkout, Env: env, Args: append([]string{"--literal-pathspecs", "ls-files", "-s", "-z", "--"}, names...)})
	if err != nil {
		return nil, listFailure("listing the surviving index", err)
	}
	blobs := map[string]string{}
	for _, rec := range strings.Split(string(out), "\x00") {
		meta, name, ok := strings.Cut(rec, "\t")
		if f := strings.Fields(meta); ok && len(f) == 3 && f[2] == "0" {
			blobs[name] = f[1]
		}
	}
	return blobs, nil
}

// anyTrue reports whether m has a true value.
func anyTrue(m map[string]bool) bool {
	for _, v := range m {
		if v {
			return true
		}
	}
	return false
}

// indexTarget says what GIT_INDEX_FILE is for the commit that runs the hook.
type indexTarget struct {
	// temporary: git stages into this file and installs it only if the commit
	// succeeds (commit -a, --include) or discards it (a path list).
	temporary bool
	// throwaway: git discards it after committing from it (a path list), so
	// nothing staged there reaches any index.
	throwaway bool
	// survivor is the index that outlives the commit when it is not the
	// repository's own: the user's persistent index, or the index a git lock
	// beside it replaces. Empty means the repository's own index.
	survivor string
}

// indexTargetOf classifies GIT_INDEX_FILE. Git's own files are index.lock and
// next-index-*.lock in the git directory. Beside an index the user chose, git's
// lock for -a and --include is "<index>.lock", recognised only when "<index>"
// exists, so a persistent index merely named like a lock is never taken for one.
// Everything else is a persistent index, whatever it is called.
func indexTargetOf(run func(io.Reader, ...string) ([]byte, error), checkout string) (indexTarget, error) {
	index, ok := os.LookupEnv("GIT_INDEX_FILE")
	if !ok {
		return indexTarget{}, nil
	}
	if !filepath.IsAbs(index) {
		index = filepath.Join(checkout, index)
	}
	base := filepath.Base(index)
	lockLike := strings.HasSuffix(base, ".lock")
	if lockLike {
		out, err := run(nil, "rev-parse", "--absolute-git-dir")
		if err != nil {
			return indexTarget{}, fmt.Errorf("locating the repository directory: %w", err)
		}
		gitDir := strings.TrimSpace(string(out))
		inGitDir := canonicalFile(index) == canonicalFile(filepath.Join(gitDir, base))
		switch {
		case inGitDir && base == "index.lock":
			return indexTarget{temporary: true}, nil
		case inGitDir && strings.HasPrefix(base, "next-index-"):
			return indexTarget{temporary: true, throwaway: true}, nil
		}
		if fi, err := os.Stat(strings.TrimSuffix(index, ".lock")); err == nil && fi.Mode().IsRegular() {
			return indexTarget{temporary: true, survivor: strings.TrimSuffix(index, ".lock")}, nil
		}
	}
	return indexTarget{survivor: index}, nil
}

// usesTemporaryIndex reports whether this commit's GIT_INDEX_FILE is a file git
// stages into and drops if the hook refuses: commit -a, --include and a path
// list.
func usesTemporaryIndex(run func(io.Reader, ...string) ([]byte, error), checkout string) (bool, error) {
	t, err := indexTargetOf(run, checkout)
	return t.temporary, err
}

// usesThrowawayIndex reports whether GIT_INDEX_FILE is the next-index file git
// creates in its own directory for a path-list (--only) commit. Git commits from
// that file and discards it, and installs the real index separately with only
// the named paths, so an entry staged there is committed but never reaches the
// index. A commit with -a or --include names index.lock, which becomes the real
// index: neither is throwaway.
func usesThrowawayIndex(checkout string) (bool, error) {
	env, err := gitenv.ActualIndexEnv()
	if err != nil {
		return false, err
	}
	run := func(stdin io.Reader, args ...string) ([]byte, error) {
		return gitRun(gitenv.Spec{Git: "git", Dir: checkout, Env: env, Args: args, Stdin: stdin})
	}
	t, err := indexTargetOf(run, checkout)
	return t.throwaway, err
}

// canonicalFile resolves the symlinks of the directory of path, which exists
// even when the file does not.
func canonicalFile(path string) string {
	dir, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return filepath.Clean(path)
	}
	return filepath.Join(dir, filepath.Base(path))
}

// workTreeBlob returns the blob id of the work-tree file name and whether that
// file is a plain file that could be hashed. Unstaging name loses the staged
// bytes unless the work-tree file hashes to the staged blob. A missing file or one
// that is no plain file is not an error; a file that cannot be examined or hashed
// is, and the caller says so.
func workTreeBlob(run func(io.Reader, ...string) ([]byte, error), checkout, name string) (string, bool, error) {
	fi, err := os.Lstat(filepath.Join(checkout, filepath.FromSlash(name)))
	switch {
	case errors.Is(err, os.ErrNotExist):
		return "", false, nil
	case err != nil:
		return "", false, err
	case !fi.Mode().IsRegular():
		return "", false, nil
	}
	out, err := run(nil, "hash-object", "--no-filters", "--", name)
	if err != nil {
		return "", false, err
	}
	return strings.TrimSpace(string(out)), true, nil
}

// listFailure wraps the failure of an index listing. Only a git that exits with
// a status (an index it cannot read) or cannot be run at all is indexUnreadable;
// a timeout or an interrupt stops the seal, as does anything else.
func listFailure(what string, err error) error {
	var exit *exec.ExitError
	if errors.Is(err, exec.ErrNotFound) || (errors.As(err, &exit) && !errors.Is(err, gitenv.ErrTimeout) && !errors.Is(err, gitenv.ErrInterrupted)) {
		return &indexUnreadable{err}
	}
	return fmt.Errorf("%s: %w", what, err)
}

// stagedRefusal is a refusal the user acts on, as opposed to a failure to read
// the index or HEAD.
type stagedRefusal struct {
	msg     string // for the pre-commit seal, which blocks the commit
	skipped string // for any other seal, which publishes nothing and goes on
}

func (e *stagedRefusal) Error() string { return e.msg }

// indexUnreadable is a failure of git to read the index at all (an empty or
// corrupt file). The pre-pass leaves it to the publication transaction, which
// reports it with the index lock held; every other error, a timeout included,
// stops the seal.
type indexUnreadable struct{ err error }

func (e *indexUnreadable) Error() string { return "reading the index: " + e.err.Error() }
func (e *indexUnreadable) Unwrap() error { return e.err }

// gitRun runs the git commands of the staged-copy scan. Tests count the calls.
var gitRun = gitenv.Run

// auditPathKind says what the staged-copy scan does with a staged path.
type auditPathKind int

const (
	notAudit     auditPathKind = iota // outside the sessions and missions audit roots, or no audit file
	scanContent                       // holds audit rows: judged by the guard
	unrecognised                      // carries a chunk prefix but is no chunk name: blocks
)

// auditCopyKind classifies name, a slash path relative to the checkout, under
// root/sessions or root/missions at any depth. A file whose name ends .jsonl or
// holds .jsonl.corrupt may hold audit rows (a chunk, a retired chunk, the legacy
// mission log), so it is scanned; a name in a chunk directory that carries a chunk
// prefix but parses as none is unrecognised. Any other file is not an audit copy.
func auditCopyKind(root, name string) (audit.Namespace, auditPathKind) {
	rest, ok := strings.CutPrefix(name, root+"/")
	if !ok {
		return 0, notAudit
	}
	parts := strings.Split(rest, "/")
	var ns audit.Namespace
	switch parts[0] {
	case "sessions":
		ns = audit.SessionNS
	case "missions":
		ns = audit.MissionNS
	default:
		return 0, notAudit
	}
	if len(parts) < 3 {
		return 0, notAudit
	}
	// artifacts/ holds files the agent owns; ethos does not redact or judge them.
	if ns == audit.MissionNS && len(parts) > 3 && parts[2] == "artifacts" {
		return ns, notAudit
	}
	base := parts[len(parts)-1]
	if len(parts) == 3 {
		if _, kind := audit.Classify(base, ns); kind == audit.KindNearMiss {
			return ns, unrecognised
		}
	}
	if strings.HasSuffix(base, ".jsonl") || strings.Contains(base, ".jsonl.corrupt") {
		return ns, scanContent
	}
	return ns, notAudit
}

// blobStream runs git with stdin as its input and its output copied to stdout as
// it is produced.
type blobStream func(stdin io.Reader, stdout io.Writer, args ...string) error

// scanBlobs streams `git cat-file --batch` for blobs through a pipe and calls
// visit with each blob as a bounded reader as it arrives, in order. It stops at the first error,
// from git, the output or visit. visit reads the body, which ends at the blob's
// size and is valid only during the call.
func scanBlobs(stream blobStream, blobs []string, visit func(blob string, body io.Reader) error) error {
	pr, pw := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := stream(strings.NewReader(strings.Join(blobs, "\n")+"\n"), pw, "cat-file", "--batch")
		pw.CloseWithError(err) // nil closes with EOF
		done <- err
	}()
	err := visitBatch(bufio.NewReader(pr), blobs, visit)
	// Closing the read side stops git when an early return left output unread.
	pr.Close()
	gitErr := <-done
	if err != nil {
		return err
	}
	return gitErr
}

func visitBatch(r *bufio.Reader, blobs []string, visit func(blob string, body io.Reader) error) error {
	for _, blob := range blobs {
		header, err := r.ReadString('\n')
		if err != nil {
			return fmt.Errorf("reading the header of blob %s: %w", blob, err)
		}
		f := strings.Fields(header)
		if len(f) != 3 || f[1] != "blob" {
			return fmt.Errorf("blob %s: %s", blob, strings.TrimSpace(header))
		}
		size, err := strconv.ParseInt(f[2], 10, 64)
		if err != nil || size < 0 {
			return fmt.Errorf("blob %s: bad size %q", blob, f[2])
		}
		// visit reads the body as a stream bounded to its size, so memory does not
		// scale with the blob; whatever it leaves unread is skipped to reach the
		// next header.
		body := io.LimitReader(r, size)
		if err := visit(blob, body); err != nil {
			return err
		}
		if _, err := io.Copy(io.Discard, body); err != nil {
			return fmt.Errorf("reading blob %s: %w", blob, err)
		}
		if _, err := r.Discard(1); err != nil { // the newline after the body
			return fmt.Errorf("reading blob %s: %w", blob, err)
		}
	}
	return nil
}

// eachRow calls fn with each non-blank line of r, holding one line at a time; fn
// must not keep the slice. It stops when fn reports stop or fails. A short read
// of r is an error.
func eachRow(r io.Reader, fn func(raw []byte) (stop bool, err error)) error {
	return eachRowMode(r, false, fn)
}

// eachCompleteRow is eachRow for a live log, whose last row has no newline while
// its writer is still appending it: that row is dropped, as every reader leaves
// it in place.
func eachCompleteRow(r io.Reader, fn func(raw []byte) (stop bool, err error)) error {
	return eachRowMode(r, true, fn)
}

func eachRowMode(r io.Reader, completeOnly bool, fn func(raw []byte) (stop bool, err error)) error {
	br := bufio.NewReader(r)
	var long []byte // a line longer than the reader's buffer, joined
	for {
		line, err := br.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			long = append(long, line...)
			continue
		}
		if long != nil {
			line, long = append(long, line...), nil
		}
		unterminated := err == io.EOF && !bytes.HasSuffix(line, []byte("\n"))
		if len(bytes.TrimSpace(line)) != 0 && !(completeOnly && unterminated) {
			if stop, ferr := fn(bytes.TrimSuffix(line, []byte("\n"))); stop || ferr != nil {
				return ferr
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// shellWord renders s as one word for a POSIX shell that expands to exactly s
// and that shows no control character. Plain runs are single-quoted (a quote
// becomes '\”); each control character, and each byte of one (a C1 control such
// as CSI is several), becomes "$(printf '\ooo')", so the printed advice cannot
// carry a terminal sequence and still names the path. A newline stays inside the
// quotes: a command substitution would strip it.
func shellWord(s string) string {
	var b, run strings.Builder
	flush := func() {
		if run.Len() > 0 {
			b.WriteString(audit.ShellQuote(run.String()))
			run.Reset()
		}
	}
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		invalid := r == utf8.RuneError && n == 1
		if r == '\n' || !invalid && !unicode.IsControl(r) {
			run.WriteString(s[i : i+n])
		} else {
			flush()
			for _, c := range []byte(s[i : i+n]) {
				fmt.Fprintf(&b, `"$(printf '\%03o')"`, c)
			}
		}
		i += n
	}
	flush()
	if b.Len() == 0 {
		return "''"
	}
	return b.String()
}

// escapeControl returns s with each control character, and each byte that is not
// valid UTF-8, written as \xNN, so printing a path cannot send a terminal
// sequence.
func escapeControl(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		if unicode.IsControl(r) || r == utf8.RuneError && n == 1 {
			for _, c := range []byte(s[i : i+n]) {
				fmt.Fprintf(&b, `\x%02x`, c)
			}
		} else {
			b.WriteString(s[i : i+n])
		}
		i += n
	}
	return b.String()
}

// commitIndex installs tx. It is a package variable so a test can make the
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
		return gitRun(gitenv.Spec{Git: "git", Dir: checkout, Env: env, Args: append([]string{"--literal-pathspecs"}, args...)})
	}
	same := map[string]bool{} // blob id -> holds exactly data
	holds := func(e treeEntry) (bool, error) {
		if !regularMode(e.mode) {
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
		return false, listFailure("listing "+name+" in the index", err)
	}
	// "<mode> <blob> <stage>\t<name>", one record per stage. A path in a merge
	// conflict has stages 1 to 3, and staging the seal's copy would resolve it.
	var staged *treeEntry
	for _, rec := range strings.Split(string(out), "\x00") {
		meta, n, ok := strings.Cut(rec, "\t")
		if !ok {
			continue
		}
		if strings.HasPrefix(n, name+"/") {
			return true, nil // the index holds a directory where the file would go
		}
		if n != name {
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
	if err != nil {
		return false, err
	}
	// A file where a directory of the new path must be, or a directory where the
	// new file must be, is a different entry at that name: `git add` would
	// replace it.
	if taken, err := ancestorHeld(env, checkout, name, hasHead); err != nil || taken {
		return taken, err
	}
	if !hasHead {
		return false, nil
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

// ancestorHeld reports whether the index (at any stage) or HEAD holds a file, a
// symlink or a gitlink at a proper ancestor of name. One git process answers for
// every ancestor: cat-file --batch-check reads `:<stage>:<path>` as an index
// entry and `HEAD:<path>` as a tree entry, and says "missing" or "tree" for a
// directory.
func ancestorHeld(env []string, checkout, name string, hasHead bool) (bool, error) {
	if strings.Contains(name, "\n") {
		return false, fmt.Errorf("audit path %q holds a newline", name)
	}
	var specs []string
	for a := path.Dir(name); a != "." && a != "/"; a = path.Dir(a) {
		for stage := 0; stage <= 3; stage++ {
			specs = append(specs, fmt.Sprintf(":%d:%s", stage, a))
		}
		if hasHead {
			specs = append(specs, "HEAD:"+a)
		}
	}
	if len(specs) == 0 {
		return false, nil
	}
	out, err := gitRun(gitenv.Spec{Git: "git", Dir: checkout, Env: env, Args: []string{"cat-file", "--batch-check"}, Stdin: strings.NewReader(strings.Join(specs, "\n") + "\n")})
	if err != nil {
		return false, fmt.Errorf("looking for a file at an ancestor of %s: %w", name, err)
	}
	for _, line := range strings.Split(string(out), "\n") {
		if f := strings.Fields(line); len(f) == 3 && (f[1] == "blob" || f[1] == "commit") {
			return true, nil
		}
	}
	return false, nil
}

// committedRowKeys returns the key (timestamp and digest of the canonical
// payload) of every row of the stream's chunks that HEAD already holds, in the
// published directory of each of the stream's dated archive directories. A clean
// row is published wherever it sits, including in a chunk that also holds a row
// the guard would change: a new copy of it would put the same row in history
// twice. With a guard each row is classed on its own, dirty when the guard would
// change it, and want says which classes to return (with no guard every row is
// clean). The index is not consulted: a different copy staged by hand at a path
// the seal writes makes that name taken, not the rows published.
func committedRowKeys(ctx context.Context, p layout.Policy, s audit.Stream, guard audit.LineGuard, selected string, want func(dirty bool) bool) (map[string]bool, error) {
	keys := map[string]bool{}
	env, err := gitenv.ActualIndexEnv()
	if err != nil {
		return nil, err
	}
	checkout := filepath.Dir(filepath.Dir(p.CheckoutRecordRoot()))
	git := func(args ...string) ([]byte, error) {
		return gitRun(gitenv.Spec{Git: "git", Dir: checkout, Env: env, Args: append([]string{"--literal-pathspecs"}, args...)})
	}
	hasHead, err := headExists(env, checkout)
	if err != nil {
		return nil, err
	}
	dirs, err := audit.StreamDirs(p, s)
	if err != nil {
		return nil, fmt.Errorf("listing the archive directories of %s: %w", s.Key(), err)
	}
	var searched []string // slash paths relative to the checkout
	for _, d := range append([]string{selected}, dirs...) {
		r, err := filepath.Rel(audit.ArchiveRoot(p), d)
		if err != nil || !filepath.IsLocal(r) {
			continue
		}
		rel, err := filepath.Rel(checkout, filepath.Join(p.CheckoutRecordRoot(), r))
		if err != nil {
			return nil, err
		}
		searched = append(searched, filepath.ToSlash(rel))
	}
	// A date directory HEAD holds exists on disk nowhere once the work tree and
	// the archive no longer have it, so StreamDirs cannot name it.
	if hasHead {
		more, err := headStreamDirs(git, checkout, p, s)
		if err != nil {
			return nil, err
		}
		searched = append(searched, more...)
	}
	seenDir, seenBlob := map[string]bool{}, map[string]bool{}
	var blobs []string
	for _, dir := range searched {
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
			blobs = append(blobs, e.blob)
		}
	}
	if len(blobs) == 0 {
		return keys, nil
	}
	// One git process reads every committed copy, however many there are.
	err = scanBlobs(func(stdin io.Reader, stdout io.Writer, args ...string) error {
		_, err := gitRun(gitenv.Spec{Git: "git", Dir: checkout, Env: env, Args: append([]string{"--literal-pathspecs"}, args...), Stdin: stdin, Stdout: stdout})
		return err
	}, blobs, func(blob string, body io.Reader) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		return eachRow(body, func(raw []byte) (bool, error) {
			k, ok := rowKey(raw)
			if ok && want(guard != nil && guardChanges(guard, raw)) {
				keys[k] = true
			}
			return false, nil
		})
	})
	if err != nil {
		return nil, fmt.Errorf("reading the committed audit copies: %w", err)
	}
	return keys, nil
}

// headStreamDirs returns the directories HEAD holds for stream s in the
// checkout's record tree, by slash path relative to the checkout: every dated
// session directory SessionDirMatches accepts, or the mission's directory.
func headStreamDirs(git func(...string) ([]byte, error), checkout string, p layout.Policy, s audit.Stream) ([]string, error) {
	rec, err := filepath.Rel(checkout, p.CheckoutRecordRoot())
	if err != nil {
		return nil, err
	}
	rec = filepath.ToSlash(rec)
	if s.Namespace == audit.MissionNS {
		return []string{rec + "/missions/" + s.Mission}, nil
	}
	out, err := git("ls-tree", "-d", "-z", "--name-only", "HEAD", "--", rec+"/sessions/")
	if err != nil {
		return nil, fmt.Errorf("listing session directories in HEAD: %w", err)
	}
	var dirs []string
	for _, n := range strings.Split(string(out), "\x00") {
		if n != "" && audit.SessionDirMatches(path.Base(n), s.Session) {
			dirs = append(dirs, n)
		}
	}
	return dirs, nil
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
// timestamps it removed, for the seal to report once. A row from a copy HEAD
// does not hold is dropped too: it is an unpublished file the user keeps in the
// work tree, and the seal leaves it alone. Those rows are the third value, so the
// seal can say they exist in that file alone.
func withoutPublishedBeforeGuard(ctx context.Context, p layout.Policy, s audit.Stream, guard audit.LineGuard, dir string, pending []audit.Line) ([]audit.Line, []int64, []audit.Line, error) {
	root := p.CheckoutRecordRoot() + string(filepath.Separator)
	var head map[string]bool
	var before []int64
	var workTreeOnly []audit.Line
	kept := make([]audit.Line, 0, len(pending))
	for _, l := range pending {
		if !strings.HasPrefix(l.Source, root) {
			kept = append(kept, l)
			continue
		}
		out, _, _ := guard(l.Raw)
		changed, err := payloadChanged(l, out)
		if err != nil {
			return nil, nil, nil, err
		}
		if !changed {
			kept = append(kept, l)
			continue
		}
		if head == nil {
			if head, err = committedRowKeys(ctx, p, s, nil, dir, func(bool) bool { return true }); err != nil {
				return nil, nil, nil, err
			}
		}
		if k, ok := rowKey(l.Raw); ok && head[k] {
			before = append(before, l.TS)
			continue
		}
		// A copy HEAD does not hold is not published: it is a file in the work
		// tree that the user keeps out of the commit (the blocked-commit advice
		// unstages it and leaves it there). It is not ours to rewrite and not a
		// reason to refuse every later commit, and the seal never stages it, so
		// the row neither archives nor publishes from here.
		workTreeOnly = append(workTreeOnly, l)
	}
	return kept, before, workTreeOnly, nil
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
	taken, err := recordedDiffers(env, checkout, filepath.ToSlash(rel), data)
	var unreadable *indexUnreadable
	if errors.As(err, &unreadable) {
		// An index git cannot read stages nothing, so no name is taken yet. The
		// publication transaction, which checks every path again under the index
		// lock, refuses with the words for that index.
		return false, nil
	}
	return taken, err
}

// headHolds reports whether HEAD has an entry at file. A path HEAD holds is
// history: the seal never stages it again, whether or not the index still has it
// (a user may have removed it from the index on purpose).
func headHolds(p layout.Policy, file string) (bool, error) {
	env, err := gitenv.ActualIndexEnv()
	if err != nil {
		return false, err
	}
	checkout := filepath.Dir(filepath.Dir(p.CheckoutRecordRoot()))
	hasHead, err := headExists(env, checkout)
	if err != nil || !hasHead {
		return false, err
	}
	rel, err := filepath.Rel(checkout, file)
	if err != nil {
		return false, err
	}
	out, err := gitRun(gitenv.Spec{Git: "git", Dir: checkout, Env: env, Args: []string{"--literal-pathspecs", "ls-tree", "-z", "HEAD", "--", filepath.ToSlash(rel)}})
	if err != nil {
		return false, fmt.Errorf("reading %s in HEAD: %w", rel, err)
	}
	return len(out) > 0, nil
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

// headRowKeysAt returns the keys of the rows HEAD holds in the file at source, an
// absolute path in the checkout. A frozen legacy log keeps its own name, which
// committedRowKeys (it reads chunk files) does not look at. A file HEAD lacks, or
// a repository with no commit, holds none.
func headRowKeysAt(ctx context.Context, p layout.Policy, source string) (map[string]bool, error) {
	keys := map[string]bool{}
	env, err := gitenv.ActualIndexEnv()
	if err != nil {
		return nil, err
	}
	checkout := filepath.Dir(filepath.Dir(p.CheckoutRecordRoot()))
	hasHead, err := headExists(env, checkout)
	if err != nil || !hasHead {
		return keys, err
	}
	rel, err := filepath.Rel(checkout, source)
	if err != nil || !filepath.IsLocal(rel) {
		return keys, nil
	}
	rel = filepath.ToSlash(rel)
	git := func(args ...string) ([]byte, error) {
		return gitRun(gitenv.Spec{Git: "git", Dir: checkout, Env: env, Args: append([]string{"--literal-pathspecs"}, args...)})
	}
	entries, err := listTree(git, path.Dir(rel), "ls-tree", "-r", "-z", "HEAD")
	if err != nil {
		return nil, err
	}
	e, ok := entries[rel]
	if !ok {
		return keys, nil
	}
	err = scanBlobs(func(stdin io.Reader, stdout io.Writer, args ...string) error {
		_, err := gitRun(gitenv.Spec{Git: "git", Dir: checkout, Env: env, Args: append([]string{"--literal-pathspecs"}, args...), Stdin: stdin, Stdout: stdout})
		return err
	}, []string{e.blob}, func(_ string, body io.Reader) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		return eachRow(body, func(raw []byte) (bool, error) {
			if k, ok := rowKey(raw); ok {
				keys[k] = true
			}
			return false, nil
		})
	})
	if err != nil {
		return nil, fmt.Errorf("reading %s from HEAD: %w", rel, err)
	}
	return keys, nil
}
