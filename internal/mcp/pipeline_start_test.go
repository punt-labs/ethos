package mcp

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// start creates a run's missions, and instantiate is an unknown method like
// any other.
func TestPipelineTool_StartIsTheOnlyNameForStarting(t *testing.T) {
	h, c := pipelineFixture(t)

	text, isErr := callVia(t, c, "pipeline", instantiateArgs(map[string]any{"method": "instantiate"}))
	assert.True(t, isErr, text)
	assert.Contains(t, text, `unknown method "instantiate"`)
	ids, err := h.missionStore.List()
	require.NoError(t, err)
	assert.Empty(t, ids, "a refused method must create nothing")

	text, isErr = callVia(t, c, "pipeline", instantiateArgs(map[string]any{"method": "start"}))
	require.False(t, isErr, text)
	ids, err = h.missionStore.List()
	require.NoError(t, err)
	assert.Len(t, ids, 2)
}
