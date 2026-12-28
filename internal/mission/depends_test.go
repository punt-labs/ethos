package mission

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// stageMission creates a mission with its own write set, waiting on deps.
func stageMission(t *testing.T, s *Store, id string, deps ...string) *Contract {
	t.Helper()
	c := newContract(id)
	c.WriteSet = []string{"stage/" + id}
	c.DependsOn = deps
	require.NoError(t, s.Create(c))
	return c
}

func TestStore_DependsOnOpenRefusesResultAndClose(t *testing.T) {
	s := testStore(t)
	first := stageMission(t, s, "m-2026-04-07-001")
	second := stageMission(t, s, "m-2026-04-07-002", first.MissionID)

	err := s.AppendResult(second.MissionID, resultFor(second, VerdictPass))
	require.Error(t, err)
	assert.Contains(t, err.Error(), `depends_on "m-2026-04-07-001" is open`)

	_, err = s.Close(second.MissionID, StatusClosed)
	require.Error(t, err)
	assert.Contains(t, err.Error(), `depends_on "m-2026-04-07-001" is open`)
}
