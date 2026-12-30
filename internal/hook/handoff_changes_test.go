//go:build linux || darwin

package hook

import (
	"path/filepath"
	"testing"
	"time"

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
