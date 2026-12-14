// Package claudemd registers and removes a single canonical @-import line
// in a user-owned CLAUDE.md, under the tool-enable-disable §2.4 write
// contract: exclusive lock, atomic temp+rename, byte-preserving with the
// host's EOL convention, terminator-insensitive idempotent matching,
// code-block exclusion, symlink resolution, and mode preservation.
//
// It is host-file-agnostic: the caller supplies both the target path and
// the canonical line, so the package owns the write correctness and knows
// nothing about ethos's canonical string.
package claudemd

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/punt-labs/ethos/v4/internal/gitenv"
	"github.com/punt-labs/ethos/v4/internal/layout"
	"github.com/punt-labs/ethos/v4/internal/textscan"
)

// ErrUnclosedFence reports a CLAUDE.md that ends inside a code fence that
// never closes. Claude Code's Markdown lexer runs such a fence to EOF, so an
// import appended below it would never load.
var ErrUnclosedFence = errors.New("ends inside an unclosed code fence; close it first")

// ErrLinkEscapes reports a host file that is a symlink resolving outside the
// host's own directory (TED-15, link-contained).
var ErrLinkEscapes = errors.New("is a link that resolves outside its own directory")

// The refusals below each also match ErrLinkEscapes, with a message of their
// own. ErrGitData: the target is inside git's data. ErrNotRegular: the target
// exists and is a directory, device or socket. ErrUnverifiable: git or the
// filesystem could not answer, so the link is refused (fail closed) and the
// cause is wrapped.
var (
	ErrGitData      = errors.New("link resolves into git data")
	ErrNotRegular   = errors.New("link resolves to a non-regular file")
	ErrOwnLock      = errors.New("link resolves to the host's own sibling lock")
	ErrUnverifiable = errors.New("cannot verify that a link stays out of git data")
)

// CheckLink returns the refusal Register or Deregister would give for a host
// link that escapes its directory or reaches git data, without touching
// anything, so a caller can refuse before its first write.
func CheckLink(path string) error {
	_, _, err := resolveTarget(path)
	return err
}

// Preflight returns an error wrapping ErrUnclosedFence when Register would
// refuse to append line to the CLAUDE.md at path, so enable can refuse before
// it changes anything else. Register repeats the check under the lock.
func Preflight(path, line string) error {
	real, _, err := resolveTarget(path)
	if err != nil {
		return err
	}
	data, err := readIfExists(real)
	if err != nil {
		return err
	}
	if len(matchIndices(data, line)) > 0 {
		return nil
	}
	return appendable(real, data)
}

// appendable returns an error wrapping ErrUnclosedFence when a line appended
// to data would sit inside a fence that never closes.
func appendable(real string, data []byte) error {
	if _, open := scanTopLevel(textscan.SplitKeepEnds(data)); open {
		return fmt.Errorf("%s %w; the import line was not added", real, ErrUnclosedFence)
	}
	return nil
}

// Register inserts line among top-level tool imports in CLAUDE.md or appends
// it if there are none. It keeps the first live match and removes duplicates.
// A missing file is created (mode 0644). New lines use the host's EOL.
// A repository directory-sync failure returns true and an
// *layout.InstallDurabilityError: the edit applied, but durability is unconfirmed.
// A matching-file retry also confirms directory durability; it returns false
// (no new write), with the same error type if confirmation still fails.
// A host ending inside an unclosed fence, with no live import above it, is
// refused with an error wrapping ErrUnclosedFence.
func Register(path, line string, opts ...Option) (bool, error) {
	edit, err := RegisterEdit(path, line, opts...)
	return edit.Changed, err
}

// RegisterEdit is Register that also returns what it read and wrote under the
// lock, for a caller that may have to roll the edit back.
func RegisterEdit(path, line string, opts ...Option) (layout.FileEdit, error) {
	policies := repositoryPolicies(opts)
	real, mode, err := resolveTarget(path)
	if err != nil {
		return layout.FileEdit{}, err
	}
	edit := layout.FileEdit{Path: real}
	err = withTargetLocks(path, real, func() error {
		phys, err := recheck(path, real)
		if err != nil {
			return err
		}
		data, err := readIfExists(real)
		if err != nil {
			return err
		}
		var out []byte
		matches := matchIndices(data, line)
		switch len(matches) {
		case 0:
			if err := appendable(real, data); err != nil {
				return err
			}
			out = insertImport(data, line)
		case 1:
			return confirmUnchangedHost(real, policies...)
		default:
			duplicates := matches[1:]
			for i, raw := range textscan.SplitKeepEnds(data) {
				if len(duplicates) != 0 && i == duplicates[0] {
					duplicates = duplicates[1:]
					continue
				}
				out = append(out, raw...)
			}
		}
		edit.Existed, edit.Before, edit.After = data != nil, data, out
		// The mode is read under the lock, with the bytes, so the mode the edit
		// installs and reports is the one the file held when it was read.
		installed := mode
		if data != nil {
			if fi, serr := os.Stat(real); serr == nil {
				edit.Mode, installed = fi.Mode(), fi.Mode().Perm()
			}
		}
		edit.Installed = installed
		if err := writeAtomic(real, path, out, installed, phys, policies...); err != nil {
			var applied *layout.InstallDurabilityError
			var unverified *UnverifiedInstallError
			edit.Unverified = errors.As(err, &unverified)
			edit.Changed = errors.As(err, &applied) || edit.Unverified
			return err
		}
		edit.Changed = true
		return nil
	})
	return edit, err
}

func insertImport(data []byte, line string) []byte {
	lines := textscan.SplitKeepEnds(data)
	at := len(lines)
	if toolImport(line) {
		top, _ := scanTopLevel(lines)
		for i, raw := range lines {
			content := strings.TrimRight(textscan.StripTerminator(raw), " \t")
			if !top[i] || !toolImport(content) {
				continue
			}
			if content > line {
				at = i
				break
			}
			at = i + 1
		}
	}
	eol := textscan.DetectEOL(data)
	out := make([]byte, 0, len(data)+len(line)+2*len(eol))
	out = append(out, strings.Join(lines[:at], "")...)
	if len(out) > 0 && !endsWithTerminator(out) {
		out = append(out, eol...)
	}
	out = append(out, line...)
	out = append(out, eol...)
	return append(out, strings.Join(lines[at:], "")...)
}

func toolImport(line string) bool {
	rest, ok := strings.CutPrefix(line, "@.punt-labs/")
	if !ok {
		return false
	}
	rest = strings.TrimPrefix(rest, "local/")
	tool, ok := strings.CutSuffix(rest, "/CLAUDE.md")
	return ok && tool != "" && !strings.ContainsAny(tool, "/\\ \t")
}

// Deregister removes every top-level, terminator-insensitive match of line
// from the CLAUDE.md at path, collapsing an accidental duplicate to zero,
// and returns whether it wrote. A missing file is a no-op. Every byte
// outside the removed lines is preserved.
// As with Register, a post-install durability failure returns true and an error.
// A no-op retry returns false but still confirms an existing repository host.
func Deregister(path, line string, opts ...Option) (bool, error) {
	edit, err := DeregisterEdit(path, line, opts...)
	return edit.Changed, err
}

// DeregisterEdit is Deregister that also returns what it read and wrote under
// the lock. Changed is false for a no-op.
func DeregisterEdit(path, line string, opts ...Option) (layout.FileEdit, error) {
	policies := repositoryPolicies(opts)
	real, mode, err := resolveTarget(path)
	if err != nil {
		return layout.FileEdit{}, err
	}
	if only := onlyTarget(opts); only != "" && only != real {
		return layout.FileEdit{}, fmt.Errorf("%s %w: it resolves to %s, not %s; nothing was changed", escapeControl(path), ErrTargetMoved, escapeControl(real), escapeControl(only))
	}
	edit := layout.FileEdit{Path: real}
	if _, err := os.Lstat(real); os.IsNotExist(err) {
		return edit, nil // nothing to remove, and no lock litter for it
	}
	err = withTargetLocks(path, real, func() error {
		phys, err := recheck(path, real)
		if err != nil {
			return err
		}
		data, err := readIfExists(real)
		if err != nil {
			return err
		}
		// An import after an unclosed fence is inert (Claude Code runs the fence
		// to EOF), so it is not matched and is left alone; one above the open
		// fence is live and is removed.
		idx := matchIndices(data, line)
		if len(idx) == 0 {
			return confirmUnchangedHost(real, policies...)
		}
		drop := make(map[int]bool, len(idx))
		for _, i := range idx {
			drop[i] = true
		}
		lines := textscan.SplitKeepEnds(data)
		out := make([]byte, 0, len(data))
		for i, l := range lines {
			if drop[i] {
				continue
			}
			out = append(out, l...)
		}
		edit.Existed, edit.Before, edit.After = data != nil, data, out
		// The mode is read under the lock, with the bytes, so the mode the edit
		// installs and reports is the one the file held when it was read.
		installed := mode
		if data != nil {
			if fi, serr := os.Stat(real); serr == nil {
				edit.Mode, installed = fi.Mode(), fi.Mode().Perm()
			}
		}
		edit.Installed = installed
		if err := writeAtomic(real, path, out, installed, phys, policies...); err != nil {
			var applied *layout.InstallDurabilityError
			var unverified *UnverifiedInstallError
			edit.Unverified = errors.As(err, &unverified)
			edit.Changed = errors.As(err, &applied) || edit.Unverified
			return err
		}
		edit.Changed = true
		return nil
	})
	return edit, err
}

// resolveTarget returns the real path to operate on (following one symlink
// so a dotfile-manager link survives the rename), the mode to preserve
// (0644 for a new file), and any resolution error.
func resolveTarget(path string) (string, os.FileMode, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", 0, fmt.Errorf("resolving path %s: %w", escapeControl(path), plainErr(err))
	}
	li, err := os.Lstat(abs)
	if err != nil {
		if os.IsNotExist(err) {
			return abs, 0o644, nil
		}
		return "", 0, fmt.Errorf("stat %s: %w", escapeControl(abs), plainErr(err))
	}
	if li.Mode()&os.ModeSymlink != 0 {
		real, err := followHostLink(abs)
		if err != nil {
			return "", 0, err
		}
		if err := contained(abs, real); err != nil {
			return "", 0, err
		}
		fi, err := os.Stat(real)
		if os.IsNotExist(err) {
			return real, 0o644, nil // a link to a file not created yet: write it
		}
		if err != nil {
			return "", 0, fmt.Errorf("stat symlink target %s: %w", escapeControl(real), plainErr(err))
		}
		return real, fi.Mode().Perm(), nil
	}
	return abs, li.Mode().Perm(), nil
}

// contained refuses a host link whose resolved target lies outside the host's
// own directory (TED-15): git stores a tracked link as the link itself, so an
// outside target is broken in every other clone, and following it would let a
// checkout make the tool rewrite any file the user can write. The error names
// the target with control characters escaped.
func contained(host, real string) error {
	dir, err := filepath.EvalSymlinks(filepath.Dir(host))
	if err != nil {
		return fmt.Errorf("resolving directory of %s: %w", escapeControl(host), plainErr(err))
	}
	unverifiable := func(err error) error {
		return &refusal{
			msg:  fmt.Sprintf("cannot verify %s stays out of git data: %v; nothing was changed", escapeControl(host), escapeControl(err.Error())),
			kind: ErrUnverifiable, cause: err,
		}
	}
	rel, err := filepath.Rel(dir, real)
	if err != nil {
		return unverifiable(err)
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("%s %w: %s; nothing was changed", escapeControl(host), ErrLinkEscapes, escapeControl(real))
	}
	if real == filepath.Join(dir, filepath.Base(layout.HostLockPath(host))) {
		return &refusal{
			msg:  fmt.Sprintf("%s is a link to its own lock %s; nothing was changed", escapeControl(host), escapeControl(real)),
			kind: ErrOwnLock,
		}
	}
	if isImportLock(real) {
		return &refusal{
			msg:  fmt.Sprintf("%s is a link to a sibling import lock %s; nothing was changed", escapeControl(host), escapeControl(real)),
			kind: ErrOwnLock,
		}
	}
	inGit, err := inGitDir(dir, real)
	if err != nil {
		return unverifiable(err)
	}
	if inGit {
		return &refusal{
			msg:  fmt.Sprintf("%s resolves into git data: %s; nothing was changed", escapeControl(host), escapeControl(real)),
			kind: ErrGitData,
		}
	}
	switch fi, err := os.Stat(real); {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return unverifiable(err)
	case !fi.Mode().IsRegular():
		return &refusal{
			msg:  fmt.Sprintf("%s resolves to a non-regular file (%s): %s; nothing was changed", escapeControl(host), fi.Mode().Type(), escapeControl(real)),
			kind: ErrNotRegular,
		}
	}
	return nil
}

// refusal is a link refusal with its own message. It matches ErrLinkEscapes
// (every refusal is one, for callers that test that) and its specific kind.
type refusal struct {
	msg   string
	kind  error
	cause error
}

func (r *refusal) Error() string { return r.msg }
func (r *refusal) Unwrap() error { return r.cause }
func (r *refusal) Is(t error) bool {
	return t == ErrLinkEscapes || t == r.kind
}

// inGitDir reports whether real is inside any git data between it and dir. A
// link into .git/hooks or .git/config would make an import edit run code or
// change repository policy. For every ancestor of real up to dir it refuses
// when (a) a component is ".git" in any letter case, (b) the ancestor is the
// same inode as the git dir or common dir git reports for dir, or (c) the
// ancestor looks like a git dir (HEAD, objects/ and refs/), which covers a
// nested repository's or submodule's data and a bare repository in the tree.
// (b) is by inode as defense in depth for a filesystem on which (a) and (c)
// miss (a case-insensitive name git itself reports, a layout that hides the
// shape). No test here exercises (b) alone: on Linux, (a) or (c) refuses every
// reachable git dir first. It fails closed: when git or the filesystem
// cannot answer, it returns the cause as an error and the caller refuses. A
// directory that is not a repository has no git dir to report, and only (a)
// and (c) apply.
func inGitDir(dir, real string) (bool, error) {
	var guarded []os.FileInfo
	// One query per path: a path may hold a newline or edge spaces, so the
	// output is never split or trimmed, only its one trailing newline removed.
	for _, flag := range []string{"--git-dir", "--git-common-dir"} {
		out, err := gitenv.Run(gitenv.Spec{
			Git: "git", Dir: dir, Env: gitenv.Parsed(),
			Args: []string{"rev-parse", "--path-format=absolute", flag},
		})
		if err != nil {
			if notARepo(err) {
				break
			}
			return false, fmt.Errorf("git could not report its directories: %w", err)
		}
		fi, err := os.Stat(strings.TrimSuffix(string(out), "\n"))
		if err != nil {
			return false, fmt.Errorf("git reported a git directory that cannot be examined: %w", err)
		}
		guarded = append(guarded, fi)
	}
	for p := real; ; p = filepath.Dir(p) {
		if strings.EqualFold(filepath.Base(p), ".git") || looksLikeGitDir(p) {
			return true, nil
		}
		fi, err := os.Stat(p)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			// an absent target (or a not yet created ancestor) is no git data
		case err != nil:
			return false, err
		default:
			for _, g := range guarded {
				if os.SameFile(fi, g) {
					return true, nil
				}
			}
		}
		if filepath.Dir(p) == p || p == dir {
			return false, nil
		}
	}
}

// notARepo reports whether git's failure was "not a git repository".
func notARepo(err error) bool {
	var ee *exec.ExitError
	return errors.As(err, &ee) && gitenv.IsNotARepo(string(ee.Stderr))
}

// looksLikeGitDir reports whether p is a directory holding HEAD, objects/ and
// refs/, which is what git requires of a git directory.
func looksLikeGitDir(p string) bool {
	if fi, err := os.Stat(filepath.Join(p, "HEAD")); err != nil || !fi.Mode().IsRegular() {
		return false
	}
	for _, d := range []string{"objects", "refs"} {
		if fi, err := os.Stat(filepath.Join(p, d)); err != nil || !fi.IsDir() {
			return false
		}
	}
	return true
}

// escapeControl quotes control characters so a hostile file name cannot forge
// terminal output.
func escapeControl(s string) string {
	q := strconv.QuoteToASCII(s)
	return q[1 : len(q)-1]
}

// readIfExists returns the file's bytes, or nil when it does not exist.
func readIfExists(real string) ([]byte, error) {
	data, err := os.ReadFile(real)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("reading %s: %w", escapeControl(real), plainErr(err))
	}
	return data, nil
}

func lockPathFor(host string) (string, error) {
	abs, err := filepath.Abs(host)
	if err != nil {
		return "", fmt.Errorf("resolving path %s: %w", escapeControl(host), plainErr(err))
	}
	return layout.HostLockPath(abs), nil
}

// WithLock runs fn while holding the mandated sibling lock of host, for a
// caller (rollback) that must edit a host file under the same exclusion.
// fn does not run when the lock cannot be taken.
func WithLock(host string, fn func() error) error { return withLock(host, fn) }

// ErrLockBusy reports that the sibling lock stayed held by another process until
// the context ended.
var ErrLockBusy = errors.New("lock is held by another process")

// WithLockContext is WithLock that gives up when ctx ends: it tries the lock
// every 10ms and returns an error wrapping ErrLockBusy at the deadline, without
// running fn. A context that can never end waits for the lock as WithLock does.
func WithLockContext(ctx context.Context, host string, fn func() error) error {
	if ctx.Done() == nil {
		return withLock(host, fn)
	}
	lockPath, err := lockPathFor(host)
	if err != nil {
		return err
	}
	f, err := openLock(lockPath)
	if err != nil {
		return fmt.Errorf("opening lock %s: %w", lockPath, err)
	}
	defer func() { _ = f.Close() }()
	for {
		held, err := tryflock(f)
		if err != nil {
			return fmt.Errorf("locking %s: %w", lockPath, err)
		}
		if held {
			break
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("locking %s: %w", lockPath, errors.Join(ErrLockBusy, ctx.Err()))
		case <-time.After(10 * time.Millisecond):
		}
	}
	defer func() { _ = funlock(f) }()
	return fn()
}

// withLock runs fn while holding the sibling lock of the host path as written.
func withLock(host string, fn func() error) error {
	lockPath, err := lockPathFor(host)
	if err != nil {
		return err
	}
	f, err := openLock(lockPath)
	if err != nil {
		return fmt.Errorf("opening lock %s: %w", lockPath, err)
	}
	defer func() { _ = f.Close() }()
	if err := flock(f); err != nil {
		return fmt.Errorf("locking %s: %w", lockPath, err)
	}
	defer func() { _ = funlock(f) }()
	if afterLock != nil {
		afterLock()
	}
	return fn()
}

// afterLock is a test seam, called once the lock is held, to stage a change
// between the early link check and the write.
var afterLock func()

// beforeInstall is a test seam, called just before the staged file is renamed
// into place, to change the target's directory after it was checked.
var beforeInstall func()

// recheck resolves path again under the lock and refuses when it no longer
// names the file that was checked before the lock was taken.
func recheck(path, real string) (string, error) {
	now, _, err := resolveTarget(path)
	if err != nil {
		return "", err
	}
	if now != real {
		return "", fmt.Errorf("%s changed from %s to %s while it was being locked; nothing was changed", path, escapeControl(real), escapeControl(now))
	}
	phys, err := filepath.EvalSymlinks(filepath.Dir(real))
	if err != nil {
		return "", fmt.Errorf("resolving directory of %s: %w", escapeControl(real), plainErr(err))
	}
	return phys, nil
}

// sameDirectory fails when the directory real sits in no longer resolves to
// phys, the physical directory the guide's containment was checked against: a
// parent swapped for a link would carry the install out of the checkout.
func sameDirectory(real, phys string) error {
	now, err := filepath.EvalSymlinks(filepath.Dir(real))
	if err != nil {
		return fmt.Errorf("resolving directory of %s: %w", escapeControl(real), plainErr(err))
	}
	if now != phys {
		return fmt.Errorf("the directory of %s changed from %s to %s during the edit: %w", escapeControl(real), escapeControl(phys), escapeControl(now), ErrLinkEscapes)
	}
	return nil
}

// createTemp uses shared-local repository staging when a policy is supplied,
// otherwise the existing global caller's adjacent staging. Its name comes from
// logical, the path the caller asked to
// write, not from real: when CLAUDE.md is a link to AGENTS.md the file is still
// classified as CLAUDE.md's staging file (DES-079).
func createTemp(real, logical string, policies ...layout.Policy) (*os.File, error) {
	if len(policies) > 0 {
		return layout.CreateLocalTemp(policies[0], filepath.Base(logical), "")
	}
	return os.CreateTemp(filepath.Dir(real), layout.DotTempPattern(filepath.Base(logical)))
}

// writeAtomic writes data to a unique temp file, then
// renames it over real. The rename is atomic on POSIX, so no reader ever
// sees a torn file. Cross-device rename is a pre-commit error, never a reason
// to fall back beside the host. logical is the caller's path; see createTemp.
func writeAtomic(real, logical string, data []byte, mode os.FileMode, phys string, policies ...layout.Policy) error {
	tmp, err := createTemp(real, logical, policies...)
	if err != nil {
		return fmt.Errorf("creating staging file for %s: %w", logical, err)
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("writing %s: %w", name, err)
	}
	if len(policies) > 0 {
		if err := tmp.Chmod(mode); err != nil {
			_ = tmp.Close()
			return fmt.Errorf("setting mode on %s: %w", name, err)
		}
		if err := syncHostFile(tmp); err != nil {
			return fmt.Errorf("syncing %s: %w", name, errors.Join(err, tmp.Close()))
		}
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("closing %s: %w", name, err)
	}
	if len(policies) == 0 {
		if err := os.Chmod(name, mode); err != nil {
			return fmt.Errorf("setting mode on %s: %w", name, err)
		}
	}
	if beforeInstall != nil {
		beforeInstall()
	}
	if err := sameDirectory(real, phys); err != nil {
		return fmt.Errorf("%w; nothing was installed", err)
	}
	if err := os.Rename(name, real); err != nil {
		return fmt.Errorf("renaming %s to %s: %w", name, real, err)
	}
	if afterRename != nil {
		afterRename()
	}
	if err := sameDirectory(real, phys); err != nil {
		return &UnverifiedInstallError{Path: real, Err: err}
	}
	if len(policies) > 0 {
		if err := syncHostDestination(policies[0], real); err != nil {
			return &layout.InstallDurabilityError{Path: real, Err: err}
		}
	}
	return nil
}

var syncHostFile = (*os.File).Sync
var syncHostDestination = layout.SyncRepositoryDestination

// Matching bytes do not prove that an earlier rename's directory sync completed.
// Confirm under the same host lock, without rewriting the file. A missing host
// has no installed replacement to confirm and remains Deregister's no-op.
func confirmUnchangedHost(real string, policies ...layout.Policy) error {
	if len(policies) == 0 {
		return nil
	}
	if _, err := os.Stat(real); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("stat %s: %w", real, err)
	}
	if err := syncHostDestination(policies[0], real); err != nil {
		return &layout.InstallDurabilityError{Path: real, Err: err}
	}
	return nil
}

// matchIndices returns the indices, into splitKeepEnds(data), of the lines
// that equal line net of their terminator and sit at the markdown top level
// (not inside a fenced or indented code block).
func matchIndices(data []byte, line string) []int {
	lines := textscan.SplitKeepEnds(data)
	top, _ := scanTopLevel(lines)
	var out []int
	for i, raw := range lines {
		// Tolerate trailing whitespace on the host line: a hand-edited import
		// with trailing spaces/tabs must still match, or enable appends a
		// duplicate beside it (audit AC4) and disable leaves an ill-formed
		// line behind (AC6). The written line stays exactly canonical.
		if top[i] && strings.TrimRight(textscan.StripTerminator(raw), " \t") == line {
			out = append(out, i)
		}
	}
	return out
}

// scanTopLevel flags each line true when it sits at the markdown top level,
// and reports whether the document ends inside a fence that never closes.
// Fences are balanced pairs (§2.4): a run of N backticks or tildes opens a
// block that only a later same-marker run of at least N, with nothing but
// whitespace after it, closes; blocks never nest. Delimiter lines are never
// top level. An unclosed opener runs to EOF, as in Claude Code's lexer, so
// every line after it is fenced.
func scanTopLevel(lines []string) (top []bool, open bool) {
	top = make([]bool, len(lines))
	var marker byte
	var run int
	for i, raw := range lines {
		content := textscan.StripTerminator(raw)
		m, n, info, ok := parseFence(content)
		switch {
		case open:
			if ok && m == marker && n >= run && strings.Trim(info, " ") == "" {
				open = false
			}
		case ok:
			open, marker, run = true, m, n
		default:
			top[i] = !isIndentedCode(content)
		}
	}
	return top, open
}

// parseFence reports whether content is a fence delimiter and returns its
// marker, run length, and the text after the run. After at most three leading
// spaces (and no tab) it begins with three or more backticks or tildes. Per
// tool-enable-disable §2.4, a line indented with a tab or four or more spaces
// is an INDENTED CODE line, not a fence. A backtick fence's info string cannot
// contain a backtick (CommonMark), so a line such as ```x``` is an inline code
// span, not a fence.
func parseFence(content string) (marker byte, run int, info string, ok bool) {
	spaces := 0
	for spaces < len(content) && content[spaces] == ' ' {
		spaces++
	}
	if spaces > 3 {
		return 0, 0, "", false // four or more leading spaces: indented code
	}
	t := content[spaces:]
	if t == "" || (t[0] != '`' && t[0] != '~') {
		return 0, 0, "", false // includes a tab in the indent: indented code
	}
	marker = t[0]
	for run < len(t) && t[run] == marker {
		run++
	}
	info = t[run:]
	if run < 3 || (marker == '`' && strings.ContainsRune(info, '`')) {
		return 0, 0, "", false
	}
	return marker, run, info, true
}

// endsWithTerminator reports whether data's last byte is a line terminator.
func endsWithTerminator(data []byte) bool {
	if len(data) == 0 {
		return false
	}
	last := data[len(data)-1]
	return last == '\n' || last == '\r'
}

// isFence reports whether content is a fence delimiter (see parseFence).
func isFence(content string) bool {
	_, _, _, ok := parseFence(content)
	return ok
}

// isIndentedCode reports whether content begins an indented code block: it
// starts with a tab or four or more spaces.
func isIndentedCode(content string) bool {
	return strings.HasPrefix(content, "\t") || strings.HasPrefix(content, "    ")
}

// ErrLinkLoop marks a host link chain that returns to a link it already passed.
var ErrLinkLoop = errors.New("is a link that loops back on itself")

// maxLinkHops bounds the chain followed from a host link.
const maxLinkHops = 40

// followHostLink resolves host the way the kernel does: one component at a
// time, following each link as it is met, so a `..` after a link to a
// directory means the parent of that directory and not of the link. It never
// cleans an unresolved path. A missing last element is returned as it is (a
// link to a file not created yet, which TED-15 writes); a missing directory on
// the way is refused. Every name in an error is escaped.
func followHostLink(host string) (string, error) {
	vol := filepath.VolumeName(host)
	root := vol + string(filepath.Separator)
	rest := splitPath(host[len(vol):])
	cur := root
	hops := 0
	for len(rest) > 0 {
		comp := rest[0]
		rest = rest[1:]
		switch comp {
		case "", ".":
			continue
		case "..":
			if cur != root {
				cur = filepath.Dir(cur)
			}
			continue
		}
		next := filepath.Join(cur, comp)
		li, err := os.Lstat(next)
		if os.IsNotExist(err) {
			if len(rest) == 0 {
				return next, nil
			}
			return "", fmt.Errorf("resolving %s: directory %s does not exist; nothing was changed", escapeControl(host), escapeControl(next))
		}
		if err != nil {
			return "", fmt.Errorf("stat %s: %w", escapeControl(next), plainErr(err))
		}
		if li.Mode()&os.ModeSymlink == 0 {
			if len(rest) > 0 && !li.IsDir() {
				return "", fmt.Errorf("%s: %s: %w; nothing was changed", escapeControl(host), escapeControl(next), syscall.ENOTDIR)
			}
			cur = next
			continue
		}
		if hops++; hops > maxLinkHops {
			return "", fmt.Errorf("%s %w: more than %d links; nothing was changed", escapeControl(host), ErrLinkLoop, maxLinkHops)
		}
		target, err := os.Readlink(next)
		if err != nil {
			return "", fmt.Errorf("reading link %s: %w", escapeControl(next), plainErr(err))
		}
		if volumeEscapes(vol, target, filepath.VolumeName) {
			return "", &refusal{
				msg:  fmt.Sprintf("%s links to %s on another volume than the checkout; nothing was changed", escapeControl(host), escapeControl(target)),
				kind: ErrLinkEscapes,
			}
		}
		if filepath.IsAbs(target) || strings.HasPrefix(target, string(filepath.Separator)) {
			cur = root
			target = target[len(filepath.VolumeName(target)):]
		}
		rest = append(splitPath(target), rest...)
	}
	return cur, nil
}

// volumeEscapes reports whether target names a volume other than hostVol. It
// takes the volume-name function as a parameter so a test can pass Windows
// rules on any OS. Volumes compare without regard to case, as Windows does.
func volumeEscapes(hostVol, target string, volumeName func(string) string) bool {
	tv := volumeName(target)
	return tv != "" && !strings.EqualFold(tv, hostVol)
}

func splitPath(p string) []string {
	return strings.Split(filepath.ToSlash(p), "/")
}

// plainErr strips the path a *fs.PathError carries, so a message that names the
// path names it escaped.
func plainErr(err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
}

// ResolveHost returns the file Register and Deregister would edit for the host
// at path: the final target of a link, which may not exist yet. It applies the
// same containment refusals.
func ResolveHost(path string) (string, error) {
	real, _, err := resolveTarget(path)
	return real, err
}

// isImportLock reports whether path names a sibling import lock of some host
// (layout.HostLockPath's shape). Replacing one leaves its holder on the old
// inode while later writers lock a new one.
func isImportLock(path string) bool {
	base := filepath.Base(path)
	return strings.HasPrefix(base, ".") && strings.HasSuffix(base, ".punt-import.lock")
}

// withTargetLocks runs fn under the sibling lock of the host as written (the
// name TED-15 mandates) and, when the host is a link, under the sibling lock
// of the file it resolves to as well, so a writer that edits that file by its
// own name excludes this one. The two are taken in path order, so two hosts
// that link to each other's targets cannot deadlock.
func withTargetLocks(host, real string, fn func() error) error {
	a, err := lockPathFor(host)
	if err != nil {
		return err
	}
	b := layout.HostLockPath(real)
	if sameLockFile(a, b) {
		return withLock(host, fn)
	}
	first, second := host, real
	if b < a {
		first, second = real, host
	}
	return withLock(first, func() error { return withLock(second, fn) })
}

// sameLockFile reports whether two lock paths name one file, whatever links
// their directories pass through. flock on two descriptors of one file would
// block the process on itself.
func sameLockFile(a, b string) bool {
	if a == b {
		return true
	}
	da, errA := filepath.EvalSymlinks(filepath.Dir(a))
	db, errB := filepath.EvalSymlinks(filepath.Dir(b))
	return errA == nil && errB == nil && da == db && filepath.Base(a) == filepath.Base(b)
}

// WithTargetLocks runs fn under the sibling locks a write to real through the
// host takes: the host's, and the target's when it differs. Rollback uses it
// so it excludes the same writers the edit did.
func WithTargetLocks(host, real string, fn func() error) error {
	return withTargetLocks(host, real, fn)
}

// afterRename is a test seam that runs between the rename and the check that
// the directory is still the one that was verified.
var afterRename func()

// UnverifiedInstallError means the rename returned success but the directory was
// not the verified one afterwards: the file was installed, and where it landed
// is unknown. The edit counts as applied (FileEdit.Unverified), so a rollback
// reports it instead of forgetting it.
type UnverifiedInstallError struct {
	Path string
	Err  error
}

func (e *UnverifiedInstallError) Error() string {
	return fmt.Sprintf("%v; the install of %s may have landed elsewhere", e.Err, e.Path)
}

func (e *UnverifiedInstallError) Unwrap() error { return e.Err }
