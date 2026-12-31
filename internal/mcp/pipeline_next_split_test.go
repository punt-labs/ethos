package mcp

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/punt-labs/ethos/v4/internal/mission"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPipelineTool_NextSplitsTheWriteSet(t *testing.T) {
	_, call, _ := startShip(t)
	text, isErr := call(nextArgs(map[string]any{"stage": "verify", "write_set": []any{"a.md b.md"}}))
	require.False(t, isErr, text)
	var got mission.PipelinePlan
	require.NoError(t, json.Unmarshal([]byte(text), &got))
	require.Len(t, got.Missions, 1)
	assert.Equal(t, []string{"a.md", "b.md"}, got.Missions[0].WriteSet)
	assert.Contains(t, strings.Join(got.Warnings, "\n"), "write_set split into 2 entries")
}
