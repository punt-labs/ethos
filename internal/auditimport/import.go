package auditimport

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/punt-labs/ethos/v4/internal/audit"
	"github.com/punt-labs/ethos/v4/internal/layout"
	"github.com/punt-labs/ethos/v4/internal/lineguard"
	"github.com/punt-labs/ethos/v4/internal/mission"
	"github.com/punt-labs/ethos/v4/internal/session"
)

// MigrateWithPolicy consolidates associated legacy sessions in the shared
// local archive, never in a tracked file, in either recording mode. Old global
// files are retained: an older process can still have one open for append, so a
// successful copy is not proof that deleting it is safe. Queries multiset-union
// those sources with the archive; retries do not duplicate legacy losses.
func MigrateWithPolicy(p layout.Policy, globalSessionsDir string, dryRun bool, out io.Writer) error {
	files, err := EnumerateLegacyFiles(globalSessionsDir)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		fmt.Fprintln(out, "nothing to migrate")
		return nil
	}
	associated, err := associatedSessions(p)
	if err != nil {
		return err
	}
	checkout := filepath.Dir(filepath.Dir(p.CheckoutRecordRoot()))
	for _, file := range files {
		id := strings.TrimSuffix(filepath.Base(file), ".audit.jsonl")
		if !associated[id] {
			fmt.Fprintf(out, "skip %s: no repo-tree session\n", id)
			continue
		}
		r, err := migrateAuditSession(context.Background(), p, checkout, id, file, dryRun, false)
		if err != nil {
			return fmt.Errorf("migrating session %s (legacy source retained): %w", id, err)
		}
		switch {
		case r.noop:
			fmt.Fprintf(out, "noop %s: already migrated; source retained\n", id)
		case dryRun:
			fmt.Fprintf(out, "migrate %s: %d new entries (dry-run); source retained\n", id, r.added)
		default:
			fmt.Fprintf(out, "migrate %s: %d new entries; source retained\n", id, r.added)
		}
	}
	return nil
}

// AuditImport is one session ImportGlobalAudit copied into the local archive.
// Deleted is whether the global file was removed, which requires the
// session's roster to name this repository and no other; a session
// associated only by a repository stream is imported but kept global.
// NoSignal is a session with no roster checkout and no repository stream:
// nothing names its owner, so the repository that upgrades first takes a
// redacted copy and the global file is kept untouched for any other owner.
type AuditImport struct {
	Session  string
	Lines    int  // entries added to the archive; 0 when it already held them
	Noop     bool // the archive already held exactly this content
	Deleted  bool
	NoSignal bool
}

// AuditImportFailure is a session ImportGlobalAudit left in place. Reason
// names the cause, never a line of the file.
type AuditImportFailure struct {
	Session string
	Reason  string
	// Err is the cause when one is available; a context error here means the
	// file's own import outlived the budget and the global copy stays.
	Err error
}

// AuditImportResult is what ImportGlobalAudit did. Unowned lists sessions
// whose global roster names another checkout; they are another repository's
// and are left alone.
type AuditImportResult struct {
	Done    []AuditImport
	Failed  []AuditImportFailure
	Unowned []string
	// Remaining is the number of files not attempted because the context was
	// done; the next run takes them.
	Remaining int
}

// ReasonNoAuditOwner is the residual reason for a global audit file nothing
// associates with a repository: imported here, kept global.
const ReasonNoAuditOwner = "no owner signal; global copy kept"

// ImportGlobalAudit imports every global session audit file
// (<globalSessionsDir>/*.audit.jsonl, v3.0-v3.11) that may belong to this
// repository into the shared local archive, redacted. A session's global
// roster (<globalSessionsDir>/<id>.yaml) naming one of roots as its checkout
// is one signal; a repository stream for the session, or no signal at all
// (every roster before v4.13.0 has no checkout and the audit lines carry no
// repository), is imported too. Every successful import deletes the global
// file once the archive has been read back equal to what was written: the
// redacted archive is the retained copy (operator ruling, DES-084). Only a
// roster naming another checkout is skipped. It prints nothing
// and keeps going past a session it cannot import. When ctx is done it
// returns after the file in progress and counts the rest in Remaining.
func ImportGlobalAudit(ctx context.Context, p layout.Policy, globalSessionsDir string, roots ...string) (AuditImportResult, error) {
	var res AuditImportResult
	files, err := EnumerateLegacyFiles(globalSessionsDir)
	if err != nil {
		return res, err
	}
	if len(files) == 0 {
		return res, nil
	}
	streams, err := associatedSessions(p)
	if err != nil {
		return res, err
	}
	checkout := filepath.Dir(filepath.Dir(p.CheckoutRecordRoot()))
	attempted := 0
	for i, file := range files {
		if ctx.Err() != nil {
			res.Remaining = len(files) - i
			break
		}
		id := strings.TrimSuffix(filepath.Base(file), ".audit.jsonl")
		owner, named, unreadable := rosterCheckout(globalSessionsDir, id)
		if unreadable {
			res.Failed = append(res.Failed, AuditImportFailure{Session: id, Reason: ReasonRosterUnreadable})
			continue
		}
		if named && !namesAny(owner, roots) {
			res.Unowned = append(res.Unowned, id)
			continue
		}
		r, err := migrateAuditSession(ctx, p, checkout, id, file, false, true)
		if err != nil {
			if ctx.Err() != nil {
				// attempted counts files that finished and so used the
				// budget; a file that failed fast did not, and must not
				// shield the one after it from being recorded.
				if attempted > 0 {
					// Earlier files used the budget; this one gets a fresh
					// budget next run, as do the files after it.
					res.Remaining = len(files) - i
					break
				}
				// A whole budget was not enough for this file, and the
				// files after it are at least as large (smallest first):
				// none would finish. Each is reported once; its global copy
				// stays.
				for _, rest := range files[i:] {
					rid := strings.TrimSuffix(filepath.Base(rest), ".audit.jsonl")
					res.Failed = append(res.Failed, AuditImportFailure{Session: rid, Reason: err.Error(), Err: err})
				}
				break
			}
			res.Failed = append(res.Failed, AuditImportFailure{Session: id, Reason: err.Error(), Err: err})
			continue
		}
		attempted++
		imp := AuditImport{Session: id, Lines: r.added, Noop: r.noop, NoSignal: !named && !streams[id]}
		// The import is the redacted archive of this file; a session another
		// checkout owns never reaches here (Unowned above). Pre-redaction
		// bytes are not kept once archived, whether or not a roster names
		// this checkout: an unnamed session (no roster at all, as v3.11
		// wrote) is still this repository's to retire.
		if err := removeGlobalAudit(file); err != nil {
			res.Failed = append(res.Failed, AuditImportFailure{Session: id, Reason: err.Error()})
			continue
		}
		imp.Deleted = true
		res.Done = append(res.Done, imp)
	}
	return res, nil
}

// ReasonRosterUnreadable is the residual reason for a global audit file
// whose roster exists but cannot be read: the one signal that could name
// another repository as owner is unavailable, so the file is kept.
const ReasonRosterUnreadable = "roster unreadable; global copy kept"

// rosterCheckout reads the checkout the global roster of session id names.
// named is false when there is no roster or it carries no checkout.
// unreadable is true when a roster file exists but cannot be loaded: the
// caller must not treat that as no signal, since the roster is what stops
// one repository from taking another's session.
func rosterCheckout(globalSessionsDir, id string) (checkout string, named, unreadable bool) {
	// A roster the filesystem will not hand over is unreadable. A roster
	// that reads but does not parse is an older shape (every roster before
	// v4.13.0 names no checkout) and counts as no signal, as the design says.
	if _, err := os.ReadFile(filepath.Join(globalSessionsDir, id+".yaml")); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", false, true
	}
	roster, err := session.NewStore(filepath.Dir(globalSessionsDir)).Load(id)
	if err != nil || roster.Checkout == "" {
		return "", false, false
	}
	return filepath.Clean(roster.Checkout), true, false
}

// namesAny reports whether checkout is one of roots under the path rule.
func namesAny(checkout string, roots []string) bool {
	for _, root := range roots {
		if root != "" && mission.SamePath(checkout, filepath.Clean(root)) {
			return true
		}
	}
	return false
}

// associatedSessions is the set of session IDs the repository holds a stream
// for, in any layer: the ownership signal for a global audit file.
func associatedSessions(p layout.Policy) (map[string]bool, error) {
	streams, err := audit.ListStreams(p)
	if err != nil {
		return nil, err
	}
	associated := map[string]bool{}
	for _, s := range streams {
		if s.Namespace == audit.SessionNS {
			associated[s.Session] = true
		}
	}
	return associated, nil
}

// removeGlobalAudit deletes a global audit file and its crash-staged twin.
func removeGlobalAudit(file string) error {
	for _, path := range []string{file, file + StagedSuffix} {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("removing imported global audit file: %w", err)
		}
	}
	return nil
}

// sessionGuard, when a test sets it, replaces the guard migrateAuditSession
// applies. Production code leaves it nil and calls SessionLineGuardFor
// directly, so the mission writer registry sees that call.
var sessionGuard func(checkout string) lineguard.LineGuard

// SetSessionGuard replaces the per-session guard for a test in another package
// and returns the function that restores it.
func SetSessionGuard(g func(checkout string) lineguard.LineGuard) (restore func()) {
	prev := sessionGuard
	sessionGuard = g
	return func() { sessionGuard = prev }
}

type auditSessionResult struct {
	added int  // entries newly written to the archive
	noop  bool // the archive already held exactly this content
}

// migrateAuditSession merges one global session file into the session's local
// archive under the stream lock. quiet suppresses the stderr notice. A write
// is read back and compared before it returns.
func migrateAuditSession(ctx context.Context, p layout.Policy, checkout, id, file string, dryRun, quiet bool) (auditSessionResult, error) {
	var res auditSessionResult
	s := audit.Stream{Namespace: audit.SessionNS, Session: id}
	err := audit.WithStreamLock(p, s, func() error {
		// Include a crash-staged old global file without creating more
		// staging there. New staging belongs exclusively to S.LocalRoot.
		var input []Line
		for _, path := range []string{file, file + StagedSuffix} {
			lines, err := ReadLegacyLines(path)
			if err != nil && !os.IsNotExist(err) {
				return err
			}
			input = append(input, lines...)
		}
		lines, err := RedactLegacyLines(ctx, input, checkout)
		if err != nil {
			return err
		}
		// A global file merges into the session's existing archive, whatever
		// its date (ArchiveDir prefers an existing directory); only a
		// session with no archive yet gets one dated today.
		dir, err := audit.ArchiveDir(p, s, time.Now().UTC().Format(audit.SessionDateFormat))
		if err != nil {
			return err
		}
		path := filepath.Join(dir, "audit.jsonl")
		data, err := audit.ReadStream(p, s)
		if err != nil {
			return err
		}
		var existing []Line
		payloads := map[string]string{}
		guard := lineguard.SessionLineGuardFor(checkout)
		if sessionGuard != nil {
			guard = sessionGuard(checkout)
		}
		for _, l := range data.Legacy {
			if err := ctx.Err(); err != nil {
				return err
			}
			// Existing frozen identities cannot be rewritten to make them safe.
			clean, _, _ := guard(l.Raw)
			before, err := audit.CanonicalPayload(l.Raw)
			if err != nil {
				return err
			}
			after, err := audit.CanonicalPayload(clean)
			if err != nil || !bytes.Equal(before, after) {
				return fmt.Errorf("unsafe immutable legacy audit source %s: original retained", l.Source)
			}
			key, err := audit.CheckLegacyIdentity(audit.SessionNS, clean, payloads)
			if err != nil {
				return err
			}
			existing = append(existing, Line{Key: key, Raw: clean})
		}
		counts := map[string]int{}
		var body []byte
		for _, l := range existing {
			counts[l.Key]++
			body = append(body, l.Raw...)
			body = append(body, '\n')
		}
		added := 0
		var notes []*Note
		for _, l := range lines {
			if err := ctx.Err(); err != nil {
				return err
			}
			// Final byte guard covers all added payload fields, including fields
			// the older structured migration pass did not recognize.
			l.Raw, _, _ = guard(l.Raw)
			l.Key, err = audit.CheckLegacyIdentity(audit.SessionNS, l.Raw, payloads)
			if err != nil {
				return err
			}
			if counts[l.Key] > 0 {
				counts[l.Key]--
				continue
			}
			// Legacy eligibility is always private, including a raw input
			// that happens to carry a newer record field.
			body = append(body, l.Raw...)
			body = append(body, '\n')
			added++
			notes = append(notes, l.Note)
		}
		if dryRun {
			if !quiet {
				NoticeMigratedFile(id, notes, added, true)
			}
			res.added = added
			return nil
		}
		prior, err := os.ReadFile(path)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if err == nil && bytes.Equal(prior, body) {
			res.noop = true
			return nil
		}
		if err := audit.InvalidateAppendFloor(p, s); err != nil {
			return err
		}
		if err := audit.ReplaceLocalFile(p, path, body); err != nil {
			return err
		}
		got, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("reading back the archive: %w", err)
		}
		if !bytes.Equal(got, body) {
			return fmt.Errorf("the archive differs from what was written")
		}
		if !quiet {
			NoticeMigratedFile(id, notes, added, false)
		}
		res.added = added
		return nil
	})
	return res, err
}

// RedactGlobalAudit redacts, in place, every global session audit file
// (<globalSessionsDir>/*.audit.jsonl) in which a line has something to
// redact. It is what runs where no repository may be written: the files live
// under ~/.punt-labs, ethos's own store, and a credential in one must not
// outlast an upgrade. A file with nothing to redact is not touched. It returns
// the sessions it rewrote and the ones it could not, and keeps going past a
// failure. When ctx is done it returns what it has.
func RedactGlobalAudit(ctx context.Context, globalSessionsDir string) (rewritten []string, failed []AuditImportFailure, err error) {
	files, err := EnumerateLegacyFiles(globalSessionsDir)
	if err != nil {
		return nil, nil, err
	}
	for _, file := range files {
		if ctx.Err() != nil {
			break
		}
		id := strings.TrimSuffix(filepath.Base(file), ".audit.jsonl")
		// The append path writes under this per-session lock; hold it from
		// before the read until the replacement, or an append in between is
		// lost. A busy lock defers the session; it is never rewritten without.
		var changed bool
		rerr := session.NewStore(filepath.Dir(globalSessionsDir)).WithSessionLockWithin(id, redactLockBudget, func() error {
			var ierr error
			changed, ierr = redactPhysicalFiles(ctx, file)
			return ierr
		})
		switch {
		case rerr != nil && ctx.Err() != nil:
		case rerr != nil:
			failed = append(failed, AuditImportFailure{Session: id, Reason: rerr.Error(), Err: rerr})
		case changed:
			rewritten = append(rewritten, id)
		}
	}
	if len(files) > 0 && len(failed) == 0 && ctx.Err() == nil {
		// A retry finds the files already redacted and writes nothing, so it
		// confirms the directory entries an earlier run could not.
		if serr := syncDir(globalSessionsDir); serr != nil {
			derr := &layout.InstallDurabilityError{Path: globalSessionsDir, Err: serr}
			failed = append(failed, AuditImportFailure{Session: "sessions", Reason: derr.Error(), Err: derr})
		}
	}
	return rewritten, failed, nil
}

// redactLockBudget is how long redaction waits for a session's lock before it
// defers that session.
var redactLockBudget = 2 * time.Second

// afterRedactRead runs between reading a file and installing its redacted copy;
// a test appends an entry there to prove the lock excludes the append path.
var afterRedactRead = func() {}

// syncFile and syncDir make a redaction durable; tests replace them to inject a
// failure that a real filesystem will not produce.
var (
	syncFile = (*os.File).Sync
	syncDir  = syncDirectory
)

// redactFileInPlace rewrites file through a temporary file in its own
// directory when any line changes under redaction, and reports whether it did.
func redactFileInPlace(ctx context.Context, file string) (bool, error) {
	lines, err := ReadLegacyLines(file)
	if err != nil {
		return false, err
	}
	out, err := RedactLegacyLines(ctx, lines, "")
	afterRedactRead()
	if err != nil {
		return false, err
	}
	var buf bytes.Buffer
	changed := false
	for i, l := range out {
		if !bytes.Equal(l.Raw, lines[i].Raw) {
			changed = true
		}
		buf.Write(l.Raw)
		buf.WriteByte('\n')
	}
	if !changed {
		return false, nil
	}
	info, err := os.Stat(file)
	if err != nil {
		return false, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(file), layout.DotTempPattern(filepath.Base(file)))
	if err != nil {
		return false, fmt.Errorf("staging %s: %w", file, err)
	}
	name := tmp.Name()
	_, werr := tmp.Write(buf.Bytes())
	if werr == nil {
		werr = syncFile(tmp)
	}
	cerr := tmp.Close()
	if err := errors.Join(werr, cerr, os.Chmod(name, info.Mode().Perm())); err != nil {
		_ = os.Remove(name)
		return false, fmt.Errorf("writing %s: %w", name, err)
	}
	if err := os.Rename(name, file); err != nil {
		_ = os.Remove(name)
		return false, fmt.Errorf("replacing %s: %w", file, err)
	}
	// The redaction is in place; until the directory entry is durable a crash
	// can bring the credential back, so a failed sync is reported, not hidden.
	if err := syncDir(filepath.Dir(file)); err != nil {
		return true, &layout.InstallDurabilityError{Path: file, Err: err}
	}
	return true, nil
}

// redactPhysicalFiles redacts every file EnumerateLegacyFiles folds into the
// canonical name: the file itself and an interrupted migration's staged copy,
// which may be the only copy. It reports whether any was rewritten.
func redactPhysicalFiles(ctx context.Context, file string) (bool, error) {
	wrote := false
	var errs []error
	for _, path := range []string{file, file + StagedSuffix} {
		changed, err := redactFileInPlace(ctx, path)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		wrote = wrote || changed
	}
	return wrote, errors.Join(errs...)
}
