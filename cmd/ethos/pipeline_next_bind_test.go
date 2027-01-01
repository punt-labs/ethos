//go:build !windows

package main

import (
	"testing"

	"github.com/punt-labs/ethos/v4/internal/layout"
	"github.com/punt-labs/ethos/v4/internal/mission"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPipelineNext_BindsOpenMissionsOfOthersOnly(t *testing.T) {
	const sess = "sess-again"
	pending := func(t *testing.T) []string {
		t.Helper()
		root, err := layout.MachineRoot()
		require.NoError(t, err)
		entries, _, err := mission.ReadDispatchPending(root, sess)
		require.NoError(t, err)
		var ids []string
		for _, e := range entries {
			ids = append(ids, e.MissionID)
		}
		return ids
	}
	release := func(t *testing.T) {
		t.Helper()
		_, stderr, err := execRun(t, "mission", "release")
		require.NoError(t, err, stderr)
		require.Empty(t, pending(t))
	}
	for name, worker := range map[string]string{"another's": "bwk", "the leader's own": "claude"} {
		t.Run(name, func(t *testing.T) {
			home := pipelineInProcessEnv(t)
			seedPipelineYAML(t, home, "quick-test", quickPipeline)
			t.Setenv("ETHOS_SESSION", sess)
			seedRosterForSession(t, sess)
			_, stderr, err := execRun(t, "pipeline", "start", "quick-test", "--id", "q-1", "--leader", "claude",
				"--worker", "bwk", "--evaluator", "djb", "--var", "target=internal/foo/")
			require.NoError(t, err, stderr)
			passFirst(t)

			// Made, then named again after its binding was released.
			for _, args := range [][]string{{"--worker", worker}, nil} {
				release(t)
				_, stderr, err = execRun(t, append([]string{"pipeline", "next", "q-1"}, args...)...)
				require.NoError(t, err, stderr)
				if worker == "claude" {
					assert.Empty(t, pending(t))
					continue
				}
				assert.Equal(t, []string{stageMissions(t, "q-1")["review"]}, pending(t))
			}
		})
	}
}
