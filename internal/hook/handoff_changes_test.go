//go:build linux || darwin

package hook

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/punt-labs/ethos/v4/internal/diagnostic"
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
	priorBaseline(ctx, r.root, "wt", "sub")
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
