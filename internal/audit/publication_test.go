package audit

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/punt-labs/ethos/v4/internal/gitenv"
	"github.com/punt-labs/ethos/v4/internal/layout"
	"github.com/punt-labs/ethos/v4/internal/testhelpers"
	"github.com/stretchr/testify/require"
)

func publicationFixture(t *testing.T) (layout.Policy, string, string) {
	t.Helper()
	root := t.TempDir()
	runGit(t, root, "init", "-q")
	if err := os.WriteFile(filepath.Join(root, "source.txt"), []byte("staged source\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit(t, root, "add", "source.txt")
	p, err := layout.NewRepository(root, root, layout.RecordFull)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(p.CheckoutRecordRoot(), "sessions", "2026-11-04-s", SessionChunkFile(100, 100))
	if err := WriteLocalAtomic(p, path, []byte(`{"ts":"`+FormatLineTS(100)+`","record":"full"}`+"\n")); err != nil {
		t.Fatal(err)
	}
	return p, path, filepath.Join(root, ".git", "index")
}

func stageFixturePublication(t *testing.T, p layout.Policy, path string) error {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return StagePublication(p, []PublicationCandidate{NewPublicationCandidate(path, body)})
}

func TestPublicationRejectsStagedBytesOrModeDifferentFromVerifiedChunk(t *testing.T) {
	p, path, index := publicationFixture(t)
	s := Stream{Namespace: SessionNS, Session: "s"}
	dir, err := ArchiveDir(p, s, "2026-11-04")
	require.NoError(t, err)
	row, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NoError(t, WriteLocalAtomic(p, filepath.Join(dir, SessionChunkFile(100, 100)), row))
	chunks, err := ReadStreamForPublication(context.Background(), p, s, dir)
	require.NoError(t, err)
	require.Len(t, chunks, 1)
	require.Len(t, chunks[0], 1)
	require.Equal(t, bytes.TrimSpace(row), chunks[0][0].Raw)
	before, err := os.ReadFile(index)
	require.NoError(t, err)
	assertRejected := func(t *testing.T, verified []byte, message string) {
		t.Helper()
		err := StagePublication(p, []PublicationCandidate{NewPublicationCandidate(path, verified)})
		require.ErrorContains(t, err, message)
		after, err := os.ReadFile(index)
		require.NoError(t, err)
		require.Equal(t, before, after)
	}
	t.Run("different bytes", func(t *testing.T) {
		require.NoError(t, os.WriteFile(path, []byte("replacement"), 0o600))
		assertRejected(t, row, "differs from verified bytes")
	})
	t.Run("symlink mode", func(t *testing.T) {
		require.NoError(t, os.Remove(path))
		if err := os.Symlink("replacement", path); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		assertRejected(t, []byte("replacement"), "is not a regular blob")
	})
}

// TestPublicationCheckAndStageAreOneTransaction: a writer that restages the
// path between the check and the add is refused by git's own index lock, so the
// staged blob is the verified one and the competing version is not overwritten
// after the fact. The seam is the check callback, which runs under the lock.
func TestPublicationCheckAndStageAreOneTransaction(t *testing.T) {
	p, path, index := publicationFixture(t)
	root := filepath.Dir(filepath.Dir(p.CheckoutRecordRoot()))
	body, err := os.ReadFile(path)
	require.NoError(t, err)
	other := filepath.Join(root, "other.txt")
	require.NoError(t, os.WriteFile(other, []byte("a different version\n"), 0o600))
	otherBlob := strings.TrimSpace(runGit(t, root, "hash-object", "-w", "other.txt"))
	rel, err := filepath.Rel(root, path)
	require.NoError(t, err)

	var competing []byte
	var competingErr error
	tx := BeginIndexTx(p)
	defer tx.Close()
	check := func(env []string) error {
		cmd := testhelpers.GitCommand("update-index", "--add", "--cacheinfo", "100644,"+otherBlob+","+filepath.ToSlash(rel))
		cmd.Dir = root
		competing, competingErr = cmd.CombinedOutput()
		return nil
	}
	require.NoError(t, StagePublicationIn(tx, []PublicationCandidate{NewPublicationCandidate(path, body)}, check))
	require.NoError(t, tx.Commit())

	require.Error(t, competingErr, "the competing restage must be refused: %s", competing)
	require.Contains(t, string(competing), "index.lock")
	data, present, err := IndexBlob(root, path)
	require.NoError(t, err)
	require.True(t, present)
	require.Equal(t, body, data, "the staged version is the verified one")
	tx.Close()
	_, err = os.Stat(index + ".lock")
	require.ErrorIs(t, err, os.ErrNotExist, "the lock is released")
}

// TestPublicationKeepsThePermissionsOfThePrivateIndex: the installed index has
// the mode the old one had. A 0600 index must not become readable by others.
func TestPublicationKeepsThePermissionsOfThePrivateIndex(t *testing.T) {
	p, path, index := publicationFixture(t)
	require.NoError(t, os.Chmod(index, 0o600))

	require.NoError(t, stageFixturePublication(t, p, path))

	fi, err := os.Stat(index)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), fi.Mode().Perm(), "index mode after the seal")
	require.Contains(t, runGit(t, filepath.Dir(filepath.Dir(index)), "ls-files"), "audit-", "the publication was staged")
}

// TestPublicationDefersWhileTheIndexIsLocked: a held index.lock is not waited
// for. The transaction fails at once with a message that says what to do, and
// the index is as it was.
func TestPublicationDefersWhileTheIndexIsLocked(t *testing.T) {
	p, path, index := publicationFixture(t)
	before, err := os.ReadFile(index)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(index+".lock", []byte("foreign lock"), 0o600))

	err = stageFixturePublication(t, p, path)

	require.ErrorIs(t, err, gitenv.ErrIndexBusy)
	require.ErrorContains(t, err, "another git process holds")
	require.ErrorContains(t, err, "the local archive is retained")
	after, err := os.ReadFile(index)
	require.NoError(t, err)
	require.Equal(t, before, after)
	lock, err := os.ReadFile(index + ".lock")
	require.NoError(t, err)
	require.Equal(t, "foreign lock", string(lock), "a lock that is not ours is left alone")
}

func TestRepositoryPublicationFailurePreservesActualIndex(t *testing.T) {
	p, path, index := publicationFixture(t)
	before, err := os.ReadFile(index)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(index+".lock", []byte("foreign lock"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := stageFixturePublication(t, p, path); err == nil {
		t.Fatal("foreign index lock ignored")
	}
	after, err := os.ReadFile(index)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("actual index changed: %v", err)
	}
	lock, err := os.ReadFile(index + ".lock")
	if err != nil || string(lock) != "foreign lock" {
		t.Fatalf("foreign lock changed: %q %v", lock, err)
	}
	if err := os.Remove(index + ".lock"); err != nil {
		t.Fatal(err)
	}
	root := filepath.Dir(filepath.Dir(p.CheckoutRecordRoot()))
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte(".punt-labs/ethos/sessions/\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := stageFixturePublication(t, p, path); err == nil {
		t.Fatal("ignored eligible publication silently skipped")
	}
	after, err = os.ReadFile(index)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("failed git add changed actual index: %v", err)
	}
	entries, err := os.ReadDir(p.TempDir())
	if err != nil || len(entries) != 0 {
		t.Fatalf("candidate index debris: %v %v", entries, err)
	}
}

func TestRepositoryPublicationHonorsAlternateCommittingIndex(t *testing.T) {
	p, path, index := publicationFixture(t)
	before, err := os.ReadFile(index)
	if err != nil {
		t.Fatal(err)
	}
	alt := filepath.Join(p.LocalRoot(), "alternate-index")
	if err := os.MkdirAll(filepath.Dir(alt), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(alt, before, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_INDEX_FILE", alt)
	if err := stageFixturePublication(t, p, path); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(index)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("ordinary index changed: %v", err)
	}
	root := filepath.Dir(filepath.Dir(p.CheckoutRecordRoot()))
	data, present, err := IndexBlob(root, filepath.Join(root, "source.txt"))
	if err != nil || !present || string(data) != "staged source\n" {
		t.Fatalf("source index blob=%q %v %v", data, present, err)
	}
	if _, present, err := IndexBlob(root, path); err != nil || !present {
		t.Fatalf("eligible chunk not in actual committing index: %v %v", present, err)
	}
}

// TestIndexTxCloseReportsAFileItCannotRemove: a lock or candidate that stays
// behind stops the next git command, so a failed removal is a warning naming the
// path. A file Commit already moved is not a failure.
func TestIndexTxCloseReportsAFileItCannotRemove(t *testing.T) {
	p, _, _ := publicationFixture(t)
	tx := BeginIndexTx(p)
	_, err := tx.Env()
	require.NoError(t, err)
	// A non-empty directory where the candidate was makes os.Remove fail.
	require.NoError(t, os.Remove(tx.cand))
	require.NoError(t, os.MkdirAll(filepath.Join(tx.cand, "inner"), 0o700))
	cand, lock := tx.cand, tx.lock

	tx.Close()

	require.Contains(t, strings.Join(tx.Warnings(), "\n"), cand, "the failed removal is a warning the caller can return")
	_, err = os.Stat(lock)
	require.True(t, os.IsNotExist(err), "the lock itself was removed")

	n := len(tx.Warnings())
	tx.Close()
	require.Len(t, tx.Warnings(), n, "a released transaction removes and reports nothing")
}

// TestIndexTxFailedLockCloseReleasesTheLockOnce: when closing the lock file
// fails, start removes the lock itself and forgets it. The deferred Close must not
// remove it again, because by then it may be another git process's lock.
func TestIndexTxFailedLockCloseReleasesTheLockOnce(t *testing.T) {
	p, _, _ := publicationFixture(t)
	old := closeLock
	closeLock = func(f *os.File) error {
		_ = f.Close()
		return os.ErrInvalid
	}
	t.Cleanup(func() { closeLock = old })
	tx := BeginIndexTx(p)

	_, err := tx.Env()

	require.Error(t, err)
	lock := filepath.Join(tx.Checkout(), ".git", "index.lock")
	_, statErr := os.Stat(lock)
	require.True(t, os.IsNotExist(statErr), "start released the lock it took")
	require.NoError(t, os.WriteFile(lock, []byte("another git"), 0o600))
	tx.Close()
	_, statErr = os.Stat(lock)
	require.NoError(t, statErr, "Close left another process's lock alone")
}
