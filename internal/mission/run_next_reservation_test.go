//go:build !windows

package mission

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// rival is an open mission of no run that claims the review stage's file.
func rival(t *testing.T, f *stageFixture) string {
	t.Helper()
	c := newContract("m-2026-01-01-050")
	c.Pipeline, c.WriteSet = "other-run", []string{"review.md"}
	require.NoError(t, f.s.Create(c))
	return c.MissionID
}

func atReservation(t *testing.T, fn func() error) {
	t.Helper()
	keep := nextReservedHook
	nextReservedHook = fn
	t.Cleanup(func() { nextReservedHook = keep })
}

func TestNextStages_CreateRefusedAfterTheReservation(t *testing.T) {
	f := readyFixture(t)
	var other string
	atReservation(t, func() error { other = rival(t, f); return nil })
	res, err := f.next()
	require.Error(t, err)
	assert.Nil(t, res)
	assert.Contains(t, err.Error(), other)

	stage := f.run().Stages[1]
	reserved := stage.Creating
	assert.NotEmpty(t, reserved)
	assert.Empty(t, stage.Missions)
	require.NotNil(t, stage.Plan)

	nextReservedHook = func() error { return nil }
	f.s = f.s.WithRepoRoot(f.repo)
	_, err = f.s.Abandon(other, "in the way")
	require.NoError(t, err)
	res, err = f.next()
	require.NoError(t, err)
	require.Len(t, res.Missions, 1)
	assert.Equal(t, reserved, res.Missions[0].Contract.MissionID)
	assert.Equal(t, []string{reserved}, f.run().Stages[1].Missions)
}

// A close holds its mission's lock and takes the record's, so next must not
// hold the record's lock between reserving and creating.
func TestNextStages_RecordLockIsFreeBetweenReservationAndCreate(t *testing.T) {
	f := readyFixture(t)
	atReservation(t, func() error {
		within(t, "the record's lock at the reservation", func() {
			assert.NoError(t, f.s.withRunLock("gs-1", func() error { return nil }))
		})
		return nil
	})
	_, err := f.next()
	require.NoError(t, err)
}

func TestNextStages_RefusedByTheCheckWritesNothing(t *testing.T) {
	f := readyFixture(t)
	rival(t, f)
	before, err := os.ReadFile(filepath.Join(f.s.runsDir(), "gs-1.yaml"))
	require.NoError(t, err)

	_, err = f.next()
	require.Error(t, err)

	after, err := os.ReadFile(filepath.Join(f.s.runsDir(), "gs-1.yaml"))
	require.NoError(t, err)
	assert.Equal(t, string(before), string(after))
}
