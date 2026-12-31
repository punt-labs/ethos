//go:build linux || darwin

package hook

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/punt-labs/ethos/v4/internal/diagnostic"
	"github.com/punt-labs/ethos/v4/internal/identity"
	"github.com/punt-labs/ethos/v4/internal/session"
	"github.com/stretchr/testify/require"
)

const handoffGoFiles = "  - name: full-gate\n    stage: handoff\n    files: ['**/*.go']\n    adapter: make\n    target: check\n"

const notCompared = "handoff could not compare"

// startUncompared starts and returns a function that stops, with the record
// of the named side made unobtainable.
func startUncompared(t *testing.T, r handoffRepo, side string) func() string {
	t.Helper()
	saved := handoffStateLimit
	t.Cleanup(func() { handoffStateLimit = saved })
	if side == "start" {
		handoffStateLimit = 0
	}
	r.start(t, "sub")
	handoffStateLimit = saved
	if side == "damaged" {
		require.NoError(t, r.ss.Join("wt", session.Participant{AgentID: "sub", AgentType: "worker", CheckoutState: "{", Joined: time.Now().UTC().Format(time.RFC3339Nano)}))
	}
	return func() string {
		if side == "stop" {
			handoffStateLimit = 0
			defer func() { handoffStateLimit = saved }()
		}
		return r.stop(t, "sub")
	}
}

// A stop that cannot compare says so, even when no file matches the check.
func TestHandoffSaysWhenNotCompared(t *testing.T) {
	for _, side := range []string{"start", "stop", "damaged"} {
		t.Run(side, func(t *testing.T) {
			r := newHandoffRepo(t, handoffGoFiles)
			stop := startUncompared(t, r, side)
			writeFile(t, filepath.Join(r.linked, "new.go"), "package n\n")
			require.Contains(t, stop(), notCompared)
			if side == "stop" {
				require.Contains(t, stop(), notCompared, "said once only")
			}
		})
	}
}

// A stop without a start record records the repository for the next one.
func TestHandoffRecoversWithoutStartRecord(t *testing.T) {
	for name, check := range map[string]string{"all files": sidecarGate, "go files": handoffGoFiles} {
		t.Run(name, func(t *testing.T) {
			r := newHandoffRepo(t, check)
			stop := startUncompared(t, r, "start")
			require.Contains(t, stop(), notCompared)
			writeFile(t, filepath.Join(r.linked, "new.go"), "package n\n")
			second := stop()
			require.Contains(t, second, "wt-linked")
			require.NotContains(t, second, notCompared)
		})
	}
}

// A locked worktree whose directory is gone is not "prunable".
func lockedMissingWorktree(t *testing.T, r handoffRepo) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "wt-locked")
	stageGit(t, r.root, "worktree", "add", "-q", "-b", "locked", dir)
	stageGit(t, r.root, "worktree", "lock", dir)
	require.NoError(t, os.RemoveAll(dir))
}

func TestHandoffIgnoresMissingWorktree(t *testing.T) {
	r := newHandoffRepo(t, sidecarGate)
	lockedMissingWorktree(t, r)
	r.start(t, "reader")
	require.Empty(t, r.stop(t, "reader"))
	r.start(t, "sub")
	writeFile(t, filepath.Join(r.linked, "new.go"), "package n\n")
	got := r.stop(t, "sub")
	require.Contains(t, got, "wt-linked")
	require.NotContains(t, got, notCompared)
}

// One unreadable worktree leaves the others compared, and is named.
func TestHandoffUnreadableWorktree(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every file")
	}
	r := newHandoffRepo(t, handoffGoFiles)
	dir := filepath.Join(t.TempDir(), "wt-closed")
	stageGit(t, r.root, "worktree", "add", "-q", "-b", "closed", dir)
	writeFile(t, filepath.Join(dir, "secret"), "x\n")
	require.NoError(t, os.Chmod(filepath.Join(dir, "secret"), 0))
	r.start(t, "sub")
	writeFile(t, filepath.Join(r.linked, "new.go"), "package n\n")
	got := r.stop(t, "sub")
	require.Contains(t, got, "wt-linked")
	require.Contains(t, got, notCompared)
	require.Contains(t, got, "wt-closed")
}

// Records that cannot be read are logged with their cause.
func TestHandoffLogsUnreadableRecords(t *testing.T) {
	r := newHandoffRepo(t, sidecarGate)
	var log bytes.Buffer
	ctx := diagnostic.WithLogger(context.Background(), slog.New(slog.NewTextHandler(&log, nil)))
	_, path, err := handoffAgentFile(r.root, "wt", "sub")
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	writeFile(t, path+".json", "{")
	readBaseline(ctx, r.root, "wt", "sub")
	require.Contains(t, log.String(), "handoff baseline not read")
	startedParticipant(ctx, r.ss, "no-such-session", "sub")
	require.Contains(t, log.String(), "handoff start record not read")
}

// commitFile writes, stages and commits one file in dir.
func commitFile(t *testing.T, dir, name string) {
	t.Helper()
	writeFile(t, filepath.Join(dir, name), "package n\n")
	stageGit(t, dir, "add", name)
	commitAll(t, dir, "add "+name)
}

// Histories that git cannot compare with three dots are compared anyway.
func TestHandoffUnrelatedHistory(t *testing.T) {
	for name, tc := range map[string]struct {
		before, act func(t *testing.T, r handoffRepo)
		want        string
	}{
		"no merge base": {act: func(t *testing.T, r handoffRepo) {
			stageGit(t, r.linked, "checkout", "-q", "--orphan", "pages")
			commitFile(t, r.linked, "new.go")
		}, want: "wt-linked"},
		"unborn HEAD": {act: func(t *testing.T, r handoffRepo) {
			stageGit(t, r.linked, "checkout", "-q", "--orphan", "pages")
			writeFile(t, filepath.Join(r.linked, "new.go"), "package n\n")
		}, want: "wt-linked"},
		"all-zero base": {
			before: func(t *testing.T, r handoffRepo) { stageGit(t, r.root, "checkout", "-q", "--orphan", "unborn") },
			act: func(t *testing.T, r handoffRepo) {
				dir := filepath.Join(t.TempDir(), "wt-new")
				stageGit(t, r.root, "worktree", "add", "-q", "-b", "new", dir, "linked")
				commitFile(t, dir, "new.go")
			}, want: "wt-new",
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newHandoffRepo(t, sidecarGate)
			if tc.before != nil {
				tc.before(t, r)
			}
			r.start(t, "sub")
			tc.act(t, r)
			got := r.stop(t, "sub")
			require.NotContains(t, got, "handoff files:")
			require.Contains(t, got, tc.want)
		})
	}
}

// peerWrites logs a Write of each file by the agent "peer".
func peerWrites(t *testing.T, r handoffRepo, files ...string) {
	t.Helper()
	logWritesAt(t, r, "peer", time.Now().Add(time.Second), files...)
}

// logWrites logs a Write of each file by agent. The lines are written
// directly: the audit sink redacts a path under a home that is not HOME, as a
// test's temporary one may be.
func logWrites(t *testing.T, r handoffRepo, agent string, files ...string) {
	t.Helper()
	logWritesAt(t, r, agent, time.Now(), files...)
}

func logWritesAt(t *testing.T, r handoffRepo, agent string, at time.Time, files ...string) {
	t.Helper()
	dir := filepath.Join(r.root, ".punt-labs/ethos/sessions/2026-12-30-wt")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	var log bytes.Buffer
	old, err := os.ReadFile(filepath.Join(dir, "audit.jsonl"))
	if !errors.Is(err, os.ErrNotExist) {
		require.NoError(t, err)
	}
	log.Write(old)
	for _, file := range files {
		require.NoError(t, json.NewEncoder(&log).Encode(auditEntry{Tool: "Write", AgentID: agent, Session: "wt", Ts: at.UTC().Format(time.RFC3339Nano), ToolInput: map[string]any{"file_path": file}, PathFormat: auditPathFormat}))
	}
	writeFile(t, filepath.Join(dir, "audit.jsonl"), log.String())
}

// A read-only agent is not gated on what others did meanwhile.
func TestHandoffReadOnlyBesideOthers(t *testing.T) {
	for name, act := range map[string]func(*testing.T, handoffRepo){
		"peer writes": func(t *testing.T, r handoffRepo) {
			file := filepath.Join(r.linked, "new.go")
			writeFile(t, file, "package n\n")
			peerWrites(t, r, file)
		},
		"peer writes and commits": func(t *testing.T, r handoffRepo) {
			commitFile(t, r.linked, "new.go")
			peerWrites(t, r, filepath.Join(r.linked, "new.go"))
		},
		"clean worktree appears": func(t *testing.T, r handoffRepo) {
			stageGit(t, r.root, "worktree", "add", "-q", "--detach", filepath.Join(t.TempDir(), "coverage-base"), "HEAD")
		},
		"unborn worktree appears": func(t *testing.T, r handoffRepo) {
			dir := filepath.Join(t.TempDir(), "wt-unborn")
			stageGit(t, r.root, "worktree", "add", "-q", "--detach", dir, "HEAD")
			stageGit(t, dir, "checkout", "-q", "--orphan", "unborn")
			stageGit(t, dir, "rm", "-rqf", ".")
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newHandoffRepo(t, sidecarGate)
			r.start(t, "reader")
			r.start(t, "peer")
			act(t, r)
			require.Empty(t, r.stop(t, "reader"))
		})
	}
	t.Run("clean worktree vanishes", func(t *testing.T) {
		r := newHandoffRepo(t, sidecarGate)
		r.start(t, "reader")
		stageGit(t, r.root, "worktree", "remove", r.linked)
		require.Empty(t, r.stop(t, "reader"))
	})
}

// The peer whose calls made a change answers for it, and a change with no
// known author is reported to every agent it may belong to.
func TestHandoffChangesByAuthor(t *testing.T) {
	r := newHandoffRepo(t, sidecarGate)
	r.start(t, "peer")
	r.start(t, "reader")
	file := filepath.Join(r.linked, "new.go")
	writeFile(t, file, "package n\n")
	peerWrites(t, r, file)
	require.Empty(t, r.stop(t, "reader"))
	require.Contains(t, r.stop(t, "peer"), "wt-linked")

	r.start(t, "second")
	writeFile(t, filepath.Join(r.linked, "bash.go"), "package n\n")
	require.Contains(t, r.stop(t, "second"), "wt-linked")
}

// A committed deletion applies a files pattern.
func TestHandoffDeletedFile(t *testing.T) {
	r := newHandoffRepo(t, handoffGoFiles)
	commitFile(t, r.linked, "old.go")
	r.start(t, "sub")
	stageGit(t, r.linked, "rm", "-q", "old.go")
	commitAll(t, r.linked, "delete")
	require.Contains(t, r.stop(t, "sub"), "wt-linked")
}

// An agent's own changes are reported wherever it left them.
func TestHandoffOwnChanges(t *testing.T) {
	for name, tc := range map[string]struct {
		act  func(t *testing.T, r handoffRepo)
		want string
	}{
		"uncommitted in the main checkout": {act: func(t *testing.T, r handoffRepo) {
			writeFile(t, filepath.Join(r.root, "new.go"), "package n\n")
		}, want: "make check"},
		"commit, then switch back": {act: func(t *testing.T, r handoffRepo) {
			stageGit(t, r.linked, "checkout", "-q", "-b", "side")
			commitFile(t, r.linked, "new.go")
			stageGit(t, r.linked, "checkout", "-q", "linked")
		}, want: "no worktree holds, on side."},
		"removed worktree": {act: func(t *testing.T, r handoffRepo) {
			dir := filepath.Join(t.TempDir(), "wt-gone")
			stageGit(t, r.root, "worktree", "add", "-q", "-b", "gone", dir)
			commitFile(t, dir, "new.go")
			stageGit(t, r.root, "worktree", "remove", dir)
		}, want: "no worktree holds, on gone."},
		"stash": {act: func(t *testing.T, r handoffRepo) {
			writeFile(t, filepath.Join(r.linked, "old.go"), "package changed\n")
			stageGit(t, r.linked, "-c", "user.name=T", "-c", "user.email=t@t", "stash", "-q")
		}, want: "no worktree holds, on refs/stash."},
	} {
		t.Run(name, func(t *testing.T) {
			r := newHandoffRepo(t, handoffGoFiles)
			commitFile(t, r.linked, "old.go")
			r.start(t, "sub")
			tc.act(t, r)
			require.Contains(t, r.stop(t, "sub"), tc.want)
		})
	}
}

type brokenPipe struct{}

func (brokenPipe) Write([]byte) (int, error) { return 0, errors.New("broken pipe") }

// A deferral that did not reach the harness is said again, about the same
// changes.
func TestHandoffUndeliveredDeferral(t *testing.T) {
	r := newHandoffRepo(t, handoffGoFiles)
	r.start(t, "sub")
	writeFile(t, filepath.Join(r.linked, "new.go"), "package n\n")
	require.NoError(t, HandleSubagentStopWithIO(context.Background(), bytes.NewReader(handoffPayload("sub")), r.ss, brokenPipe{}, io.Discard))
	got := r.stop(t, "sub")
	require.Contains(t, got, "wt-linked")
	require.NotContains(t, got, notCompared)
}

// Under stop_hook_active a deferral is only a notice, so it still blocks the
// next ordinary stop.
func TestHandoffDeferralNoticeStillBlocks(t *testing.T) {
	r := newHandoffRepo(t, sidecarGate)
	r.start(t, "sub")
	writeFile(t, filepath.Join(r.linked, "new.go"), "package n\n")
	var payload map[string]any
	require.NoError(t, json.Unmarshal(handoffPayload("sub"), &payload))
	payload["stop_hook_active"] = true
	active, err := json.Marshal(payload)
	require.NoError(t, err)
	var out bytes.Buffer
	require.NoError(t, HandleSubagentStopWithIO(context.Background(), bytes.NewReader(active), r.ss, &out, io.Discard))
	require.Contains(t, out.String(), "wt-linked")
	require.NotContains(t, out.String(), `"decision"`)
	require.Contains(t, r.stop(t, "sub"), `"decision":"block"`)
}

// A linked session checkout that was already dirty and did not change is not
// gated when another worktree did.
func TestHandoffUnchangedDirtySessionCheckout(t *testing.T) {
	r := newHandoffRepo(t, sidecarGate)
	other := filepath.Join(t.TempDir(), "wt-other")
	stageGit(t, r.root, "worktree", "add", "-q", "-b", "other", other)
	writeFile(t, filepath.Join(r.linked, "left.go"), "package l\n")
	t.Chdir(r.linked)
	t.Setenv("CLAUDE_PROJECT_DIR", r.linked)
	r.start(t, "sub")
	writeFile(t, filepath.Join(other, "new.go"), "package n\n")
	got := r.stop(t, "sub")
	require.Contains(t, got, "wt-other")
	require.NotContains(t, got, "wt-linked")
}

// When the worktrees cannot be listed, a check in one of them cannot be ruled
// out, so a failure to list the files is reported.
func TestHandoffFailedWorktreeListIsReported(t *testing.T) {
	git, err := exec.LookPath("git")
	require.NoError(t, err)
	root, bin := postEditFixture(t)
	t.Setenv("HOME", t.TempDir())
	require.NoError(t, os.Remove(filepath.Join(bin, "git")))
	postEditTool(t, bin, "git", "for a in \"$@\"; do [ \"$a\" = worktree ] && exit 1; done\nexec '"+git+"' \"$@\"\n")
	got := runStageRootChecks(context.Background(), root, "worker", "handoff", func() (map[string][]string, error) {
		return nil, errors.New("no audit log")
	})
	require.Contains(t, got.Blocking, "no audit log")
}

// A rejected sidecar is a configuration error that on_unavailable cannot
// quiet.
func TestHandoffRejectedSidecarIgnoresOnUnavailable(t *testing.T) {
	r := newHandoffRepo(t, sidecarGate+"    on_fail: block\n    on_unavailable: skip\n")
	writeFile(t, filepath.Join(r.root, ".punt-labs/ethos/checks/snapshots/project.yaml"), "checks: {full-gate: {profile: nope}}\n")
	require.NotEmpty(t, RunStageChecks(context.Background(), r.root, "worker", "handoff").Blocking)
}

// forgetSaid drops what the agent was told, so that a gated stop says it
// again and a silent one has nothing to gate.
func forgetSaid(t *testing.T, r handoffRepo) {
	t.Helper()
	_, said, err := handoffAgentFile(r.root, "wt", "sub")
	require.NoError(t, err)
	require.NoError(t, os.Remove(said))
}

// A blocked stop keeps the record it compared with, and any other stop
// replaces it.
func TestHandoffRecordMovesUnlessBlocked(t *testing.T) {
	for name, tc := range map[string]struct {
		fields string
		keeps  bool
	}{
		"blocked": {keeps: true},
		"advised": {fields: "    on_unavailable: advise\n"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newHandoffRepo(t, sidecarGate+tc.fields)
			r.start(t, "sub")
			writeFile(t, filepath.Join(r.linked, "new.go"), "package n\n")
			require.Contains(t, r.stop(t, "sub"), "wt-linked")
			forgetSaid(t, r)
			got := r.stop(t, "sub")
			require.Equal(t, tc.keeps, strings.Contains(got, "wt-linked"), got)
		})
	}
}

// With `files: all`, an unchanged session checkout would be gated if listed.
func TestHandoffUnchangedCheckoutIsNotListed(t *testing.T) {
	r := newHandoffRepo(t, sidecarGate)
	r.start(t, "sub")
	writeFile(t, filepath.Join(r.linked, "new.go"), "package n\n")
	got := r.stop(t, "sub")
	require.Contains(t, got, "wt-linked")
	require.Equal(t, 1, strings.Count(reasonOf(t, got), "(cd "), got)
}

// A resumed agent answers only for the calls made since its earlier stop.
func TestHandoffResumedAgentOldWrites(t *testing.T) {
	r := newHandoffRepo(t, sidecarGate+"    on_unavailable: advise\n")
	r.start(t, "sub")
	file := filepath.Join(r.root, "own.go")
	writeFile(t, file, "package o\n")
	logWrites(t, r, "sub", file)
	require.NotEmpty(t, r.stop(t, "sub"))
	forgetSaid(t, r)
	require.Empty(t, r.stop(t, "sub"))
}

// A stop blocked without a start record still owes the gate a run, though
// the record it keeps shows no change at the next stop.
func TestHandoffBlockedStopWithoutStartStillOwes(t *testing.T) {
	r := newHandoffRepo(t, sidecarGate)
	stop := startUncompared(t, r, "start")
	require.Contains(t, stop(), `"decision":"block"`)
	forgetSaid(t, r)
	require.Contains(t, stop(), `"decision":"block"`)
}

// A peer's Write stands for a change only while the peer's gate has the
// path's present content.
func TestHandoffPeerWriteCovers(t *testing.T) {
	for name, tc := range map[string]struct {
		after func(t *testing.T, r handoffRepo, file string)
		gated bool
	}{
		"untouched":  {after: func(*testing.T, handoffRepo, string) {}},
		"same bytes": {after: func(t *testing.T, _ handoffRepo, file string) { writeFile(t, file, "package p\n") }},
		"same commit": {after: func(t *testing.T, r handoffRepo, _ string) {
			stageGit(t, r.linked, "add", "new.go")
			commitAll(t, r.linked, "peer work")
		}},
		"edited":  {after: func(t *testing.T, _ handoffRepo, file string) { writeFile(t, file, "package x\n") }, gated: true},
		"deleted": {after: func(t *testing.T, _ handoffRepo, file string) { require.NoError(t, os.Remove(file)) }, gated: true},
		"edited and committed": {after: func(t *testing.T, r handoffRepo, file string) {
			writeFile(t, file, "package x\n")
			stageGit(t, r.linked, "add", "new.go")
			commitAll(t, r.linked, "work")
		}, gated: true},
		"record lost": {after: func(t *testing.T, r handoffRepo, _ string) {
			_, path, err := handoffAgentFile(r.root, "wt", "peer")
			require.NoError(t, err)
			require.NoError(t, os.Remove(path+".json"))
		}, gated: true},
	} {
		t.Run(name, func(t *testing.T) {
			r := newHandoffRepo(t, sidecarGate)
			commitFile(t, r.linked, "new.go")
			r.start(t, "sub")
			r.start(t, "peer")
			file := filepath.Join(r.linked, "new.go")
			writeFile(t, file, "package p\n")
			peerWrites(t, r, file)
			require.Contains(t, r.stop(t, "peer"), "wt-linked")
			tc.after(t, r, file)
			got := r.stop(t, "sub")
			require.Equal(t, tc.gated, strings.Contains(got, "wt-linked"), got)
		})
	}
}

// Two agents that wrote one file both answer for it, in either stop order.
func TestHandoffSharedWrite(t *testing.T) {
	for _, order := range [][]string{{"a", "b"}, {"b", "a"}} {
		t.Run(order[0]+" first", func(t *testing.T) {
			r := newHandoffRepo(t, sidecarGate)
			r.start(t, "a")
			r.start(t, "b")
			file := filepath.Join(r.linked, "new.go")
			writeFile(t, file, "package n\n")
			logWritesAt(t, r, "a", time.Now().Add(time.Second), file)
			logWritesAt(t, r, "b", time.Now().Add(time.Second), file)
			for _, agent := range order {
				require.Contains(t, r.stop(t, agent), "wt-linked", agent)
			}
		})
	}
}

// A peer still running is gated on the final content at its own stop.
func TestHandoffRunningPeerCovers(t *testing.T) {
	r := newHandoffRepo(t, sidecarGate)
	r.start(t, "sub")
	r.start(t, "peer")
	file := filepath.Join(r.linked, "new.go")
	writeFile(t, file, "package n\n")
	peerWrites(t, r, file)
	require.Empty(t, r.stop(t, "sub"))
}

// A call logged in the second this agent started does not count as a peer's.
func TestHandoffPeerWriteInStartSecond(t *testing.T) {
	r := newHandoffRepo(t, sidecarGate)
	r.start(t, "sub")
	r.start(t, "peer")
	p := startedParticipant(context.Background(), r.ss, "wt", "sub")
	joined, err := time.Parse(time.RFC3339Nano, p.Joined)
	require.NoError(t, err)
	file := filepath.Join(r.linked, "new.go")
	writeFile(t, file, "package n\n")
	logWritesAt(t, r, "peer", joined, file)
	require.Contains(t, r.stop(t, "sub"), "wt-linked")
}

// A peer whose gate runs other checks does not answer for this agent's paths.
func TestHandoffPeerWithOtherPolicyDoesNotCover(t *testing.T) {
	const goGate = "  - name: full-gate\n    stage: handoff\n    files: ['**/*.go']\n    adapter: make\n    target: check\n"
	for _, state := range []string{"running", "stopped"} {
		t.Run(state, func(t *testing.T) {
			r := newHandoffRepo(t, goGate)
			checkPolicy(t, r.root, "docs", "  - name: md-gate\n    stage: handoff\n    files: ['**/*.md']\n    adapter: make\n    target: docs\n")
			writeFile(t, filepath.Join(r.root, ".punt-labs/ethos/identities/docsy.yaml"), "name: Docsy\nhandle: docsy\nkind: agent\nchecks: docs\n")
			stageGit(t, r.root, "add", ".punt-labs")
			commitAll(t, r.root, "docsy")
			payload := []byte(`{"session_id":"wt","agent_id":"peer","agent_type":"docsy"}`)
			r.start(t, "sub")
			_, err := captureStdout(t, func() error {
				return HandleSubagentStartWithDeps(bytes.NewReader(payload), SubagentStartDeps{Identities: identity.NewStore(t.TempDir()), Sessions: r.ss})
			})
			require.NoError(t, err)
			file := filepath.Join(r.linked, "new.go")
			writeFile(t, file, "package n\n")
			peerWrites(t, r, file)
			if state == "stopped" {
				var out, stderr bytes.Buffer
				require.NoError(t, HandleSubagentStopWithIO(context.Background(), bytes.NewReader(payload), r.ss, &out, &stderr))
				require.NotContains(t, out.String(), "make check")
			}
			require.Contains(t, r.stop(t, "sub"), "wt-linked")
		})
	}
}
