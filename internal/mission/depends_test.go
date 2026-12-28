package mission

import (
	"testing"
	"time"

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

// finish submits a result with verdict and closes c with status.
func finish(t *testing.T, s *Store, c *Contract, verdict, status string) {
	t.Helper()
	require.NoError(t, s.AppendResult(c.MissionID, resultFor(c, verdict)))
	_, err := s.Close(c.MissionID, status)
	require.NoError(t, err)
}

// slotMission creates a stage of pipeline "run-1" waiting on deps, created at
// the given time.
func slotMission(t *testing.T, s *Store, id, pipeline string, at time.Time, deps ...string) *Contract {
	t.Helper()
	c := newContract(id)
	c.WriteSet = []string{"stage/" + id}
	c.Pipeline = pipeline
	c.DependsOn = deps
	c.CreatedAt = at.UTC().Format(time.RFC3339)
	require.NoError(t, s.Create(c))
	return c
}

func abandon(t *testing.T, s *Store, c *Contract) {
	t.Helper()
	_, err := s.Abandon(c.MissionID, "replaced")
	require.NoError(t, err)
}

func TestStore_DependsOn(t *testing.T) {
	const (
		root = "m-2026-04-07-001"
		dep  = "m-2026-04-07-002"
		next = "m-2026-04-07-003"
		alt  = "m-2026-04-07-004"
		late = "m-2026-04-07-009"
	)
	started := time.Now().Add(-time.Hour)

	// Each case builds the dependency of the late stage on dep. want is the
	// refusal, or "" when the late stage takes a result and closes.
	cases := []struct {
		name  string
		build func(t *testing.T, s *Store)
		want  string
	}{
		{"passed", func(t *testing.T, s *Store) {
			finish(t, s, stageMission(t, s, dep), VerdictPass, StatusClosed)
		}, ""},
		{"closed with verdict fail", func(t *testing.T, s *Store) {
			finish(t, s, stageMission(t, s, dep), VerdictFail, StatusClosed)
		}, `depends_on "m-2026-04-07-002" is closed with verdict fail`},
		{"status failed", func(t *testing.T, s *Store) {
			finish(t, s, stageMission(t, s, dep), VerdictPass, StatusFailed)
		}, `depends_on "m-2026-04-07-002" is failed`},
		{"unknown id", func(t *testing.T, s *Store) {},
			`depends_on "m-2026-04-07-002": no such mission`},
		{"abandoned", func(t *testing.T, s *Store) {
			abandon(t, s, slotMission(t, s, dep, "run-1", started))
		}, `depends_on "m-2026-04-07-002" is abandoned and has no replacement`},
		{"abandoned outside a pipeline", func(t *testing.T, s *Store) {
			abandon(t, s, stageMission(t, s, dep))
			finish(t, s, stageMission(t, s, next), VerdictPass, StatusClosed)
		}, `is abandoned and has no replacement`},
		{"replacement passed", func(t *testing.T, s *Store) {
			abandon(t, s, slotMission(t, s, dep, "run-1", started))
			finish(t, s, slotMission(t, s, next, "run-1", time.Now()), VerdictPass, StatusClosed)
		}, ""},
		{"replacement of a replacement passed", func(t *testing.T, s *Store) {
			abandon(t, s, slotMission(t, s, dep, "run-1", started))
			second := slotMission(t, s, next, "run-1", time.Now())
			abandon(t, s, second)
			time.Sleep(time.Second)
			finish(t, s, slotMission(t, s, alt, "run-1", time.Now()), VerdictPass, StatusClosed)
		}, ""},
		{"replacement open", func(t *testing.T, s *Store) {
			abandon(t, s, slotMission(t, s, dep, "run-1", started))
			slotMission(t, s, next, "run-1", time.Now())
		}, `its replacement "m-2026-04-07-003" is open`},
		{"replacement failed", func(t *testing.T, s *Store) {
			abandon(t, s, slotMission(t, s, dep, "run-1", started))
			finish(t, s, slotMission(t, s, next, "run-1", time.Now()), VerdictFail, StatusClosed)
		}, `its replacement "m-2026-04-07-003" is closed with verdict fail`},
		{"other pipeline", func(t *testing.T, s *Store) {
			abandon(t, s, slotMission(t, s, dep, "run-1", started))
			finish(t, s, slotMission(t, s, next, "run-2", time.Now()), VerdictPass, StatusClosed)
		}, `is abandoned and has no replacement`},
		{"other depends_on", func(t *testing.T, s *Store) {
			finish(t, s, slotMission(t, s, root, "run-1", started), VerdictPass, StatusClosed)
			abandon(t, s, slotMission(t, s, dep, "run-1", started, root))
			finish(t, s, slotMission(t, s, next, "run-1", time.Now()), VerdictPass, StatusClosed)
		}, `is abandoned and has no replacement`},
		{"sibling from the same start", func(t *testing.T, s *Store) {
			a := slotMission(t, s, dep, "run-1", started)
			b := slotMission(t, s, next, "run-1", started)
			abandon(t, s, a)
			finish(t, s, b, VerdictPass, StatusClosed)
		}, `is abandoned and has no replacement`},
		{"sibling open alongside", func(t *testing.T, s *Store) {
			a := slotMission(t, s, dep, "run-1", started)
			b := slotMission(t, s, next, "run-1", started.Add(time.Second))
			abandon(t, s, a)
			finish(t, s, b, VerdictPass, StatusClosed)
		}, `is abandoned and has no replacement`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Abandon needs a repo root for its delegations gate.
			s := testStore(t).WithRepoRoot(t.TempDir())
			tc.build(t, s)
			c := stageMission(t, s, late, dep)

			err := s.AppendResult(c.MissionID, resultFor(c, VerdictPass))
			if tc.want == "" {
				require.NoError(t, err)
				_, err = s.Close(c.MissionID, StatusClosed)
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
			_, err = s.Close(c.MissionID, StatusClosed)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
			// A blocked mission can still be abandoned.
			abandon(t, s, c)
		})
	}
}

// Every entry of depends_on must pass, not only the first.
func TestStore_DependsOnEveryEntry(t *testing.T) {
	s := testStore(t)
	finish(t, s, stageMission(t, s, "m-2026-04-07-001"), VerdictPass, StatusClosed)
	stageMission(t, s, "m-2026-04-07-002")
	c := stageMission(t, s, "m-2026-04-07-003", "m-2026-04-07-001", "m-2026-04-07-002")

	err := s.AppendResult(c.MissionID, resultFor(c, VerdictPass))
	require.Error(t, err)
	assert.Contains(t, err.Error(), `depends_on "m-2026-04-07-002" is open`)
}
