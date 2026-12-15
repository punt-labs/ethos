package hook

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/punt-labs/ethos/v4/internal/audit"
	"github.com/punt-labs/ethos/v4/internal/gitenv"
)

// SealOptions configures a local archive and optional full publication run.
type SealOptions struct {
	DryRun  bool
	Verbose bool
	// CommitBudget limits local archival (not required publication). Zero
	// leaves a normal seal unbudgeted.
	CommitBudget time.Duration
	// BlockStaged makes a staged audit copy the guard would change fail the seal,
	// which blocks the commit. Only the pre-commit seal sets it; any other caller
	// archives, reports the copy as a warning and publishes nothing.
	BlockStaged bool
	// Out receives per-stream dry-run/verbose reporting. Nil discards it.
	Out io.Writer
	// StartDate returns an authoritative session start date (YYYY-MM-DD).
	// An existing archive directory wins; otherwise an empty result falls back
	// to the first live line's date, then now.
	StartDate func(sessionID string) string

	// predated collects the timestamps of rows that were published before the
	// current guard and are left as history.
	predated *[]int64
	// unarchived collects the flagged rows the seal left in a work-tree copy of
	// the publication tree: they are in no archive.
	unarchived *[]audit.Line

	checkpointHistory bool
	beforePublication func()
	beforeStage       func()
}

// SealResult separates local archive completion from publication completion.
type SealResult struct {
	SessionsSealed int
	LinesSealed    int
	ChunksStaged   int
	// Withheld counts the sealed rows kept out of publication because the
	// guard would change them now, not reported by an earlier run. They stay in
	// the local archive.
	Withheld int
	// WithheldRows names those rows, by stream and timestamp.
	WithheldRows []WithheldRow
	// PublishedBefore names rows already in HEAD that the current guard would
	// change: published before the guard knew the field. They are history, are
	// left, and are reported once so they can be scrubbed forward.
	PublishedBefore []WithheldRow
	// Unarchived names flagged rows that exist only in a work-tree copy of the
	// publication tree (Reason is that file): the seal archives and publishes
	// neither, and reports them once.
	Unarchived []WithheldRow
	// Warnings are whole lines for the user that no row cursor tracks, such as
	// a publication skipped for a staged copy. Notice includes them.
	Warnings []string
	// Deferred is retained for caller compatibility. Local archival is never
	// deferred merely because a record tree is gitlink-mounted or ignored.
	Deferred bool

	// cursors hold the withheld-row records to save once a caller has shown the
	// Notice, so a row is reported by the first caller that prints, not by one
	// that discards the result.
	cursors []withheldCursor
}

// WithheldRow names one sealed row kept out of publication.
type WithheldRow struct {
	Stream string
	TS     int64
	// Reason is empty for a row the guard would change, and names the cause
	// otherwise.
	Reason string
}

// Notice returns the lines a caller must show the user, empty when the seal
// withheld nothing new and found no row published before the current guard.
func (r SealResult) Notice() string {
	var b strings.Builder
	for _, w := range r.Warnings {
		fmt.Fprintf(&b, "ethos: audit seal: %s\n", w)
	}
	if r.Withheld > 0 {
		var guarded []string
		byReason := map[string][]string{}
		for _, w := range r.WithheldRows {
			row := fmt.Sprintf("%s at %s", w.Stream, audit.FormatLineTS(w.TS))
			if w.Reason == "" {
				guarded = append(guarded, row)
			} else {
				byReason[w.Reason] = append(byReason[w.Reason], row)
			}
		}
		reasons := make([]string, 0, len(byReason))
		for reason := range byReason {
			reasons = append(reasons, reason)
		}
		sort.Strings(reasons)
		if len(guarded) > 0 {
			fmt.Fprintf(&b, "ethos: audit seal: withheld %d sealed audit row(s) from publication: they hold content the current redaction would change; they stay in the local archive (%s)\n",
				len(guarded), strings.Join(guarded, ", "))
		}
		for _, reason := range reasons {
			rows := byReason[reason]
			fmt.Fprintf(&b, "ethos: audit seal: withheld %d sealed audit row(s) from publication: %s; they stay in the local archive (%s)\n",
				len(rows), reason, strings.Join(rows, ", "))
		}
	}
	byFile := map[string][]string{}
	var files []string
	for _, w := range r.Unarchived {
		if _, ok := byFile[w.Reason]; !ok {
			files = append(files, w.Reason)
		}
		byFile[w.Reason] = append(byFile[w.Reason], fmt.Sprintf("%s at %s", w.Stream, audit.FormatLineTS(w.TS)))
	}
	sort.Strings(files)
	for _, f := range files {
		fmt.Fprintf(&b, "ethos: audit seal: %d audit row(s) were not archived: they hold content the current redaction would change and exist only in the work-tree copy %s (%s)\n",
			len(byFile[f]), f, strings.Join(byFile[f], ", "))
	}
	if len(r.PublishedBefore) > 0 {
		rows := make([]string, 0, len(r.PublishedBefore))
		for _, w := range r.PublishedBefore {
			rows = append(rows, fmt.Sprintf("%s at %s", w.Stream, audit.FormatLineTS(w.TS)))
		}
		fmt.Fprintf(&b, "ethos: audit seal: %d audit row(s) were published before the current guard and hold content it would change; they are in history and were left as they are (%s)\n",
			len(r.PublishedBefore), strings.Join(rows, ", "))
	}
	return b.String()
}

// Acknowledge records the withheld rows as shown. A caller calls it after it
// has printed or returned the Notice, never before.
func (r SealResult) Acknowledge() error {
	// Two cursors of one record (the rows found at archive time and at
	// publication) are saved as one, so neither overwrites the other's rows.
	var order []string
	byPath := map[string]withheldCursor{}
	for _, c := range r.cursors {
		have, ok := byPath[c.path]
		if !ok {
			order = append(order, c.path)
			byPath[c.path] = c
			continue
		}
		seen := map[int64]bool{}
		for _, ts := range have.known {
			seen[ts] = true
		}
		for _, ts := range c.known {
			if !seen[ts] {
				have.known = append(have.known, ts)
			}
		}
		byPath[c.path] = have
	}
	var errs []error
	for _, path := range order {
		errs = append(errs, byPath[path].save())
	}
	return errors.Join(errs...)
}

// warn adds a warning line the user must see.
func (r *SealResult) warn(w string) { r.Warnings = append(r.Warnings, escapeControl(w)) }

// addPublishedBefore adds rows HEAD already holds in a copy the guard would
// change. A row found both at archive time and at publication is reported once.
func (r *SealResult) addPublishedBefore(rows ...WithheldRow) {
	for _, w := range rows {
		if !slices.Contains(r.PublishedBefore, w) {
			r.PublishedBefore = append(r.PublishedBefore, w)
		}
	}
}

// Report writes the Notice to w and, once that succeeds, acknowledges it.
func (r SealResult) Report(w io.Writer) error {
	n := r.Notice()
	if n == "" {
		return r.Acknowledge()
	}
	if _, err := io.WriteString(w, n); err != nil {
		return fmt.Errorf("writing audit seal notice: %w", err)
	}
	return r.Acknowledge()
}

// ReportFailed writes the Notice to w without acknowledging it. A seal that
// failed in full mode blocks the commit, so what it withheld is shown but not
// yet reported: the next seal that succeeds reports it.
func (r SealResult) ReportFailed(w io.Writer) error {
	if n := r.Notice(); n != "" {
		if _, err := io.WriteString(w, n); err != nil {
			return fmt.Errorf("writing audit seal notice: %w", err)
		}
	}
	return nil
}

// SealRepo archives all known session and mission streams under the supplied
// canonical store root. Blame archival never accesses the Git index. Full mode
// additionally publishes eligible copies; failure retains the local archive.
// Linked-checkout callers must use SealRepoWithPolicy with their roots snapshot.
func SealRepo(repoRoot string, now time.Time, opts SealOptions) (SealResult, error) {
	p, err := auditPolicy(repoRoot)
	if err != nil {
		return SealResult{}, err
	}
	return SealRepoWithPolicy(p, now, opts)
}

func reportf(opts SealOptions, format string, args ...any) {
	if opts.Out != nil && (opts.Verbose || opts.DryRun) {
		fmt.Fprintf(opts.Out, format, args...)
	}
}

// SealGitError is the root-resolution caller's pre-archive failure diagnostic.
// unchanged may be true only before any archive/publication work was applied.
func SealGitError(repoRoot, phase string, err error, unchanged bool) error {
	var e error
	if errors.Is(err, gitenv.ErrTimeout) {
		e = fmt.Errorf("the seal could not run because git did not answer in %s while %s (%w)", repoRoot, phase, err)
	} else {
		e = fmt.Errorf("%s: %w", phase, err)
	}
	if unchanged {
		return fmt.Errorf("%w; nothing was sealed or staged, the commit is blocked and the tree is unchanged", e)
	}
	return e
}
