package hook

import (
	"bytes"
	"context"
	"crypto/sha256"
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
	streams, err := audit.ListStreams(p)
	var res SealResult
	if err == nil {
		opts.checkpointHistory = true
		res, err = sealPolicyStreams(p, streams, now, opts)
	}
	// This is a retry of previously captured full consent, not new eligibility
	// inferred from the current mode. Run once, outside every audit/prompt lock,
	// even after archival failure; keep both failures and all completed archives.
	// Mission-only seal/export deliberately does not retry unrelated prompts.
	if !opts.DryRun {
		if retryErr := mission.RetryPromptPublications(p); retryErr != nil {
			err = errors.Join(err, &PromptPublicationRetryError{Err: retryErr})
		}
	}
	return res, err
}

func SealMissionWithPolicy(p layout.Policy, missionID string, now time.Time, opts SealOptions) (SealResult, error) {
	streams, err := audit.ListStreams(p)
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
	bounded := opts.CommitBudget > 0 && !opts.DryRun
	if bounded {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, opts.CommitBudget)
		defer cancel()
	}
	return sealPolicyStreamsContext(ctx, p, streams, now, opts, bounded)
}

// streamArchive names a sealed stream and the archive directory holding it.
type streamArchive struct {
	stream audit.Stream
	dir    string
}

func sealPolicyStreamsContext(ctx context.Context, p layout.Policy, streams []audit.Stream, now time.Time, opts SealOptions, bounded bool) (SealResult, error) {
	var res SealResult
	var archives []streamArchive
	var archiveErrors []error
	for _, s := range streams {
		if ctx.Err() != nil {
			archiveErrors = append(archiveErrors, fmt.Errorf("commit audit seal budget exhausted; remaining live data retained: %w", ctx.Err()))
			break
		}
		err := withSealStreamLock(p, s, bounded, func() error {
			n, dir, err := sealPolicyStream(ctx, p, s, now, opts, bounded)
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
	var publish []audit.PublicationCandidate
	var publicationErrors []error
	for _, entry := range archives {
		err := withSealStreamLock(p, entry.stream, bounded, func() error {
			paths, withheld, err := prepareStreamPublication(publicationCtx, p, entry.stream, entry.dir)
			publish = append(publish, paths...)
			res.Withheld += withheld
			return err
		})
		if err != nil {
			publicationErrors = append(publicationErrors, fmt.Errorf("preparing stream %s: %w", entry.stream.Key(), err))
		}
	}
	if len(publicationErrors) > 0 {
		return res, fmt.Errorf("full audit publication incomplete; local archive retained: %w", errors.Join(publicationErrors...))
	}
	if opts.beforeStage != nil {
		opts.beforeStage()
	}
	if err := audit.StagePublication(p, publish); err != nil {
		return res, fmt.Errorf("full audit publication incomplete; local archive retained: %w", err)
	}
	res.ChunksStaged = len(publish)
	if _, err := unstageDirtyPublications(publicationCtx, p, archives); err != nil {
		return res, fmt.Errorf("full audit publication incomplete; local archive retained: %w", err)
	}
	return res, nil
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
	dir, err := audit.ArchiveDir(p, s, date)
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
			return 0, "", errNeedsMigration(l.TS)
		}
	}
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
// never copied toward git, and does not fail the commit. The int is how many
// rows were withheld that an earlier run had not already reported.
func prepareStreamPublication(ctx context.Context, p layout.Policy, s audit.Stream, dir string) ([]audit.PublicationCandidate, int, error) {
	guard := LiveLineGuard(p, s.Namespace)
	chunks, err := audit.ReadStreamForPublication(ctx, p, s, dir)
	if err != nil {
		return nil, 0, err
	}
	var candidates []audit.PublicationCandidate
	var withheld []int64
	for _, lines := range chunks {
		var eligible []audit.Line
		for _, l := range lines {
			if !audit.Eligible(s, l) {
				continue
			}
			if err := ctx.Err(); err != nil {
				return nil, 0, err
			}
			// A changed payload cannot keep evidence for its old digest, so it
			// is not published, and the archive keeps the original.
			changed, err := guardChanges(guard, l.Raw)
			if err != nil {
				return nil, 0, err
			}
			if changed {
				withheld = append(withheld, l.TS)
				continue
			}
			eligible = append(eligible, l)
		}
		if len(eligible) == 0 {
			continue
		}
		if len(candidates) == 0 {
			if err := audit.InvalidateAppendFloor(p, s); err != nil {
				return nil, 0, err
			}
		}
		rel, err := filepath.Rel(audit.ArchiveRoot(p), dir)
		if err != nil {
			return nil, 0, err
		}
		path := filepath.Join(p.CheckoutRecordRoot(), rel, policyChunkName(s, eligible[0].TS, eligible[len(eligible)-1].TS))
		data := auditLinesBytes(eligible)
		if err := audit.WriteLocalAtomic(p, path, data); err != nil {
			return nil, 0, err
		}
		candidates = append(candidates, audit.NewPublicationCandidate(path, data))
	}
	fresh, err := recordWithheld(p, s, withheld)
	if err != nil {
		return nil, 0, err
	}
	return candidates, fresh, nil
}

// guardChanges reports whether the line guard would change raw's payload.
// A payload that cannot be read after the guard ran counts as changed.
func guardChanges(guard audit.LineGuard, raw []byte) (bool, error) {
	out, _, _ := guard(raw)
	before, err := audit.CanonicalPayload(raw)
	if err != nil {
		return false, err
	}
	after, err := audit.CanonicalPayload(out)
	if err != nil {
		return true, nil
	}
	return !bytes.Equal(before, after), nil
}

// unstageDirtyPublications removes from the actual index every staged audit
// copy under a published stream directory that the guard would change. A
// release that did not sweep some field may have staged such a copy under a
// name this run no longer writes, so replacing by name is not enough. The
// copy's work-tree file is removed too, so a later `git add -A` cannot bring
// it back; the local archive keeps the original rows. It returns the number
// of staged copies dropped.
func unstageDirtyPublications(ctx context.Context, p layout.Policy, archives []streamArchive) (int, error) {
	checkout := filepath.Dir(filepath.Dir(p.CheckoutRecordRoot()))
	env, err := gitenv.ActualIndexEnv()
	if err != nil {
		return 0, err
	}
	dropped := 0
	for _, entry := range archives {
		rel, err := filepath.Rel(audit.ArchiveRoot(p), entry.dir)
		if err != nil {
			return dropped, err
		}
		dir, err := filepath.Rel(checkout, filepath.Join(p.CheckoutRecordRoot(), rel))
		if err != nil {
			return dropped, err
		}
		guard := LiveLineGuard(p, entry.stream.Namespace)
		list, err := gitenv.Run(gitenv.Spec{Git: "git", Dir: checkout, Env: env, Args: []string{"--literal-pathspecs", "ls-files", "-z", "--", filepath.ToSlash(dir)}})
		if err != nil {
			return dropped, fmt.Errorf("listing staged audit copies under %s: %w", dir, err)
		}
		var dirty []string
		for _, name := range strings.Split(string(list), "\x00") {
			if !strings.HasSuffix(name, ".jsonl") {
				continue
			}
			blob, err := gitenv.Run(gitenv.Spec{Git: "git", Dir: checkout, Env: env, Args: []string{"cat-file", "blob", ":0:" + name}})
			if err != nil {
				return dropped, fmt.Errorf("reading staged audit copy %s: %w", name, err)
			}
			for _, raw := range bytes.Split(blob, []byte("\n")) {
				if len(bytes.TrimSpace(raw)) == 0 {
					continue
				}
				if err := ctx.Err(); err != nil {
					return dropped, err
				}
				changed, err := guardChanges(guard, raw)
				if err != nil || changed {
					dirty = append(dirty, name)
					break
				}
			}
		}
		if len(dirty) == 0 {
			continue
		}
		if err := gitenv.UntrackPaths(ctx, checkout, dirty); err != nil {
			return dropped, fmt.Errorf("unstaging audit copies the guard would change: %w", err)
		}
		for _, name := range dirty {
			if err := os.Remove(filepath.Join(checkout, filepath.FromSlash(name))); err != nil && !errors.Is(err, os.ErrNotExist) {
				return dropped, fmt.Errorf("removing unstaged audit copy %s: %w", name, err)
			}
		}
		dropped += len(dirty)
	}
	return dropped, nil
}

// recordWithheld saves the timestamps of the withheld rows in the checkout's
// local state and returns how many were not saved by an earlier run, so each
// withheld row is reported once and a later commit stays quiet.
func recordWithheld(p layout.Policy, s audit.Stream, ts []int64) (int, error) {
	if len(ts) == 0 {
		return 0, nil
	}
	path := filepath.Join(p.LocalRoot(), "cursors", fmt.Sprintf("withheld-%x.json", sha256.Sum256([]byte(s.Key()))))
	var known []int64
	raw, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return 0, fmt.Errorf("reading withheld-row record %s: %w", path, err)
	default:
		if err := json.Unmarshal(raw, &known); err != nil {
			// A damaged record only means the rows are reported again.
			known = nil
		}
	}
	seen := make(map[int64]bool, len(known))
	for _, t := range known {
		seen[t] = true
	}
	fresh := 0
	for _, t := range ts {
		if !seen[t] {
			seen[t] = true
			known = append(known, t)
			fresh++
		}
	}
	if fresh == 0 {
		return 0, nil
	}
	b, err := json.Marshal(known)
	if err != nil {
		return 0, fmt.Errorf("encoding withheld-row record: %w", err)
	}
	if err := audit.ReplaceLocalFile(p, path, b); err != nil {
		return 0, fmt.Errorf("saving withheld-row record %s: %w", path, err)
	}
	return fresh, nil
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
	streams, err := audit.ListStreams(p)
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
	autorepair.SealSession = func(p layout.Policy, sessionID, startDate string, now time.Time) (int, error) {
		res, err := SealSessionWithPolicy(p, sessionID, now, SealOptions{
			StartDate: func(string) string { return startDate },
		})
		return res.LinesSealed, err
	}
}
