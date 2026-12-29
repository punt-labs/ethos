//go:build !windows

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/punt-labs/ethos/v4/internal/mission"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestMissionShow_ReplacedBy: showing an ended stage names the mission that
// stands in for it, and says so when the search was incomplete.
func TestMissionShow_ReplacedBy(t *testing.T) {
	missionTestEnv(t)
	t.Cleanup(func() { jsonOutput = false })
	is := identityStore()
	sources, err := mission.NewLiveHashSources(is, layeredRoleStore(is), layeredTeamStore(is))
	require.NoError(t, err)
	ms := missionStoreForCreate()
	create := func(replaces string) string {
		c := mission.DispatchSpec{
			Leader: "claude", Worker: "bwk", Evaluator: "djb",
			WriteSet: []string{"a.go"}, Criteria: []string{"make check passes"},
			Type: mission.DefaultDispatchType, Budget: mission.DefaultDispatchBudget,
			Pipeline: "run-1", Replaces: replaces,
		}.Contract()
		require.NoError(t, ms.ApplyServerFields(&c, time.Now(), sources))
		require.NoError(t, ms.Create(&c))
		return c.MissionID
	}
	show := func(id string) string {
		return captureStdoutE(t, func() error { return runMissionShow(id) })
	}

	old := create("")
	assert.NotContains(t, show(old), "Replaced by:")
	_, err = missionStore().Abandon(old, "starting over")
	require.NoError(t, err)
	assert.NotContains(t, show(old), "Replaced by:")
	next := create(old)

	assert.Regexp(t, `Replaced by:\s+`+next+` \(open\)\n`, show(old))
	assert.NotContains(t, show(next), "Replaced by:")

	jsonOutput = true
	var got struct {
		ReplacedBy      []map[string]string `json:"replaced_by"`
		ReplacedByError string              `json:"replaced_by_error"`
	}
	require.NoError(t, json.Unmarshal([]byte(show(old)), &got))
	jsonOutput = false
	assert.Equal(t, []map[string]string{{"mission_id": next, "status": "open"}}, got.ReplacedBy)
	assert.Empty(t, got.ReplacedByError)

	const bad = "m-2026-01-01-001"
	path, err := missionStore().ContractPath(bad)
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte("{{{"), 0o600))

	shown := show(old)
	assert.Regexp(t, `Replaced by:\s+`+next+` \(open\)\n`, shown)
	assert.Regexp(t, `Replaced by:\s+unknown: .*`+bad, shown)
	jsonOutput = true
	require.NoError(t, json.Unmarshal([]byte(show(old)), &got))
	assert.Contains(t, got.ReplacedByError, bad)
}
