//go:build linux || darwin

package autorepair

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/audit"
	"github.com/punt-labs/ethos/v4/internal/layout"
	"github.com/punt-labs/ethos/v4/internal/mission"
	"github.com/punt-labs/ethos/v4/internal/repair"
)

// traceFiles lists record-tree files this step owns.
func traceFiles(t *testing.T, env Env) []string {
	t.Helper()
	var out []string
	for _, f := range listFiles(t, env.Policy.RecordRoot()) {
		if _, ok := classifyTrace(f); ok {
			out = append(out, f)
		}
	}
	return out
}

func run5(t *testing.T, env Env) Outcome {
	t.Helper()
	out, err := runRecordTreeTrace(context.Background(), env)
	require.NoError(t, err)
	return out
}

// Pre-v4.21 missions have no round_decisions, so their reflections.yaml is
// the only round authority and stays, as a residual naming step 3. Every
// other trace is archived and deleted.
func TestRecordTreeTraceOverCorpus(t *testing.T) {
	withTrace := map[string]bool{"v4.0.0": true, "v4.8.0": true, "v4.13.0": true, "v4.17.0": true, "v4.20.4": true}
	for _, v := range corpusVersions {
		t.Run(v, func(t *testing.T) {
			env := corpusEnv(t, v)
			before := traceFiles(t, env)
			var reflections []string
			for _, f := range before {
				if strings.HasSuffix(f, "/reflections.yaml") {
					reflections = append(reflections, f)
				}
			}
			out := run5(t, env)
			assert.False(t, out.Deferred)
			if withTrace[v] {
				require.NotEmpty(t, before, "corpus %s must hold trace in the record tree", v)
				if v == "v3.12.0" {
					require.Empty(t, reflections, "corpus %s predates reflections.yaml", v)
				} else {
					require.Len(t, reflections, 1, "corpus %s holds one legacy reflections.yaml", v)
				}
			} else {
				assert.Empty(t, before, "corpus %s holds no record-tree trace", v)
			}
			assert.Equal(t, len(before)-len(reflections), out.Items)
			require.Len(t, out.Residuals, len(reflections))
			for i, r := range reflections {
				assert.Equal(t, r, out.Residuals[i].ID)
				assert.Contains(t, out.Residuals[i].Reason, "round-decisions")
			}
			assert.Equal(t, reflections, traceFiles(t, env), "only the reflections aggregate remains")
			home := os.Getenv("HOME")
			for _, f := range listFiles(t, env.Policy.TraceArchiveRoot()) {
				b, err := os.ReadFile(filepath.Join(env.Policy.TraceArchiveRoot(), f))
				require.NoError(t, err)
				assert.NotContains(t, string(b), fakeToken, f)
				assert.NotContains(t, string(b), home, f)
			}
			streams, err := audit.ListStreams(env.Policy)
			require.NoError(t, err)
			for _, s := range streams {
				_, err := audit.ReadStream(env.Policy, s)
				assert.NoError(t, err, s.Key())
			}
			snapshot := hashFiles(t, env.Policy.RecordRoot(), env.Policy.LocalRoot())
			again := run5(t, env)
			assert.Equal(t, out.Residuals, again.Residuals, "the same residuals on every run")
			assert.Equal(t, 0, again.Items)
			assert.False(t, again.Deferred)
			assert.Equal(t, snapshot, hashFiles(t, env.Policy.RecordRoot(), env.Policy.LocalRoot()), "second run leaves every file as it was")
		})
	}
}

// A mission without round_decisions keeps reflections.yaml and the current
// reader still returns its rounds from it.
func TestRecordTreeTraceKeepsReflectionsWithoutDecisions(t *testing.T) {
	env := corpusEnv(t, "v4.8.0")
	const id = "m-2026-11-09-001"
	agg := filepath.Join(env.Policy.RecordRoot(), "missions", id, "reflections.yaml")
	require.FileExists(t, agg)
	run5(t, env)
	assert.FileExists(t, agg)
	assert.NoFileExists(t, filepath.Join(env.Policy.TraceArchiveRoot(), "missions", id, "reflection-1.yaml"))
	store := mission.NewStoreWithRoots(env.Roots.Store, env.Global)
	states, err := store.ReadReflections(id)
	require.NoError(t, err)
	require.NotEmpty(t, states)
	assert.Equal(t, "present", states[0].DetailState)
	require.NotNil(t, states[0].Reflection)
	assert.Equal(t, "round 1 finished cleanly", states[0].Reflection.Reason)
}

// Once the contract holds round_decisions the aggregate becomes per-round
// envelopes that join the contract's decision, and the aggregate goes.
func TestRecordTreeTraceArchivesReflectionsAfterDecisions(t *testing.T) {
	env := corpusEnv(t, "v4.22.1")
	const id = "m-2026-11-09-001"
	// The v4.8.0 aggregate under a contract whose round-1 decision id is the
	// legacy-import hash of that entry: the state step 3 produces.
	agg := importedAggregateFor(t, env)

	out := run5(t, env)
	assert.Empty(t, out.Residuals)
	assert.NoFileExists(t, agg)
	env1 := filepath.Join(env.Policy.TraceArchiveRoot(), "missions", id, "reflection-1.yaml")
	assert.FileExists(t, env1)
	store := mission.NewStoreWithRoots(env.Roots.Store, env.Global)
	states, err := store.ReadReflections(id)
	require.NoError(t, err)
	require.Len(t, states, 2)
	assert.Equal(t, "present", states[0].DecisionState)
	assert.Equal(t, "present", states[0].DetailState, "%v", states[0].Diagnostics)
	require.NotNil(t, states[0].Reflection)
	assert.Equal(t, "round 1 finished cleanly", states[0].Reflection.Reason)
}

// An aggregate holding a round the contract never decided cannot be shown to
// be legacy detail (only the legacy import leaves a matching decision id), so
// it is treated as a publication: left in place, no item, no residual.
func TestRecordTreeTraceLeavesReflectionsForUndecidedRound(t *testing.T) {
	env := corpusEnv(t, "v4.22.1")
	const id = "m-2026-11-09-001"
	agg := filepath.Join(env.Policy.RecordRoot(), "missions", id, "reflections.yaml")
	body := "reflections:\n  - round: 2\n    created_at: \"2026-11-09T23:05:00Z\"\n    author: claude\n    converging: true\n    signals: [ok]\n    recommendation: continue\n    reason: undecided\n"
	require.NoError(t, os.WriteFile(agg, []byte(body), 0o600))
	out := run5(t, env)
	assert.Empty(t, out.Residuals)
	assert.Equal(t, 0, out.Items)
	assert.FileExists(t, agg)
}

func TestRecordTreeTraceKeepsPublicationsAndExports(t *testing.T) {
	env := corpusEnv(t, "v4.20.4")
	rec := env.Policy.RecordRoot()
	full := filepath.Join(rec, "missions", "m-full", audit.MissionChunkFile("sid", 100, 200))
	exp := filepath.Join(rec, "missions", "m-exp", "log.jsonl")
	art := filepath.Join(rec, "missions", "m-art", "artifacts", "log.jsonl")
	for path, body := range map[string]string{
		full: `{"ts":"1970-01-01T00:00:00.000000100Z","event":"x","record":"full"}` + "\n",
		exp:  `{"ts":"2026-01-01T00:00:00Z","event":"x"}` + "\n",
		art:  "agent notes\n",
		filepath.Join(rec, "missions", "m-exp.contract.yaml"): "mission_id: m-exp\n",
	} {
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	}
	run5(t, env)
	assert.FileExists(t, full)
	assert.FileExists(t, exp)
	assert.FileExists(t, art)
	assert.FileExists(t, filepath.Join(rec, "missions", "m-exp.contract.yaml"))
}

func TestRecordTreeTraceUnreadableFileIsResidual(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permission failure requires an unprivileged process")
	}
	env := corpusEnv(t, "v4.8.0")
	prompt := filepath.Join(env.Policy.RecordRoot(), "missions", "m-2026-11-09-002", "delegations", "d-2026-11-09-001", "prompt.md")
	require.NoError(t, os.Chmod(prompt, 0))
	t.Cleanup(func() { _ = os.Chmod(prompt, 0o600) })
	out := run5(t, env)
	var ids []string
	for _, r := range out.Residuals {
		ids = append(ids, r.ID)
	}
	assert.Contains(t, ids, "missions/m-2026-11-09-002/delegations/d-2026-11-09-001/prompt.md")
	assert.FileExists(t, prompt, "an unreadable file is never deleted")
}

// An existing archived copy counts only when it is byte-equal to the
// redacted payload: the original is then deleted. A different file at the
// destination is a collision: the original stays, as a residual.
func TestRecordTreeTraceExistingArchiveMustMatch(t *testing.T) {
	env := corpusEnv(t, "v4.20.4")
	const id = "m-2026-11-09-002"
	prompt := filepath.Join(env.Policy.RecordRoot(), "missions", id, "delegations", "d-2026-11-09-001", "prompt.md")
	dest := filepath.Join(env.Policy.TraceArchiveRoot(), "missions", id, "delegations", "d-2026-11-09-001", "prompt.md")
	body, err := os.ReadFile(prompt)
	require.NoError(t, err)

	t.Run("identical copy", func(t *testing.T) {
		env := corpusEnv(t, "v4.20.4")
		dest := filepath.Join(env.Policy.TraceArchiveRoot(), "missions", id, "delegations", "d-2026-11-09-001", "prompt.md")
		prompt := filepath.Join(env.Policy.RecordRoot(), "missions", id, "delegations", "d-2026-11-09-001", "prompt.md")
		require.NoError(t, os.MkdirAll(filepath.Dir(dest), 0o700))
		require.NoError(t, os.WriteFile(dest, body, 0o600))
		out := run5(t, env)
		assert.NoFileExists(t, prompt)
		for _, r := range out.Residuals {
			assert.NotContains(t, r.ID, "prompt.md")
		}
	})
	t.Run("differing copy", func(t *testing.T) {
		require.NoError(t, os.MkdirAll(filepath.Dir(dest), 0o700))
		require.NoError(t, os.WriteFile(dest, []byte("someone else's prompt\n"), 0o600))
		out := run5(t, env)
		assert.FileExists(t, prompt)
		var found bool
		for _, r := range out.Residuals {
			if strings.HasSuffix(r.ID, "prompt.md") {
				found = true
				assert.Contains(t, r.Reason, "different content")
			}
		}
		assert.True(t, found, "collision is a residual")
		b, err := os.ReadFile(dest)
		require.NoError(t, err)
		assert.Equal(t, "someone else's prompt\n", string(b), "the existing archive is never overwritten")

		snapshot := hashFiles(t, env.Policy.RecordRoot(), env.Policy.LocalRoot())
		again := run5(t, env)
		assert.Equal(t, out.Residuals, again.Residuals, "the same single residual on the second run")
		assert.Equal(t, 0, again.Items)
		assert.Equal(t, snapshot, hashFiles(t, env.Policy.RecordRoot(), env.Policy.LocalRoot()), "nothing written on the second run")
	})
}

// A busy mission-state lock defers that mission's trace; a busy session
// stream lock defers that session's chunk. Neither file is touched.
func TestRecordTreeTraceBusyLocksDefer(t *testing.T) {
	env := corpusEnv(t, "v4.8.0")
	rec := env.Policy.RecordRoot()
	missionLock, err := env.Policy.LockPath("mission-state", "m-2026-11-09-002")
	require.NoError(t, err)
	streamLock, err := repair.StreamLockPath(env.Policy, "sessions/2026-11-09-sess-corpus-0001/x")
	require.NoError(t, err)
	var holders []*os.File
	for _, p := range []string{missionLock, streamLock} {
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o700))
		f, err := os.OpenFile(p, os.O_CREATE|os.O_RDWR, 0o600)
		require.NoError(t, err)
		require.NoError(t, syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))
		holders = append(holders, f)
	}
	t.Cleanup(func() {
		for _, f := range holders {
			f.Close()
		}
	})
	prompt := filepath.Join(rec, "missions", "m-2026-11-09-002", "delegations", "d-2026-11-09-001", "prompt.md")
	sessionChunks := filepath.Join(rec, "sessions", "2026-11-09-sess-corpus-0001")
	chunksBefore := listFiles(t, sessionChunks)
	require.NotEmpty(t, chunksBefore)

	out := run5(t, env)
	assert.True(t, out.Deferred)
	assert.FileExists(t, prompt)
	assert.Equal(t, chunksBefore, listFiles(t, sessionChunks))

	for _, f := range holders {
		require.NoError(t, f.Close())
	}
	out = run5(t, env)
	assert.False(t, out.Deferred)
	assert.NoFileExists(t, prompt)
	assert.Empty(t, listFiles(t, sessionChunks))
}

// A file that changed between the inventory and the delete is left in place.
func TestRecordTreeTraceChangedFileIsLeft(t *testing.T) {
	env := corpusEnv(t, "v4.8.0")
	prompt := filepath.Join(env.Policy.RecordRoot(), "missions", "m-2026-11-09-002", "delegations", "d-2026-11-09-001", "prompt.md")
	plan, err := repair.Inventory(context.Background(), env.Policy)
	require.NoError(t, err)
	var item *repair.Item
	for i := range plan.Items {
		if plan.Items[i].Path == prompt {
			item = &plan.Items[i]
		}
	}
	require.NotNil(t, item)
	require.NoError(t, os.WriteFile(prompt, []byte("edited after inventory\n"), 0o600))
	a := &archiver{env: env, repo: env.Roots.Store}
	a.red, err = mission.NewPathRedactor(a.repo)
	require.NoError(t, err)
	deferred, err := a.archiveAndDelete(kindPrompt, "missions/m-2026-11-09-002/delegations/d-2026-11-09-001/prompt.md", *item)
	assert.False(t, deferred)
	require.ErrorContains(t, err, "changed since the inventory")
	assert.FileExists(t, prompt)
}

// Lines are redacted by the seal's own guard: a home path becomes a token,
// tool_input_hash is recomputed over the stored tool_input, and a line the
// guard cannot clear becomes a loss marker that keeps its ts.
func TestRecordTreeTraceRedactsLinesLikeTheSeal(t *testing.T) {
	env := corpusEnv(t, "v4.8.0")
	home := os.Getenv("HOME")
	rec := env.Policy.RecordRoot()
	frozen := filepath.Join(rec, "sessions", "2026-11-09-sess-corpus-0001", "audit.jsonl")
	hashed := `{"ts":"2026-11-09T23:02:21Z","session":"sess-corpus-0001","tool":"Read","tool_input":{"file_path":"` + home + `/secret/notes.md"},"tool_input_hash":"0000000000000000000000000000000000000000000000000000000000000000"}`
	// Keys that differ only in case fold onto one struct field when a reader
	// decodes the line, so the guard replaces the whole line with a marker
	// (hook/audit_guard.go, caseCollision).
	unclearable := `{"ts":"2026-11-09T23:02:22Z","session":"sess-corpus-0001","Tool":"Bash","tool":"Read"}`
	require.NoError(t, os.WriteFile(frozen, []byte(hashed+"\n"+unclearable+"\n"), 0o600))

	out := run5(t, env)
	assert.NoFileExists(t, frozen)
	for _, r := range out.Residuals {
		assert.NotContains(t, r.ID, "audit.jsonl")
	}
	dest := filepath.Join(env.Policy.TraceArchiveRoot(), "sessions", "2026-11-09-sess-corpus-0001", "audit.jsonl")
	b, err := os.ReadFile(dest)
	require.NoError(t, err)
	assert.NotContains(t, string(b), home)
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	require.Len(t, lines, 2)

	var first map[string]any
	require.NoError(t, json.Unmarshal([]byte(lines[0]), &first))
	assert.Equal(t, "2026-11-09T23:02:21Z", first["ts"])
	ti, err := json.Marshal(first["tool_input"])
	require.NoError(t, err)
	assert.Contains(t, string(ti), "~/secret/notes.md")
	sum := sha256.Sum256(ti)
	assert.Equal(t, hex.EncodeToString(sum[:]), first["tool_input_hash"], "hash is sha256 of the stored tool_input's JSON")

	var second map[string]any
	require.NoError(t, json.Unmarshal([]byte(lines[1]), &second))
	assert.Equal(t, "2026-11-09T23:02:22Z", second["ts"])
	assert.NotEmpty(t, second["audit_error"], "an unclearable line is a loss marker")
}

// legacyAggregateFor plants the v4.8.0 aggregate for m-2026-11-09-001 with
// its created_at aligned to the decision the v4.22.1 contract holds. That
// contract's decision id (bf96036b...) is a live reflect's random operation
// id, so the aggregate reads as that reflect's publication.
func legacyAggregateFor(t *testing.T, root string) string {
	t.Helper()
	const id = "m-2026-11-09-001"
	agg := filepath.Join(root, "missions", id, "reflections.yaml")
	src := filepath.Join("testdata", "corpus", "v4.8.0", "repo", ".punt-labs", "ethos", "missions", id, "reflections.yaml")
	b, err := os.ReadFile(src)
	require.NoError(t, err)
	b = []byte(strings.ReplaceAll(string(b), "2026-11-09T23:02:27Z", "2026-11-09T23:03:22Z"))
	require.NoError(t, os.MkdirAll(filepath.Dir(agg), 0o700))
	require.NoError(t, os.WriteFile(agg, b, 0o600))
	return agg
}

// dropLiveEnvelope removes the round-1 envelope the v4.22.1 snapshot's live
// reflect wrote. Each caller simulates a state in which no live reflect ran
// for that round (a legacy import, or a mission whose aggregate is judged on
// its own), and a true legacy mission has no local envelope; leaving it would
// make the archiver correctly see a conflict and keep the aggregate.
func dropLiveEnvelope(t *testing.T, env Env) {
	t.Helper()
	p := filepath.Join(env.Policy.TraceArchiveRoot(), "missions", "m-2026-11-09-001", "reflection-1.yaml")
	require.FileExists(t, p, "the v4.22.1 corpus holds the live envelope")
	require.NoError(t, os.Remove(p))
}

// importedAggregateFor plants the same aggregate and rewrites the contract's
// round-1 decision id to the legacy-import hash of that entry, the state step
// 3 (round-decisions) leaves a pre-v4.21 mission in.
func importedAggregateFor(t *testing.T, env Env) string {
	t.Helper()
	const id = "m-2026-11-09-001"
	dropLiveEnvelope(t, env)
	agg := legacyAggregateFor(t, env.Policy.RecordRoot())
	b, err := os.ReadFile(agg)
	require.NoError(t, err)
	rs, err := mission.DecodeLegacyReflections(b, id)
	require.NoError(t, err)
	require.Len(t, rs, 1)
	want := mission.LegacyDecisionID(rs[0])
	contract := filepath.Join(env.Policy.RecordRoot(), "missions", id, "contract.yaml")
	c, err := os.ReadFile(contract)
	require.NoError(t, err)
	require.Contains(t, string(c), "id: bf96036b8393d71fc23fadc534e00376")
	c = []byte(strings.Replace(string(c), "id: bf96036b8393d71fc23fadc534e00376", "id: "+want, 1))
	require.NoError(t, os.WriteFile(contract, c, 0o600))
	return agg
}

func logLines(env Env) []logEntry {
	l := env.Log.(*memLog)
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]logEntry(nil), l.Entries...)
}

// (1) A record:full repository publishes reflections.yaml as a current
// publication (reflection_authority.go). Step 5 leaves it: no item, no
// residual, and nothing written for it.
func TestRecordTreeTraceFullModePublicationKept(t *testing.T) {
	env := corpusEnv(t, "v4.22.1")
	p, err := layout.NewRepository(env.Roots.Store, env.Roots.Store, layout.RecordFull)
	require.NoError(t, err)
	env.Policy = p
	const id = "m-2026-11-09-001"
	dropLiveEnvelope(t, env)
	agg := legacyAggregateFor(t, p.CheckoutRecordRoot())
	before := hashFiles(t, p.RecordRoot(), p.LocalRoot())
	out := run5(t, env)
	assert.FileExists(t, agg, "full-mode published reflections.yaml must survive")
	assert.Empty(t, out.Residuals)
	assert.Equal(t, 0, out.Items)
	assert.NoFileExists(t, filepath.Join(p.TraceArchiveRoot(), "missions", id, "reflection-1.yaml"))
	assert.Equal(t, before, hashFiles(t, p.RecordRoot(), p.LocalRoot()), "nothing written")
	assert.Empty(t, logLines(env), "a kept publication is not a repair event")
	again := run5(t, env)
	assert.Equal(t, Outcome{}, again)
	assert.Equal(t, before, hashFiles(t, p.RecordRoot(), p.LocalRoot()))
	assert.Empty(t, logLines(env))
}

// (3) In blame mode, an aggregate whose round already has an envelope a live
// reflect wrote is that reflect's publication: left in place, no residual,
// and the live envelope is not touched.
func TestRecordTreeTraceAggregateWithLiveEnvelopeKept(t *testing.T) {
	env := corpusEnv(t, "v4.22.1")
	const id = "m-2026-11-09-001"
	agg := legacyAggregateFor(t, env.Policy.RecordRoot())
	dest := filepath.Join(env.Policy.TraceArchiveRoot(), "missions", id, "reflection-1.yaml")
	live := "version: 1\nkind: reflect\nmission: " + id + "\nevent_session: sess-real-0001\npublish: true\n"
	require.NoError(t, os.MkdirAll(filepath.Dir(dest), 0o700))
	require.NoError(t, os.WriteFile(dest, []byte(live), 0o600))
	out := run5(t, env)
	assert.FileExists(t, agg)
	assert.Empty(t, out.Residuals)
	assert.Equal(t, 0, out.Items)
	b, err := os.ReadFile(dest)
	require.NoError(t, err)
	assert.Equal(t, live, string(b), "the live envelope is never rewritten")
	assert.Empty(t, logLines(env), "a kept publication is not a repair event")
	before := hashFiles(t, env.Policy.RecordRoot(), env.Policy.LocalRoot())
	again := run5(t, env)
	assert.Equal(t, Outcome{}, again)
	assert.Equal(t, before, hashFiles(t, env.Policy.RecordRoot(), env.Policy.LocalRoot()))
	assert.Empty(t, logLines(env))
}

// A repository ran record:full, published reflections.yaml in C and committed
// it, then switched ethos.yaml to record:blame. A fresh clone has no live
// envelope in its local zone. Mode changes never delete published history
// (docs/storage-layout.md): the file survives, with no item, no residual and
// no log line. The contract's decision id is a live reflect's, not the
// legacy-import hash, which is how the step knows.
func TestRecordTreeTracePublishedAggregateAfterSwitchToBlameOnClone(t *testing.T) {
	env := corpusEnv(t, "v4.22.1") // blame policy, decisions present for round 1
	agg := legacyAggregateFor(t, env.Policy.CheckoutRecordRoot())
	before := hashFiles(t, env.Policy.RecordRoot(), env.Policy.LocalRoot())
	out := run5(t, env)
	assert.FileExists(t, agg, "published reflections.yaml must survive a full->blame switch on a clone")
	assert.Empty(t, out.Residuals)
	assert.Equal(t, 0, out.Items)
	assert.Equal(t, before, hashFiles(t, env.Policy.RecordRoot(), env.Policy.LocalRoot()), "nothing written")
	assert.Empty(t, logLines(env))
}

// In a linked checkout S and C hold different reflections.yaml files. The
// contract's decision id is the legacy-import hash of S's entry, so S's file is
// legacy detail, but cannot be deleted here; C's entry differs only in a credential, which redaction
// removes, so it archives to the very same envelope and nothing but the
// decision check stands between C's file and deletion. C's file is not what
// the decision describes, so it must stay.
func TestRecordTreeTraceLinkedCheckoutVerifiesTheFileDeleted(t *testing.T) {
	env := corpusEnv(t, "v4.22.1")
	p, err := layout.NewRepository(env.Roots.Store, t.TempDir(), layout.RecordBlame)
	require.NoError(t, err)
	env.Policy = p
	plant := func(agg, token string) {
		b, err := os.ReadFile(agg)
		require.NoError(t, err)
		b = []byte(strings.ReplaceAll(string(b), "round 1 finished cleanly", "round 1 finished cleanly "+token))
		require.NoError(t, os.WriteFile(agg, b, 0o600))
	}
	sAgg := legacyAggregateFor(t, p.RecordRoot())
	plant(sAgg, fakeToken)
	rs := func(agg string) []mission.Reflection {
		b, err := os.ReadFile(agg)
		require.NoError(t, err)
		rs, err := mission.DecodeLegacyReflections(b, "m-2026-11-09-001")
		require.NoError(t, err)
		return rs
	}
	contract := filepath.Join(p.RecordRoot(), "missions", "m-2026-11-09-001", "contract.yaml")
	c, err := os.ReadFile(contract)
	require.NoError(t, err)
	c = []byte(strings.Replace(string(c), "id: bf96036b8393d71fc23fadc534e00376", "id: "+mission.LegacyDecisionID(rs(sAgg)[0]), 1))
	require.NoError(t, os.WriteFile(contract, c, 0o600))
	cAgg := legacyAggregateFor(t, p.CheckoutRecordRoot())
	plant(cAgg, strings.Replace(fakeToken, "FAKE", "FAKF", 1))

	// S's deletion fails (read-only directory), so S's file is still there to
	// supply a stale verdict when C's turn comes.
	sDir := filepath.Dir(sAgg)
	require.NoError(t, os.Chmod(sDir, 0o500))
	t.Cleanup(func() { _ = os.Chmod(sDir, 0o700) })
	run5(t, env)
	assert.FileExists(t, cAgg, "C's file is not the one the decision describes")
}

// The archiver proves the file it deletes, not a sibling: a round whose
// contract decision id is not the legacy-import hash of this very entry was
// made by a live reflect, and its aggregate is a publication.
func TestRecordTreeTraceReflectionsRejectsLiveDecisionAtDeletion(t *testing.T) {
	env := corpusEnv(t, "v4.22.1")
	const id = "m-2026-11-09-001"
	dropLiveEnvelope(t, env)
	agg := legacyAggregateFor(t, env.Policy.RecordRoot()) // contract keeps the live reflect's id
	data, err := os.ReadFile(agg)
	require.NoError(t, err)
	a := &archiver{env: env, repo: env.Roots.Store, store: mission.NewStoreWithRoots(env.Roots.Store, env.Global)}
	a.red, err = mission.NewPathRedactor(a.repo)
	require.NoError(t, err)
	err = a.reflections(id, data)
	require.ErrorIs(t, err, errPublishedEnvelope)
	assert.NoFileExists(t, filepath.Join(env.Policy.TraceArchiveRoot(), "missions", id, "reflection-1.yaml"))
}

// A legacy record-tree session file archives under its own date, even when
// an earlier import gave the session an archive directory under another
// date. Routing it to that other directory refused it as a collision with a
// different day's audit and left it in the record tree on every run
// (operator QA, xboing).
func TestRecordTreeTraceArchivesLegacySessionUnderItsOwnDate(t *testing.T) {
	env := corpusEnv(t, "v4.20.4")
	const legacyDir = "2026-11-09-sess-corpus-0001"
	src := filepath.Join(env.Policy.RecordRoot(), "sessions", legacyDir)
	entries, err := os.ReadDir(src)
	require.NoError(t, err)
	require.NotEmpty(t, entries, "corpus holds a legacy session chunk")
	chunk := entries[0].Name()

	// An earlier run archived another day of this session.
	other := filepath.Join(audit.ArchiveRoot(env.Policy), "sessions", "2026-10-01-sess-corpus-0001")
	require.NoError(t, os.MkdirAll(other, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(other, chunk), []byte(`{"ts":"2026-10-01T00:00:00Z","session":"sess-corpus-0001","tool":"Read"}`+"\n"), 0o600))

	out := run5(t, env)
	for _, r := range out.Residuals {
		assert.NotContains(t, r.Reason, "already holds different content", "no false collision: %+v", r)
	}
	assert.FileExists(t, filepath.Join(audit.ArchiveRoot(env.Policy), "sessions", legacyDir, chunk), "archived under its own date")
	assert.NoFileExists(t, filepath.Join(src, chunk), "cleared from the record tree")
}

// A root .ethos/ folder is not a record tree: the step reads, archives and
// deletes nothing in it.
func TestRecordTreeTraceIgnoresRootEthosFolder(t *testing.T) {
	env := corpusEnv(t, "v3.12.0")
	old := filepath.Join(env.Roots.Store, ".ethos")
	require.DirExists(t, old)
	before := hashFiles(t, old)
	require.NotEmpty(t, before)

	out := run5(t, env)

	assert.Equal(t, 0, out.Items)
	assert.Empty(t, out.Residuals)
	assert.Equal(t, before, hashFiles(t, old), ".ethos/ is untouched")
	assert.Empty(t, listFiles(t, env.Policy.TraceArchiveRoot()), "nothing archived from .ethos/")
}
