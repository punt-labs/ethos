//go:build linux || darwin

package hook

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/punt-labs/ethos/v4/internal/checkset"
	"github.com/stretchr/testify/require"
)

// TestHandoffOnUnavailable proves on_unavailable, not on_fail, decides what a
// stop hears when the gate cannot run. A check with no snapshot profile can
// never be sandboxed, so it defers on every host.
func TestHandoffOnUnavailable(t *testing.T) {
	for _, tc := range []struct {
		name, fields  string
		block, advise string
	}{
		{name: "unset follows a blocking on_fail", fields: "    on_fail: block\n", block: "handoff checks deferred"},
		{name: "unset follows an advisory on_fail", fields: "    on_fail: advisory\n", advise: "handoff checks deferred"},
		{name: "advise under a blocking on_fail", fields: "    on_fail: block\n    on_unavailable: advise\n", advise: "make check"},
		{name: "skip under a blocking on_fail", fields: "    on_fail: block\n    on_unavailable: skip\n"},
		{name: "block under an advisory on_fail", fields: "    on_fail: advisory\n    on_unavailable: block\n", block: "handoff checks deferred"},
		{name: "invalid value", fields: "    on_unavailable: ignore\n", block: `unknown on_unavailable "ignore"`},
		{name: "empty value", fields: "    on_unavailable:\n", block: `unknown on_unavailable ""`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, _ := postEditFixture(t)
			t.Setenv("HOME", t.TempDir())
			writeFile(t, filepath.Join(root, ".punt-labs/ethos.yaml"), "checks: project\n")
			checkPolicy(t, root, "project", "  - name: full-gate\n    stage: handoff\n    files: all\n    adapter: make\n    target: check\n"+tc.fields)
			got := RunStageChecks(context.Background(), root, "worker", "handoff")
			if tc.block == "" {
				require.Empty(t, got.Blocking)
				require.Empty(t, got.Notice)
			} else {
				require.Contains(t, got.Blocking, tc.block)
			}
			if tc.advise == "" {
				require.Empty(t, got.Advisory)
			} else {
				require.Contains(t, got.Advisory, tc.advise)
			}
		})
	}
}

func TestHandoffDeferralSaidOncePerAgent(t *testing.T) {
	r := newHandoffRepo(t, sidecarGate)
	// No start record: every stop reaches the gate.
	require.Contains(t, r.stop(t, "sub"), "handoff checks deferred (full-gate)")
	require.Empty(t, r.stop(t, "sub"))
	require.Contains(t, r.stop(t, "other"), "handoff checks deferred (full-gate)")

	// A different deferral is news.
	checkPolicy(t, r.root, "project", strings.Replace(sidecarGate, "full-gate", "lint-gate", 1))
	require.Contains(t, r.stop(t, "sub"), "handoff checks deferred (lint-gate)")

	// A broken policy is not a deferral, and blocks every time.
	writeFile(t, filepath.Join(r.root, ".punt-labs/ethos.yaml"), "checks: absent\n")
	for range 2 {
		require.Contains(t, r.stop(t, "sub"), `"decision":"block"`)
	}
}

// Saying a deferral once must not let later work through: new content in the
// named worktree is a new deferral.
func TestHandoffDeferralRepeatsOnNewContent(t *testing.T) {
	r := newHandoffRepo(t, sidecarGate)
	r.start(t, "sub")
	file := filepath.Join(r.linked, "new.go")
	for _, content := range []string{"package one\n", "package two\n"} {
		writeFile(t, file, content)
		require.Contains(t, r.stop(t, "sub"), `"decision":"block"`, content)
		require.Empty(t, r.stop(t, "sub"), "no change since: %s", content)
	}
	stageGit(t, r.linked, "add", "new.go")
	commitAll(t, r.linked, "work")
	require.Contains(t, r.stop(t, "sub"), `"decision":"block"`)
	require.Empty(t, r.stop(t, "sub"))
}

func TestHandoffSaidPrunesOldFiles(t *testing.T) {
	// The record of deferrals and the baseline are written separately.
	for _, tc := range []struct {
		name  string
		start bool
	}{{"deferral", false}, {"baseline", true}} {
		t.Run(tc.name, func(t *testing.T) {
			r := newHandoffRepo(t, sidecarGate)
			if tc.start {
				r.start(t, "sub")
			}
			dir := filepath.Join(r.root, ".punt-labs/local/ethos/handoff-said")
			old, recent := filepath.Join(dir, "old"), filepath.Join(dir, "recent")
			// A directory that is not empty cannot be removed.
			stuck := filepath.Join(dir, "a-stuck")
			writeFile(t, old, "x")
			writeFile(t, recent, "x")
			writeFile(t, filepath.Join(stuck, "child"), "x")
			day := 24 * time.Hour
			for path, age := range map[string]time.Duration{old: 8 * day, stuck: 8 * day, recent: 6 * day} {
				then := time.Now().Add(-age)
				require.NoError(t, os.Chtimes(path, then, then))
			}
			out := r.stop(t, "sub")
			if tc.start {
				require.Empty(t, out)
			} else {
				require.Contains(t, out, "handoff checks deferred")
			}
			require.NoFileExists(t, old)
			require.FileExists(t, recent)
			require.DirExists(t, stuck)
		})
	}
}

// A live-verified deferral is a notice unless the check says block, whatever
// on_fail says. The untrusted Xcode deferral takes the same path.
func TestHandoffOnUnavailableLiveVerified(t *testing.T) {
	for _, mode := range []string{"", "block"} {
		t.Run("on_unavailable="+mode, func(t *testing.T) {
			check := checkset.Check{Name: "live-gate", Stage: "handoff", Run: []string{"/bin/false"}, Files: checkset.Patterns{All: true},
				OnFail: "block", OnUnavailable: mode, HandoffPolicySlug: "project",
				WorktreeSnapshot: &checkset.WorktreeSnapshot{Isolation: checkset.IsolationLiveVerified}}
			got := runHandoffGate(context.Background(), t.TempDir(), "worker", []string{"file"}, check, nil)
			if mode == "block" {
				require.Contains(t, got.Blocking, "live-verified")
				require.Empty(t, got.Advisory)
				return
			}
			require.Contains(t, got.Advisory, "live-verified")
			require.Empty(t, got.Blocking)
		})
	}
}

// A deferral given as a message is given again when it starts to block; one
// that blocked is not repeated as a message.
func TestHandoffDeferralRepeatsWhenItStartsToBlock(t *testing.T) {
	r := newHandoffRepo(t, sidecarGate)
	checks, _, err := configuredStageChecks(r.linked, "worker", "handoff")
	require.NoError(t, err)
	require.Len(t, checks, 1)
	stop := func(mode string) StageFeedback {
		ctx, record := withSaidDeferrals(context.Background(), r.root, "wt", "sub")
		check := checks[0]
		check.OnUnavailable = mode
		feedback := runHandoffGate(ctx, r.linked, "worker", []string{"new.go"}, check, checks)
		record(false)
		return feedback
	}
	require.NotEmpty(t, stop("advise").Advisory)
	require.Empty(t, stop("advise"))
	require.NotEmpty(t, stop("block").Blocking)
	require.Empty(t, stop("block"))
	require.Empty(t, stop("advise"))
}
