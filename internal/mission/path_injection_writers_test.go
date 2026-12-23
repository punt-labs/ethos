package mission

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// writerIDPairs are (mission, delegation) pairs where at least one ID would
// name a directory above the delegation record directory if joined into a path.
var writerIDPairs = [][2]string{
	{"..", ".."},
	{"m-2026-01-01-001", ".."},
	{"m-2026-01-01-001", "."},
	{"m-2026-01-01-001", "../x"},
	{"m-2026-01-01-001", "x/.."},
	{"m-2026-01-01-001", "d-2026-01-01-001\x00"},
	{".", "d-2026-01-01-001"},
	{"..", "d-2026-01-01-001"},
	// "_invalid" is where every malformed ID is redirected by the builders; a
	// writer must not be able to create it either.
	{"_invalid", "_invalid"},
	{"m-2026-01-01-001", "_invalid"},
	{"_invalid", "d-2026-01-01-001"},
	{"M", "d-2026-01-01-001"},
	{"m-2026-01-01-001", "d link"},
}

// recordsUnder lists every record.yaml below root.
func recordsUnder(t *testing.T, root string) []string {
	t.Helper()
	var found []string
	require.NoError(t, filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && filepath.Base(p) == "record.yaml" {
			found = append(found, p)
		}
		return nil
	}))
	return found
}

func TestDelegationWritersRefuseTraversal(t *testing.T) {
	now := time.Now().UTC().Format(time.RFC3339)
	for _, pair := range writerIDPairs {
		mid, did := pair[0], pair[1]
		t.Run(mid+"|"+did, func(t *testing.T) {
			repo := t.TempDir()
			// A real delegation record one level up, where ".." resolves.
			up := RepoStatePath(repo)
			require.NoError(t, os.MkdirAll(filepath.Join(up, "missions", "m-2026-01-01-001"), 0o700))
			for _, dir := range []string{up, filepath.Join(up, "missions", "m-2026-01-01-001")} {
				require.NoError(t, os.WriteFile(filepath.Join(dir, "record.yaml"), []byte("verdict: open\n"), 0o600))
			}
			before := map[string]string{}
			for _, p := range recordsUnder(t, repo) {
				b, err := os.ReadFile(p)
				require.NoError(t, err)
				before[p] = string(b)
			}

			_, err := WriteDelegationSkeleton(repo, mid, did, DelegationSkeleton{Tier: TierB, AgentType: "bwk"})
			require.Error(t, err, "WriteDelegationSkeleton")
			require.ErrorContains(t, err, "invalid", "WriteDelegationSkeleton")

			err = CloseDelegationSkeleton(repo, mid, did, DelegationVerdictAborted, now)
			require.Error(t, err, "CloseDelegationSkeleton")
			require.ErrorContains(t, err, "invalid", "CloseDelegationSkeleton")

			redact, rerr := NewPathRedactor(repo)
			require.NoError(t, rerr)
			_, _, err = DisclaimDelegationRecord(repo, mid, did, redact, "reason", now)
			require.Error(t, err, "DisclaimDelegationRecord")
			require.ErrorContains(t, err, "invalid", "DisclaimDelegationRecord")

			after := map[string]string{}
			for _, p := range recordsUnder(t, repo) {
				b, err := os.ReadFile(p)
				require.NoError(t, err)
				after[p] = string(b)
			}
			require.Equal(t, before, after, "no record may be created or rewritten")
		})
	}
}

func TestDisclaimDelegationRefusesTraversalID(t *testing.T) {
	repo, global := t.TempDir(), t.TempDir()
	s := NewStoreWithRoots(repo, global)
	c := newContract("m-2026-09-08-811")
	require.NoError(t, s.Create(c))
	// A record in the mission directory itself, where delegation ".." resolves.
	dir := RepoStatePath(repo, "missions", c.MissionID)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "record.yaml"), []byte("verdict: pass\nbound_via: sidecar_dispatch\n"), 0o600))
	before, err := os.ReadFile(filepath.Join(dir, "record.yaml"))
	require.NoError(t, err)

	for _, did := range []string{"..", ".", "../x", "x/.."} {
		_, err := s.DisclaimDelegation(c.MissionID, did, "reason")
		require.ErrorContains(t, err, "invalid delegation id", did)
	}
	after, err := os.ReadFile(filepath.Join(dir, "record.yaml"))
	require.NoError(t, err)
	require.Equal(t, string(before), string(after))
}

// In single-tree mode a malformed ID used to yield an empty lock path that the
// caller opened and failed on with ENOENT; the error must name the ID instead.
func TestStateLockPathReportsInvalidIDInLegacyMode(t *testing.T) {
	for name, s := range map[string]*Store{
		"legacy":     NewStore(t.TempDir()),
		"repository": NewStoreWithRoots(t.TempDir(), t.TempDir()),
	} {
		for _, id := range badIDs {
			_, err := s.stateLockPath(id)
			require.ErrorContains(t, err, "invalid mission id", name+" "+id)
			_, err = s.checkedGlobalLockPath(id)
			require.ErrorContains(t, err, "invalid mission id", name+" "+id)
		}
		path, err := s.checkedGlobalLockPath("m-2026-01-01-001")
		require.NoError(t, err)
		require.NotEmpty(t, path)
	}
}

func TestDispatchPendingRefusesBadMissionIDs(t *testing.T) {
	global := t.TempDir()
	ids := append([]string{"_invalid", "/abs", "x/.."}, badIDs...)
	for _, id := range ids {
		err := WriteDispatchPending(global, "sess1", id, "bwk")
		require.ErrorContains(t, err, "invalid mission id", "WriteDispatchPending %q", id)
		err = ConsumeDispatchPending(global, "sess1", id)
		require.ErrorContains(t, err, "invalid mission id", "ConsumeDispatchPending %q", id)
	}
	require.NoDirExists(t, filepath.Join(global, "sessions", "sess1", "dispatch-pending", "_invalid"))
	// A real entry survives a Consume of a bad ID, and round-trips for a good one.
	const good = "m-2026-01-01-001"
	require.NoError(t, WriteDispatchPending(global, "sess1", good, "bwk"))
	require.Error(t, ConsumeDispatchPending(global, "sess1", ".."))
	require.FileExists(t, DispatchPendingPath(global, "sess1", good))
	require.NoError(t, ConsumeDispatchPending(global, "sess1", good))
	require.NoFileExists(t, DispatchPendingPath(global, "sess1", good))
}

func TestMissionLocksRefuseTraversalID(t *testing.T) {
	repo := t.TempDir()
	for _, id := range badIDs {
		if id == "a b" {
			continue // one plain component: the lock check refuses escapes, not spaces
		}
		_, err := AcquireMissionLock(repo, id)
		require.Error(t, err, "AcquireMissionLock %q", id)
		_, err = AcquireMissionLockExclusive(repo, id)
		require.Error(t, err, "AcquireMissionLockExclusive %q", id)
	}
}

// Builders return a path even for a bad ID because their signatures carry no
// error; the path must still stay under the store.
func TestPathBuildersStayInsideStore(t *testing.T) {
	repo, global := t.TempDir(), t.TempDir()
	s := NewStoreWithRoots(repo, global)
	require.NoError(t, s.policyErr)
	rec := s.policy.RecordRoot()
	local := s.policy.LocalRoot()
	inside := func(root, p string) bool {
		rel, err := filepath.Rel(root, p)
		return err == nil && filepath.IsLocal(rel) && rel != "."
	}
	for _, id := range badIDs {
		require.True(t, inside(filepath.Join(rec, "missions"), s.correctionsPath(id)), "correctionsPath %q -> %s", id, s.correctionsPath(id))
		require.NotEqual(t, filepath.Join(rec, "missions", "corrections.yaml"), s.correctionsPath(id), id)
		require.True(t, inside(local, s.correctionIntentPath(id)), "correctionIntentPath %q", id)
		require.True(t, inside(local, s.intentPath(id, 1)), "intentPath %q", id)
		require.True(t, inside(local, s.reflectionArchivePath(id, 1)), "reflectionArchivePath %q", id)
		require.Contains(t, s.correctionsPath(id), "_invalid", id)
		require.Contains(t, s.intentPath(id, 1), "_invalid", id)
		require.Contains(t, s.reflectionArchivePath(id, 1), "_invalid", id)
		require.Contains(t, s.correctionIntentPath(id), "_invalid", id)

		dir := DelegationDir(repo, id, "d-2026-01-01-001")
		require.True(t, inside(RepoStatePath(repo, "missions"), dir), "DelegationDir mission %q", id)
		dir = DelegationDir(repo, "m-2026-01-01-001", id)
		require.True(t, inside(RepoStatePath(repo, "missions", "m-2026-01-01-001", "delegations"), dir), "DelegationDir delegation %q -> %s", id, dir)
		art := DelegationArtifactsDir(repo, "m-2026-01-01-001", id)
		require.True(t, inside(filepath.Join(repo, ".punt-labs", "local", "ethos", "artifacts", "missions", "m-2026-01-01-001", "delegations"), art), "DelegationArtifactsDir %q", id)
		pp := delegationPromptPath(s.policy, "m-2026-01-01-001", id)
		require.True(t, inside(filepath.Join(local, "trace", "missions", "m-2026-01-01-001", "delegations"), pp), "delegationPromptPath %q", id)
	}
	for _, id := range []string{"..", "."} {
		pending := DispatchPendingPath(global, "sess-1", id)
		require.NotEqual(t, filepath.Dir(pending), filepath.Dir(filepath.Dir(pending)), id)
		require.Equal(t, filepath.Dir(DispatchPendingPath(global, "sess-1", "m-2026-01-01-001")), filepath.Dir(pending), "DispatchPendingPath %q", id)
		require.NotEqual(t, DispatchPendingPath(global, "sess-1", "m-2026-01-01-001"), pending)
	}
}

func TestPromptAndIntentEntryPointsRefuseBadIDs(t *testing.T) {
	repo, global := t.TempDir(), t.TempDir()
	s := NewStoreWithRoots(repo, global)
	require.NoError(t, s.policyErr)
	const mid, did = "m-2026-01-01-001", "d-2026-01-01-001"
	for _, bad := range badIDs {
		require.ErrorContains(t, withPromptLock(s.policy, bad, did, func() error { return nil }), "invalid prompt identity", bad)
		require.ErrorContains(t, withPromptLock(s.policy, mid, bad, func() error { return nil }), "invalid prompt identity", bad)
		_, err := readPromptConsent(s.policy, bad, did)
		require.ErrorContains(t, err, "invalid prompt identity", bad)
		_, err = readPromptConsent(s.policy, mid, bad)
		require.ErrorContains(t, err, "invalid prompt identity", bad)
		consent := &promptConsent{Publish: true}
		require.ErrorContains(t, publishPromptLocked(s.policy, bad, did, consent), "invalid prompt identity", bad)
		require.ErrorContains(t, publishPromptLocked(s.policy, mid, bad, consent), "invalid prompt identity", bad)
		_, err = readIntent(filepath.Join(repo, "x.yaml"), bad)
		require.ErrorContains(t, err, "invalid mission id", bad)
		_, err = s.readRoundIntent(bad, 1)
		require.ErrorContains(t, err, "invalid mission id", bad)
		// ReadReflections' own check, reached without going through Load.
		_, err = s.ReadReflections(bad)
		require.ErrorContains(t, err, "invalid mission id", bad)
	}
}
