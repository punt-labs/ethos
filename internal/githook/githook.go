// Package githook chains a marker-delimited section carrying an ethos hook
// script into a repo's git hook, coexisting with any host hook already
// there, and unchains it again. It ports every protection the v4.1.1
// install.sh shell installer carried — marker sections, positional line-2
// standalone identification, non-shell skip-and-warn, unterminated-marker
// abort, symlink-target resolution, temp-fail-loud, host-status
// preservation, and the exit/exec tail warning — into Go, and adds the
// Unchain inverse the shell never had.
//
// Marker scanning is heredoc-aware (internal/textscan): a marker-shaped line
// inside a here-document body is host-owned text, never a real section
// boundary, so Chain/Unchain never delete host data that merely looks like a
// marker. As defense in depth, stripSection refuses to remove a region whose
// line after BEGIN does not carry the ethos ident fingerprint.
package githook

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/punt-labs/ethos/v4/internal/layout"
	"github.com/punt-labs/ethos/v4/internal/textscan"
)

// ErrSectionTruncated indicates a BEGIN marker was found with no matching
// END — a hand-truncated section. stripSection, InstalledSection, Chain,
// and Unchain all refuse to touch such data rather than guess where the
// section ends.
var ErrSectionTruncated = errors.New("section has a BEGIN marker with no matching END")

// ErrSectionNotEthosOwned indicates a BEGIN marker was found but the line
// immediately after it does not carry the ident fingerprint. The region is
// not an ethos-written section, so stripSection refuses to remove it and
// InstalledSection refuses to report it as installed.
var ErrSectionNotEthosOwned = errors.New("section does not carry the ethos fingerprint")

// ErrSectionDuplicated indicates data carries more than one real
// BEGIN...END section for the same tag — not reachable through normal
// Chain use, which always strips every existing section before appending
// a fresh one, but reachable by hand-editing the hook file. InstalledSection
// refuses to silently pick one of the duplicates over the other.
var ErrSectionDuplicated = errors.New("multiple sections found for the same tag")

// Result reports the outcome of a Chain or Unchain call.
type Result struct {
	// Path is the file operated on — the symlink target when the hook was a
	// symlink, the hook path otherwise.
	Path string
	// Action is one of: installed, chained, refreshed, already, skipped-non-shell
	// (Chain); removed, reduced, noop, absent (Unchain).
	// A write action is also retained with *layout.InstallDurabilityError:
	// the edit already applied, but crash durability is unconfirmed.
	Action string
	// Warnings holds advisory messages (symlink redirection, non-shell host,
	// unconditional exit/exec tail).
	Warnings []string
	// Wrote and WroteMode are the bytes and permission bits this call installed,
	// as it wrote them: a caller records them instead of reading the file back.
	// Gone is set when the call removed the hook.
	Wrote     []byte
	WroteMode os.FileMode
	Gone      bool
}

// Chain installs the marker section carrying src into the hook at destPath.
//
//   - no hook present: write the standalone marker form (shebang + section)
//   - our section present: strip and re-append in place (idempotent upgrade)
//   - our pre-marker standalone (ident on line 2, no markers): replace with
//     the marker form
//   - a foreign or hybrid shell hook: append our section, preserving the host
//   - a non-shell host: leave it untouched with a warning
//
// tag is the marker tag (e.g. "ETHOS DES-058 SEAL"); ident is the header
// line that positively identifies our own section — both our pre-marker
// standalone (on line 2) and, immediately after BEGIN, the fingerprint that
// guards stripSection. src is the hook script; its shebang is dropped when
// emitted inside a section.
func Chain(destPath string, src []byte, tag, ident string, opts ...Option) (Result, error) {
	policies := repositoryPolicies(opts)
	res := Result{Path: destPath}

	target, warns, err := resolveHookSymlink(destPath)
	if err != nil {
		return res, err
	}
	res.Warnings = append(res.Warnings, warns...)
	destPath = target
	res.Path = target

	data, err := os.ReadFile(destPath)
	if err != nil {
		if os.IsNotExist(err) {
			res.Action = "installed"
			if err := writeExecNoting(&res, destPath, markerForm(tag, src), policies...); err != nil {
				return hookWriteFailure(res, err)
			}
			return res, nil
		}
		return res, fmt.Errorf("reading %s: %w", destPath, err)
	}

	// A host ending inside an unterminated heredoc is malformed: its trailing
	// lines — including our own append point — are masked opaque, so any edit
	// would be blind. Refuse rather than guess (parity with claudemd's open
	// fence).
	if textscan.HeredocOpenAtEOF(data) {
		return res, fmt.Errorf("%s ends inside an unterminated here-document — left unchanged", destPath)
	}

	hadMarker := hasBegin(data, tag)
	if !hadMarker && isOurStandalone(data, ident) {
		res.Action = "refreshed"
		if err := writeExecNoting(&res, destPath, markerForm(tag, src), policies...); err != nil {
			return hookWriteFailure(res, err)
		}
		return res, nil
	}

	// Only chain into a shell host. git runs a mixed file with the host's
	// interpreter, so appending a POSIX-sh section to a Python/Node/binary
	// hook would break the host and never run the section. Leaving it
	// untouched is better; doctor then FAILs on the missing seal.
	if !textscan.IsShellHook(data) {
		res.Warnings = append(res.Warnings, fmt.Sprintf(
			"%s has a non-shell shebang — leaving it untouched; the ethos section was not chained in", destPath))
		res.Action = "skipped-non-shell"
		return res, nil
	}

	// A BEGIN with no matching END is a hand-truncated section; stripping it
	// would delete everything after BEGIN. Abort and let the operator fix it.
	if hasBegin(data, tag) && !hasEnd(data, tag) {
		return res, fmt.Errorf(
			"%s has a %q BEGIN marker with no matching END — refusing to edit a truncated hook; left unchanged", destPath, tag)
	}

	stripped, err := stripSection(data, tag, ident)
	if err != nil {
		return res, fmt.Errorf("%s: %w", destPath, err)
	}
	if w := warnTail(lastEffectiveLine(stripped)); w != "" {
		res.Warnings = append(res.Warnings, destPath+" "+w)
	}

	// Match the host's EOL for the appended section so a CRLF host does not
	// gain LF-only lines (reviewer N1).
	eol := textscan.DetectEOL(stripped)
	section := ExpectedSection(tag, src)
	if !bytes.Equal(eol, []byte("\n")) {
		section = bytes.ReplaceAll(section, []byte("\n"), eol)
	}

	out := make([]byte, 0, len(stripped)+len(section)+len(eol))
	out = append(out, stripped...)
	if len(out) > 0 && !endsWithTerminator(out) {
		out = append(out, eol...)
	}
	out = append(out, section...)
	switch {
	case hadMarker && bytes.Equal(out, data) && isExecutable(destPath):
		// Nothing to change: leave the file, and its mtime, alone (TED-9).
		res.Action = "already"
		return res, confirmHookInstall(destPath, policies...)
	case hadMarker:
		res.Action = "refreshed"
	default:
		res.Action = "chained"
	}
	if err := writeExecNoting(&res, destPath, out, policies...); err != nil {
		return hookWriteFailure(res, err)
	}
	return res, nil
}

// Unchain removes our tag's marker section from the hook at destPath. If
// stripping leaves only our standalone (a shebang and nothing else) the file
// is removed; a hook with remaining host content is kept, reduced. A hook
// without our section, or no hook at all, is a no-op. ident is the fingerprint
// stripSection verifies before removing the region. This is the inverse of
// Chain. A repository no-op on an existing hook confirms directory durability
// without rewriting; an unconfirmed earlier reduction returns action noop and
// *layout.InstallDurabilityError rather than claiming another edit.
func Unchain(destPath, tag, ident string, opts ...Option) (Result, error) {
	policies := repositoryPolicies(opts)
	res := Result{Path: destPath}

	target, _, err := resolveHookSymlink(destPath)
	if err != nil {
		return res, err
	}
	destPath = target
	res.Path = target

	// A FIFO, socket or device holds no hook of ours, and reading a FIFO with
	// no writer blocks forever: leave it alone without opening it.
	if info, serr := os.Stat(destPath); serr == nil && !info.Mode().IsRegular() {
		res.Action = "noop"
		return res, nil
	}

	data, err := os.ReadFile(destPath)
	if err != nil {
		if os.IsNotExist(err) {
			res.Action = "absent"
			return res, nil
		}
		return res, fmt.Errorf("reading %s: %w", destPath, err)
	}

	// Refuse a host ending inside an unterminated heredoc: our section could
	// be masked opaque, so "noop" would be a lie and a strip would be blind.
	if textscan.HeredocOpenAtEOF(data) {
		return res, fmt.Errorf("%s ends inside an unterminated here-document — left unchanged", destPath)
	}

	if !hasBegin(data, tag) {
		res.Action = "noop"
		return res, confirmHookInstall(destPath, policies...)
	}
	if !hasEnd(data, tag) {
		return res, fmt.Errorf(
			"%s has a %q BEGIN marker with no matching END — refusing to edit a truncated hook; left unchanged", destPath, tag)
	}

	stripped, err := stripSection(data, tag, ident)
	if err != nil {
		return res, fmt.Errorf("%s: %w", destPath, err)
	}
	if isBareShebang(stripped) {
		if err := os.Remove(destPath); err != nil {
			return res, fmt.Errorf("removing %s: %w", destPath, err)
		}
		res.Action = "removed"
		res.Gone = true
		return res, nil
	}
	res.Action = "reduced"
	if err := writeExecNoting(&res, destPath, stripped, policies...); err != nil {
		return hookWriteFailure(res, err)
	}
	return res, nil
}

// Only post-install durability failures retain the action: the bytes already
// changed, even though the operation returned an error. Pre-install errors keep
// the historical empty action.
func hookWriteFailure(res Result, err error) (Result, error) {
	var applied *layout.InstallDurabilityError
	if !errors.As(err, &applied) {
		res.Action = ""
	}
	return res, err
}

// resolveHookSymlink follows one level of symlink so a rename does not
// flatten a dotfile-manager link. It returns the path to operate on and any
// warning about the redirection. A non-symlink path is returned unchanged.
func resolveHookSymlink(destPath string) (string, []string, error) {
	fi, err := os.Lstat(destPath)
	if err != nil || fi.Mode()&os.ModeSymlink == 0 {
		return destPath, nil, nil
	}
	target, err := os.Readlink(destPath)
	if err != nil {
		return destPath, nil, fmt.Errorf("resolving symlink %s: %w", destPath, err)
	}
	if target == "" {
		return destPath, nil, fmt.Errorf("empty symlink target for %s", destPath)
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(destPath), target)
	}
	warn := fmt.Sprintf("%s is a symlink — updating its target %s instead", destPath, target)
	return target, []string{warn}, nil
}

// markerForm returns a fresh hook: a shebang plus the marker-delimited
// section. Every state Chain creates is marker-managed, so a re-run always
// resolves through the marker branch.
func markerForm(tag string, src []byte) []byte {
	var b bytes.Buffer
	b.WriteString("#!/bin/sh\n")
	b.Write(ExpectedSection(tag, src))
	return b.Bytes()
}

// ExpectedSection returns the exact bytes Chain would write for tag's
// section from src today: the marker lines plus src with its shebang
// stripped. Exported so a caller other than Chain (doctor's currency check)
// can compute the canonical section without a second implementation of the
// same transform.
func ExpectedSection(tag string, src []byte) []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, "# --- BEGIN %s ---\n", tag)
	b.Write(stripShebang(src))
	fmt.Fprintf(&b, "# --- END %s ---\n", tag)
	return b.Bytes()
}

// stripShebang drops a leading "#!" line from src.
func stripShebang(src []byte) []byte {
	if !bytes.HasPrefix(src, []byte("#!")) {
		return src
	}
	if i := bytes.IndexByte(src, '\n'); i >= 0 {
		return src[i+1:]
	}
	return nil
}

// stripSection removes the lines from a real BEGIN-tag marker to its matching
// END-tag marker, inclusive, preserving every other byte. "Real" excludes any
// marker-shaped line inside a heredoc body (host-owned text). A versioned
// marker (e.g. "ETHOS DES-058 SEAL v4.1.0") matches by prefix, so an interim
// versioned section is replaced.
//
// Defense in depth: before removing a region it verifies the line immediately
// after BEGIN carries the ethos ident fingerprint. A region that does not is
// not an ethos-written section — stripSection refuses with a named error
// rather than delete host data, so even a scanner gap degrades to a loud
// refusal instead of silent deletion.
func stripSection(data []byte, tag, ident string) ([]byte, error) {
	lines := textscan.SplitKeepEnds(data)
	ranges, err := sectionRanges(data, tag, ident)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, len(data))
	skip := make([]bool, len(lines))
	for _, r := range ranges {
		for i := r[0]; i < r[1]; i++ {
			skip[i] = true
		}
	}
	for i, line := range lines {
		if !skip[i] {
			out = append(out, line...)
		}
	}
	return out, nil
}

// InstalledSection returns the on-disk section for tag in data — the marker
// lines through the matching END, inclusive. ok is false when no BEGIN for
// tag exists: nothing installed, nothing to compare. A non-nil error means a
// BEGIN was found but failed a check stripSection already enforces on this
// data: no matching END (truncated section), the line after BEGIN does not
// carry ident (not an ethos-written section), or more than one real section
// exists for tag (ErrSectionDuplicated) — stripSection, by contrast, would
// silently remove every matching range it finds; InstalledSection refuses
// rather than silently report only the first.
func InstalledSection(data []byte, tag, ident string) ([]byte, bool, error) {
	lines := textscan.SplitKeepEnds(data)
	ranges, err := sectionRanges(data, tag, ident)
	if err != nil {
		return nil, false, err
	}
	if len(ranges) == 0 {
		return nil, false, nil
	}
	if len(ranges) > 1 {
		return nil, false, fmt.Errorf(
			"%q: %d sections found for the same tag; left unchanged: %w", tag, len(ranges), ErrSectionDuplicated)
	}
	r := ranges[0]
	var body []byte
	for i := r[0]; i < r[1]; i++ {
		body = append(body, lines[i]...)
	}
	return body, true, nil
}

// sectionRanges walks data for every real (non-heredoc) BEGIN-tag marker,
// returning each one's [begin, end) line-index range through its matching
// END, inclusive. It is the single scanner stripSection (delete the ranges)
// and InstalledSection (refuse when more than one) both build on — "single
// authoritative copy" applied to the code that finds a section, not just the
// code that writes one.
//
// Checking per-BEGIN (not file-global) is what catches a complete section
// followed by a truncated duplicate BEGIN: an unpaired BEGIN refuses rather
// than dropping from it to EOF (silent host-content deletion).
func sectionRanges(data []byte, tag, ident string) ([][2]int, error) {
	lines := textscan.SplitKeepEnds(data)
	mask := textscan.HeredocMask(data)
	begin := "# --- BEGIN " + tag
	end := "# --- END " + tag
	var ranges [][2]int
	for i := 0; i < len(lines); {
		if !mask[i] && strings.HasPrefix(textscan.StripTerminator(lines[i]), begin) {
			if i+1 >= len(lines) || !strings.Contains(textscan.StripTerminator(lines[i+1]), ident) {
				return nil, fmt.Errorf(
					"%q section does not carry the ethos fingerprint %q — refusing to remove a region that is not an ethos-written section; left unchanged: %w", tag, ident, ErrSectionNotEthosOwned)
			}
			j := i + 1
			paired := false
			for j < len(lines) {
				if !mask[j] && strings.HasPrefix(textscan.StripTerminator(lines[j]), end) {
					paired = true
					break
				}
				j++
			}
			if !paired {
				return nil, fmt.Errorf(
					"%q section has a BEGIN with no matching END — refusing to edit a truncated hook; left unchanged: %w", tag, ErrSectionTruncated)
			}
			ranges = append(ranges, [2]int{i, j + 1})
			i = j + 1
			continue
		}
		i++
	}
	return ranges, nil
}

// hasBegin reports whether data carries a real (non-heredoc) BEGIN marker for tag.
func hasBegin(data []byte, tag string) bool {
	return hasLinePrefix(data, "# --- BEGIN "+tag)
}

// hasEnd reports whether data carries a real (non-heredoc) END marker for tag.
func hasEnd(data []byte, tag string) bool {
	return hasLinePrefix(data, "# --- END "+tag)
}

// hasAnyBegin reports whether data carries any real (non-heredoc) BEGIN marker.
func hasAnyBegin(data []byte) bool {
	return hasLinePrefix(data, "# --- BEGIN ")
}

// hasLinePrefix reports whether any non-heredoc line has the given prefix.
func hasLinePrefix(data []byte, prefix string) bool {
	lines := textscan.SplitKeepEnds(data)
	mask := textscan.HeredocMask(data)
	for i, raw := range lines {
		if !mask[i] && strings.HasPrefix(textscan.StripTerminator(raw), prefix) {
			return true
		}
	}
	return false
}

// isOurStandalone reports whether data is our own pre-marker standalone: its
// header ident sits on line 2 and it carries no marker section anywhere.
// Checking line 2 specifically distinguishes our standalone from a
// `cat hook.sh >> hook` hybrid, whose host content pushes our header mid-file.
func isOurStandalone(data []byte, ident string) bool {
	if hasAnyBegin(data) {
		return false
	}
	lines := textscan.SplitKeepEnds(data)
	if len(lines) < 2 {
		return false
	}
	return strings.Contains(textscan.StripTerminator(lines[1]), ident)
}

// IsLegacyStandalone reports whether data is an ethos hook still in the
// pre-marker standalone format Chain converts on sight (isOurStandalone's
// same test, exported so a caller other than Chain — doctor's currency
// check — can recognize the format without a second implementation of the
// same detection).
func IsLegacyStandalone(data []byte, ident string) bool {
	return isOurStandalone(data, ident)
}

// isBareShebang reports whether data is only a shebang line and blank lines —
// nothing of the host's own remains.
func isBareShebang(data []byte) bool {
	first := true
	for _, raw := range textscan.SplitKeepEnds(data) {
		c := textscan.StripTerminator(raw)
		if first {
			first = false
			if strings.HasPrefix(c, "#!") {
				continue
			}
		}
		if strings.TrimSpace(c) == "" {
			continue
		}
		return false
	}
	return true
}

// lastEffectiveLine returns the last non-blank, non-comment line, trimmed. A
// trailing comment after an exit must not hide it.
func lastEffectiveLine(data []byte) string {
	last := ""
	for _, raw := range textscan.SplitKeepEnds(data) {
		c := textscan.StripTerminator(raw)
		if strings.TrimSpace(c) == "" {
			continue
		}
		if strings.HasPrefix(strings.TrimLeft(c, " \t"), "#") {
			continue
		}
		last = strings.TrimSpace(c)
	}
	return last
}

// warnTail returns a warning when last is an unconditional exit or an exec of
// a program — either bypasses the appended section. An exec with an fd
// redirection target (exec 3>&1, exec >log) is an fd builtin that does not
// replace the shell, so those forms are not flagged.
func warnTail(last string) string {
	switch {
	case last == "exit" || strings.HasPrefix(last, "exit ") || strings.HasPrefix(last, "exit;"):
		return "ends in an unconditional 'exit' — the ethos section may not run"
	case strings.HasPrefix(last, "exec "):
		rest := last[len("exec "):]
		if rest == "" {
			return ""
		}
		switch rest[0] {
		case '<', '>', '&':
			return ""
		}
		if rest[0] >= '0' && rest[0] <= '9' {
			return ""
		}
		return "ends in an unconditional 'exec' — the ethos section may not run"
	}
	return ""
}

// writeExec writes data to a unique temp file (shared-local with a policy), renames it
// over dest, and makes it executable. An existing hook's mode is preserved
// (only the owner-exec bit is OR'd in if missing) so chaining never silently
// widens a 0700 hook to 0755; a brand-new hook gets 0755. A temp-file failure
// aborts loudly.
func writeExec(dest string, data []byte, policies ...layout.Policy) error {
	// Preserve an existing hook's mode; a new hook gets 0755.
	mode := os.FileMode(0o755)
	if fi, err := os.Stat(dest); err == nil {
		mode = fi.Mode().Perm() | 0o100 // ensure owner-exec without widening
	}
	tmp, err := createTemp(dest, policies...)
	if err != nil {
		return fmt.Errorf("cannot create a staging file for %s — hook not installed: %w", dest, err)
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
		if err := syncHookFile(tmp); err != nil {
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
	if err := os.Rename(name, dest); err != nil {
		return fmt.Errorf("renaming %s to %s: %w", name, dest, err)
	}
	return confirmHookInstall(dest, policies...)
}

var syncHookFile = (*os.File).Sync
var syncHookDestination = layout.SyncRepositoryDestination

// Also used for no-op retries: marker absence alone cannot confirm an earlier
// reduction's directory entry, and confirmation must not change the action.
func confirmHookInstall(dest string, policies ...layout.Policy) error {
	if len(policies) > 0 {
		if err := syncHookDestination(policies[0], dest); err != nil {
			return &layout.InstallDurabilityError{Path: dest, Err: err}
		}
	}
	return nil
}

func createTemp(dest string, policies ...layout.Policy) (*os.File, error) {
	if len(policies) > 0 {
		return layout.CreateLocalTemp(policies[0], filepath.Base(dest), "")
	}
	return os.CreateTemp(filepath.Dir(dest), layout.DotTempPattern(filepath.Base(dest)))
}

// endsWithTerminator reports whether data's last byte is a line terminator.
func endsWithTerminator(data []byte) bool {
	if len(data) == 0 {
		return false
	}
	last := data[len(data)-1]
	return last == '\n' || last == '\r'
}

// isExecutable reports whether the file at path has the owner execute bit, the
// one the writer sets and git needs to run the hook as the repository's owner.
func isExecutable(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.Mode().Perm()&0o100 != 0
}

// execMode is the mode writeExec gives dest: an existing hook's own, with the
// owner-exec bit; 0755 for a new one.
func execMode(dest string) os.FileMode {
	if fi, err := os.Stat(dest); err == nil {
		return fi.Mode().Perm() | 0o100
	}
	return 0o755
}

// writeExecNoting is writeExec that also records on res what it installed,
// including when only the directory sync failed (the file is in place).
func writeExecNoting(res *Result, dest string, data []byte, policies ...layout.Policy) error {
	mode := execMode(dest)
	err := writeExec(dest, data, policies...)
	var applied *layout.InstallDurabilityError
	if err == nil || errors.As(err, &applied) {
		res.Wrote, res.WroteMode = data, mode
	}
	return err
}
