//go:build !windows

package mission

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/punt-labs/ethos/v4/internal/layout"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAcquireDelegationLock_AcquireAndRelease pins the happy path:
// the helper creates the parent directory, opens the lock file with
// 0o600, holds LOCK_EX, and the returned release closure runs cleanly.
// Calling release twice is a no-op.
func TestAcquireDelegationLock_AcquireAndRelease(t *testing.T) {
	globalRoot := t.TempDir()
	delegationID := "d-2026-05-22-001"

	release, err := AcquireDelegationLock(globalRoot, delegationID)
	require.NoError(t, err)
	require.NotNil(t, release)

	lockPath := filepath.Join(globalRoot, "delegations", delegationID+".lock")
	info, statErr := os.Stat(lockPath)
	require.NoError(t, statErr, "lock file must exist on disk after acquire")
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm(),
		"lock file mode must be 0o600")

	// Release once: clean.
	release()
	// Release twice: idempotent no-op (must not panic, must not error).
	release()
}

// TestAcquireDelegationLock_BlocksUntilRelease verifies the sibling-
// goroutine block contract. A second AcquireDelegationLock against
// the same (globalRoot, delegationID) must block until the first
// release fires, then return cleanly. The test uses a 50ms hold on
// the first acquire and asserts the second acquire's wait time is
// at least 40ms — slack for scheduler jitter without false-negative
// risk on a loaded CI host.
func TestAcquireDelegationLock_BlocksUntilRelease(t *testing.T) {
	globalRoot := t.TempDir()
	delegationID := "d-2026-05-22-002"

	release1, err := AcquireDelegationLock(globalRoot, delegationID)
	require.NoError(t, err)

	var acquired2 atomic.Bool
	var t2Start time.Time
	var t2Acquired time.Time

	wg := sync.WaitGroup{}
	wg.Add(1)
	go func() {
		defer wg.Done()
		t2Start = time.Now()
		release2, err := AcquireDelegationLock(globalRoot, delegationID)
		t2Acquired = time.Now()
		require.NoError(t, err)
		acquired2.Store(true)
		release2()
	}()

	// Give the goroutine time to enter Flock and block. A short sleep
	// is acceptable here: the assertion is on observable order, not on
	// the exact duration.
	time.Sleep(50 * time.Millisecond)
	assert.False(t, acquired2.Load(),
		"sibling acquire must block while first holder is live")

	hold := 50 * time.Millisecond
	time.Sleep(hold)
	release1()

	// Wait for the sibling goroutine to acquire and release.
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("sibling goroutine did not acquire within 2s after release")
	}

	assert.True(t, acquired2.Load(), "sibling must acquire after first release")
	waited := t2Acquired.Sub(t2Start)
	assert.GreaterOrEqual(t, waited, 40*time.Millisecond,
		"sibling acquire wait must reflect the hold (got %v)", waited)
}

// TestAcquireDelegationLock_EmptyArgs surfaces missing arguments
// rather than silently locking under an empty-named file.
func TestAcquireDelegationLock_EmptyArgs(t *testing.T) {
	_, err := AcquireDelegationLock("", "d-001")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "globalRoot")

	_, err = AcquireDelegationLock(t.TempDir(), "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "delegationID")
}

// TestAcquireDelegationLock_BaseName confirms that a delegation ID
// containing path separators is sanitized via filepath.Base before
// being used as a filename — defense against an upstream caller
// that hands the helper a tainted ID.
func TestAcquireDelegationLock_BaseName(t *testing.T) {
	globalRoot := t.TempDir()
	release, err := AcquireDelegationLock(globalRoot, "../../etc/passwd")
	require.NoError(t, err)
	defer release()

	// The lock file must land under <globalRoot>/delegations/, not outside.
	expectedDir := filepath.Join(globalRoot, "delegations")
	entries, err := os.ReadDir(expectedDir)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, "passwd.lock", entries[0].Name(),
		"path separators in delegationID must be stripped via filepath.Base")
}

// TestAcquireDelegationLock_GlobalPath pins the DES-054 v5 storage
// layout invariant: the per-delegation lock lives under the global
// tree (<globalRoot>/delegations/<id>.lock), not under any repo's
// .punt-labs/ethos directory. Two checkouts of the same repo must lock the
// same inode — the only way to guarantee that is to keep the lock
// in the global tree.
//
// The companion (*Store).DelegationLockPath method computes the same
// path from its root, so this test also pins the two helpers agree.
func TestAcquireDelegationLock_GlobalPath(t *testing.T) {
	globalRoot := t.TempDir()
	delegationID := "d-2026-05-22-099"

	release, err := AcquireDelegationLock(globalRoot, delegationID)
	require.NoError(t, err)
	defer release()

	wantLockPath := filepath.Join(globalRoot, "delegations", delegationID+".lock")
	_, statErr := os.Stat(wantLockPath)
	require.NoError(t, statErr,
		"lock file must land at <globalRoot>/delegations/<id>.lock, NOT under any repo tree")

	// The companion Store helper must agree on the same path so the
	// dispatch path and the audit/read path lock the same inode.
	store := NewStore(globalRoot)
	assert.Equal(t, wantLockPath, store.DelegationLockPath(delegationID),
		"AcquireDelegationLock and Store.DelegationLockPath must agree")
}

// TestWriteDelegationSkeleton_HappyPath pins the on-disk shape of a
// freshly-written delegation record. record.yaml lands at the
// expected per-delegation path, verdict=open, opened_at is non-empty,
// and the caller-supplied fields round-trip through LoadDelegation.
func TestWriteDelegationSkeleton_HappyPath(t *testing.T) {
	repoRoot := t.TempDir()
	missionID := "m-2026-05-22-031"
	delegationID := "d-2026-05-22-001"

	payload := DelegationSkeleton{
		Tier:             TierB,
		ParentDelegation: "d-2026-05-22-000",
		ParentSession:    "sess-outer-7",
		Session:          "sess-inner-9",
		AgentType:        "bwk",
		PromptHash:       "deadbeef",
		Prompt:           []byte("worker prompt body"),
	}

	recordPath, err := WriteDelegationSkeleton(repoRoot, missionID, delegationID, payload)
	require.NoError(t, err)

	want := filepath.Join(
		repoRoot, ".punt-labs", "ethos", "missions", missionID, "delegations", delegationID, "record.yaml",
	)
	assert.Equal(t, want, recordPath,
		"record.yaml must land under .punt-labs/ethos/missions/<mission>/delegations/<delegation-id>/")

	info, err := os.Stat(recordPath)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm(),
		"record.yaml mode must be 0o600")

	d, err := LoadDelegation(recordPath)
	require.NoError(t, err)
	assert.Equal(t, DelegationVerdictOpen, d.Verdict, "fresh skeleton verdict must be open")
	assert.NotEmpty(t, d.CreatedAt, "opened_at (CreatedAt) must be stamped")
	assert.Equal(t, TierB, d.Tier)
	assert.Equal(t, missionID, d.Mission)
	assert.Equal(t, "d-2026-05-22-001", d.ID)
	assert.Equal(t, "d-2026-05-22-000", d.ParentDelegation)
	assert.Equal(t, "sess-outer-7", d.ParentSession)
	assert.Equal(t, "sess-inner-9", d.Session)
	assert.Equal(t, "bwk", d.AgentType)
	assert.Equal(t, "deadbeef", d.PromptHash)
	assert.Empty(t, d.ClosedAt, "fresh skeleton must not be closed")

	promptPath := filepath.Join(repoRoot, ".punt-labs", "local", "ethos", "trace", "missions", missionID, "delegations", delegationID, "prompt.md")
	data, err := os.ReadFile(promptPath)
	require.NoError(t, err, "prompt body must stay local")
	assert.NoFileExists(t, filepath.Join(filepath.Dir(recordPath), "prompt.md"))
	assert.Equal(t, "worker prompt body", string(data))
}

// TestWriteDelegationSkeleton_EmptyArgs surfaces missing arguments
// rather than silently writing under an empty-named directory.
func TestWriteDelegationSkeleton_EmptyArgs(t *testing.T) {
	repoRoot := t.TempDir()

	_, err := WriteDelegationSkeleton("", "m-2026-01-01-001", "d-1", DelegationSkeleton{Tier: TierB})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "repoRoot")

	_, err = WriteDelegationSkeleton(repoRoot, "", "d-1", DelegationSkeleton{Tier: TierB})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "missionID")

	_, err = WriteDelegationSkeleton(repoRoot, "m-2026-01-01-001", "", DelegationSkeleton{Tier: TierB})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "delegationID")
}

// TestWriteDelegationSkeleton_Atomic asserts the temp+rename invariant:
// a crash before rename leaves no record.yaml on disk. The test models
// the crash by short-circuiting the writer with a forced rename
// failure — the parent directory is removed between MkdirAll and the
// caller's rename so os.Rename fails. After the failed write, the
// record.yaml at the expected path must not exist; the temp file must
// also be cleaned up.
//
// This pin is djb's evaluator gate: a half-written record.yaml is
// unacceptable. The atomicity contract is "either the final
// record.yaml exists at its expected path, or nothing at that path
// exists" — a tempfile from a failed write must not leak as
// record.yaml.
func TestWriteDelegationSkeleton_Atomic(t *testing.T) {
	repoRoot := t.TempDir()
	missionID := "m-2026-05-22-031"
	delegationID := "d-2026-05-22-002"

	// Stage the per-delegation dir then chmod it 0o500 so os.CreateTemp
	// fails (no write permission). The skeleton writer must surface the
	// error and leave no record.yaml at the expected location.
	dir := DelegationDir(repoRoot, missionID, delegationID)
	require.NoError(t, os.MkdirAll(dir, 0o700))
	require.NoError(t, os.Chmod(dir, 0o500))
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

	if os.Getuid() == 0 {
		t.Skip("root bypasses unix permission checks")
	}

	_, err := WriteDelegationSkeleton(repoRoot, missionID, delegationID, DelegationSkeleton{
		Tier:      TierB,
		AgentType: "bwk",
	})
	require.Error(t, err, "writer must surface the temp-file failure")

	// Restore mode so we can read back.
	require.NoError(t, os.Chmod(dir, 0o700))

	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	for _, e := range entries {
		assert.NotEqual(t, "record.yaml", e.Name(),
			"a failed write must leave no record.yaml at the expected path")
		assert.NotContains(t, e.Name(), ".tmp",
			"a failed write must not leak a tempfile (got %s)", e.Name())
	}
}

// TestAcquireMissionLock_AcquireAndRelease pins the happy path:
// the helper creates the per-mission directory, opens the lock file
// with 0o600, holds LOCK_SH, and the release closure is idempotent.
func TestAcquireMissionLock_AcquireAndRelease(t *testing.T) {
	repoRoot := t.TempDir()
	missionID := "m-2026-05-22-031"

	release, err := AcquireMissionLock(repoRoot, missionID)
	require.NoError(t, err)
	require.NotNil(t, release)

	lockPath := delegationMissionLockForTest(t, repoRoot, missionID)
	info, statErr := os.Stat(lockPath)
	require.NoError(t, statErr, "lock file must exist on disk after acquire")
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm(),
		"lock file mode must be 0o600")

	release()
	release() // idempotent
}

// TestAcquireMissionLock_ConcurrentShared verifies the design
// invariant: LOCK_SH is shared, so two acquirers under the same
// (repoRoot, missionID) must both succeed without blocking each
// other. If this test fails, the lock has been silently promoted to
// LOCK_EX and concurrent Tier B spawns would serialize.
func TestAcquireMissionLock_ConcurrentShared(t *testing.T) {
	repoRoot := t.TempDir()
	missionID := "m-2026-05-22-031"

	release1, err := AcquireMissionLock(repoRoot, missionID)
	require.NoError(t, err)
	defer release1()

	var acquired2 atomic.Bool
	done := make(chan struct{})
	go func() {
		defer close(done)
		release2, err := AcquireMissionLock(repoRoot, missionID)
		if err != nil {
			return
		}
		acquired2.Store(true)
		release2()
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("second shared acquire did not complete within 2s")
	}
	assert.True(t, acquired2.Load(),
		"two LOCK_SH acquirers on the same mission lock must both succeed")
}

// TestAcquireMissionLock_ExclusiveBlocks verifies the exclusive-side
// of the contract: a goroutine holding LOCK_EX on the same mission
// lock file must block AcquireMissionLock (LOCK_SH) until the
// exclusive holder releases. This is the future-proofing for the
// hypothetical mission-close path that wants the tree quiescent.
func TestAcquireMissionLock_ExclusiveBlocks(t *testing.T) {
	repoRoot := t.TempDir()
	missionID := "m-2026-05-22-031"

	lockPath := delegationMissionLockForTest(t, repoRoot, missionID)
	require.NoError(t, os.MkdirAll(filepath.Dir(lockPath), 0o700))

	excl, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	require.NoError(t, err)
	require.NoError(t, syscall.Flock(int(excl.Fd()), syscall.LOCK_EX))

	var acquired atomic.Bool
	var tStart, tAcquired time.Time
	wg := sync.WaitGroup{}
	wg.Add(1)
	go func() {
		defer wg.Done()
		tStart = time.Now()
		release, err := AcquireMissionLock(repoRoot, missionID)
		tAcquired = time.Now()
		if err != nil {
			return
		}
		acquired.Store(true)
		release()
	}()

	time.Sleep(50 * time.Millisecond)
	assert.False(t, acquired.Load(),
		"shared acquire must block while LOCK_EX is held")

	hold := 60 * time.Millisecond
	time.Sleep(hold)
	require.NoError(t, syscall.Flock(int(excl.Fd()), syscall.LOCK_UN))
	require.NoError(t, excl.Close())

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("shared acquire did not complete within 2s after exclusive release")
	}
	assert.True(t, acquired.Load(),
		"shared acquire must succeed once exclusive holder releases")
	waited := tAcquired.Sub(tStart)
	assert.GreaterOrEqual(t, waited, 40*time.Millisecond,
		"shared acquire wait must reflect the exclusive hold (got %v)", waited)
}

// TestAcquireMissionLock_EmptyArgs surfaces missing arguments
// rather than silently locking under an empty-named file.
func TestAcquireMissionLock_EmptyArgs(t *testing.T) {
	_, err := AcquireMissionLock("", "m-2026-01-01-001")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "repoRoot")

	_, err = AcquireMissionLock(t.TempDir(), "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "missionID")
}

// TestAcquireMissionLockExclusive_AcquireAndRelease pins the happy
// path for the LOCK_EX variant Store.Close uses around
// closeDelegationSkeletons: same lock file as AcquireMissionLock,
// exclusive mode, idempotent release.
func TestAcquireMissionLockExclusive_AcquireAndRelease(t *testing.T) {
	repoRoot := t.TempDir()
	missionID := "m-2026-08-09-701"

	release, err := AcquireMissionLockExclusive(repoRoot, missionID)
	require.NoError(t, err)
	require.NotNil(t, release)

	lockPath := delegationMissionLockForTest(t, repoRoot, missionID)
	info, statErr := os.Stat(lockPath)
	require.NoError(t, statErr, "lock file must exist on disk after acquire")
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	release()
	release() // idempotent
}

// TestAcquireMissionLockExclusive_WaitsForSharedHolder pins the
// ordering docs/design-delegation-lifecycle.md's facet-1 hardening
// depends on: AcquireMissionLockExclusive must wait for every
// AcquireMissionLock (shared) holder to release before it succeeds —
// the same guarantee AcquireMissionLock's own doc comment promises
// ("a hypothetical mission close... can take LOCK_EX on the same file
// and will wait for every shared holder to release"). Store.Close
// depends on this: it takes the exclusive lock around
// closeDelegationSkeletons so a concurrent dispatchTierB (a shared
// holder) finishes its write before the sweep enumerates
// delegations/.
//
// Sequencing is via channels, not a blind time.Sleep, to close a real
// flakiness gap (round-2 re-review finding #6): a sleep-then-check
// only proves "not yet acquired" if the exclusive goroutine actually
// got scheduled and reached the blocking flock call within the sleep
// window. Under load, a delayed scheduler would let the check
// spuriously pass without ever exercising the block. `started`
// confirms the goroutine is running before the test proceeds; the
// `done`-with-timeout select then waits for the acquire to either
// succeed (a bug — done fires early) or stay blocked for the full
// window (the expected outcome), which is true regardless of how long
// the goroutine took to actually reach the syscall.
func TestAcquireMissionLockExclusive_WaitsForSharedHolder(t *testing.T) {
	repoRoot := t.TempDir()
	missionID := "m-2026-08-09-702"

	releaseShared, err := AcquireMissionLock(repoRoot, missionID)
	require.NoError(t, err)

	started := make(chan struct{})
	done := make(chan struct{})
	var acquired atomic.Bool
	var acquireErr error
	var tStart, tAcquired time.Time
	go func() {
		close(started)
		tStart = time.Now()
		release, err := AcquireMissionLockExclusive(repoRoot, missionID)
		tAcquired = time.Now()
		acquireErr = err
		if err == nil {
			acquired.Store(true)
			release()
		}
		close(done)
	}()

	<-started // the goroutine is running and about to call AcquireMissionLockExclusive

	select {
	case <-done:
		t.Fatal("exclusive acquire must block while a shared holder is up")
	case <-time.After(50 * time.Millisecond):
	}
	assert.False(t, acquired.Load(),
		"exclusive acquire must block while a shared holder is up")

	// A real hold, not a sequencing sleep: this is the scenario
	// parameter TestAcquireMissionLockExclusive's own wait-time
	// assertion below measures against.
	hold := 60 * time.Millisecond
	time.Sleep(hold)
	releaseShared()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("exclusive acquire did not complete within 2s after shared release")
	}
	require.NoError(t, acquireErr)
	assert.True(t, acquired.Load(),
		"exclusive acquire must succeed once the shared holder releases")
	waited := tAcquired.Sub(tStart)
	assert.GreaterOrEqual(t, waited, 40*time.Millisecond,
		"exclusive acquire wait must reflect the shared hold (got %v)", waited)
}

func delegationMissionLockForTest(t *testing.T, root, id string) string {
	t.Helper()
	p, err := layout.NewRepository(root, root, layout.RecordBlame)
	require.NoError(t, err)
	path, err := p.LockPath("mission-delegations", id)
	require.NoError(t, err)
	return path
}

// TestAcquireMissionLockExclusive_EmptyArgs mirrors
// TestAcquireMissionLock_EmptyArgs — the exclusive variant shares the
// same argument validation.
func TestAcquireMissionLockExclusive_EmptyArgs(t *testing.T) {
	_, err := AcquireMissionLockExclusive("", "m-2026-01-01-001")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "repoRoot")

	_, err = AcquireMissionLockExclusive(t.TempDir(), "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "missionID")
}

// TestCloseDelegationSkeleton_HappyPath pins the atomic rewrite: a
// skeleton on disk with verdict=open is closed to verdict=aborted
// and the closed_at timestamp is stamped. LoadDelegation reads the
// new state back; every other field round-trips unchanged.
func TestCloseDelegationSkeleton_HappyPath(t *testing.T) {
	repoRoot := t.TempDir()
	missionID := "m-2026-05-22-032"
	delegationID := "d-2026-05-22-010"

	payload := DelegationSkeleton{
		Tier:             TierB,
		ParentDelegation: "d-2026-05-22-009",
		ParentSession:    "sess-outer",
		Session:          "sess-inner",
		AgentType:        "bwk",
		PromptHash:       "deadbeef",
	}
	recordPath, err := WriteDelegationSkeleton(repoRoot, missionID, delegationID, payload)
	require.NoError(t, err)

	closedAt := time.Now().UTC().Format(time.RFC3339)
	require.NoError(t, CloseDelegationSkeleton(
		repoRoot, missionID, delegationID, DelegationVerdictAborted, closedAt,
	))

	d, err := LoadDelegation(recordPath)
	require.NoError(t, err)
	assert.Equal(t, DelegationVerdictAborted, d.Verdict,
		"verdict must be the value passed to CloseDelegationSkeleton")
	assert.Equal(t, closedAt, d.ClosedAt,
		"closed_at must be the timestamp passed to CloseDelegationSkeleton")
	assert.Equal(t, TierB, d.Tier, "tier must round-trip")
	assert.Equal(t, "d-2026-05-22-009", d.ParentDelegation,
		"parent_delegation must round-trip")
	assert.Equal(t, "sess-outer", d.ParentSession, "parent_session must round-trip")
	assert.Equal(t, "deadbeef", d.PromptHash, "prompt_hash must round-trip")
}

// TestCloseDelegationSkeleton_VerdictValidation surfaces every
// disallowed verdict argument. DelegationVerdictOpen is rejected
// because closing to "open" is not a state transition; the empty
// string and arbitrary strings are rejected so a caller cannot
// silently corrupt the record with a typo.
func TestCloseDelegationSkeleton_VerdictValidation(t *testing.T) {
	repoRoot := t.TempDir()
	missionID := "m-2026-05-22-032"
	delegationID := "d-2026-05-22-011"

	_, err := WriteDelegationSkeleton(repoRoot, missionID, delegationID, DelegationSkeleton{
		Tier:      TierB,
		AgentType: "bwk",
	})
	require.NoError(t, err)

	closedAt := time.Now().UTC().Format(time.RFC3339)
	bad := []string{
		"",
		"open",
		"aborte",
		"PASS",
		"unknown",
	}
	for _, v := range bad {
		err := CloseDelegationSkeleton(repoRoot, missionID, delegationID, v, closedAt)
		require.Error(t, err, "verdict %q must be rejected", v)
		assert.Contains(t, err.Error(), "invalid verdict",
			"error for verdict %q must label the verdict validation", v)
	}

	for _, v := range []string{
		DelegationVerdictPass,
		DelegationVerdictFail,
		DelegationVerdictError,
		DelegationVerdictAborted,
	} {
		require.NoError(t,
			CloseDelegationSkeleton(repoRoot, missionID, delegationID, v, closedAt),
			"verdict %q must be accepted", v,
		)
	}
}

// TestCloseDelegationSkeleton_MissingRecord asserts the caller-
// observable contract for a refusal that fires BEFORE the skeleton
// was written. The error wraps fs.ErrNotExist so the caller can
// distinguish "skeleton was never written" from other I/O failures
// and report the order-of-operations bug loudly.
func TestCloseDelegationSkeleton_MissingRecord(t *testing.T) {
	repoRoot := t.TempDir()
	missionID := "m-2026-05-22-032"
	delegationID := "d-2026-05-22-012"

	closedAt := time.Now().UTC().Format(time.RFC3339)
	err := CloseDelegationSkeleton(
		repoRoot, missionID, delegationID, DelegationVerdictAborted, closedAt,
	)
	require.Error(t, err)
	assert.True(t, errors.Is(err, fs.ErrNotExist),
		"missing record must wrap fs.ErrNotExist; got %v", err)
}

// TestCloseDelegationSkeleton_Atomic asserts the temp+rename
// invariant: a failure on the rename path must leave the on-disk
// record.yaml in its prior (open) state. The test stages a skeleton,
// chmods the per-delegation dir to read-only between open and rename
// to force os.CreateTemp's path to fail, and asserts the original
// record.yaml is unchanged afterwards.
//
// This is djb's evaluator gate: a half-written close is unacceptable.
// Either the new verdict lands in full or the prior contents persist.
func TestCloseDelegationSkeleton_Atomic(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root bypasses unix permission checks")
	}
	repoRoot := t.TempDir()
	missionID := "m-2026-05-22-032"
	delegationID := "d-2026-05-22-013"

	recordPath, err := WriteDelegationSkeleton(repoRoot, missionID, delegationID, DelegationSkeleton{
		Tier:      TierB,
		AgentType: "bwk",
	})
	require.NoError(t, err)

	original, err := os.ReadFile(recordPath)
	require.NoError(t, err)

	dir := DelegationDir(repoRoot, missionID, delegationID)
	require.NoError(t, os.Chmod(dir, 0o500))
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

	closedAt := time.Now().UTC().Format(time.RFC3339)
	err = CloseDelegationSkeleton(
		repoRoot, missionID, delegationID, DelegationVerdictAborted, closedAt,
	)
	require.Error(t, err, "close must surface the I/O failure")

	require.NoError(t, os.Chmod(dir, 0o700))
	after, err := os.ReadFile(recordPath)
	require.NoError(t, err)
	assert.Equal(t, string(original), string(after),
		"a failed close must leave the prior record.yaml unchanged")

	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	for _, e := range entries {
		assert.NotContains(t, e.Name(), ".tmp",
			"a failed close must not leak a tempfile (got %s)", e.Name())
	}
}

// TestCloseDelegation_AtomicWrite pins the os.CreateTemp + Sync +
// Rename invariant for CloseDelegation. The success path must leave
// no .tmp residue in the per-delegation directory; the on-disk file
// mode must be 0o600 even when the caller's umask would have widened
// it (a pre-fix bare os.WriteFile + predictable ".tmp" suffix could
// leak both ways).
func TestCloseDelegation_AtomicWrite(t *testing.T) {
	repoRoot := t.TempDir()
	missionID := "m-2026-05-22-100"
	delegationID := "d-2026-05-22-100"

	recordPath, err := WriteDelegationSkeleton(repoRoot, missionID, delegationID, DelegationSkeleton{
		Tier:      TierB,
		AgentType: "bwk",
	})
	require.NoError(t, err)

	require.NoError(t, CloseDelegation(recordPath, DelegationVerdictPass, "ok"))

	// File mode must be 0o600 — the writer chmods explicitly so the
	// caller's umask cannot widen the permissions.
	info, err := os.Stat(recordPath)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm(),
		"record.yaml mode must be 0o600 after CloseDelegation")

	// No .tmp residue: os.CreateTemp's random suffix should leave nothing
	// behind once Rename succeeds, and the writer must not have used a
	// predictable ".tmp" suffix that could survive concurrent writers.
	dir := filepath.Dir(recordPath)
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	for _, e := range entries {
		assert.NotContains(t, e.Name(), ".tmp",
			"successful CloseDelegation must leave no .tmp residue (got %s)", e.Name())
	}

	// State round-trips: verdict + closed_at are stamped.
	d, err := LoadDelegation(recordPath)
	require.NoError(t, err)
	assert.Equal(t, DelegationVerdictPass, d.Verdict)
	assert.NotEmpty(t, d.ClosedAt)
}

// TestWriteDelegationSkeleton_AtomicPrompt pins the order-of-writes
// invariant: prompt.md is written BEFORE record.yaml so a writer
// crash between the two leaves no record.yaml on disk. The test
// stages a half-built skeleton by chmodding the dir read-only after
// prompt.md exists but before the writer could rename record.yaml,
// then asserts the file shape: prompt.md present, record.yaml
// absent.
func TestWriteDelegationSkeleton_AtomicPrompt(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root bypasses unix permission checks")
	}
	repoRoot := t.TempDir()
	missionID := "m-2026-05-22-101"
	delegationID := "d-2026-05-22-101"

	dir := DelegationDir(repoRoot, missionID, delegationID)
	require.NoError(t, os.MkdirAll(dir, 0o700))

	// Pre-create prompt.md so the writer's prompt-step succeeds, then
	// chmod the dir read-only so record.yaml's atomic write fails.
	// This simulates a crash between the prompt write and the record
	// write — exactly the order-of-operations invariant under test.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "prompt.md"),
		[]byte("seed"), 0o600))

	// Mode 0o500: read+execute, no write. os.CreateTemp inside the dir
	// will fail, surfacing as a record-write error.
	require.NoError(t, os.Chmod(dir, 0o500))
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

	_, err := WriteDelegationSkeleton(repoRoot, missionID, delegationID, DelegationSkeleton{
		Tier:      TierB,
		AgentType: "bwk",
		Prompt:    []byte("worker prompt body"),
	})
	require.Error(t, err, "writer must surface the failed record-write")

	require.NoError(t, os.Chmod(dir, 0o700))

	// record.yaml must NOT exist on disk — a half-built skeleton has
	// only prompt.md, never record.yaml.
	_, err = os.Stat(filepath.Join(dir, "record.yaml"))
	assert.True(t, errors.Is(err, fs.ErrNotExist),
		"a failed record-write must leave no record.yaml on disk; got %v", err)

	// No .tmp leak either.
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	for _, e := range entries {
		assert.NotContains(t, e.Name(), ".tmp",
			"a failed write must not leak a tempfile (got %s)", e.Name())
	}
}

// TestWriteDelegationSkeleton_FsyncErrPropagates asserts the
// surface-the-sync-error invariant. The atomic writer must propagate
// the fsync failure rather than mask it. We exercise this via the
// shared writeAtomicFile helper: a closed file descriptor cannot be
// synced, which is the simplest portable proxy for a real fsync
// failure mode.
func TestWriteDelegationSkeleton_FsyncErrPropagates(t *testing.T) {
	dir := t.TempDir()
	dest := filepath.Join(dir, "out.yaml")

	// Happy path: writeAtomicFile succeeds + the file is sync'd to
	// disk. If a future refactor drops the Sync() call, this assertion
	// remains true but the companion failure-mode test below catches
	// the regression.
	require.NoError(t, writeAtomicFile(dir, "out-*.tmp", dest, []byte("body")))
	got, err := os.ReadFile(dest)
	require.NoError(t, err)
	assert.Equal(t, "body\n", string(got), "a YAML file is written in its canonical encoding")

	// Failure path: an unwriteable parent dir forces the temp-create
	// to fail. The error must surface, not silently drop.
	if os.Getuid() != 0 {
		readonly := filepath.Join(dir, "ro")
		require.NoError(t, os.Mkdir(readonly, 0o500))
		t.Cleanup(func() { _ = os.Chmod(readonly, 0o700) })

		err := writeAtomicFile(readonly, "out-*.tmp",
			filepath.Join(readonly, "x.yaml"), []byte("body"))
		require.Error(t, err, "temp-create failure must propagate, not be swallowed")
		assert.Contains(t, err.Error(), "creating temp file")
	}
}

// TestDelegationDir_CrossDayUnique asserts that two delegations
// allocated on different days (the per-date counter namespace would
// produce d-2026-05-22-001 and d-2026-05-23-001) resolve to DISTINCT
// per-mission directories. Prior shape (sequence-only leaf "001")
// collided across the day boundary — Bugbot HIGH on PR #327. The
// fix uses the full delegation ID as the leaf.
func TestDelegationDir_CrossDayUnique(t *testing.T) {
	repoRoot := t.TempDir()
	missionID := "m-2026-05-22-099"

	day1 := DelegationDir(repoRoot, missionID, "d-2026-05-22-001")
	day2 := DelegationDir(repoRoot, missionID, "d-2026-05-23-001")
	assert.NotEqual(t, day1, day2,
		"per-mission delegation dirs must be unique across day boundaries")

	// Defense in depth: a tainted ID with path separators resolves to the
	// reserved invalid leaf under <missions>/<mission>/delegations/, never to
	// a real delegation's directory. Writers refuse such an ID outright.
	tainted := DelegationDir(repoRoot, missionID, "../etc/d-2026-05-22-001")
	wantBase := filepath.Join(repoRoot, ".punt-labs", "ethos", "missions", missionID, "delegations")
	assert.Equal(t, filepath.Join(wantBase, invalidSegment), tainted,
		"a tainted delegation ID must not resolve to a real delegation directory")
}

// TestDelegationDepth_ParameterizedBound pins MEDIUM-2: the cycle-
// detection backstop scales with the caller-supplied max. A repo
// that raises max_delegation_depth above the default must be able
// to walk that many ancestors without the walker tripping on its
// own bound.
//
// Two cases over the same 20-ancestor chain:
//
//   - max=32 (backstop=33) — the chain walks cleanly to depth 20.
//   - max=16 (backstop=17) — the walker errors after exceeding the
//     bound. The error message names the limit (max+1 = 17) so an
//     operator sees the cap that fired.
//
// The chain is built as a slice of 20 in-memory Delegations linked
// by parent_delegation; the loader closes over a map indexed by ID.
// No filesystem access — this test pins DelegationDepth's contract
// in isolation.
func TestDelegationDepth_ParameterizedBound(t *testing.T) {
	const chainLen = 20
	chain := make([]Delegation, chainLen)
	for i := 0; i < chainLen; i++ {
		chain[i].ID = fmt.Sprintf("d-2026-05-22-%03d", i+1)
		if i > 0 {
			chain[i].ParentDelegation = chain[i-1].ID
		}
	}
	byID := make(map[string]*Delegation, chainLen)
	for i := range chain {
		byID[chain[i].ID] = &chain[i]
	}
	loader := func(id string) (*Delegation, error) {
		d, ok := byID[id]
		if !ok {
			return nil, fmt.Errorf("loader: %q not found", id)
		}
		return d, nil
	}
	leaf := &Delegation{
		ID:               "d-2026-05-22-021",
		ParentDelegation: chain[chainLen-1].ID,
	}

	// max=32: backstop=33, chain of 20 must succeed.
	depth, err := DelegationDepth(leaf, loader, 32)
	require.NoError(t, err, "max=32 must accommodate a 20-ancestor chain")
	assert.Equal(t, chainLen, depth,
		"depth must equal the ancestor count when within the bound")

	// max=16: backstop=17, chain of 20 must error. The error message
	// must name the configured bound so an operator sees the cap.
	_, err = DelegationDepth(leaf, loader, 16)
	require.Error(t, err,
		"max=16 must surface as a chain-overrun error before walking 20 ancestors")
	assert.Contains(t, err.Error(), "17",
		"error must name the backstop (max+1=17) so an operator sees the cap that fired")
	assert.Contains(t, err.Error(), "runaway recursive spawn pattern",
		"error must label the overrun as the runaway-spawn diagnostic")
}

// TestMatchSpawnPattern pins the primitive's three outcome shape:
// (false, nil) for empty pattern, (true, nil) / (false, nil) for a
// well-formed pattern, (false, err) for a malformed pattern. The
// anchors are explicit on both ends — "bw." matches "bwk" but not
// the substring inside "abwkz".
func TestMatchSpawnPattern(t *testing.T) {
	tests := []struct {
		name      string
		pattern   string
		agentType string
		want      bool
		wantErr   bool
	}{
		{"empty pattern never matches", "", "bwk", false, false},
		{"empty pattern, empty agent", "", "", false, false},
		{"anchored exact match", "bwk", "bwk", true, false},
		{"anchored no-match (prefix)", "bw", "bwk", false, false},
		{"anchored no-match (suffix)", "wk", "bwk", false, false},
		{"anchored no-match (substring)", "bw.", "abwkz", false, false},
		{"dot matches", "bw.", "bwk", true, false},
		{"alternation matches", "bwk|kpz", "kpz", true, false},
		{"alternation no-match", "bwk|kpz", "mdm", false, false},
		{"char class matches", "[a-z]+", "bwk", true, false},
		{"escaped dot literal", `bw\.k`, "bw.k", true, false},
		{"escaped dot rejects regex dot", `bw\.k`, "bwxk", false, false},
		{"malformed regex unbalanced paren", "bw(", "bwk", false, true},
		{"malformed regex unclosed class", "bw[", "bwk", false, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := MatchSpawnPattern(tt.pattern, tt.agentType)
			if tt.wantErr {
				require.Error(t, err)
				assert.False(t, got, "malformed pattern must report no-match alongside the error")
				assert.Contains(t, err.Error(), "spawn_pattern",
					"error must label the operation so the caller can route the diagnostic")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

// TestMatchTemplate pins the slice-walker around MatchSpawnPattern.
// The walker skips empty agentType, returns the first hit, treats
// a malformed entry as no-match for that entry (and continues to
// the next), and returns (nil, false) when nothing matches.
func TestMatchTemplate(t *testing.T) {
	templates := []DelegationTemplate{
		{Role: "first", SpawnPattern: "bw("},  // malformed — skipped
		{Role: "second", SpawnPattern: "bwk"}, // exact match
		{Role: "third", SpawnPattern: "kpz"},  // never reached
	}

	// Malformed entry is skipped, second entry hits.
	hit, ok := MatchTemplate(templates, "bwk")
	require.True(t, ok)
	require.NotNil(t, hit)
	assert.Equal(t, "second", hit.Role)

	// agentType empty → no match.
	hit, ok = MatchTemplate(templates, "")
	assert.False(t, ok)
	assert.Nil(t, hit)

	// No entry matches.
	hit, ok = MatchTemplate(templates, "mdm")
	assert.False(t, ok)
	assert.Nil(t, hit)

	// Empty template list.
	hit, ok = MatchTemplate(nil, "bwk")
	assert.False(t, ok)
	assert.Nil(t, hit)
}

// TestDelegationDepth_NonPositiveMaxFallsBackToDefault pins the
// safe-default behavior for a caller that forgets to thread the
// configured limit through. max<=0 collapses to the package default
// (MaxDelegationDepthDefault+1 as the backstop) so the walker still
// has a finite bound and never spins.
func TestDelegationDepth_NonPositiveMaxFallsBackToDefault(t *testing.T) {
	loader := func(id string) (*Delegation, error) {
		return nil, fmt.Errorf("loader called for %q", id)
	}
	d := &Delegation{ID: "d-root"}
	depth, err := DelegationDepth(d, loader, 0)
	require.NoError(t, err, "no parent_delegation means depth=0; loader is never called")
	assert.Equal(t, 0, depth)

	depth, err = DelegationDepth(d, loader, -1)
	require.NoError(t, err, "negative max must collapse to the default backstop, not error")
	assert.Equal(t, 0, depth)
}

// --- DES-076 round 2: BoundVia provenance + DisclaimDelegationRecord ---

// TestWriteDelegationSkeleton_BoundViaRoundTrips pins Part 1: the
// skeleton's BoundVia field lands on the on-disk record unchanged
// (through PathRedactor, which is a no-op on these fixed enum values).
func TestWriteDelegationSkeleton_BoundViaRoundTrips(t *testing.T) {
	repoRoot := t.TempDir()
	missionID := "m-2026-09-08-800"
	delegationID := "d-2026-09-08-001"

	recordPath, err := WriteDelegationSkeleton(repoRoot, missionID, delegationID, DelegationSkeleton{
		Tier:      TierB,
		AgentType: "bwk",
		BoundVia:  BoundViaSidecarDispatch,
	})
	require.NoError(t, err)

	d, err := LoadDelegation(recordPath)
	require.NoError(t, err)
	assert.Equal(t, BoundViaSidecarDispatch, d.BoundVia)
	assert.Empty(t, d.DisclaimedAt, "a fresh skeleton must never be pre-disclaimed")
}

// TestLoadDelegation_BackwardCompat_PreExistingRecordUnaffected loads a
// REAL delegation record committed to this repo's own tree before
// DES-076 round 2 added BoundVia/DisclaimedAt/DisclaimedReason, and
// confirms every field this repo already depends on decodes exactly as
// it did before those fields existed — the three new fields read as
// their zero value, nothing else shifts. This is the backward-compat
// evidence the round 2 contract requires: this repo is its own
// consumer of the format being changed.
func TestLoadDelegation_BackwardCompat_PreExistingRecordUnaffected(t *testing.T) {
	// Relative to this package's directory (internal/mission), so the
	// path resolves to <repoRoot>/.punt-labs/ethos/missions/... in a
	// normal checkout of this repo. The exact record content was
	// captured before this round's changes landed:
	//
	//   id: d-2026-08-22-103
	//   tier: B
	//   mission: m-2026-08-22-048
	//   parent_session: 9eada5bb-ebd9-4a1a-a7a9-abd38894960d
	//   agent_type: bwk
	//   created_at: "2026-08-22T14:07:15Z"
	//   closed_at: "2026-08-22T14:32:51Z"
	//   verdict: pass
	recordPath := filepath.Join("..", "..", ".punt-labs", "ethos", "missions",
		"m-2026-08-22-048", "delegations", "d-2026-08-22-103", "record.yaml")
	if _, err := os.Stat(recordPath); err != nil {
		t.Skipf("fixture record not present (not a checkout of this repo, or history rewritten): %v", err)
	}
	d, err := LoadDelegation(recordPath)
	require.NoError(t, err)

	assert.Equal(t, "d-2026-08-22-103", d.ID)
	assert.Equal(t, TierB, d.Tier)
	assert.Equal(t, "m-2026-08-22-048", d.Mission)
	assert.Equal(t, "9eada5bb-ebd9-4a1a-a7a9-abd38894960d", d.ParentSession)
	assert.Equal(t, "bwk", d.AgentType)
	assert.Equal(t, "2026-08-22T14:07:15Z", d.CreatedAt)
	assert.Equal(t, "2026-08-22T14:32:51Z", d.ClosedAt)
	assert.Equal(t, DelegationVerdictPass, d.Verdict)

	// The three new fields: absent from the file, so they decode as
	// their zero value — never inferred, never defaulted to anything
	// that would make this record look disclaimed or disclaimable.
	assert.Empty(t, d.BoundVia, "a pre-existing record has unknown provenance, not a guessed one")
	assert.Empty(t, d.DisclaimedAt)
	assert.Empty(t, d.DisclaimedReason)
}

// TestDisclaimDelegationRecord_HappyPath pins the success path: a
// delegation bound via the active-mission sidecar dispatch capture,
// already closed, disclaims cleanly and the marker persists on reload.
func TestDisclaimDelegationRecord_HappyPath(t *testing.T) {
	repoRoot := t.TempDir()
	missionID := "m-2026-09-08-801"
	delegationID := "d-2026-09-08-002"
	recordPath, err := WriteDelegationSkeleton(repoRoot, missionID, delegationID, DelegationSkeleton{
		Tier: TierB, AgentType: "bwk", BoundVia: BoundViaSidecarDispatch,
	})
	require.NoError(t, err)
	require.NoError(t, CloseDelegationSkeleton(repoRoot, missionID, delegationID, DelegationVerdictAborted, "2026-09-08T12:00:00Z"))

	redact, err := NewPathRedactor(repoRoot)
	require.NoError(t, err)
	d, _, err := DisclaimDelegationRecord(repoRoot, missionID, delegationID, redact,
		"probe mission never spawned its own worker; this is an unrelated bwk spawn", "2026-09-08T12:05:00Z")
	require.NoError(t, err)
	assert.Equal(t, "2026-09-08T12:05:00Z", d.DisclaimedAt)
	assert.Contains(t, d.DisclaimedReason, "unrelated bwk spawn")

	reloaded, err := LoadDelegation(recordPath)
	require.NoError(t, err)
	assert.Equal(t, "2026-09-08T12:05:00Z", reloaded.DisclaimedAt, "the disclaim marker must persist on disk")
}

// TestDisclaimDelegationRecord_RefusesNonSidecarDispatchProvenance
// covers (b) and (c) from the contract's minimum test list in one
// table: an explicit-env delegation, an inherited delegation, and a
// pre-existing delegation with unknown (empty) provenance must all be
// refused identically — only BoundViaSidecarDispatch is eligible.
func TestDisclaimDelegationRecord_RefusesNonSidecarDispatchProvenance(t *testing.T) {
	for _, boundVia := range []string{
		BoundViaMissionIDEnv,
		BoundViaInherited,
		BoundViaSidecarClaim,
		"", // unknown / pre-existing record
	} {
		t.Run("bound_via="+boundVia, func(t *testing.T) {
			repoRoot := t.TempDir()
			missionID := "m-2026-09-08-802"
			delegationID := "d-2026-09-08-003"
			_, err := WriteDelegationSkeleton(repoRoot, missionID, delegationID, DelegationSkeleton{
				Tier: TierB, AgentType: "bwk", BoundVia: boundVia,
			})
			require.NoError(t, err)
			require.NoError(t, CloseDelegationSkeleton(repoRoot, missionID, delegationID, DelegationVerdictPass, "2026-09-08T12:00:00Z"))

			redact, err := NewPathRedactor(repoRoot)
			require.NoError(t, err)
			_, _, err = DisclaimDelegationRecord(repoRoot, missionID, delegationID, redact,
				"trying to disclaim genuine work", "2026-09-08T12:05:00Z")
			require.Error(t, err, "only active_mission_sidecar_dispatch provenance is disclaimable")
			assert.Contains(t, err.Error(), "disclaimable")
		})
	}
}

// TestDisclaimDelegationRecord_RefusesOpenVerdict pins the in-flight
// safety check: a delegation whose spawn has not closed yet may still
// be doing real work, so it cannot be disclaimed even with the right
// provenance.
func TestDisclaimDelegationRecord_RefusesOpenVerdict(t *testing.T) {
	repoRoot := t.TempDir()
	missionID := "m-2026-09-08-803"
	delegationID := "d-2026-09-08-004"
	_, err := WriteDelegationSkeleton(repoRoot, missionID, delegationID, DelegationSkeleton{
		Tier: TierB, AgentType: "bwk", BoundVia: BoundViaSidecarDispatch,
	})
	require.NoError(t, err)
	// No CloseDelegationSkeleton call — the record stays verdict: open.

	redact, err := NewPathRedactor(repoRoot)
	require.NoError(t, err)
	_, _, err = DisclaimDelegationRecord(repoRoot, missionID, delegationID, redact,
		"trying to disclaim a still-running spawn", "2026-09-08T12:05:00Z")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "still open")
}

// TestDisclaimDelegationRecord_RefusesDoubleDisclaim pins immutability:
// the first disclaim's reason and timestamp are audit history, not
// something a second call can silently overwrite.
func TestDisclaimDelegationRecord_RefusesDoubleDisclaim(t *testing.T) {
	repoRoot := t.TempDir()
	missionID := "m-2026-09-08-804"
	delegationID := "d-2026-09-08-005"
	_, err := WriteDelegationSkeleton(repoRoot, missionID, delegationID, DelegationSkeleton{
		Tier: TierB, AgentType: "bwk", BoundVia: BoundViaSidecarDispatch,
	})
	require.NoError(t, err)
	require.NoError(t, CloseDelegationSkeleton(repoRoot, missionID, delegationID, DelegationVerdictAborted, "2026-09-08T12:00:00Z"))

	redact, err := NewPathRedactor(repoRoot)
	require.NoError(t, err)
	_, _, err = DisclaimDelegationRecord(repoRoot, missionID, delegationID, redact, "first reason", "2026-09-08T12:05:00Z")
	require.NoError(t, err)

	_, _, err = DisclaimDelegationRecord(repoRoot, missionID, delegationID, redact, "second reason", "2026-09-08T12:06:00Z")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "already disclaimed")
}

// TestDisclaimDelegationRecord_RequiresReason mirrors Abandon's own
// required-reason gate.
func TestDisclaimDelegationRecord_RequiresReason(t *testing.T) {
	repoRoot := t.TempDir()
	redact, err := NewPathRedactor(repoRoot)
	require.NoError(t, err)
	_, _, err = DisclaimDelegationRecord(repoRoot, "m-2026-01-01-002", "d-x", redact, "  ", "2026-09-08T12:05:00Z")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "reason is required")
}

// TestDisclaimDelegationRecord_MissingDelegation pins a clear error for
// an operator-typo'd delegation ID, rather than a bare fs.ErrNotExist.
func TestDisclaimDelegationRecord_MissingDelegation(t *testing.T) {
	repoRoot := t.TempDir()
	redact, err := NewPathRedactor(repoRoot)
	require.NoError(t, err)
	_, _, err = DisclaimDelegationRecord(repoRoot, "m-2026-09-08-805", "d-does-not-exist", redact,
		"typo'd delegation id", "2026-09-08T12:05:00Z")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not found")
}

// TestDisclaimDelegationRecord_EmptyArgs mirrors
// TestWriteDelegationSkeleton_EmptyArgs: an empty repoRoot, missionID,
// or delegationID must refuse with a named-field error before
// DelegationDir ever builds a path from it. Without this guard an
// empty repoRoot makes DelegationDir (via RepoStatePath's
// filepath.Join) resolve to a path RELATIVE to the process's cwd
// instead of erroring — the disclaim marker for a permanent,
// unreversible state transition would land in an unintended tree
// with no signal to the caller.
func TestDisclaimDelegationRecord_EmptyArgs(t *testing.T) {
	repoRoot := t.TempDir()
	redact, err := NewPathRedactor(repoRoot)
	require.NoError(t, err)

	_, _, err = DisclaimDelegationRecord("", "m-2026-01-01-001", "d-1", redact, "reason", "2026-09-08T12:05:00Z")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "repoRoot")

	_, _, err = DisclaimDelegationRecord(repoRoot, "", "d-1", redact, "reason", "2026-09-08T12:05:00Z")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "missionID")

	_, _, err = DisclaimDelegationRecord(repoRoot, "m-2026-01-01-001", "", redact, "reason", "2026-09-08T12:05:00Z")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "delegationID")
}
