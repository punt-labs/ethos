package mcp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/punt-labs/ethos/v4/internal/mission"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// start records the run, and status reads it back.
func TestPipelineTool_Status(t *testing.T) {
	h, c := pipelineFixture(t)
	text, isErr := callVia(t, c, "pipeline", startArgs(map[string]any{"id": "run-1", "ticket": "PL-9"}))
	require.False(t, isErr, text)

	text, isErr = callVia(t, c, "pipeline", map[string]any{"method": "status", "id": "run-1"})
	require.False(t, isErr, text)
	var got mission.RunStatus
	require.NoError(t, json.Unmarshal([]byte(text), &got))
	assert.Equal(t, "run-1", got.ID)
	assert.Equal(t, mission.RunOpen, got.State)
	assert.Equal(t, "PL-9", got.Ticket)
	assert.Equal(t, map[string]string{"target": "pkg/widget"}, got.Vars)
	require.Len(t, got.Stages, 2)

	text, isErr = callVia(t, c, "pipeline", startArgs(map[string]any{"id": "run-2", "parent": "run-1",
		"vars": map[string]any{"target": "pkg/other"}}))
	require.False(t, isErr, text)
	r, err := h.missionStore.LoadRun("run-2")
	require.NoError(t, err)
	assert.Equal(t, "run-1", r.ParentRun)
}

func TestPipelineTool_StatusRefuses(t *testing.T) {
	_, c := pipelineFixture(t)
	for name, tc := range map[string]struct {
		args map[string]any
		want string
	}{
		"no id":      {map[string]any{}, "id is required for status"},
		"not a run":  {map[string]any{"id": "nosuch"}, `no run "nosuch"`},
		"not a text": {map[string]any{"id": 7}, "pipeline status:"},
		"bad parent": {startArgs(map[string]any{"method": "start", "parent": "nosuch"}), `parent run: no run "nosuch"`},
	} {
		t.Run(name, func(t *testing.T) {
			if _, ok := tc.args["method"]; !ok {
				tc.args["method"] = "status"
			}
			text, isErr := callVia(t, c, "pipeline", tc.args)
			assert.True(t, isErr, text)
			assert.Contains(t, text, tc.want)
		})
	}
}

// A stage whose mission this copy does not hold reads unknown, and is named.
func TestPipelineTool_StatusOfAnAbsentMission(t *testing.T) {
	h, c := pipelineFixture(t)
	text, isErr := callVia(t, c, "pipeline", startArgs(map[string]any{"id": "run-1"}))
	require.False(t, isErr, text)
	r, err := h.missionStore.LoadRun("run-1")
	require.NoError(t, err)
	id := r.Stages[0].Missions[0]
	require.NoError(t, os.Remove(filepath.Join(h.missionStore.Root(), "missions", id+".yaml")))

	text, isErr = callVia(t, c, "pipeline", map[string]any{"method": "status", "id": "run-1"})
	require.False(t, isErr, text)
	var got mission.RunStatus
	require.NoError(t, json.Unmarshal([]byte(text), &got))
	assert.Equal(t, "unknown", got.State)
	assert.Contains(t, strings.Join(got.Problems, "\n"), id)
}

// A dry run makes the run record's checks too.
func TestPipelineTool_DryRunChecksTheRun(t *testing.T) {
	_, c := pipelineFixture(t)
	args := startArgs(map[string]any{"parent": "nosuch", "dry_run": true})
	args["method"] = "start"
	text, isErr := callVia(t, c, "pipeline", args)
	assert.True(t, isErr, text)
	assert.Contains(t, text, `parent run: no run "nosuch"`)
}

func TestPipelineTool_StartNamesTheRun(t *testing.T) {
	_, c := pipelineFixture(t)
	text, isErr := callVia(t, c, "pipeline", startArgs(map[string]any{"id": "run-1"}))
	require.False(t, isErr, text)
	var got map[string]any
	require.NoError(t, json.Unmarshal([]byte(text), &got))
	assert.Equal(t, "run-1", got["run"])
	assert.Equal(t, "run-1", got["pipeline"])
}
