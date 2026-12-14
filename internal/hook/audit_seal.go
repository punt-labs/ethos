package hook

import (
	"errors"
	"fmt"
	"io"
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
	// Out receives per-stream dry-run/verbose reporting. Nil discards it.
	Out io.Writer
	// StartDate returns an authoritative session start date (YYYY-MM-DD).
	// An existing archive directory wins; otherwise an empty result falls back
	// to the first live line's date, then now.
	StartDate func(sessionID string) string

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
	// Unstaged lists the staged publication copies, relative to the checkout,
	// that held a row the guard would change and were dropped from the index.
	Unstaged []string
	// Replaced lists the publication copies, relative to the checkout, that held
	// such a row and were rewritten without it.
	Replaced []string
	// InHistory lists committed publication copies, relative to the checkout,
	// that hold such a row. They are shared history: the seal leaves them.
	InHistory []string
	// Changed lists staged publication copies, relative to the checkout, that
	// were staged again while the seal ran. The seal did not judge the newer
	// content and did not touch it.
	Changed []string
	// Kept lists publication copies, relative to the checkout, at which the
	// user had staged a version of their own that the seal would have
	// overwritten. The staged version stays; the seal wrote nothing there.
	Kept []string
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
}

// Notice returns the lines a caller must show the user, empty when the seal
// withheld, unstaged and replaced nothing new.
func (r SealResult) Notice() string {
	var b strings.Builder
	if r.Withheld > 0 {
		rows := make([]string, 0, len(r.WithheldRows))
		for _, w := range r.WithheldRows {
			rows = append(rows, fmt.Sprintf("%s at %s", w.Stream, audit.FormatLineTS(w.TS)))
		}
		fmt.Fprintf(&b, "ethos: audit seal: withheld %d sealed audit row(s) from publication: they hold content the current redaction would change; they stay in the local archive and the commit proceeds (%s)\n",
			r.Withheld, strings.Join(rows, ", "))
	}
	if len(r.Unstaged) > 0 {
		fmt.Fprintf(&b, "ethos: audit seal: unstaged %d audit copy(ies) whose content the current redaction removes: %s\n",
			len(r.Unstaged), strings.Join(r.Unstaged, ", "))
	}
	if len(r.Replaced) > 0 {
		fmt.Fprintf(&b, "ethos: audit seal: replaced %d audit copy(ies) whose content the current redaction removes: %s\n",
			len(r.Replaced), strings.Join(r.Replaced, ", "))
	}
	if len(r.InHistory) > 0 {
		fmt.Fprintf(&b, "ethos: audit seal: %d committed audit copy(ies) hold content the current redaction would remove; they are in history and were left as they are: %s\n",
			len(r.InHistory), strings.Join(r.InHistory, ", "))
	}
	if len(r.Kept) > 0 {
		fmt.Fprintf(&b, "ethos: audit seal: staged version kept for %d audit copy(ies); the seal wrote nothing there: %s\n",
			len(r.Kept), strings.Join(r.Kept, ", "))
	}
	if len(r.Changed) > 0 {
		fmt.Fprintf(&b, "ethos: audit seal: %d audit copy(ies) changed while sealing; not touched: %s\n",
			len(r.Changed), strings.Join(r.Changed, ", "))
	}
	return b.String()
}

// Acknowledge records the withheld rows as shown. A caller calls it after it
// has printed or returned the Notice, never before.
func (r SealResult) Acknowledge() error {
	var errs []error
	for _, c := range r.cursors {
		errs = append(errs, c.save())
	}
	return errors.Join(errs...)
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
