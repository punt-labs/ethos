package mcp

import (
	"testing"

	"github.com/punt-labs/ethos/v4/internal/layout"
	"github.com/punt-labs/ethos/v4/internal/mission"
	"github.com/punt-labs/ethos/v4/internal/session"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPipelineTool_NextBindsTheSpawn(t *testing.T) {
	const sess = "sess-mcp-next"
	t.Setenv("ETHOS_SESSION", sess)
	h, call, _ := startShip(t)
	root, err := layout.MachineRoot()
	require.NoError(t, err)
	WithSessionStore(session.NewStore(root))(h)
	seedSessionRoster(t, h.sessionStore, sess)

	text, isErr := call(nextArgs(nil))
	require.False(t, isErr, text)
	entries, _, err := mission.ReadDispatchPending(root, sess)
	require.NoError(t, err)
	require.Len(t, entries, 1, text)
	assert.Equal(t, "bwk", entries[0].Worker)
}
