//go:build linux || darwin

package hook

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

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
