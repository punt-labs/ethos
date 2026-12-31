package mcp

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPipelineTool_RefusesAnotherMethodsArguments(t *testing.T) {
	h, call, _ := startShip(t)
	before, err := h.missionStore.List()
	require.NoError(t, err)

	for name, tc := range map[string]struct {
		args map[string]any
		want string
	}{
		"start given stage":        {startArgs(map[string]any{"id": "run-2", "stage": "verify"}), "start takes no stage"},
		"start given criteria":     {startArgs(map[string]any{"id": "run-2", "criteria": []any{"x"}}), "start takes no criteria"},
		"next given leader":        {nextArgs(map[string]any{"leader": "x"}), "next takes no leader"},
		"next given vars":          {nextArgs(map[string]any{"vars": map[string]any{}}), "next takes no vars"},
		"next given ticket":        {nextArgs(map[string]any{"ticket": "PL-2"}), "next takes no ticket"},
		"next with an empty stage": {nextArgs(map[string]any{"stage": ""}), "stage is empty"},
	} {
		t.Run(name, func(t *testing.T) {
			text, isErr := call(tc.args)
			assert.True(t, isErr, text)
			assert.Contains(t, text, tc.want)
		})
	}
	after, err := h.missionStore.List()
	require.NoError(t, err)
	assert.Equal(t, before, after, "a refused call makes nothing")
}
