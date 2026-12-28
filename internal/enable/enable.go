// Package enable turns ethos on and off in a repo per the
// tool-enable-disable standard: it deposits the vendored guide and its punt-labs-dir PLD-9
// manifest, writes the enabled marker, adds the canonical @-import line to
// the repo CLAUDE.md, chains the two git hooks, and ensures the repo
// .gitignore covers ethos's runtime zones — and reverses the reversible parts
// non-destructively on disable. It composes internal/claudemd (the import
// line) and internal/githook (the hook chaining); it never reads, merges, or
// overwrites repo config or seal-managed data.
package enable

import (
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/punt-labs/ethos/v4/internal/audit"
	"github.com/punt-labs/ethos/v4/internal/claudemd"
	"github.com/punt-labs/ethos/v4/internal/claudesettings"
	"github.com/punt-labs/ethos/v4/internal/gitenv"
	"github.com/punt-labs/ethos/v4/internal/githook"
	"github.com/punt-labs/ethos/v4/internal/layout"
	"github.com/punt-labs/ethos/v4/internal/resolve"
	"github.com/punt-labs/ethos/v4/internal/textscan"
	"github.com/punt-labs/ethos/v4/plugin/hooks"
)

// Guide is the vendored agent-facing user guide deposited at
// .punt-labs/ethos/CLAUDE.md, as shipped with the binary. Enable fills the
// pipeline table in it from the repository's templates before depositing.
//
//go:embed guide/CLAUDE.md
var Guide []byte

// Setup is the vendored one-time setup playbook deposited at
// .punt-labs/ethos/ETHOS-SETUP.md (DES-071 tier C). It is not @-imported by
// the guide; an agent opens it on demand. Kept in sync with
// docs/ETHOS-SETUP.md via `make sync-embed` and its validate-content check.
//
//go:embed setup/ETHOS-SETUP.md
var Setup []byte

// CanonicalImport is the exact import line enable writes to and disable
// removes from the repo CLAUDE.md. It must be byte-identical across every
// ethos install.
const CanonicalImport = "@.punt-labs/ethos/CLAUDE.md"

const markerRel = ".punt-labs/ethos/enabled"

// ErrGitlinkMount indicates that enable cannot deposit into the team submodule.
var ErrGitlinkMount = errors.New(".punt-labs/ethos is a git submodule (gitlink); the vendored guide cannot be written into a foreign git repo — convert it to an inline directory first (ethos-e29s)")

// StoreRoot falls back to the checkout only when an explicit override names a
// repository whose store has not been created yet.
func StoreRoot(checkout, store string, err error) (string, error) {
	switch {
	case err == nil:
		return store, nil
	case errors.Is(err, resolve.ErrOverrideNoStore):
		return checkout, nil
	default:
		return "", fmt.Errorf("enable: locating the store: %w", err)
	}
}

// StepResult is one line of the per-step report.
type StepResult struct {
	Step   string `json:"step"`
	Status string `json:"status"`
	Detail string `json:"detail,omitempty"`
	// Cause states why a skipped step stays skipped, when the reason is a
	// permanent condition of the file rather than of the run.
	Cause string `json:"cause,omitempty"`
}

// Report is the outcome of an enable or disable run.
type Report struct {
	RepoRoot string       `json:"repo_root"`
	Steps    []StepResult `json:"steps"`
	Warnings []string     `json:"warnings,omitempty"`
	Hint     string       `json:"hint,omitempty"`
}

func (r *Report) step(name, status, detail string) {
	r.Steps = append(r.Steps, StepResult{Step: name, Status: status, Detail: detail})
}

func (r *Report) stepCause(name, status, detail, cause string) {
	r.Steps = append(r.Steps, StepResult{Step: name, Status: status, Detail: detail, Cause: cause})
}

// Enable turns ethos on in the repo at repoRoot without updating existing
// guides. Steps run in order: gitlink guard,
// legacy-ignore preflight (a refusal still chains the hooks), vendored deposit,
// hook chaining, gitignore protection, marker (written only after a complete
// deposit and verified protection), import line. It ends with a next-step hint
// when the repo has no ethos config.
func Enable(repoRoot string) (*Report, error) {
	return EnableTo(repoRoot, repoRoot)
}

// EnableTo is Enable with the checkout root (repoRoot: the per-checkout
// deposit — vendored guide, marker, @-import, hooks) split from the store
// root (storeRoot: shared-local locks/staging and the config-existence read). They
// differ only in a linked worktree: setup writes .punt-labs/ethos.yaml to the
// store, so configStatus must read it there or it spuriously hints "run
// setup" (#370 reader-side). Enable(repoRoot) passes repoRoot for both, so
// existing callers and the single-tree case are unchanged.
func EnableTo(repoRoot, storeRoot string, options ...Options) (*Report, error) {
	return enableTo(repoRoot, storeRoot, defaultGitignoreIO(), options...)
}

// Options controls whether enable updates an existing vendored deposit.
type Options struct {
	Refresh      bool
	ClearOptOut  bool
	BeforeMarker func(*Report, *AgentFiles) error
}

// enableTo carries per-request ignore I/O so persistence failures can be tested
// through the orchestration boundary without replacing process-wide hooks.
func enableTo(repoRoot, storeRoot string, io gitignoreIO, options ...Options) (_ *Report, resultErr error) {
	rep := &Report{RepoRoot: repoRoot}
	// Host staging does not depend on the recording mode. These roots are
	// supplied by the caller's resolver, never independently rediscovered here.
	p, err := layout.NewRepository(storeRoot, repoRoot, layout.RecordBlame)
	if err != nil {
		return rep, fmt.Errorf("enable layout: %w", err)
	}

	// Refuse before writing anything: a root with no .git of its own would
	// get hook files git never runs.
	lk, hooksDir, err := hooksTarget(repoRoot)
	if err != nil {
		return rep, err
	}

	// Guard the gitlink case: a submodule-mounted .punt-labs/ethos is a
	// foreign git repo the vendored zone cannot be written into. After the
	// hooks check, so a missing git is reported as "git not found on PATH".
	gitlink, err := audit.IsGitlinkMount(repoRoot)
	if err != nil {
		return rep, fmt.Errorf("checking for a gitlink mount: %w", err)
	}
	if gitlink {
		return rep, ErrGitlinkMount
	}
	optedOut, err := resolve.ProjectOptedOut(repoRoot)
	if err != nil {
		return rep, err
	}
	clearOptOut := len(options) > 0 && options[0].ClearOptOut
	if optedOut && !clearOptOut {
		return rep, fmt.Errorf("ethos is opted out by %s", resolve.ProjectOptOutFile)
	}

	// A marker that exists but is not a regular file (a directory, a FIFO, a
	// link to nothing) is refused before anything is written: writing through
	// the link or opening the FIFO would be the wrong answer to it.
	if _, err := resolve.EnabledMarker(repoRoot); err != nil {
		return rep, fmt.Errorf("enable: %w; marker left unchanged", err)
	}
	// A CLAUDE.md ending in an unclosed fence would swallow the import, so it
	// is refused before the marker, guide, hooks, or any permission rule.
	if err := claudemd.Preflight(filepath.Join(repoRoot, "CLAUDE.md"), CanonicalImport); err != nil {
		return rep, fmt.Errorf("checking CLAUDE.md: %w", err)
	}
	if err := claudesettings.Preflight(repoRoot, PermissionRules); err != nil {
		return rep, fmt.Errorf("checking .claude/settings.json: %w", err)
	}

	// Preflight both hosts before any ignore mutation (or deposit). Old rules
	// may be the only protection for private overlays or another tool's data;
	// enable is not permission to move or expose those files.
	//
	if err := preflightLegacyIgnores(repoRoot); err != nil {
		return rep, err
	}
	if !textscan.SamePath(repoRoot, storeRoot) {
		if err := preflightLegacyIgnores(storeRoot); err != nil {
			return rep, err
		}
	}

	tx := fileTransaction{p: p}
	defer tx.finish(&resultErr)
	refresh := len(options) > 0 && options[0].Refresh
	// A guide that stays as it is needs no table, so a source that cannot be
	// read only stops a run that would write one.
	_, statErr := os.Lstat(filepath.Join(repoRoot, guideRel))
	exists := !errors.Is(statErr, fs.ErrNotExist)
	writes := refresh || !exists
	guide, tableWarns, err := renderGuide(storeRoot, false, exists)
	switch {
	case err != nil && writes:
		return rep, err
	case err != nil:
		guide = Guide
	case writes:
		rep.Warnings = append(rep.Warnings, tableWarns...)
	}
	depositWarns, written, err := depositVendoredTo(repoRoot, guide, Setup, refresh, &tx, p)
	if err != nil {
		return rep, err
	}
	rep.Warnings = append(rep.Warnings, depositWarns...)
	if written > 0 {
		rep.step("vendored", "done", "deposited "+guideRel+", "+setupRel+", and "+manifestRel)
	} else {
		rep.step("vendored", "already", "deposited files are current")
	}

	// Hooks go before gitignore protection, which can still refuse (an
	// unwritable or unprotectable ignore file). The sections are stateless
	// templates, so chaining them first does not create an enabled-but-
	// unprotected state: the marker below is still written last.
	if err := tx.snapshotHooks(hooksDir); err != nil {
		return rep, err
	}
	chainErr := chainHooks(lk, hooksDir, rep, p, tx.wroteHook)
	afterHooksWritten()
	if err := chainErr; err != nil {
		return rep, err
	}

	// Protect before marking enabled, so "enabled implies protected" holds: a
	// rare .gitignore write error must not leave an enabled-but-unprotected
	// checkout.
	ignore, err := gitignoreTarget(filepath.Join(repoRoot, ".gitignore"))
	if err != nil {
		return rep, err
	}
	if err := tx.snapshot(ignore); err != nil {
		return rep, err
	}
	io.noted = tx.wroteFile
	action, detail, err := ensureGitignoreWithIO(repoRoot, p, io)
	if action != "" {
		rep.step("gitignore", action, detail)
	}
	if err != nil {
		return rep, err
	}
	if !textscan.SamePath(repoRoot, storeRoot) {
		// The checkout's ignore file travels with its next commit, but it does
		// not exclude runtime we just created in the canonical store checkout.
		// Maintain that owner's shared-local exclusion as well.
		ignore, err := gitignoreTarget(filepath.Join(storeRoot, ".gitignore"))
		if err != nil {
			return rep, err
		}
		if err := tx.snapshot(ignore); err != nil {
			return rep, err
		}
		io.noted = tx.wroteFile
		action, detail, err := ensureGitignoreWithIO(storeRoot, p, io)
		if action != "" {
			rep.step("gitignore:store", action, detail)
		}
		if err != nil {
			return rep, fmt.Errorf("protecting shared store local zone: %w", err)
		}
	}

	// The .gitignore only stops future tracking; warn (loudly) when runtime
	// files are already committed — the exact state this guard targets.
	if tracked, err := trackedRuntimeFiles(repoRoot); err != nil {
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("checking for already-tracked runtime files: %v", err))
	} else if len(tracked) > 0 {
		rep.step("gitignore", "tracked", fmt.Sprintf("%d runtime file(s) already git-tracked — see warning", len(tracked)))
		rep.Warnings = append(rep.Warnings, trackedRuntimeWarning(tracked))
	}

	// Marker-last: install a new marker only after deposit and protection
	// complete. A preexisting marker is not proof of protection and is not
	// removed on failure; re-enable must still fail visibly if rules changed.
	// Recheck C after maintaining S too; success at one host is not proof about
	// the other. Like other host edits this does not fence concurrent user edits.
	protectionRoots := []string{repoRoot}
	if !textscan.SamePath(repoRoot, storeRoot) {
		protectionRoots = append(protectionRoots, storeRoot)
	}
	for _, root := range protectionRoots {
		if err := verifyLocalProtection(root, p, io); err != nil {
			return rep, err
		}
	}
	host := filepath.Join(repoRoot, "CLAUDE.md")
	target, err := claudemd.ResolveHost(host)
	if err != nil {
		return rep, err
	}
	if err := tx.snapshotShared(target); err != nil {
		return rep, err
	}
	if err := ensureSharedLockExcludes(repoRoot, &tx, false); err != nil {
		return rep, err
	}
	if err := ensureTargetLockExclude(repoRoot, host, target, &tx, false); err != nil {
		return rep, err
	}
	hedit, err := claudemd.RegisterEdit(host, CanonicalImport, claudemd.WithRepository(p))
	if err = tx.recordImport(host, CanonicalImport, hedit, err); err != nil {
		return rep, fmt.Errorf("adding import line: %w", err)
	}
	if hedit.Changed {
		rep.step("import", "done", "added "+CanonicalImport)
	} else {
		rep.step("import", "already", CanonicalImport+" already present")
	}

	if err := tx.snapshotShared(filepath.Join(repoRoot, ".claude", "settings.json")); err != nil {
		return rep, err
	}
	settingsPath := filepath.Join(repoRoot, ".claude", "settings.json")
	granted, _, gedit, err := claudesettings.RegisterEdit(repoRoot, PermissionRules, nil, p)
	if err = tx.recordApplied(settingsPath, gedit, err); err != nil {
		return rep, fmt.Errorf("adding ethos settings to .claude/settings.json: %w", err)
	}
	_, _, redit, err := claudesettings.DeregisterEdit(repoRoot, legacyPermissionRules, nil, p)
	if err = tx.recordApplied(settingsPath, redit, err); err != nil {
		return rep, fmt.Errorf("removing retired ethos permission rules from .claude/settings.json: %w", err)
	}
	permissionStep(rep, granted, ".claude/settings.json", "added ", "all rules already present")

	if len(options) > 0 && options[0].BeforeMarker != nil {
		hookErr := options[0].BeforeMarker(rep, &AgentFiles{snapshot: func(p string) error { return tx.snapshot(p) }, wrote: tx.wroteFile, gone: tx.wroteGone})
		if hookErr != nil {
			return rep, hookErr
		}
	}
	if optedOut {
		path := filepath.Join(repoRoot, resolve.ProjectOptOutFile)
		if err := tx.snapshot(path); err != nil {
			return rep, err
		}
		rmErr := os.Remove(path)
		if rmErr == nil {
			tx.wroteGone(path)
		}
		if err := rmErr; err != nil {
			return rep, fmt.Errorf("clearing opt-out: %w", err)
		}
		rep.step("opt-out", "done", "deleted "+resolve.ProjectOptOutFile)
	}
	if err := tx.snapshot(filepath.Join(repoRoot, markerRel)); err != nil {
		return rep, err
	}
	created, err := writeMarker(repoRoot)
	if created {
		tx.wroteFile(filepath.Join(repoRoot, markerRel), nil, 0o644)
	}
	if err != nil {
		return rep, err
	}
	if !created {
		// Not ours to roll back, and not ours to report as done.
		tx.forget(filepath.Join(repoRoot, markerRel))
		rep.step("marker", "already", markerRel)
	} else {
		rep.step("marker", "done", markerRel)
	}

	if note := StaysOffNote(repoRoot); note != "" {
		rep.step("local", "off", note)
	}

	hint, warning := configStatus(storeRoot)
	if warning != "" {
		rep.Warnings = append(rep.Warnings, warning)
	}
	rep.Hint = hint
	return rep, nil
}

// Disable turns ethos off in the repo at repoRoot, non-destructively. It
// refuses when a sibling worktree is still enabled (the hooks dir is shared)
// unless force is set. It removes the import line, deletes the marker, and
// unchains both hooks; it leaves the vendored guide and all config/seal data
// dormant on disk and does not run a final seal.
func Disable(repoRoot string, force bool) (*Report, error) {
	return DisableTo(repoRoot, repoRoot, force)
}

// DisableTo is Disable with explicit checkout and canonical shared-store roots.
// Linked-worktree callers must use this form so host locks match EnableTo.
func DisableTo(repoRoot, storeRoot string, force bool, optOut ...bool) (_ *Report, resultErr error) {
	rep := &Report{RepoRoot: repoRoot}
	recordOptOut := len(optOut) > 0 && optOut[0]
	if recordOptOut {
		gitlink, err := audit.IsGitlinkMount(repoRoot)
		if err != nil {
			return rep, fmt.Errorf("checking for a gitlink mount: %w", err)
		}
		if gitlink {
			return rep, errors.New("project opt-out requires an inline .punt-labs/ethos directory; start the migration with `git rm --cached -- .punt-labs/ethos` (docs/enable-disable.md)") // msgguard: allow explicit gitlink migration requested by the operator
		}
	}
	p, err := layout.NewRepository(storeRoot, repoRoot, layout.RecordBlame)
	if err != nil {
		return rep, fmt.Errorf("disable layout: %w", err)
	}

	// Resolve the hooks directory before the sibling probe and before changing
	// anything, so a refusal leaves the repo enabled rather than half disabled,
	// and a degraded lookup is reported as such, not as a failed git probe.
	lk, hooksDir, err := unchainTarget(repoRoot, force)
	if err != nil {
		return rep, err
	}

	if !force {
		// Fail closed: a probe that cannot confirm the siblings are disabled
		// must refuse, not silently degrade the operator-ruled refuse-by-
		// default to --force behavior.
		siblings, err := enabledSiblingWorktrees(repoRoot)
		if err != nil {
			return rep, fmt.Errorf(
				"cannot verify sibling worktrees are disabled: %w — refusing; --force unchains anyway", err)
		}
		if len(siblings) > 0 {
			return rep, fmt.Errorf(
				"disable would unchain the shared git hooks, but these worktrees are still enabled: %s — --force unchains anyway",
				strings.Join(siblings, ", "))
		}
	}

	host := filepath.Join(repoRoot, "CLAUDE.md")
	// Refuse an escaping CLAUDE.md link before the first write, so a refusal
	// cannot leave the repository half disabled.
	if err := claudemd.CheckLink(host); err != nil {
		return rep, fmt.Errorf("removing import line: %w", err)
	}
	tx := fileTransaction{p: p}
	defer tx.finish(&resultErr)
	settings := filepath.Join(repoRoot, ".claude", "settings.json")
	hostTarget, err := claudemd.ResolveHost(host)
	if err != nil {
		return rep, err
	}
	// Everything disable changes is snapshotted up front, so a failure at any
	// later step rolls the whole disable back, opt-out or not.
	if err := tx.snapshotShared(settings, hostTarget); err != nil {
		return rep, err
	}
	if err := tx.snapshot(filepath.Join(repoRoot, markerRel)); err != nil {
		return rep, err
	}
	if err := tx.snapshotHooks(hooksDir); err != nil {
		return rep, err
	}
	afterDisableSnapshot()

	// Disable must always be able to leave, so a lock that cannot be kept out
	// of git status is a warning, not a refusal. With the hooks directory
	// unverified (git failed) this usually fails too, and the warning names the
	// locks the user may need to ignore or delete.
	if err := ensureSharedLockExcludes(repoRoot, &tx, true); err != nil {
		rep.Warnings = append(rep.Warnings, err.Error())
	}
	if err := ensureTargetLockExclude(repoRoot, host, hostTarget, &tx, true); err != nil {
		rep.Warnings = append(rep.Warnings, err.Error())
	}

	// The CLAUDE.md link was checked above, so this settings edit is the first
	// write that can still fail; the transaction rolls it back.
	revoked, envRemoved, sedit, err := claudesettings.DeregisterEdit(repoRoot, disableRules, legacyEnvDefaults, p)
	if errors.Is(err, claudesettings.ErrEnvMalformed) {
		// Enable writes no env block, so a malformed one is not ours to refuse
		// over: leave it, remove the rules, and say so.
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("leaving the env block in .claude/settings.json alone, it is malformed: %v", err))
		revoked, envRemoved, sedit, err = claudesettings.DeregisterEdit(repoRoot, disableRules, nil, p)
	}
	if err = tx.recordApplied(settings, sedit, err); err != nil {
		return rep, fmt.Errorf("removing ethos settings from .claude/settings.json: %w", err)
	}
	permissionStep(rep, revoked, ".claude/settings.json", "removed ", "no ethos rules present")
	if len(envRemoved) > 0 {
		envStep(rep, envRemoved, "removed ", "")
	}

	hedit, err := claudemd.DeregisterEdit(host, CanonicalImport, claudemd.WithRepository(p))
	if err = tx.recordApplied(host, hedit, err); err != nil {
		return rep, fmt.Errorf("removing import line: %w", err)
	}
	if hedit.Changed {
		rep.step("import", "done", "removed "+CanonicalImport)
	} else {
		rep.step("import", "already", "no import line present")
	}

	if recordOptOut {
		path := filepath.Join(repoRoot, resolve.ProjectOptOutFile)
		if err := tx.snapshot(path); err != nil {
			return rep, err
		}
		markWrote, markErr := ensureMarkerFile(path, p)
		if markWrote {
			tx.wroteFile(path, nil, 0o644)
		}
		if err := markErr; err != nil {
			return rep, fmt.Errorf("recording project opt-out: %w", err)
		}
		rep.step("opt-out", "done", resolve.ProjectOptOutFile)
	}
	markerRemoved, err := removeMarker(repoRoot)
	if markerRemoved {
		tx.wroteGone(filepath.Join(repoRoot, markerRel))
	}
	if err != nil {
		return rep, err
	}
	afterMarkerRemoved()
	if !markerRemoved {
		// Nothing was removed, so there is nothing to put back: a marker that
		// appears from here on is a peer's, and rollback must not delete it.
		tx.forget(filepath.Join(repoRoot, markerRel))
	}
	if markerRemoved {
		rep.step("marker", "done", "deleted "+markerRel)
	} else {
		rep.step("marker", "already", "no marker present")
	}

	unchainErr := unchainHooks(lk, hooksDir, rep, p, tx.wroteHook)
	afterHooksWritten()
	if err := unchainErr; err != nil {
		return rep, err
	}

	n, uErr := unsealedAuditLines(storeRoot, repoRoot)
	switch {
	case uErr != nil:
		rep.step("audit", "info", fmt.Sprintf("could not count unsealed audit lines: %v", uErr))
	case n > 0:
		rep.step("audit", "info", fmt.Sprintf("%d unsealed audit lines remain in the local zone; re-enable to seal them", n))
	}

	rep.step("vendored", "kept", "guide left dormant at "+guideRel)
	return rep, nil
}

// permissionStep records the .claude/settings.json outcome, naming each rule.
func permissionStep(rep *Report, rules []string, file, verb, none string) {
	if len(rules) == 0 {
		rep.step("permissions", "already", none)
		return
	}
	var allow, ask []string
	for _, rule := range rules {
		if slices.Contains(PermissionRules["allow"], rule) {
			allow = append(allow, rule)
		} else {
			ask = append(ask, rule)
		}
	}
	var parts []string
	if len(allow) > 0 {
		parts = append(parts, "allow: "+strings.Join(allow, ", "))
	}
	if len(ask) > 0 {
		parts = append(parts, "ask: "+strings.Join(ask, ", "))
	}
	rep.step("permissions", "done", verb+strings.Join(parts, "; ")+" in "+file)
}

// envStep records the .claude/settings.json env outcome, naming each entry.
func envStep(rep *Report, entries []string, verb, none string) {
	if len(entries) == 0 {
		rep.step("env", "already", none)
		return
	}
	rep.step("env", "done", verb+strings.Join(entries, ", ")+" in .claude/settings.json")
}

// beforeMarkerCreate is a test seam: it runs just before the exclusive create,
// where another process can win the race.
var beforeMarkerCreate = func() {}

// afterMarkerRemoved is a test seam: it runs once disable has removed (or
// found absent) the marker, where a peer can create one.
var afterMarkerRemoved = func() {}

// writeMarker creates the enabled marker and reports whether this call created
// it. A marker that already existed, or that a concurrent enable wrote first,
// is created=false: the caller must neither report it as done nor roll it back.
func writeMarker(repoRoot string) (created bool, err error) {
	path := filepath.Join(repoRoot, markerRel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return false, fmt.Errorf("creating marker dir: %w", err)
	}
	present, err := resolve.EnabledMarker(repoRoot)
	if err != nil {
		return false, fmt.Errorf("writing marker %s: %w", markerRel, err)
	}
	if present {
		return false, nil // a regular file already: nothing to write
	}
	beforeMarkerCreate()
	// O_EXCL: never through a link or onto anything that appeared since.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, fs.ErrExist) {
		present, perr := resolve.EnabledMarker(repoRoot)
		if perr == nil && present {
			return false, nil // a concurrent enable won the race; the marker is there
		}
		if perr != nil {
			err = errors.Join(err, perr)
		}
	}
	if err != nil {
		return false, fmt.Errorf("writing marker %s: %w", markerRel, err)
	}
	if err := f.Close(); err != nil {
		return true, fmt.Errorf("writing marker %s: %w", markerRel, err)
	}
	return true, nil
}

// removeMarker deletes the enabled marker and reports whether it removed one.
// A missing marker is not an error (idempotent) but returns removed=false, so
// disable can report "already" rather than telling a --json consumer a
// deletion happened.
func removeMarker(repoRoot string) (bool, error) {
	if err := os.Remove(filepath.Join(repoRoot, markerRel)); err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, fmt.Errorf("deleting marker %s: %w", markerRel, err)
	}
	return true, nil
}

// hooksTarget resolves the hooks directory for enable. Only a directory git
// itself named is acted on: a degraded lookup ignores core.hooksPath, so the
// hooks written there might never run, and enable would report success for a
// repo whose seal does not fire.
func hooksTarget(repoRoot string) (githook.Lookup, string, error) {
	l := githook.HooksDir(repoRoot)
	dir, err := l.Verified()
	if err != nil {
		return l, "", fmt.Errorf("cannot install hooks: %w", l.Refusal())
	}
	return l, dir, nil
}

// chainHooks chains the seal and trailer sections into pre-commit and
// commit-msg in dir, the hooks directory hooksTarget verified.
func chainHooks(l githook.Lookup, dir string, rep *Report, p layout.Policy, note func(githook.Result)) error {
	rep.Warnings = append(rep.Warnings, l.Warnings...)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("creating hooks dir %s: %w", dir, err)
	}
	for _, name := range layout.HookNames() {
		s, ok := hookSpecs[name]
		if !ok {
			return fmt.Errorf("no hook template for %s", name)
		}
		res, err := githook.Chain(filepath.Join(dir, name), s.src, s.tag, s.ident, githook.WithRepository(p))
		note(res)
		if err != nil {
			return fmt.Errorf("chaining %s: %w", name, err)
		}
		rep.Warnings = append(rep.Warnings, res.Warnings...)
		rep.step("hook:"+name, res.Action, res.Path)
	}
	return nil
}

// hookSpecs is what `ethos enable` chains into each hook named by
// layout.HookNames.
var hookSpecs = map[string]struct {
	src   []byte
	tag   string
	ident string
}{
	layout.HookPreCommit: {hooks.PreCommit, hooks.SealTag, hooks.SealIdent},
	layout.HookCommitMsg: {hooks.CommitMsg, hooks.TrailerTag, hooks.TrailerIdent},
}

// unchainTarget resolves the hooks directory disable strips. A degraded lookup
// cannot see core.hooksPath, so the directory it guesses may not be the one git
// runs, whether or not the guess exists. Without force disable refuses; with
// force it returns an empty dir and unchainHooks records that the hooks were
// skipped.
func unchainTarget(repoRoot string, force bool) (githook.Lookup, string, error) {
	l := githook.HooksDir(repoRoot)
	dir, err := l.Verified()
	switch {
	case err == nil:
		return l, dir, nil
	case force:
		return l, "", nil
	}
	return l, "", fmt.Errorf("%s; --force removes the import and marker and leaves hook sections in place", err.Error())
}

// unchainHooks strips the seal and trailer sections from the hooks in dir. An
// empty dir means unchainTarget found none it could verify.
func unchainHooks(l githook.Lookup, dir string, rep *Report, p layout.Policy, note func(githook.Result)) error {
	rep.Warnings = append(rep.Warnings, l.Warnings...)
	if dir == "" {
		rep.step("hook:*", "skipped", fmt.Sprintf(
			"hooks directory not verified (%s); ethos sections may remain under core.hooksPath", l.Reason))
		return nil
	}
	for _, name := range layout.HookNames() {
		s, ok := hookSpecs[name]
		if !ok {
			return fmt.Errorf("no hook template for %s", name)
		}
		res, err := githook.Unchain(filepath.Join(dir, name), s.tag, s.ident, githook.WithRepository(p))
		note(res)
		if err != nil {
			return fmt.Errorf("unchaining %s: %w", name, err)
		}
		rep.Warnings = append(rep.Warnings, res.Warnings...)
		rep.step("hook:"+name, res.Action, res.Path)
	}
	return nil
}

// configStatus decides enable's closing message. It returns a "run ethos
// setup" hint when the repo has no ethos config (no .punt-labs/ethos.yaml and
// no identities), or a warning when the config file exists but cannot be read
// or parsed — a malformed config must not masquerade as absent and draw the
// setup hint. At most one of the two is non-empty.
//
// storeRoot is the shared store (StoreRootIfAny), where setup writes
// .punt-labs/ethos.yaml and identities live — NOT the checkout, or from a
// worktree the check reads an absent config and spuriously hints "run setup"
// (#370). An empty storeRoot (no repo / a refused override) yields no hint:
// the config existence cannot be determined, and a relative read would probe
// the cwd.
func configStatus(storeRoot string) (hint, warning string) {
	if storeRoot == "" {
		return "", ""
	}
	cfg, err := resolve.ConfigOf(storeRoot)
	if err != nil {
		return "", fmt.Sprintf(".punt-labs/ethos.yaml is unreadable: %v", err)
	}
	if cfg != nil {
		return "", ""
	}
	if entries, err := os.ReadDir(filepath.Join(storeRoot, ".punt-labs", "ethos", "identities")); err == nil && len(entries) > 0 {
		return "", ""
	}
	return "run `ethos setup` to configure identities", ""
}

// enabledSiblingWorktrees returns the other worktrees of this repo that still
// are effectively enabled. git runs in the parsed
// environment, so an inherited GIT_DIR (a hook's) cannot redirect it. The git
// hooks dir is shared across all worktrees,
// so unchaining here disables the seal for every one of them. It fails closed:
// a worktree-list probe failure returns an error (disable refuses), and a
// sibling whose marker cannot be examined is counted as enabled with the cause
// named, never silently treated as disabled.
func enabledSiblingWorktrees(repoRoot string) ([]string, error) {
	out, err := gitenv.OutputEnv(repoRoot, "git", gitenv.Parsed(), "worktree", "list", "--porcelain")
	if err != nil {
		// Surface git's own diagnostic (dubious ownership, not a repo, …)
		// rather than a bare "exit status 128".
		var ee *exec.ExitError
		if errors.As(err, &ee) && len(ee.Stderr) > 0 {
			return nil, fmt.Errorf("git worktree list: %w: %s", err, strings.TrimSpace(string(ee.Stderr)))
		}
		return nil, fmt.Errorf("git worktree list: %w", err)
	}
	var enabled []string
	for _, line := range strings.Split(string(out), "\n") {
		path, ok := strings.CutPrefix(line, "worktree ")
		if !ok {
			continue
		}
		path = strings.TrimSpace(path)
		if path == "" || textscan.SamePath(path, repoRoot) {
			continue
		}
		// The same rule as doctor and the hooks: a store path that cannot be read,
		// or a marker that is not a regular file, is counted as enabled with the
		// cause named, never silently as disabled.
		state, markErr := resolve.EffectiveEnablement(path)
		switch {
		case markErr != nil:
			enabled = append(enabled, fmt.Sprintf("%s (cannot tell: %v)", path, markErr))
		case state.Enabled:
			enabled = append(enabled, path)
		}
	}
	return enabled, nil
}

// unsealedAuditLines counts live session audit lines past the sealed
// watermark, in the store's live zone and the checkout's (they differ in a
// linked worktree). A session with no sealed directory yet has every live line
// unsealed. A missing live directory counts zero; any other read error is
// returned, because it proves nothing about the lines.
func unsealedAuditLines(storeRoot, repoRoot string) (int, error) {
	roots := []string{storeRoot}
	if repoRoot != storeRoot {
		roots = append(roots, repoRoot)
	}
	total := 0
	const suffix = ".audit.jsonl"
	for _, root := range roots {
		dir := audit.LiveSessionsDir(root)
		entries, err := os.ReadDir(dir)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return 0, fmt.Errorf("reading %s: %w", dir, err)
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), suffix) {
				continue
			}
			sid := strings.TrimSuffix(e.Name(), suffix)
			n, err := audit.SessionUnsealedCountAcross(storeRoot, repoRoot, root, sid)
			if err == nil {
				total += n
				continue
			}
			// A live file that cannot be read proves nothing: report it. Only a
			// failure on the sealed side falls back to counting every live line.
			if _, rErr := os.ReadFile(filepath.Join(dir, e.Name())); rErr != nil {
				return 0, fmt.Errorf("reading %s: %w", filepath.Join(dir, e.Name()), rErr)
			}
			total += countNonEmptyLines(filepath.Join(dir, e.Name()))
		}
	}
	return total, nil
}

func countNonEmptyLines(path string) int {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	n := 0
	for _, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) != "" {
			n++
		}
	}
	return n
}

// afterDisableSnapshot is a test seam: it runs once disable has snapshotted
// every file it may change, before the first edit.
var afterDisableSnapshot = func() {}

// afterHooksWritten is a test seam: it runs once the hooks are written, before
// the run records them.
var afterHooksWritten = func() {}

// AgentFiles is what BeforeMarker uses to keep its own file writes inside the
// rollback. Snapshot runs before a file is written or removed; Wrote reports
// the bytes and mode the callback installed, and Gone a file it removed. The
// callback reports what it wrote; the transaction never reads a file back, so a
// peer's later edit is not taken for the callback's own.
type AgentFiles struct {
	snapshot func(string) error
	wrote    func(path string, data []byte, mode os.FileMode)
	gone     func(path string)
}

// Snapshot records path's state before the callback changes it.
func (a *AgentFiles) Snapshot(path string) error { return a.snapshot(path) }

// Wrote records the bytes and mode the callback left at path.
func (a *AgentFiles) Wrote(path string, data []byte, mode os.FileMode) { a.wrote(path, data, mode) }

// Gone records that the callback removed path.
func (a *AgentFiles) Gone(path string) { a.gone(path) }
