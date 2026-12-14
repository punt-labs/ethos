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
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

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
	policies := repositoryPolicies(opts)
	real, mode, err := resolveTarget(path)
	if err != nil {
		return false, err
	}
	wrote := false
	err = withLock(real, func() error {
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
		if err := writeAtomic(real, path, out, mode, policies...); err != nil {
			var applied *layout.InstallDurabilityError
			wrote = errors.As(err, &applied)
			return err
		}
		wrote = true
		return nil
	}, policies...)
	return wrote, err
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
	policies := repositoryPolicies(opts)
	real, mode, err := resolveTarget(path)
	if err != nil {
		return false, err
	}
	wrote := false
	err = withLock(real, func() error {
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
		if err := writeAtomic(real, path, out, mode, policies...); err != nil {
			var applied *layout.InstallDurabilityError
			wrote = errors.As(err, &applied)
			return err
		}
		wrote = true
		return nil
	}, policies...)
	return wrote, err
}

// resolveTarget returns the real path to operate on (following one symlink
// so a dotfile-manager link survives the rename), the mode to preserve
// (0644 for a new file), and any resolution error.
func resolveTarget(path string) (string, os.FileMode, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", 0, fmt.Errorf("resolving path %s: %w", path, err)
	}
	li, err := os.Lstat(abs)
	if err != nil {
		if os.IsNotExist(err) {
			return abs, 0o644, nil
		}
		return "", 0, fmt.Errorf("stat %s: %w", abs, err)
	}
	if li.Mode()&os.ModeSymlink != 0 {
		real, err := filepath.EvalSymlinks(abs)
		if err != nil {
			return "", 0, fmt.Errorf("resolving symlink %s: %w", abs, err)
		}
		if err := contained(abs, real); err != nil {
			return "", 0, err
		}
		fi, err := os.Stat(real)
		if err != nil {
			return "", 0, fmt.Errorf("stat symlink target %s: %w", real, err)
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
		return fmt.Errorf("resolving directory of %s: %w", host, err)
	}
	rel, err := filepath.Rel(dir, real)
	if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) &&
		!inGitDir(dir, real) && regularOrAbsent(real) {
		return nil
	}
	return fmt.Errorf("%s %w: %s; nothing was changed", host, ErrLinkEscapes, escapeControl(real))
}

// regularOrAbsent is false for a target that exists and is not a regular file.
func regularOrAbsent(real string) bool {
	fi, err := os.Stat(real)
	return err != nil || fi.Mode().IsRegular()
}

// inGitDir reports whether real is inside any git data between it and dir. A
// link into .git/hooks or .git/config would make an import edit run code or
// change repository policy. For every ancestor of real up to dir it refuses
// when (a) a component is ".git" in any letter case, (b) the ancestor is the
// same inode as the git dir or common dir git reports for dir, or (c) the
// ancestor looks like a git dir (HEAD, objects/ and refs/), which covers a
// nested repository's or submodule's data and a bare repository in the tree.
// (b) is by inode so a case-insensitive filesystem or a second name cannot
// slip past a name comparison. It fails closed: when git cannot say where its
// directories are, the answer is yes. A directory that is not a repository
// has none to report, and only (a) and (c) apply.
func inGitDir(dir, real string) bool {
	var guarded []os.FileInfo
	out, err := gitenv.Run(gitenv.Spec{
		Git: "git", Dir: dir, Env: gitenv.Parsed(),
		Args: []string{"rev-parse", "--path-format=absolute", "--git-dir", "--git-common-dir"},
	})
	switch {
	case err == nil:
		for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			fi, err := os.Stat(strings.TrimSpace(line))
			if err != nil {
				return true
			}
			guarded = append(guarded, fi)
		}
	case !notARepo(err):
		return true
	}
	for p := real; ; p = filepath.Dir(p) {
		if strings.EqualFold(filepath.Base(p), ".git") || looksLikeGitDir(p) {
			return true
		}
		if fi, err := os.Stat(p); err == nil {
			for _, g := range guarded {
				if os.SameFile(fi, g) {
					return true
				}
			}
		}
		if filepath.Dir(p) == p || p == dir {
			return false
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
		return nil, fmt.Errorf("reading %s: %w", real, err)
	}
	return data, nil
}

// lockPathFor returns a domain-qualified shared-local repository lock when a
// policy is supplied. Otherwise it preserves the global caller's per-user file
// named by SHA-256 of the target, under ~/.punt-labs/ethos/locks/.
//
// It is deliberately NOT under os.TempDir() (this org sets TMPDIR per-repo via
// direnv, so a temp-dir lock would put a direnv-shell writer and an env-less
// writer — a hook, a daemon — on different lock files for the same target, a
// lost update) and NOT a sibling in the work tree (that litters the repo with
// an untracked .CLAUDE.md.lock that survives disable). Keying on the resolved
// target alone makes it deterministic across TMPDIR, direnv, and callers,
// env-independent, and leaves zero work-tree litter.
//
// Scope: same-user exclusion. Two different users sharing one checkout are out
// of scope — they already collide on file permissions and are not a case §2.4
// targets.
func lockPathFor(real string, policies ...layout.Policy) (string, error) {
	if len(policies) > 0 {
		return policies[0].LockPath("claudemd", real)
	}
	globalRoot, err := layout.MachineRoot()
	if err != nil {
		return "", fmt.Errorf("resolving home dir for the lock: %w", err)
	}
	sum := sha256.Sum256([]byte(real))
	dir := filepath.Join(globalRoot, "locks")
	return filepath.Join(dir, hex.EncodeToString(sum[:])+".lock"), nil
}

// withLock runs fn while holding the repository-local or per-user lock for
// real. Cooperating Register/Deregister calls coordinate independently of
// TMPDIR. Repository callers must supply the same shared-store policy.
func withLock(real string, fn func() error, policies ...layout.Policy) error {
	lockPath, err := lockPathFor(real, policies...)
	if err != nil {
		return err
	}
	var dirErr error
	if len(policies) > 0 {
		dirErr = layout.EnsureLocalDir(policies[0], filepath.Dir(lockPath))
	} else {
		dirErr = os.MkdirAll(filepath.Dir(lockPath), 0o700)
	}
	if err := dirErr; err != nil {
		return fmt.Errorf("creating lock dir %s: %w", filepath.Dir(lockPath), err)
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return fmt.Errorf("opening lock %s: %w", lockPath, err)
	}
	defer func() { _ = f.Close() }()
	if err := flock(f); err != nil {
		return fmt.Errorf("locking %s: %w", lockPath, err)
	}
	defer func() { _ = funlock(f) }()
	return fn()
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
func writeAtomic(real, logical string, data []byte, mode os.FileMode, policies ...layout.Policy) error {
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
	if err := os.Rename(name, real); err != nil {
		return fmt.Errorf("renaming %s to %s: %w", name, real, err)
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
