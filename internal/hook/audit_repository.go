package hook

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/punt-labs/ethos/v4/internal/audit"
	"github.com/punt-labs/ethos/v4/internal/autorepair"
	"github.com/punt-labs/ethos/v4/internal/gitenv"
	"github.com/punt-labs/ethos/v4/internal/layout"
	"github.com/punt-labs/ethos/v4/internal/mission"
	"github.com/punt-labs/ethos/v4/internal/resolve"
)

// auditPolicy is the compatibility boundary for callers that already supply a
// store root. Linked-checkout callers must pass their Located.Layout snapshot to
// the policy-taking APIs; do not rediscover roots or mutate process state here.
func auditPolicy(repoRoot string) (layout.Policy, error) {
	if repoRoot == "" {
		return layout.Policy{}, fmt.Errorf("audit repository root is empty")
	}
	root, err := filepath.Abs(repoRoot)
	if err != nil {
		return layout.Policy{}, err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return layout.Policy{}, err
	}
	cfg, err := resolve.ConfigOf(root)
	if err != nil {
		return layout.Policy{}, err
	}
	return (resolve.Located{Store: root, Checkout: root, Config: cfg}).Layout()
}

// PromptPublicationRetryError distinguishes required captured-consent publication
// failure from warn-only local archival failure in a blame commit context.
type PromptPublicationRetryError struct {
	Err error
}

func (e *PromptPublicationRetryError) Error() string {
	return fmt.Sprintf("captured prompt publication retry incomplete: %v", e.Err)
}

func (e *PromptPublicationRetryError) Unwrap() error { return e.Err }

// SealRepoWithPolicy always archives locally, including full mode. Automatic
// publication is prospective: only entries stamped eligible at their write are
// copied. Blame mode does not inspect or mutate the Git index, even to check
// ignore rules or discover gitlinks. Eligible audit chunks are retried by a full
// seal; captured full-consent prompt copies are retried in either mode, without
// index access in blame. Local completion survives publication failure.
func SealRepoWithPolicy(p layout.Policy, now time.Time, opts SealOptions) (SealResult, error) {
	streams, err := listStreamsAfterStagedCheck(p, opts)
	var res SealResult
	if err == nil {
		opts.checkpointHistory = true
		res, err = sealPolicyStreams(p, streams, now, opts)
	}
	// This is a retry of previously captured full consent, not new eligibility
	// inferred from the current mode. Run once, outside every audit/prompt lock,
	// even after archival failure; keep both failures and all completed archives.
	// Mission-only seal/export deliberately does not retry unrelated prompts.
	// Under a path-list commit the retry would write an untracked copy into the
	// checkout (git commits from a throwaway index), so it waits for the next seal.
	if !opts.DryRun {
		throwaway, throwErr := usesThrowawayIndex(filepath.Dir(filepath.Dir(p.CheckoutRecordRoot())))
		switch {
		case throwErr != nil:
			err = errors.Join(err, &PromptPublicationRetryError{Err: throwErr})
		case !throwaway:
			if retryErr := mission.RetryPromptPublications(p); retryErr != nil {
				err = errors.Join(err, &PromptPublicationRetryError{Err: retryErr})
			}
		}
	}
	return res, err
}

// listStreamsAfterStagedCheck is audit.ListStreams preceded by the staged-copy
// scan. Discovery rejects a malformed chunk name wherever the file sits, so a
// malformed name that is also staged would otherwise fail with the discovery
// error, and never reach the refusal that says how to unstage and move it. A
// malformed file that is not staged still fails discovery.
func listStreamsAfterStagedCheck(p layout.Policy, opts SealOptions) ([]audit.Stream, error) {
	if err := blockOnStagedCopy(context.Background(), p, opts); err != nil {
		return nil, err
	}
	return audit.ListStreams(p)
}

func SealMissionWithPolicy(p layout.Policy, missionID string, now time.Time, opts SealOptions) (SealResult, error) {
	streams, err := listStreamsAfterStagedCheck(p, opts)
	if err != nil {
		return SealResult{}, err
	}
	selected := streams[:0]
	for _, s := range streams {
		if s.Namespace == audit.MissionNS && s.Mission == missionID {
			selected = append(selected, s)
		}
	}
	return sealPolicyStreams(p, selected, now, opts)
}

func sealPolicyStreams(p layout.Policy, streams []audit.Stream, now time.Time, opts SealOptions) (SealResult, error) {
	ctx := context.Background()
	// The callers have run the staged-copy scan (listStreamsAfterStagedCheck)
	// before the archival budget starts, so a slow scan that finds nothing leaves
	// the archival its whole budget.
	bounded := opts.CommitBudget > 0 && !opts.DryRun
	if bounded {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, opts.CommitBudget)
		defer cancel()
	}
	return sealPolicyStreamsContext(ctx, p, streams, now, opts, bounded)
}

// blockOnStagedCopy is the pre-commit seal's first step: it refuses a staged
// copy the guard would change before anything else, so the user sees the
// command that unstages it first. The scan is bounded by git's own deadline, and
// its failure is never "allow". Only an index git cannot read is left to the
// publication transaction, which reports it with the right words. Every other
// caller archives first and finds the copy at publication.
func blockOnStagedCopy(ctx context.Context, p layout.Policy, opts SealOptions) error {
	if !opts.BlockStaged || opts.DryRun || p.RecordMode() != layout.RecordFull {
		return nil
	}
	var unreadable *indexUnreadable
	if err := refuseDirtyStaged(ctx, p, gitenv.ActualIndexEnv); err != nil && !errors.As(err, &unreadable) {
		return fmt.Errorf("full audit publication blocked; local archive retained: %w", err)
	}
	return nil
}

// streamArchive names a sealed stream and the archive directory holding it.
type streamArchive struct {
	stream audit.Stream
	dir    string
}

func sealPolicyStreamsContext(ctx context.Context, p layout.Policy, streams []audit.Stream, now time.Time, opts SealOptions, bounded bool) (res SealResult, _ error) {
	var archives []streamArchive
	var archiveErrors []error
	for _, s := range streams {
		if ctx.Err() != nil {
			archiveErrors = append(archiveErrors, fmt.Errorf("commit audit seal budget exhausted; remaining live data retained: %w", ctx.Err()))
			break
		}
		err := withSealStreamLock(p, s, bounded, func() error {
			var before []int64
			var kept []audit.Line
			streamOpts := opts
			streamOpts.predated = &before
			streamOpts.unarchived = &kept
			n, dir, err := sealPolicyStream(ctx, p, s, now, streamOpts, bounded)
			fresh, cursor := pendingOrWarn(p, s, "predated", before, res.warn)
			for _, ts := range fresh {
				res.addPublishedBefore(WithheldRow{Stream: streamLabel(s), TS: ts})
			}
			if cursor != nil {
				res.cursors = append(res.cursors, *cursor)
			}
			// A row kept only in a work-tree copy is in no archive: say so once. A
			// legacy log can hold different rows at one timestamp, so a row is
			// identified by its payload as well, not by its timestamp alone.
			type keptRow struct {
				ts     int64
				source string
			}
			byID := map[int64]keptRow{}
			var ids []int64
			for _, l := range kept {
				id := rowID(l)
				if _, ok := byID[id]; !ok {
					ids = append(ids, id)
				}
				byID[id] = keptRow{l.TS, l.Source}
			}
			freshKept, keptCursor := pendingOrWarn(p, s, "unarchived", ids, res.warn)
			for _, id := range freshKept {
				k := byID[id]
				res.Unarchived = append(res.Unarchived, WithheldRow{Stream: streamLabel(s), TS: k.ts, Reason: escapeControl(k.source)})
			}
			if keptCursor != nil {
				res.cursors = append(res.cursors, *keptCursor)
			}
			res.LinesSealed += n
			if n > 0 {
				res.SessionsSealed++
			}
			if dir != "" && !opts.DryRun && p.RecordMode() == layout.RecordFull {
				archives = append(archives, streamArchive{s, dir})
			}
			return err
		})
		if err != nil {
			// Historical damage in one stream must not prevent independent new
			// streams from being retained. Still report every failure to manual
			// callers, and do not begin full index publication after an error.
			archiveErrors = append(archiveErrors, fmt.Errorf("archiving stream %s (live data retained): %w", s.Key(), err))
		}
	}
	if len(archiveErrors) > 0 {
		return res, errors.Join(archiveErrors...)
	}
	if opts.DryRun || p.RecordMode() == layout.RecordBlame {
		return res, nil
	}
	if opts.beforePublication != nil {
		opts.beforePublication()
	}
	publicationCtx := context.WithoutCancel(ctx)
	// Local archival is done and never waits on this. A staged copy the guard
	// would change is the user's: it blocks the commit for the pre-commit seal,
	// and for any other caller it is a warning and nothing is published. The scan
	// runs on git's own deadline, not the archival budget, and its failure is
	// never "allow". Only an index git cannot read is left to the publication
	// transaction, which reports it with the right words.
	var unreadable *indexUnreadable
	var scanUnreadable error
	if err := refuseDirtyStaged(publicationCtx, p, gitenv.ActualIndexEnv); err != nil && !errors.As(err, &unreadable) {
		var refusal *stagedRefusal
		if !opts.BlockStaged && errors.As(err, &refusal) {
			res.Warnings = append(res.Warnings, "publication skipped, local archive retained: "+refusal.skipped)
			return res, nil
		}
		return res, fmt.Errorf("full audit publication blocked; local archive retained: %w", err)
	} else if err != nil {
		scanUnreadable = err
	}
	// A path-list commit commits from a temporary index that git then discards,
	// and updates the real index with the named paths only. A chunk staged there
	// would be in HEAD and absent from the index, and the next commit would record
	// it as deleted. The chunks stay in the local archive; the next commit that
	// stages into the real index publishes them. This runs before anything is
	// written to the checkout: an untracked copy there would read as a taken name.
	throwaway, err := usesThrowawayIndex(filepath.Dir(filepath.Dir(p.CheckoutRecordRoot())))
	if err != nil {
		return res, fmt.Errorf("full audit publication incomplete; local archive retained: %w", err)
	}
	if throwaway && len(archives) > 0 {
		res.warn("audit chunks were not published: a path-list commit uses a temporary index; the local archive is retained and the next commit without a path list publishes them")
		return res, nil
	}
	var publish []audit.PublicationCandidate
	var checks []stagedCheck
	var publicationErrors []error
	for _, entry := range archives {
		err := withSealStreamLock(p, entry.stream, bounded, func() error {
			pub, err := prepareStreamPublication(publicationCtx, p, entry.stream, entry.dir)
			publish = append(publish, pub.candidates...)
			checks = append(checks, pub.checks...)
			res.WithheldRows = append(res.WithheldRows, pub.withheld...)
			if pub.cursor != nil {
				res.cursors = append(res.cursors, *pub.cursor)
			}
			res.addPublishedBefore(pub.predated...)
			res.Warnings = append(res.Warnings, pub.warnings...)
			if pub.predatedCursor != nil {
				res.cursors = append(res.cursors, *pub.predatedCursor)
			}
			return err
		})
		if err != nil {
			publicationErrors = append(publicationErrors, fmt.Errorf("preparing stream %s: %w", entry.stream.Key(), err))
		}
	}
	res.Withheld = len(res.WithheldRows)
	if len(publicationErrors) > 0 {
		return res, fmt.Errorf("full audit publication incomplete; local archive retained: %w", errors.Join(publicationErrors...))
	}
	if opts.beforeStage != nil {
		opts.beforeStage()
	}
	// With nothing to stage there is no transaction: no lock, no candidate and no
	// rename over the index, which would break git's racily-clean protection. The
	// pre-pass has already judged what the index holds. The pre-commit seal still
	// looks once more under the index lock, on a candidate it never installs: git
	// does not hold the lock while the hook runs, so a copy staged after the
	// unlocked scan must still block this commit.
	if len(publish) == 0 {
		if !opts.BlockStaged {
			if scanUnreadable != nil {
				res.warn("the staged audit copies could not be checked (" + scanUnreadable.Error() + "); nothing was published")
			}
			return res, nil
		}
		tx := audit.BeginIndexTx(p)
		defer closeTx(&res, tx)
		// An index git cannot read is a commit whose staged copies were not
		// verified: the pre-commit seal does not report success for it.
		if err := refuseDirtyStaged(publicationCtx, p, tx.Env); err != nil {
			return res, fmt.Errorf("full audit publication blocked; local archive retained: %w", err)
		}
		return res, nil
	}
	// One transaction on the index, and it only adds: the check of what is
	// already staged, the refusal of a staged copy the guard would change, and
	// the stage of new files are made against a candidate index while the
	// index lock is held, and installed together, so no other git process can
	// stage between any two of them. No existing entry is changed.
	tx := audit.BeginIndexTx(p)
	defer closeTx(&res, tx)
	verify := func(env []string) error {
		for _, c := range checks {
			if err := refuseForeignStagingIn(env, tx.Checkout(), c.path, c.data); err != nil {
				return err
			}
		}
		return nil
	}
	if err := audit.StagePublicationIn(tx, publish, verify); err != nil {
		return res, fmt.Errorf("full audit publication incomplete; local archive retained: %w", err)
	}
	// A staged copy the guard would change is not the seal's to touch: for the
	// pre-commit seal it blocks the commit, for any other it is a warning, as at
	// the first scan. tx is closed without committing, so the index is unchanged.
	if err := refuseDirtyStaged(publicationCtx, p, tx.Env); err != nil {
		var refusal *stagedRefusal
		if !opts.BlockStaged && errors.As(err, &refusal) {
			res.warn("publication skipped, local archive retained: " + refusal.skipped)
			return res, nil
		}
		return res, fmt.Errorf("full audit publication incomplete; local archive retained: %w", err)
	}
	if err := commitIndex(tx); err != nil {
		return res, fmt.Errorf("full audit publication incomplete; local archive retained: %w", err)
	}
	res.ChunksStaged = len(publish)
	return res, nil
}

// closeTx releases the index transaction and returns what it could not remove
// in the result, where a caller with no terminal still sees it.
func closeTx(res *SealResult, tx *audit.IndexTx) {
	tx.Close()
	for _, w := range tx.Warnings() {
		res.warn(w)
	}
}

func withSealStreamLock(p layout.Policy, s audit.Stream, bounded bool, run func() error) error {
	if !bounded {
		return audit.WithStreamLock(p, s, run)
	}
	busy, err := audit.TryWithStreamLock(p, s, run)
	if busy {
		return errors.New("stream lock busy")
	}
	return err
}

// sealDate is the date of the archive directory a stream with none yet gets.
func sealDate(p layout.Policy, s audit.Stream, now time.Time, opts SealOptions) string {
	date := ""
	if s.Namespace == audit.SessionNS && opts.StartDate != nil {
		date = opts.StartDate(s.Session)
	}
	if date == "" {
		date = audit.LiveFirstLineDate(s.LivePath(p))
	}
	if date == "" {
		date = now.UTC().Format(audit.SessionDateFormat)
	}
	return date
}

func sealPolicyStream(ctx context.Context, p layout.Policy, s audit.Stream, now time.Time, opts SealOptions, bounded bool) (_ int, _ string, sealErr error) {
	guard := LiveLineGuard(p, s.Namespace)
	var guardScope string
	var chunk string
	var newestArchived int64
	saveCheckpoint := true
	// New writes are guarded before their append. A live line may predate that
	// guard: it is redacted in place, and a line whose ts is archived with
	// another payload is dropped (the archive wins), before the union read
	// would refuse it and before anything immutable is written.
	if !opts.DryRun {
		if bounded {
			guardScope, _ = os.UserHomeDir()
			res, err := audit.RedactLiveUntil(ctx, p, s, guard, guardScope)
			if err != nil {
				return 0, "", err
			}
			if !res.Complete {
				return 0, "", fmt.Errorf("commit audit seal budget exhausted: %w", context.DeadlineExceeded)
			}
			defer func() {
				if saveCheckpoint {
					sealErr = errors.Join(sealErr, res.SaveLiveSealCursor(p, s, guardScope, chunk, newestArchived))
				}
			}()
		} else if _, err := audit.RedactLive(ctx, p, s, guard, 0); err != nil {
			return 0, "", err
		}
	}
	if err := ctx.Err(); err != nil {
		return 0, "", err
	}
	dir, err := audit.ArchiveDir(p, s, sealDate(p, s, now, opts))
	if err != nil {
		return 0, "", err
	}
	data, err := audit.ReadStreamForSeal(ctx, p, s, dir, !opts.DryRun && (bounded || opts.checkpointHistory))
	if err != nil {
		// Keep separate live-redaction progress on a history deadline. A
		// conflict, however, may require replaying it against current bytes.
		if bounded && !errors.Is(err, context.DeadlineExceeded) {
			saveCheckpoint = false
			err = errors.Join(err, audit.ResetLiveSealCursor(p, s, guardScope))
		}
		return 0, "", err
	}
	pending := data.Lines
	if opts.DryRun {
		reportf(opts, "would archive %d line(s) for stream %s\n", len(pending), s.Key())
		return len(pending), "", nil
	}
	// A row HEAD already holds is history, whatever the guard now says about
	// it: it is neither pending nor a reason to refuse the commit.
	pending, before, workTreeOnly, err := withoutPublishedBeforeGuard(ctx, p, s, guard, dir, pending)
	if err != nil {
		return 0, "", err
	}
	if opts.predated != nil {
		*opts.predated = append(*opts.predated, before...)
	}
	if opts.unarchived != nil {
		*opts.unarchived = append(*opts.unarchived, workTreeOnly...)
	}
	// Any pending line a source other than the live file would still change
	// (frozen legacy, a published copy) is not ours to rewrite; do not
	// manufacture a conflict with its retained source on the next union read.
	for i, l := range pending {
		if err := ctx.Err(); err != nil {
			var archiveErr error
			chunk, archiveErr = writePendingPolicyChunk(p, s, dir, pending[:i], opts)
			if archiveErr != nil {
				saveCheckpoint = false
				return 0, "", errors.Join(err, archiveErr)
			}
			if i > 0 {
				newestArchived = pending[i-1].TS
			}
			return i, "", err
		}
		out, _, _ := guard(l.Raw)
		changed, err := payloadChanged(l, out)
		if err != nil {
			return 0, "", err
		}
		if changed {
			if bounded && l.Source == s.LivePath(p) {
				saveCheckpoint = false
				return 0, "", errors.Join(
					fmt.Errorf("live audit payload at ts %d no longer matches the seal guard; retry after resetting its checkpoint", l.TS),
					audit.ResetLiveSealCursor(p, s, guardScope),
				)
			}
			return 0, "", errNeedsMigration(l.TS)
		}
	}
	// A flagged frozen row in a work-tree copy of the publication tree is a file
	// the user keeps (the blocked-commit advice leaves one there, and HEAD may
	// hold one an earlier release wrote). It is not ours to rewrite and is not
	// carried into the private archive; it never refuses the commit.
	checkoutRoot := p.CheckoutRecordRoot() + string(filepath.Separator)
	legacy := make([]audit.Line, 0, len(data.Legacy))
	var headBySource map[string]map[string]bool
	for _, l := range data.Legacy {
		if err := ctx.Err(); err != nil {
			return 0, "", err
		}
		out, _, _ := guard(l.Raw)
		changed, err := payloadChanged(l, out)
		if err != nil {
			return 0, "", err
		}
		if changed {
			if strings.HasPrefix(l.Source, checkoutRoot) {
				// A row a commit already holds is history, reported as such; any other
				// exists in this copy alone.
				if headBySource == nil {
					headBySource = map[string]map[string]bool{}
				}
				keys, ok := headBySource[l.Source]
				if !ok {
					if keys, err = headRowKeysAt(ctx, p, l.Source); err != nil {
						return 0, "", err
					}
					headBySource[l.Source] = keys
				}
				if k, ok := rowKey(l.Raw); ok && keys[k] {
					if opts.predated != nil {
						*opts.predated = append(*opts.predated, l.TS)
					}
				} else if opts.unarchived != nil {
					*opts.unarchived = append(*opts.unarchived, l)
				}
				continue
			}
			return 0, "", errNeedsMigration(l.TS)
		}
		legacy = append(legacy, l)
	}
	data.Legacy = legacy
	if err := ctx.Err(); err != nil {
		return 0, "", err
	}
	chunk, err = writePendingPolicyChunk(p, s, dir, pending, opts)
	if err != nil {
		saveCheckpoint = false
		return 0, "", err
	}
	if len(pending) > 0 {
		newestArchived = pending[len(pending)-1].TS
	}
	// Frozen legacy stays frozen and private. Its multiset identity must not
	// be converted to the monotonic timestamp identity by migration/archival.
	if len(data.Legacy) > 0 && (s.Namespace == audit.SessionNS || s.Session == "no-session") {
		name := "audit.jsonl"
		if s.Namespace == audit.MissionNS {
			name = "log.jsonl"
		}
		if err := audit.InvalidateAppendFloor(p, s); err != nil {
			return len(pending), "", err
		}
		if err := audit.ReplaceLocalFile(p, filepath.Join(dir, name), auditLinesBytes(data.Legacy)); err != nil {
			return len(pending), "", err
		}
	}
	return len(pending), dir, nil
}

// prepareStreamPublication writes the eligible copies of a stream's sealed
// lines and returns them as staging candidates. A sealed line the guard would
// now change (it was written before a redaction pass existed, so it holds
// something that pass removes) is withheld: it stays in the local archive, is
// never copied toward git, and does not fail the commit. The withheld rows
// returned are those an earlier run had not already reported; the cursor that
// records them is saved only when a caller has shown them.
func prepareStreamPublication(ctx context.Context, p layout.Policy, s audit.Stream, dir string) (streamPublication, error) {
	var pub streamPublication
	guard := LiveLineGuard(p, s.Namespace)
	chunks, err := audit.ReadStreamForPublication(ctx, p, s, dir)
	if err != nil {
		return pub, err
	}
	// A stream with nothing eligible (a frozen legacy mirror, say) publishes
	// nothing, so it never consults git.
	anyEligible := false
	for _, lines := range chunks {
		for _, l := range lines {
			anyEligible = anyEligible || audit.Eligible(s, l)
		}
	}
	if !anyEligible {
		return pub, nil
	}
	var withheld []int64
	rel, err := filepath.Rel(audit.ArchiveRoot(p), dir)
	if err != nil {
		return pub, err
	}
	// A row sealed in two archive directories is one row. A chunk is published
	// as it is when a copy of exactly those bytes is already at its name (an
	// earlier release's copy, or an earlier run's). Otherwise only the rows no
	// earlier chunk of this run publishes are, named by their own endpoints: a
	// copy is named by its first and last rows, so a name derived from a reduced
	// row set never lands on another chunk's name with different bytes, because
	// its endpoint rows are published by this chunk alone.
	judged := map[string]bool{} // row key -> clean
	// A row an earlier release committed, in any dated directory of the stream,
	// is already published.
	published, err := committedRowKeys(ctx, p, s, guard, dir, func(dirty bool) bool { return !dirty })
	if err != nil {
		return pub, err
	}
	// A row the guard would change that HEAD already holds, in a copy the guard
	// would change, is history: it is reported as published before the guard, not
	// as withheld. Read lazily, since most seals meet no such row.
	var headDirty map[string]bool
	var predated []int64
	reasons := map[int64]string{} // why a withheld row is not the guard's: its name is taken, or its payload is unreadable
	type row struct {
		l   audit.Line
		key string
	}
	// emit writes one copy and makes it a staging candidate.
	emit := func(path string, data []byte) error {
		if len(pub.candidates) == 0 {
			if err := audit.InvalidateAppendFloor(p, s); err != nil {
				return err
			}
		}
		if err := audit.WriteLocalAtomic(p, path, data); err != nil {
			return err
		}
		pub.candidates = append(pub.candidates, audit.NewPublicationCandidate(path, data))
		pub.checks = append(pub.checks, stagedCheck{path: path, data: data})
		return nil
	}
	for _, lines := range chunks {
		var eligible []row
		for _, l := range lines {
			if !audit.Eligible(s, l) {
				continue
			}
			canon, err := audit.CanonicalPayload(l.Raw)
			if err != nil {
				withheld = append(withheld, l.TS)
				reasons[l.TS] = "payload unreadable: " + err.Error()
				continue
			}
			key := fmt.Sprintf("%d\x00%x", l.TS, sha256.Sum256(canon))
			clean, seen := judged[key]
			if !seen {
				if err := ctx.Err(); err != nil {
					return pub, err
				}
				// A changed payload cannot keep evidence for its old digest, so
				// it is not published, and the archive keeps the original.
				clean = !guardChanges(guard, l.Raw)
				judged[key] = clean
				if !clean {
					if headDirty == nil {
						if headDirty, err = committedRowKeys(ctx, p, s, guard, dir, func(dirty bool) bool { return dirty }); err != nil {
							return pub, err
						}
					}
					if headDirty[key] {
						predated = append(predated, l.TS)
					} else {
						withheld = append(withheld, l.TS)
					}
				}
			}
			if clean {
				eligible = append(eligible, row{l, key})
			}
		}
		if len(eligible) == 0 {
			continue
		}
		name := func(ls []audit.Line) string {
			return filepath.Join(p.CheckoutRecordRoot(), rel, policyChunkName(s, ls[0].TS, ls[len(ls)-1].TS))
		}
		// Only rows HEAD does not hold are candidates, under any name.
		var fresh []row
		for _, r := range eligible {
			if !published[r.key] {
				fresh = append(fresh, r)
			}
		}
		if len(fresh) == 0 {
			continue
		}
		lines := make([]audit.Line, len(fresh))
		for i, r := range fresh {
			lines[i] = r.l
		}
		path, data := name(lines), auditLinesBytes(lines)
		taken, err := nameTaken(p, path, data)
		if err != nil {
			return pub, err
		}
		if !taken {
			// A path HEAD holds is never staged again, even with these bytes: a
			// user may have removed it from the index on purpose.
			held, err := headHolds(p, path)
			if err != nil {
				return pub, err
			}
			if held {
				for _, r := range fresh {
					published[r.key] = true
				}
				continue
			}
		}
		if taken {
			// A name never blocks a commit and never overwrites: the chunk's
			// fresh rows go one per file, each named by its own timestamp, and a
			// row whose own name is taken too stays in the local archive and is
			// reported.
			for _, r := range fresh {
				one, oneData := name([]audit.Line{r.l}), auditLinesBytes([]audit.Line{r.l})
				oneTaken, err := nameTaken(p, one, oneData)
				if err != nil {
					return pub, err
				}
				if oneTaken {
					withheld = append(withheld, r.l.TS)
					reasons[r.l.TS] = withheldNameTaken
					continue
				}
				published[r.key] = true
				held, err := headHolds(p, one)
				if err != nil {
					return pub, err
				}
				if held {
					continue
				}
				if err := emit(one, oneData); err != nil {
					return pub, err
				}
			}
			continue
		}
		for _, r := range fresh {
			published[r.key] = true
		}
		if err := emit(path, data); err != nil {
			return pub, err
		}
	}
	fresh, cursor := pendingOrWarn(p, s, "withheld", withheld, pub.warn)
	for _, ts := range fresh {
		w := WithheldRow{Stream: streamLabel(s), TS: ts}
		w.Reason = reasons[ts]
		pub.withheld = append(pub.withheld, w)
	}
	pub.cursor = cursor
	before, beforeCursor := pendingOrWarn(p, s, "predated", predated, pub.warn)
	for _, ts := range before {
		pub.predated = append(pub.predated, WithheldRow{Stream: streamLabel(s), TS: ts})
	}
	pub.predatedCursor = beforeCursor
	return pub, nil
}

// stagedCheck is what refuseForeignStagingIn needs to judge one candidate again
// under the index lock.
type stagedCheck struct {
	path string
	data []byte
}

// streamPublication is what one stream contributes to a full publication.
type streamPublication struct {
	candidates []audit.PublicationCandidate
	checks     []stagedCheck
	withheld   []WithheldRow
	cursor     *withheldCursor
	// predated are the rows HEAD holds in a copy the guard would change, with the
	// cursor that records them once shown.
	predated       []WithheldRow
	predatedCursor *withheldCursor
	// warnings are the seal's warnings for this stream, for SealResult.Warnings.
	warnings []string
}

func (pub *streamPublication) warn(w string) { pub.warnings = append(pub.warnings, escapeControl(w)) }

// streamLabel names a stream for a person.
func streamLabel(s audit.Stream) string {
	if s.Namespace == audit.MissionNS {
		return "mission " + s.Mission + " session " + s.Session
	}
	return "session " + s.Session
}

// guardChanges reports whether the line guard would change raw's payload. A
// payload that cannot be read, before or after the guard, counts as changed:
// it cannot be published with evidence for its digest, so it is withheld. So
// does a tool_input that is not an object, which has no hash or preview to
// rebuild.
func guardChanges(guard audit.LineGuard, raw []byte) bool {
	before, err := audit.CanonicalPayload(raw)
	if err != nil {
		return true
	}
	if nonObjectToolInput(raw) {
		return true
	}
	out, _, _ := guard(raw)
	after, err := audit.CanonicalPayload(out)
	if err != nil {
		return true
	}
	return !bytes.Equal(before, after)
}

// nonObjectToolInput reports whether raw has a tool_input that is not an object.
func nonObjectToolInput(raw []byte) bool {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return false
	}
	v, ok := fields["tool_input"]
	return ok && !bytes.HasPrefix(bytes.TrimSpace(v), []byte("{"))
}

func writePendingPolicyChunk(p layout.Policy, s audit.Stream, dir string, pending []audit.Line, opts SealOptions) (string, error) {
	if len(pending) == 0 {
		return "", nil
	}
	name := policyChunkName(s, pending[0].TS, pending[len(pending)-1].TS)
	path := filepath.Join(dir, name)
	if err := audit.InvalidateAppendFloor(p, s); err != nil {
		return "", err
	}
	if err := audit.WriteLocalAtomic(p, path, auditLinesBytes(pending)); err != nil {
		return "", err
	}
	reportf(opts, "archived %d line(s) for stream %s into %s\n", len(pending), s.Key(), name)
	return path, nil
}

// payloadChanged reports whether guarding l produced a different payload.
func payloadChanged(l audit.Line, guarded []byte) (bool, error) {
	before, err := audit.CanonicalPayload(l.Raw)
	if err != nil {
		return false, err
	}
	after, err := audit.CanonicalPayload(guarded)
	if err != nil {
		return false, fmt.Errorf("guarded audit payload at ts %d is not a valid line: %w", l.TS, err)
	}
	return !bytes.Equal(before, after), nil
}

func errNeedsMigration(ts int64) error {
	return fmt.Errorf("audit payload at ts %d sits in a published or frozen source that ethos does not rewrite; it was left in place and the live data kept", ts)
}

func policyChunkName(s audit.Stream, first, last int64) string {
	if s.Namespace == audit.MissionNS {
		return audit.MissionChunkFile(s.Session, first, last)
	}
	return audit.SessionChunkFile(first, last)
}

func auditLinesBytes(lines []audit.Line) []byte {
	var b bytes.Buffer
	for _, l := range lines {
		b.Write(l.Raw)
		b.WriteByte('\n')
	}
	return b.Bytes()
}

// QueryAuditByDelegationWithPolicy reads all layers irrespective of the mode
// captured for new writes. Corruption and identity conflicts remain errors.
func QueryAuditByDelegationWithPolicy(p layout.Policy, globalSessionsDir, delegationID string) ([]AuditView, error) {
	if delegationID == "" {
		return nil, nil
	}
	streams, err := audit.ListStreams(p)
	if err != nil {
		return nil, err
	}
	var out []AuditView
	legacyCounts := map[string]map[string]int{}
	legacyPayloads := map[string]map[string]string{}
	for _, s := range streams {
		if s.Namespace != audit.SessionNS {
			continue
		}
		data, err := audit.ReadStream(p, s)
		if err != nil {
			return nil, err
		}
		counts := map[string]int{}
		payloads := map[string]string{}
		for _, l := range data.Legacy {
			key, err := audit.CheckLegacyIdentity(audit.SessionNS, l.Raw, payloads)
			if err != nil {
				return nil, err
			}
			counts[key]++
		}
		legacyCounts[s.Session] = counts
		legacyPayloads[s.Session] = payloads
		for _, l := range append(data.Legacy, data.Lines...) {
			e, err := decodeAuditLine(l.Raw)
			if err != nil {
				return nil, err
			}
			if e.DelegationID == delegationID {
				out = append(out, toView(e))
			}
		}
	}
	if globalSessionsDir == "" {
		return out, nil
	}
	files, err := enumerateLegacyAuditFiles(globalSessionsDir)
	if err != nil {
		return nil, err
	}
	checkout := filepath.Dir(filepath.Dir(p.CheckoutRecordRoot()))
	legacyGuard := sessionLineGuard(checkout)
	for _, file := range files {
		id := strings.TrimSuffix(filepath.Base(file), ".audit.jsonl")
		if legacyPayloads[id] == nil {
			legacyPayloads[id] = map[string]string{}
		}
		for _, path := range []string{file, file + stagedSuffix} {
			lines, err := readLegacyAuditLines(path)
			if err != nil && !os.IsNotExist(err) {
				return nil, err
			}
			lines, err = redactLegacyLines(context.Background(), lines, checkout)
			if err != nil {
				return nil, err
			}
			for _, l := range lines {
				l.Raw, _, _ = legacyGuard(l.Raw)
				l.Key, err = audit.CheckLegacyIdentity(audit.SessionNS, l.Raw, legacyPayloads[id])
				if err != nil {
					return nil, fmt.Errorf("global legacy session %s: %w", id, err)
				}
				if legacyCounts[id][l.Key] > 0 {
					legacyCounts[id][l.Key]--
					continue
				}
				e, err := decodeAuditLine(l.Raw)
				if err != nil {
					return nil, err
				}
				if e.DelegationID == delegationID {
					out = append(out, toView(e))
				}
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Ts < out[j].Ts })
	return out, nil
}

// CollectAuditDiagnosticsWithPolicy reads the same union as the query. No
// gitlink/index probe is necessary for a local archive.
func CollectAuditDiagnosticsWithPolicy(p layout.Policy) (AuditDiagnostics, error) {
	streams, err := audit.ListStreams(p)
	if err != nil {
		return AuditDiagnostics{}, err
	}
	var diag AuditDiagnostics
	for _, s := range streams {
		if s.Namespace != audit.SessionNS {
			continue
		}
		data, err := audit.ReadStream(p, s)
		if err != nil {
			return AuditDiagnostics{}, err
		}
		diag.Gaps = append(diag.Gaps, data.Gaps...)
		for _, l := range append(data.Lines, data.Legacy...) {
			var h struct {
				Ts    string `json:"ts"`
				Error string `json:"audit_error"`
			}
			if err := json.Unmarshal(l.Raw, &h); err != nil {
				return AuditDiagnostics{}, err
			}
			if h.Error != "" {
				diag.LossMarkers = append(diag.LossMarkers, LossMarker{Session: s.Session, Ts: h.Ts, Error: h.Error})
			}
		}
	}
	return diag, nil
}

// SealSessionWithPolicy archives every stream of one session, session and
// mission namespaces, under p. It is SealRepoWithPolicy scoped to one session,
// for the repair step that seals a dead session before purging its roster.
func SealSessionWithPolicy(p layout.Policy, sessionID string, now time.Time, opts SealOptions) (SealResult, error) {
	streams, err := listStreamsAfterStagedCheck(p, opts)
	if err != nil {
		return SealResult{}, err
	}
	var selected []audit.Stream
	for _, s := range streams {
		if s.Session == sessionID {
			selected = append(selected, s)
		}
	}
	return sealPolicyStreams(p, selected, now, opts)
}

func init() {
	autorepair.SealSession = func(p layout.Policy, sessionID, startDate string, now time.Time) (int, []string, error) {
		res, err := SealSessionWithPolicy(p, sessionID, now, SealOptions{
			StartDate: func(string) string { return startDate },
		})
		// The repair log gets what the seal withheld. It is not acknowledged: no
		// person has seen it, so the next seal a user runs reports it.
		var notes []string
		for _, l := range strings.Split(strings.TrimSpace(res.Notice()), "\n") {
			if l != "" {
				notes = append(notes, l)
			}
		}
		return res.LinesSealed, notes, err
	}
}

// rowID is a row's identity as a cursor key: its timestamp and payload digest,
// folded to 64 bits. The cursor records int64 keys, and two rows of a frozen
// legacy log can share a timestamp.
func rowID(l audit.Line) int64 {
	key, ok := rowKey(l.Raw)
	if !ok {
		key = fmt.Sprintf("%d\x00%x", l.TS, sha256.Sum256(l.Raw))
	}
	sum := sha256.Sum256([]byte(key))
	return int64(binary.BigEndian.Uint64(sum[:8]))
}
