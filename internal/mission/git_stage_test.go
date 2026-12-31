package mission

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHostCLIName(t *testing.T) {
	for remote, want := range map[string]string{
		"https://github.com/o/r.git":         "gh",
		"git@github.com:o/r.git":             "gh",
		"ssh://git@ssh.github.com:443/o/r":   "gh",
		"http://10.0.0.1:8081/github/o/r":    "gh",
		"git@gitlab.com:o/r.git":             "glab",
		"https://git.example.com/group/r":    "glab",
		"/srv/git/r.git":                     "",
		"../r":                               "",
		"file:///srv/git/r.git":              "",
		`C:\repos\r`:                         "",
		"host-alias:o/r.git":                 "glab",
		"https://gitlab.com/o/github-mirror": "glab",
	} {
		assert.Equal(t, want, hostCLIName(remote), remote)
	}
}

func TestChoosePullRequest(t *testing.T) {
	prs := []pullRequest{{number: 3, state: prMerged}, {number: 9, state: prClosed}, {number: 5, state: prOpen}}
	assert.Equal(t, 5, choosePullRequest(prs, 0).number, "the newest open or merged one")
	assert.Equal(t, 3, choosePullRequest(prs, 3).number, "the recorded one")
	assert.Equal(t, 5, choosePullRequest(prs, 9).number, "a recorded one closed unmerged is passed over")
	assert.Nil(t, choosePullRequest([]pullRequest{{number: 9, state: prClosed}}, 0))
}

func gitStageRun(id, missionID string) *Run {
	return &Run{
		ID: id, Pipeline: "gs", TemplateHash: "h", CreatedAt: "2026-01-01T00:00:00Z", Leader: "claude",
		Stages: []RunStage{{Name: "open", Missions: []string{missionID}}},
	}
}

// Two stages of a run can close at once, so the record is written under the
// run's own lock.
func TestRecordStageWaitsForTheRunLock(t *testing.T) {
	s := testStore(t)
	require.NoError(t, s.writeRun(gitStageRun("gs-1", "m-2026-01-01-001")))
	done := make(chan error, 1)
	require.NoError(t, s.withRunLock("gs-1", func() error {
		go func() {
			_, err := s.recordStage(&stageCheck{run: "gs-1", branch: "feat/x"}, &MutationOutcome{})
			done <- err
		}()
		select {
		case err := <-done:
			t.Errorf("recordStage did not wait for the run lock: %v", err)
			done <- err
		case <-time.After(200 * time.Millisecond):
		}
		return nil
	}))
	require.NoError(t, <-done)
	r, err := s.LoadRun("gs-1")
	require.NoError(t, err)
	assert.Equal(t, "feat/x", r.Branch)
}

// The stage is found again under the mission lock: what was not checked then
// is not closed with a pass.
func TestCloseFindsTheStageAgainUnderTheLock(t *testing.T) {
	s := testStore(t)
	c := newContract("m-2026-01-01-001")
	c.Type, c.Pipeline = gitStageType, "gs-1"
	require.NoError(t, s.Create(c))
	result := validResult()
	result.Mission = c.MissionID
	require.NoError(t, s.AppendResult(c.MissionID, &result))
	s.beforeCloseLock = func() {
		require.NoError(t, s.writeRun(gitStageRun("gs-1", c.MissionID)))
	}
	_, err := s.Close(c.MissionID, StatusClosed)
	require.ErrorContains(t, err, "changed while its open stage was checked")
	got, err := s.Load(c.MissionID)
	require.NoError(t, err)
	assert.Equal(t, StatusOpen, got.Status)
}
