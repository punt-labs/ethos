package enable

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/punt-labs/ethos/v4/internal/audit"
	"github.com/punt-labs/ethos/v4/internal/claudemd"
	"github.com/punt-labs/ethos/v4/internal/claudesettings"
	"github.com/punt-labs/ethos/v4/internal/gitenv"
	"github.com/punt-labs/ethos/v4/internal/layout"
	"github.com/punt-labs/ethos/v4/internal/resolve"
)

const (
	localGuide    = ".punt-labs/local/ethos/CLAUDE.md"
	localImport   = "@" + localGuide
	localHost     = "CLAUDE.local.md"
	localSettings = ".claude/settings.local.json"
	// createdHost records, in the local zone, that a personal enable created
	// CLAUDE.local.md. Disable deletes that file only on this evidence.
	createdHost = ".punt-labs/local/ethos/created-host"
)

func EnableLocal(root string, refresh bool) (_ *Report, resultErr error) {
	rep := &Report{RepoRoot: root}
	optedOut, err := resolve.ProjectOptedOut(root)
	if err != nil {
		return rep, err
	}
	if optedOut {
		return rep, fmt.Errorf("ethos is opted out by %s", resolve.ProjectOptOutFile)
	}
	shared, err := resolve.EnabledMarker(root)
	if err != nil {
		return rep, err
	}
	off := filepath.Join(root, resolve.LocalDisabledFile)
	if shared {
		if err := checkExistingLocalTargets(root, resolve.LocalDisabledFile); err != nil {
			return rep, err
		}
		gone, rmErr := removeLocalFile(off)
		switch {
		case rmErr != nil:
		case gone:
			rep.step("disabled", "done", "deleted "+resolve.LocalDisabledFile)
		default:
			rep.step("disabled", "already", "nothing to change: the project marker decides and no "+resolve.LocalDisabledFile+" is present")
		}
		return rep, rmErr
	}
	p, err := layout.NewRepository(root, root, layout.RecordBlame)
	if err != nil {
		return rep, err
	}
	host := filepath.Join(root, localHost)
	if err := claudemd.Preflight(host, localImport); err != nil {
		return rep, err
	}
	if err := claudesettings.PreflightWithEnv(root, PermissionRules, nil, claudesettings.Local); err != nil {
		return rep, err
	}
	tx := fileTransaction{p: p}
	defer tx.finish(&resultErr)
	if err := ensureLocalExcludes(root, &tx, localGuide, localHost, localSettings, createdHost, resolve.LocalEnabledFile, resolve.LocalDisabledFile); err != nil {
		return rep, err
	}
	if err := ensurePersonalLockExcludes(root, &tx, false); err != nil {
		return rep, err
	}
	guide := filepath.Join(root, localGuide)
	if err := tx.snapshot(guide); err != nil {
		return rep, err
	}
	old := tx.files[len(tx.files)-1]
	var want []byte
	var tableWarns []string
	if !old.exists || refresh {
		// The table reads the templates of the store, which a linked worktree
		// shares with the main checkout.
		storeRoot, err := audit.StoreRootOf(root)
		if err != nil {
			return rep, err
		}
		if want, tableWarns, err = renderGuide(storeRoot, true, old.exists); err != nil {
			return rep, err
		}
	}
	if !old.exists || refresh && !bytes.Equal(old.data, want) {
		rep.Warnings = append(rep.Warnings, tableWarns...)
		werr := writeVendored(guide, want, p)
		if landed(werr) {
			tx.wroteFile(guide, want, 0o644)
		}
		if werr != nil {
			return rep, werr
		}
		rep.step("vendored", "done", "deposited "+localGuide)
	} else {
		rep.step("vendored", "already", localGuide+" is current")
	}
	if err := tx.snapshotShared(host); err != nil {
		return rep, err
	}
	hedit, err := claudemd.RegisterEdit(host, localImport, claudemd.WithRepository(p))
	if err = tx.recordImport(host, localImport, hedit, err); err != nil {
		return rep, err
	}
	// What the locked edit read decides who created the file, and only the file
	// at the path as written counts (a link's target is not ours to delete).
	if hedit.Changed && !hedit.Existed && samePath(hedit.Path, host) {
		if err := recordCreatedHost(root, &tx, p); err != nil {
			return rep, err
		}
	}
	if hedit.Changed {
		rep.step("import", "done", "added "+localImport+" to "+localHost)
	} else {
		rep.step("import", "already", localImport+" already present")
	}
	if err := tx.snapshotShared(filepath.Join(root, localSettings)); err != nil {
		return rep, err
	}
	granted, _, sedit, err := claudesettings.RegisterEdit(root, PermissionRules, nil, p, claudesettings.Local)
	if err = tx.recordApplied(filepath.Join(root, localSettings), sedit, err); err != nil {
		return rep, err
	}
	permissionStep(rep, granted, localSettings, "added ", "all rules already present")

	marker := filepath.Join(root, resolve.LocalEnabledFile)
	if err := tx.snapshot(off, marker); err != nil {
		return rep, err
	}
	offGone, rmErr := removeLocalFile(off)
	if offGone {
		tx.wroteGone(off)
	}
	if err := rmErr; err != nil {
		return rep, err
	}
	if offGone {
		rep.step("disabled", "done", "deleted "+resolve.LocalDisabledFile)
	}
	_, statErr := os.Lstat(marker)
	if statErr != nil && !os.IsNotExist(statErr) {
		return rep, fmt.Errorf("examining %s: %w", resolve.LocalEnabledFile, statErr)
	}
	present := statErr == nil
	markWrote, markErr := ensureMarkerFile(marker, p)
	if markWrote {
		tx.wroteFile(marker, nil, 0o644)
	}
	if err := markErr; err != nil {
		return rep, err
	}
	if present {
		rep.step("marker", "already", resolve.LocalEnabledFile)
	} else {
		rep.step("marker", "done", resolve.LocalEnabledFile)
	}
	return rep, nil
}

func DisableLocal(root string) (_ *Report, resultErr error) {
	rep := &Report{RepoRoot: root}
	shared, err := resolve.EnabledMarker(root)
	if err != nil {
		return rep, err
	}
	if err := checkExistingLocalTargets(root, localHost, localSettings, resolve.LocalEnabledFile, resolve.LocalDisabledFile); err != nil {
		return rep, err
	}
	// The disabled marker records an explicit disable, so a checkout that still
	// holds the legacy .gitignore block is not taken for one ethos should
	// convert. Under a shared marker it is the whole effect; otherwise it is
	// kept only where the local zone is ignored, and disable still leaves.
	recordOff := true
	if err := checkLocalTargets(context.Background(), root, resolve.LocalDisabledFile); err != nil {
		if shared {
			return rep, err
		}
		recordOff = false
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("not recording the disable in %s: %v", resolve.LocalDisabledFile, err))
	}
	p, err := layout.NewRepository(root, root, layout.RecordBlame)
	if err != nil {
		return rep, err
	}
	tx := fileTransaction{p: p}
	defer tx.finish(&resultErr)
	host := filepath.Join(root, localHost)
	on := filepath.Join(root, resolve.LocalEnabledFile)
	off := filepath.Join(root, resolve.LocalDisabledFile)
	if err := tx.snapshotShared(host, filepath.Join(root, localSettings)); err != nil {
		return rep, err
	}
	if err := tx.snapshot(on, off); err != nil {
		return rep, err
	}
	// Disable must always be able to leave: a lock that cannot be kept out of
	// git status is a warning, as in project disable.
	if err := ensurePersonalLockExcludes(root, &tx, true); err != nil {
		rep.Warnings = append(rep.Warnings, err.Error())
	}
	localSettingsPath := filepath.Join(root, localSettings)
	revoked, envRemoved, sedit, err := claudesettings.DeregisterEdit(root, disableRules, legacyEnvDefaults, p, claudesettings.Local)
	if errors.Is(err, claudesettings.ErrEnvMalformed) {
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("leaving the env block in %s alone, it is malformed: %v", localSettings, err))
		revoked, envRemoved, sedit, err = claudesettings.DeregisterEdit(root, disableRules, nil, p, claudesettings.Local)
	}
	if err = tx.recordApplied(localSettingsPath, sedit, err); err != nil {
		return rep, err
	}
	permissionStep(rep, revoked, localSettings, "removed ", "no ethos rules present")
	if len(envRemoved) > 0 {
		envStep(rep, envRemoved, "removed ", "")
	}
	hostEmptied := false
	if _, err := os.Lstat(host); !os.IsNotExist(err) {
		hedit, err := claudemd.DeregisterEdit(host, localImport, claudemd.WithRepository(p))
		if err = tx.recordApplied(host, hedit, err); err != nil {
			return rep, err
		}
		if hedit.Changed {
			rep.step("import", "done", "removed "+localImport+" from "+localHost)
			hostEmptied = len(hedit.After) == 0
		} else {
			rep.step("import", "already", "no import line present")
		}
	} else {
		rep.step("import", "already", "no import line present")
	}
	removedOn, onErr := removeLocalFile(on)
	afterLocalMarkerRemoved()
	if removedOn {
		tx.wroteGone(on)
	}
	if err := onErr; err != nil {
		return rep, err
	}
	if removedOn {
		rep.step("marker", "done", "deleted "+resolve.LocalEnabledFile)
	} else {
		rep.step("marker", "already", "no marker present")
	}
	if _, err := os.Lstat(filepath.Join(root, localGuide)); err == nil {
		rep.step("vendored", "kept", "guide left dormant at "+localGuide)
	}
	var offErr error
	if recordOff {
		var offWrote bool
		offWrote, offErr = ensureMarkerFile(off, p)
		if offWrote {
			tx.wroteFile(off, nil, 0o644)
			rep.step("disabled", "done", "wrote "+resolve.LocalDisabledFile)
		}
	} else {
		var offGone bool
		offGone, offErr = removeLocalFile(off)
		if offGone {
			tx.wroteGone(off)
		}
	}
	if offErr == nil {
		removeCreatedHost(rep, &tx, root, hostEmptied)
	}
	return rep, offErr
}

func ensureMarkerFile(path string, p layout.Policy) (wrote bool, err error) {
	if fi, err := os.Lstat(path); err == nil && fi.Mode().IsRegular() {
		return false, nil
	} else if !os.IsNotExist(err) {
		if err != nil {
			return false, err
		}
		return false, fmt.Errorf("%s is not a regular file", path)
	}
	err = writeVendored(path, nil, p)
	return landed(err), err
}

func removeLocalFile(path string) (removed bool, err error) {
	err = os.Remove(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	return err == nil, err
}

func checkExistingLocalTargets(root string, targets ...string) error {
	var existing []string
	for _, target := range targets {
		if _, err := os.Lstat(filepath.Join(root, target)); !os.IsNotExist(err) {
			existing = append(existing, target)
		}
	}
	return checkLocalTargets(context.Background(), root, existing...)
}

// ensureLockExcludes keeps the TED-15 sibling locks of the named host files
// out of git status. A repo that carries the TED-20 gitignore baseline already
// ignores them and nothing is written; otherwise the rules go to the clone's
// own info/exclude, never to a tracked file. With existingOnly, a host file
// that does not exist has no lock to ignore.
func ensureLockExcludes(root string, tx *fileTransaction, existingOnly bool, hosts ...string) error {
	var targets []string
	for _, host := range hosts {
		abs := filepath.Join(root, host)
		if existingOnly {
			if _, err := os.Lstat(abs); os.IsNotExist(err) {
				continue
			}
		}
		rel, err := filepath.Rel(root, layout.HostLockPath(abs))
		if err != nil {
			return err
		}
		targets = append(targets, filepath.ToSlash(rel))
	}
	return ensureLocalExcludes(root, tx, targets...)
}

func ensurePersonalLockExcludes(root string, tx *fileTransaction, existingOnly bool) error {
	if err := ensureLockExcludes(root, tx, existingOnly, localHost, localSettings); err != nil {
		return fmt.Errorf("keeping the sibling lock files out of git status: %w", err)
	}
	return nil
}

// sharedLockNames are the sibling locks the shared (project-scope) host files
// take, relative to the checkout root.
var sharedLockNames = []string{".CLAUDE.md.punt-import.lock", ".claude/.settings.json.punt-import.lock"}

// ensureSharedLockExcludes keeps the shared hosts' sibling locks out of git
// status. The error names the lock step: the underlying messages come from the
// personal-scope checks and would otherwise mislead.
func ensureSharedLockExcludes(root string, tx *fileTransaction, existingOnly bool) error {
	if err := ensureLockExcludes(root, tx, existingOnly, "CLAUDE.md", ".claude/settings.json"); err != nil {
		return fmt.Errorf("keeping the sibling lock files %s out of git status: %w", strings.Join(sharedLockNames, ", "), err)
	}
	return nil
}

func ensureLocalExcludes(root string, tx *fileTransaction, targets ...string) error {
	return ensureLocalExcludesCtx(context.Background(), root, tx, targets...)
}

// ensureLocalExcludesCtx is ensureLocalExcludes that gives up on a held exclude
// lock when ctx ends, with an error wrapping claudemd.ErrLockBusy.
func ensureLocalExcludesCtx(ctx context.Context, root string, tx *fileTransaction, targets ...string) error {
	if len(targets) == 0 {
		return nil
	}
	rules, err := pendingExcludeRules(ctx, root, targets)
	if err != nil {
		return err
	}
	if len(rules) > 0 {
		out, err := gitenv.Run(gitenv.Spec{
			Git: "git", Dir: root, Env: gitenv.Parsed(), Ctx: ctx,
			Args: []string{"rev-parse", "--path-format=absolute", "--git-path", "info/exclude"},
		})
		if err != nil {
			return fmt.Errorf("locating Git's local exclude file: %w", err)
		}
		path, err := gitenv.IndexPathOutput(out)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		// vox, quarry and biff append to the same file: hold its sibling lock
		// (the mandated name, beside it) and read it under the lock.
		if err := claudemd.WithLockContext(ctx, path, func() error { return appendExcludeRules(ctx, root, tx, path, targets) }); err != nil {
			return fmt.Errorf("writing %s: %w", path, err)
		}
	}
	return checkLocalTargets(ctx, root, targets...)
}

// localZoneProbe is a path inside the machine-local zone; ignoring it stands
// for ignoring .punt-labs/local/ as a whole.
const localZoneProbe = ".punt-labs/local/.zone"

// ExcludeLocalZone makes git ignore .punt-labs/local/ through
// .git/info/exclude, in the git directory worktrees share, and writes no
// tracked file. It does nothing when git already ignores the zone. The
// autorepair gitignore step calls it for a checkout no shared marker decides.
func ExcludeLocalZone(ctx context.Context, root string, p layout.Policy) (changed bool, err error) {
	tx := &fileTransaction{p: p}
	err = ensureLocalExcludesCtx(ctx, root, tx, localZoneProbe)
	// changed is whether bytes were written, whatever came after.
	changed = len(tx.written) > 0
	var refused *notIgnoredError
	if errors.As(err, &refused) {
		// Only the post-write check refusing names a defeating rule; a busy
		// lock or an I/O error passes through unchanged.
		d, cerr := defeatedBy(ctx, root)
		if cerr != nil {
			return changed, fmt.Errorf("%w (and the cause could not be determined: %v)", err, cerr)
		}
		if d != nil {
			return changed, d
		}
	}
	return changed, err
}

// notIgnoredError is the post-write check's refusal: git still does not ignore
// a path that must be ignored.
type notIgnoredError struct{ target string }

func (e *notIgnoredError) Error() string {
	return fmt.Sprintf("personal scope requires %s to be ignored by git", e.target)
}

// DefeatedError reports that the local-zone rule is in .git/info/exclude but a
// higher-priority rule (By, as "source:line pattern") un-ignores the zone. The
// rule is not appended again; the cause is for the repository owner to fix.
type DefeatedError struct{ Rule, By string }

func (e *DefeatedError) Error() string {
	return fmt.Sprintf("%s in .git/info/exclude is defeated by %s", e.Rule, e.By)
}

// defeatedBy returns the negation that keeps the zone tracked, or nil when the
// zone is ignored or no negation is the cause.
func defeatedBy(ctx context.Context, root string) (*DefeatedError, error) {
	excluded, err := localZoneExcluded(ctx, root)
	if err != nil {
		return nil, fmt.Errorf("asking git whether the zone is ignored: %w", err)
	}
	if excluded {
		return nil, nil
	}
	// check-ignore cannot name a winning negation for a directory that does
	// not exist yet, so read the ignore files that outrank info/exclude. The
	// last rule that matches the zone decides; a negation there is the cause.
	var by *DefeatedError
	for _, rel := range []string{".gitignore", ".punt-labs/.gitignore"} {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", rel, err)
		}
		base := path.Dir(rel)
		for i, line := range strings.Split(string(data), "\n") {
			negated, ok := zoneRuleMatches(base, line)
			if !ok {
				continue
			}
			if negated {
				by = &DefeatedError{Rule: "/" + LocalIgnoreRule, By: fmt.Sprintf("%s:%d %s", rel, i+1, strings.TrimSpace(line))}
			} else {
				by = nil
			}
		}
	}
	return by, nil
}

// LocalZoneExcluded reports whether git ignores the whole .punt-labs/local/
// directory in this clone, by a rule in .gitignore or in .git/info/exclude.
func LocalZoneExcluded(root string) (bool, error) {
	return localZoneExcluded(context.Background(), root)
}

func localZoneExcluded(ctx context.Context, root string) (bool, error) {
	dir := strings.TrimSuffix(LocalIgnoreRule, "/")
	matches, err := gitIgnoreMatchesInScope(ctx, root, []string{dir, dir + "/"}, true)
	if err != nil {
		return false, err
	}
	bare, directory := matches[dir], matches[dir+"/"]
	return directoryRuleExcludes(bare, directory, directory.pattern != "" && !strings.HasPrefix(directory.pattern, "!")), nil
}

// HasLegacyGitignoreBlock reports whether the .gitignore at repoRoot still
// holds the managed block earlier releases wrote. Such a repo keeps the full
// conversion whether or not it has a marker.
func HasLegacyGitignoreBlock(repoRoot string) (bool, error) {
	original, err := readIgnoreSource(repoRoot, ".gitignore")
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, fmt.Errorf("reading .gitignore: %w", err)
	}
	_, retiring := removeLegacyManagedRules(original)
	return len(retiring) > 0, nil
}

// pendingExcludeRules returns the rules for the targets git does not ignore
// now. A target that a later negation un-ignores counts as not ignored, whether
// or not the rule text is already in the file.
func pendingExcludeRules(ctx context.Context, root string, targets []string) ([]string, error) {
	var probes []string
	zone := false
	for _, target := range targets {
		if target == localZoneProbe {
			zone = true
			continue
		}
		probes = append(probes, target)
	}
	matches := map[string]gitIgnoreMatch{}
	if len(probes) > 0 {
		var err error
		if matches, err = gitIgnoreMatchesInScope(ctx, root, probes, true); err != nil {
			return nil, err
		}
	}
	var rules []string
	if zone {
		// A match on one file name proves nothing about the directory (a
		// `.punt-labs/local/.*` rule ignores `.zone` only): ask for the
		// directory's own rule.
		excluded, err := localZoneExcluded(ctx, root)
		if err != nil {
			return nil, err
		}
		if !excluded {
			rules = append(rules, "/"+LocalIgnoreRule)
		}
	}
	for _, target := range probes {
		if pattern := matches[target].pattern; pattern == "" || strings.HasPrefix(pattern, "!") {
			rule := "/" + target
			switch target {
			case localGuide, resolve.LocalEnabledFile, resolve.LocalDisabledFile:
				rule = "/.punt-labs/local/ethos/"
			}
			if !contains(rules, rule) {
				rules = append(rules, rule)
			}
		}
	}
	return rules, nil
}

// appendExcludeRules recomputes which targets are still unignored, now that the
// file's sibling lock is held, appends their rules, and records the edit it
// made (the bytes it read and wrote) with the transaction. Rollback restores
// the file to what it read, plus the lines that cover the lock files, which
// stay for as long as the locks do.
func appendExcludeRules(ctx context.Context, root string, tx *fileTransaction, path string, targets []string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	rules, err := pendingExcludeRules(ctx, root, targets)
	if err != nil || len(rules) == 0 {
		return err
	}
	before, err := snapshotFile(path)
	if err != nil {
		return err
	}
	if before.exists && !before.mode.IsRegular() {
		return fmt.Errorf("local Git exclude file %s is not a regular file", path)
	}
	if !before.exists {
		before.mode = 0o644
	}
	rules = withoutStandingRules(before.data, rules)
	defer func() { tx.protectRules(path, root, rules, targets) }()
	if len(rules) == 0 {
		return nil
	}
	after := appendLines(before.data, rules)
	next := fileSnapshot{path: path, mode: before.mode, data: after, exists: true}
	if err := next.replace(tx.p); err != nil {
		return err
	}
	// The rename has happened: record the edit before reporting a sync failure.
	syncErr := syncExclude(tx.p, path)
	var keep []string
	for _, r := range rules {
		if strings.HasSuffix(r, ".punt-import.lock") {
			keep = append(keep, r)
		}
	}
	return tx.recordApplied(path, layout.FileEdit{
		Path: path, Changed: true, Existed: before.exists, Mode: before.mode, Installed: before.mode, Before: before.data, After: after,
	}, syncErr, keep...)
}

var syncExclude = layout.SyncRepositoryDestination

func checkLocalTargets(ctx context.Context, root string, targets ...string) error {
	if len(targets) == 0 {
		return nil
	}
	if !filepath.IsAbs(root) || root != filepath.Clean(root) {
		return fmt.Errorf("invalid checkout root %q", root)
	}
	// The zone probe stands for the whole directory: a dotfile name alone can be
	// ignored by `.punt-labs/local/.*` while ordinary names stay stageable.
	// Ask for the directory rule itself and probe an ordinary name too.
	var expanded []string
	for _, t := range targets {
		if t != localZoneProbe {
			expanded = append(expanded, t)
			continue
		}
		zoneIgnored, err := localZoneExcluded(ctx, root)
		if err != nil {
			return err
		}
		if !zoneIgnored {
			return &notIgnoredError{target: LocalIgnoreRule}
		}
		expanded = append(expanded, t, strings.TrimSuffix(t, ".zone")+"zone")
	}
	targets = expanded
	matches, err := gitIgnoreMatchesInScope(ctx, root, targets, true)
	if err != nil {
		return err
	}
	for _, target := range targets {
		if pattern := matches[target].pattern; pattern == "" || strings.HasPrefix(pattern, "!") {
			return &notIgnoredError{target: target}
		}
		for path := filepath.Join(root, target); path != root; path = filepath.Dir(path) {
			fi, err := os.Lstat(path)
			if os.IsNotExist(err) {
				continue
			}
			if err != nil {
				return err
			}
			if fi.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("personal target %s crosses symlink %s", target, path)
			}
		}
	}
	args := append([]string{"ls-files", "-z", "--cached", "--"}, targets...)
	out, err := gitenv.Run(gitenv.Spec{Git: "git", Dir: root, Args: args, Env: gitenv.Parsed(), Ctx: ctx})
	if err != nil {
		return fmt.Errorf("checking tracked personal files: %w", err)
	}
	if first, _, _ := bytes.Cut(out, []byte{0}); len(first) != 0 {
		return fmt.Errorf("personal target %s is tracked by git", first)
	}
	return nil
}

// withoutStandingRules drops each rule whose exact line is already in data with
// no negation after it: appending it again changes nothing git evaluates, and a
// rule defeated from another file would otherwise gain a copy on every run. A
// later negation in the same file does beat the rule, so then it is appended.
func withoutStandingRules(data []byte, rules []string) []string {
	lines := strings.Split(string(data), "\n")
	var out []string
	for _, rule := range rules {
		last := -1
		for i, l := range lines {
			if strings.TrimRight(l, "\r") == rule {
				last = i
			}
		}
		standing := last >= 0
		for _, l := range lines[last+1:] {
			if standing && strings.HasPrefix(strings.TrimSpace(l), "!") {
				standing = false
			}
		}
		if !standing {
			out = append(out, rule)
		}
	}
	return out
}

// ensureTargetLockExclude keeps the sibling lock of a linked host's target out
// of git status when the target is in the checkout: edits through the link take
// that lock too.
func ensureTargetLockExclude(root, host, target string, tx *fileTransaction, existingOnly bool) error {
	if target == host {
		return nil
	}
	rel, err := filepath.Rel(root, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil
	}
	return ensureLockExcludes(root, tx, existingOnly, rel)
}

// afterLocalMarkerRemoved is a test seam: it runs once personal disable has
// looked for the enabled marker, before anything else is written.
var afterLocalMarkerRemoved = func() {}

// LocalZoneIgnored reports whether git ignores .punt-labs/local/ by any rule,
// .git/info/exclude and the user's global excludes included. A personal
// checkout is protected by those, since it writes no tracked ignore file;
// LocalIgnored asks only about repository-owned rules.
func LocalZoneIgnored(ctx context.Context, root string) (bool, error) {
	return localZoneExcluded(ctx, root)
}

// recordCreatedHost notes in the local zone that this enable created
// CLAUDE.local.md, so disable may delete it and no other file by that name.
func recordCreatedHost(root string, tx *fileTransaction, p layout.Policy) error {
	path := filepath.Join(root, createdHost)
	if err := tx.snapshot(path); err != nil {
		return err
	}
	data := []byte(localHost + "\n")
	werr := writeVendored(path, data, p)
	if landed(werr) {
		tx.wroteFile(path, data, 0o644)
	}
	return werr
}

// createdHostRecorded reports whether the record names CLAUDE.local.md.
func createdHostRecorded(root string) bool {
	data, err := os.ReadFile(filepath.Join(root, createdHost))
	return err == nil && strings.TrimSpace(string(data)) == localHost
}

// removeCreatedHost deletes CLAUDE.local.md when ethos's own enable created it
// (the record exists) and removing the import left it with no bytes, then
// deletes the record. A file that existed before enable, even an empty one, has
// no record and stays; so does a created file that now holds other lines (the
// standard, TED-15: disable leaves every other byte alone). It runs last, after
// every step that can fail, under the host's lock, and only while the file is
// still empty. A failure is a warning: the disable itself is complete.
func removeCreatedHost(rep *Report, tx *fileTransaction, root string, emptied bool) {
	if !emptied || !createdHostRecorded(root) {
		return
	}
	// The record is a file disable deletes, so it gets the check every other
	// local file gets: ignored and untracked. A staged or committed record is
	// not ours to delete, and the host stays with it.
	if err := checkLocalTargets(context.Background(), root, createdHost); err != nil {
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("kept %s and %s: %v", localHost, createdHost, err))
		return
	}
	host := filepath.Join(root, localHost)
	removed := false
	err := claudemd.WithTargetLocks(host, host, func() error {
		info, serr := os.Lstat(host)
		if serr != nil || !info.Mode().IsRegular() || info.Size() != 0 {
			return nil
		}
		if rerr := os.Remove(host); rerr != nil {
			return rerr
		}
		removed = true
		return nil
	})
	if err != nil {
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("could not remove the empty %s: %v", localHost, err))
		return
	}
	if !removed {
		return
	}
	tx.forget(host)
	rec := filepath.Join(root, createdHost)
	if _, rerr := removeLocalFile(rec); rerr != nil {
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("could not remove %s: %v", createdHost, rerr))
	}
	rep.step("host", "done", "deleted "+localHost+" (ethos created it and it held only the ethos import)")
}

// StaysOffNote says why a project enable leaves the checkout off: a personal
// disable wrote the local disabled marker, which only a personal enable removes
// (TED-24, TED-9). It is empty when no such marker exists.
func StaysOffNote(checkout string) string {
	if _, err := os.Lstat(filepath.Join(checkout, resolve.LocalDisabledFile)); err != nil {
		return ""
	}
	return "this checkout stays off because of " + resolve.LocalDisabledFile + "; `ethos enable` turns it on here" // msgguard: allow the user chooses a personal enable to turn the checkout on
}

// samePath reports whether a and b name the same file by directory and name,
// whatever links the directories pass through. The file itself is compared by
// name: a link to another file is not the same path.
func samePath(a, b string) bool {
	if a == b {
		return true
	}
	da, errA := filepath.EvalSymlinks(filepath.Dir(a))
	db, errB := filepath.EvalSymlinks(filepath.Dir(b))
	return errA == nil && errB == nil && da == db && filepath.Base(a) == filepath.Base(b)
}
