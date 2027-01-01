//go:build !windows

package main

import (
	"strings"
	"testing"

	"github.com/punt-labs/ethos/v4/internal/layout"
	"github.com/punt-labs/ethos/v4/internal/mission"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// forkPipeline has two first stages, and two stages after one of them that
// write the same file.
const forkPipeline = `name: fork
description: "Two first stages and two branches"
stages:
  - {name: a, archetype: implement, write_set: [a.md], success_criteria: [ok]}
  - {name: b, archetype: implement, write_set: [b.md], success_criteria: [ok]}
  - {name: c, archetype: implement, inputs_from: a, write_set: [out.md], success_criteria: [ok]}
  - {name: d, archetype: implement, inputs_from: a, write_set: [out.md], success_criteria: [ok]}
`

// What the guides say of several first stages, and of overlapping branches,
// through the command.
func TestPipelineNext_ForkedRun(t *testing.T) {
	const sess = "sess-fork"
	home := pipelineInProcessEnv(t)
	seedPipelineYAML(t, home, "fork", forkPipeline)
	t.Setenv("ETHOS_SESSION", sess)
	seedRosterForSession(t, sess)
	pending := func() []string {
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

	_, stderr, err := execRun(t, "pipeline", "start", "fork", "--id", "f-1", "--leader", "claude",
		"--worker", "bwk", "--evaluator", "djb")
	require.NoError(t, err, stderr)
	first := stageMissions(t, "f-1")
	require.Len(t, first, 2)
	assert.Empty(t, pending(), "start binds no spawn for two missions")

	_, stderr, err = execRun(t, "pipeline", "next", "f-1", "--stage", "b")
	require.NoError(t, err, stderr)
	assert.Equal(t, []string{first["b"]}, pending())

	submitResult(t, first["a"])
	closePasses(t, first["a"])
	stdout, stderr, err := execRun(t, "pipeline", "next", "f-1", "--dry-run")
	require.Error(t, err, stdout)
	assert.Contains(t, err.Error()+stderr, `stage "d"`)
	assert.Len(t, stageMissions(t, "f-1"), 2)

	stdout, stderr, err = execRun(t, "pipeline", "next", "f-1")
	require.Error(t, err, stdout)
	made := stageMissions(t, "f-1")
	require.Len(t, made, 3)
	assert.True(t, strings.Contains(err.Error()+stderr, made["c"]), "names the mission in the way: %v %s", err, stderr)
}
