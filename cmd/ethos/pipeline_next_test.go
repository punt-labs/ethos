//go:build !windows

package main

import (
	"maps"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// stageMissions returns the missions the record of run id names, by stage.
func stageMissions(t *testing.T, id string) map[string]string {
	t.Helper()
	stages := map[string]string{}
	for _, s := range readRunRecord(t, id).Stages {
		if len(s.Missions) > 0 {
			stages[s.Name] = s.Missions[0]
		}
	}
	return stages
}

// passAndNext passes mission id and creates the stages of run that it frees.
func passAndNext(t *testing.T, run, id string) map[string]string {
	t.Helper()
	submitResult(t, id)
	closePasses(t, id)
	stages := stageMissions(t, run)
	nextStage(t, run, stages)
	return stages
}

func TestPipelineNext_CreatesEachStageWhenItIsReady(t *testing.T) {
	stages := gitStageRepo(t)
	require.Equal(t, []string{"open"}, slices.Sorted(maps.Keys(stages)), "start creates the first stage only")
	listed, stderr, err := execRun(t, "mission", "list", "--pipeline", "gs-1", "--status", "all", "--json")
	require.NoError(t, err, stderr)
	assert.NotContains(t, listed, `"implement"`)

	gitOut(t, "checkout", "-b", "work")
	submitResult(t, stages["open"])
	closePasses(t, stages["open"])
	_, stderr, err = execRun(t, "pipeline", "next", "gs-1")
	require.NoError(t, err, stderr)

	after := stageMissions(t, "gs-1")
	require.Equal(t, []string{"implement", "open"}, slices.Sorted(maps.Keys(after)))
	c, err := missionStore().Load(after["implement"])
	require.NoError(t, err)
	assert.Equal(t, []string{stages["open"]}, c.DependsOn)
	assert.Equal(t, "gs-1", c.Pipeline)
	assert.Equal(t, []string{"source.txt"}, c.WriteSet)
}
