package mission

import (
	"os"
	"path/filepath"
	"runtime"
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

// finish submits a result with verdict and closes c with status.
func finish(t *testing.T, s *Store, c *Contract, verdict, status string) {
	t.Helper()
	require.NoError(t, s.AppendResult(c.MissionID, resultFor(c, verdict)))
	_, err := s.Close(c.MissionID, status)
	require.NoError(t, err)
}

// runMission creates a stage of pipeline run waiting on deps and, when
// replaces is not empty, standing in for that mission.
func runMission(t *testing.T, s *Store, id, run, replaces string, deps ...string) *Contract {
	t.Helper()
	c := runContract(id, run, replaces, deps...)
	require.NoError(t, s.Create(c))
	return c
}

func runContract(id, run, replaces string, deps ...string) *Contract {
	c := newContract(id)
	c.WriteSet = []string{"stage/" + id}
	c.Pipeline = run
	c.Replaces = replaces
	c.DependsOn = deps
	return c
}

func abandon(t *testing.T, s *Store, c *Contract) {
	t.Helper()
	_, err := s.Abandon(c.MissionID, "replaced")
	require.NoError(t, err)
}

func TestStore_DependsOn(t *testing.T) {
	const (
		dep   = "m-2026-04-07-002"
		next  = "m-2026-04-07-003"
		alt   = "m-2026-04-07-004"
		late  = "m-2026-04-07-009"
		never = "m-2026-04-07-099"
	)
	// failed creates dep in run-1 and closes it with verdict fail.
	failed := func(t *testing.T, s *Store) {
		finish(t, s, runMission(t, s, dep, "run-1", ""), VerdictFail, StatusClosed)
	}
	// dispatchHint is the command a refusal gives for replacing id.
	dispatchHint := func(id string) string {
		return `dispatch a replacement: mission dispatch with pipeline "run-1" and replaces "` + id +
			`" (CLI: ethos mission dispatch --pipeline run-1 --replaces ` + id + `)`
	}

	// Each case builds the dependency of the late stage on dep. want lists
	// parts of the refusal; with none the late stage takes a result and closes.
	cases := []struct {
		name  string
		build func(t *testing.T, s *Store)
		want  []string
	}{
		{"passed", func(t *testing.T, s *Store) {
			finish(t, s, stageMission(t, s, dep), VerdictPass, StatusClosed)
		}, nil},
		{"open", func(t *testing.T, s *Store) {
			runMission(t, s, dep, "run-1", "")
		}, []string{`depends_on "` + dep + `" is open`, "ethos mission close " + dep}},
		{"open outside a pipeline", func(t *testing.T, s *Store) {
			stageMission(t, s, dep)
		}, []string{`is open`, "ethos mission close " + dep}},
		{"closed with verdict fail", failed,
			[]string{`depends_on "` + dep + `" is closed with verdict fail`, dispatchHint(dep)}},
		{"status failed", func(t *testing.T, s *Store) {
			finish(t, s, runMission(t, s, dep, "run-1", ""), VerdictPass, StatusFailed)
		}, []string{`is failed`, dispatchHint(dep)}},
		{"status escalated", func(t *testing.T, s *Store) {
			finish(t, s, runMission(t, s, dep, "run-1", ""), VerdictEscalate, StatusEscalated)
		}, []string{`is escalated`, dispatchHint(dep)}},
		{"abandoned", func(t *testing.T, s *Store) {
			abandon(t, s, runMission(t, s, dep, "run-1", ""))
		}, []string{`is abandoned`, dispatchHint(dep)}},
		{"failed outside a pipeline", func(t *testing.T, s *Store) {
			finish(t, s, stageMission(t, s, dep), VerdictFail, StatusClosed)
		}, []string{"nothing can replace it", "ethos mission abandon " + late}},
		{"unknown id", func(t *testing.T, s *Store) {},
			[]string{`depends_on "` + dep + `" does not exist`, "ethos mission abandon " + late}},
		{"failed, replacement passed", func(t *testing.T, s *Store) {
			failed(t, s)
			finish(t, s, runMission(t, s, next, "run-1", dep), VerdictPass, StatusClosed)
		}, nil},
		{"abandoned, replacement passed", func(t *testing.T, s *Store) {
			abandon(t, s, runMission(t, s, dep, "run-1", ""))
			finish(t, s, runMission(t, s, next, "run-1", dep), VerdictPass, StatusClosed)
		}, nil},
		{"replacement of a failed replacement passed", func(t *testing.T, s *Store) {
			failed(t, s)
			finish(t, s, runMission(t, s, next, "run-1", dep), VerdictFail, StatusClosed)
			finish(t, s, runMission(t, s, alt, "run-1", next), VerdictPass, StatusClosed)
		}, nil},
		{"second replacement of one mission passed", func(t *testing.T, s *Store) {
			failed(t, s)
			abandon(t, s, runMission(t, s, next, "run-1", dep))
			finish(t, s, runMission(t, s, alt, "run-1", dep), VerdictPass, StatusClosed)
		}, nil},
		{"a later join does not undo a passed replacement", func(t *testing.T, s *Store) {
			failed(t, s)
			finish(t, s, runMission(t, s, next, "run-1", dep), VerdictPass, StatusClosed)
			runMission(t, s, alt, "run-1", "")
		}, nil},
		{"a sibling with the same inputs does not disturb a replacement", func(t *testing.T, s *Store) {
			failed(t, s)
			runMission(t, s, alt, "run-1", "")
			finish(t, s, runMission(t, s, next, "run-1", dep), VerdictPass, StatusClosed)
		}, nil},
		{"replacement waits on a different mission", func(t *testing.T, s *Store) {
			failed(t, s)
			up := runMission(t, s, alt, "run-1", "")
			finish(t, s, up, VerdictPass, StatusClosed)
			finish(t, s, runMission(t, s, next, "run-1", dep, up.MissionID), VerdictPass, StatusClosed)
		}, nil},
		{"closed with no result", func(t *testing.T, s *Store) {
			c := runMission(t, s, dep, "run-1", "")
			// Close refuses this; a hand edit or an old record can carry it.
			c.Status = StatusClosed
			c.ClosedAt = c.CreatedAt
			require.NoError(t, s.writeContract(c))
		}, []string{`is closed with no result for round 1`, dispatchHint(dep)}},
		{"replacement open", func(t *testing.T, s *Store) {
			failed(t, s)
			runMission(t, s, next, "run-1", dep)
		}, []string{`its replacement "` + next + `" is open`, "ethos mission close " + next}},
		{"replacement failed", func(t *testing.T, s *Store) {
			failed(t, s)
			finish(t, s, runMission(t, s, next, "run-1", dep), VerdictFail, StatusClosed)
		}, []string{`its replacement "` + next + `" is closed with verdict fail`, dispatchHint(next)}},
		{"a passed replacement beside an open one", func(t *testing.T, s *Store) {
			failed(t, s)
			runMission(t, s, next, "run-1", dep)
			c := runContract(alt, "run-1", dep)
			require.NoError(t, s.Create(c))
			finish(t, s, c, VerdictPass, StatusClosed)
		}, nil},
		{"open replacement named over a failed one", func(t *testing.T, s *Store) {
			failed(t, s)
			runMission(t, s, next, "run-1", dep)
			c := runContract(alt, "run-1", dep)
			require.NoError(t, s.Create(c))
			finish(t, s, c, VerdictFail, StatusClosed)
		}, []string{`its replacement "` + next + `" is open`}},
		{"an unrelated follow-up replaces nothing", func(t *testing.T, s *Store) {
			abandon(t, s, runMission(t, s, dep, "run-1", ""))
			finish(t, s, runMission(t, s, next, "run-1", ""), VerdictPass, StatusClosed)
		}, []string{`is abandoned`, dispatchHint(dep)}},
		{"replacement moved to another run", func(t *testing.T, s *Store) {
			failed(t, s)
			c := runMission(t, s, next, "run-1", dep)
			c.Pipeline = "run-2"
			require.NoError(t, s.Update(c))
			finish(t, s, c, VerdictPass, StatusClosed)
		}, []string{dispatchHint(dep)}},
		{"replacement chain that loops", func(t *testing.T, s *Store) {
			failed(t, s)
			c := runMission(t, s, next, "run-1", dep)
			finish(t, s, c, VerdictFail, StatusClosed)
			// No Create writes this; a hand edit can.
			d, err := s.Load(dep)
			require.NoError(t, err)
			d.Replaces = next
			require.NoError(t, s.writeContract(d))
		}, []string{`depends_on "` + dep + `"`}},
		{"unreadable mission file", func(t *testing.T, s *Store) {
			failed(t, s)
			path, err := s.contractPath(never)
			require.NoError(t, err)
			require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
			require.NoError(t, os.WriteFile(path, []byte("not: [a contract"), 0o600))
		}, []string{dispatchHint(dep), "could not be read and were not searched: " + never}},
		{"unreadable file beside a passed replacement", func(t *testing.T, s *Store) {
			failed(t, s)
			finish(t, s, runMission(t, s, next, "run-1", dep), VerdictPass, StatusClosed)
			path, err := s.contractPath(never)
			require.NoError(t, err)
			require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
			require.NoError(t, os.WriteFile(path, []byte("not: [a contract"), 0o600))
		}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Abandon needs a repo root for its delegations gate.
			s := testStore(t).WithRepoRoot(t.TempDir())
			tc.build(t, s)
			c := stageMission(t, s, late, dep)

			err := s.AppendResult(c.MissionID, resultFor(c, VerdictPass))
			if tc.want == nil {
				require.NoError(t, err)
				_, err = s.Close(c.MissionID, StatusClosed)
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			_, closeErr := s.Close(c.MissionID, StatusClosed)
			require.Error(t, closeErr)
			for _, want := range tc.want {
				assert.Contains(t, err.Error(), want)
				assert.Contains(t, closeErr.Error(), want)
			}
			// A blocked mission can still be abandoned.
			abandon(t, s, c)
		})
	}
}

// Create accepts replaces only for a mission of the same run that ended
// without a pass.
func TestStore_CreateReplaces(t *testing.T) {
	const (
		target = "m-2026-04-07-001"
		repl   = "m-2026-04-07-002"
	)
	cases := []struct {
		name  string
		build func(t *testing.T, s *Store)
		run   string
		want  string
	}{
		{"no such mission", func(t *testing.T, s *Store) {}, "run-1",
			`replaces "` + target + `": no such mission`},
		{"open", func(t *testing.T, s *Store) {
			runMission(t, s, target, "run-1", "")
		}, "run-1", "is still open"},
		{"passed", func(t *testing.T, s *Store) {
			finish(t, s, runMission(t, s, target, "run-1", ""), VerdictPass, StatusClosed)
		}, "run-1", "closed with a pass"},
		{"another run", func(t *testing.T, s *Store) {
			abandon(t, s, runMission(t, s, target, "run-2", ""))
		}, "run-1", `is in pipeline "run-2"`},
		{"no run given", func(t *testing.T, s *Store) {
			abandon(t, s, runMission(t, s, target, "run-1", ""))
		}, "", `is in pipeline "run-1"`},
		{"target outside any run", func(t *testing.T, s *Store) {
			abandon(t, s, stageMission(t, s, target))
		}, "", "is not part of a pipeline run"},
		{"abandoned in the run", func(t *testing.T, s *Store) {
			abandon(t, s, runMission(t, s, target, "run-1", ""))
		}, "run-1", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := testStore(t).WithRepoRoot(t.TempDir())
			tc.build(t, s)
			err := s.Create(runContract(repl, tc.run, target))
			if tc.want == "" {
				require.NoError(t, err)
				c, err := s.Load(repl)
				require.NoError(t, err)
				assert.Equal(t, target, c.Replaces)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}

func TestContract_ValidateReplaces(t *testing.T) {
	for replaces, want := range map[string]string{
		"not-an-id":        "replaces: invalid mission ID",
		"m-2026-04-07-001": "replaces: self-reference",
	} {
		c := newContract("m-2026-04-07-001")
		c.Replaces = replaces
		err := testStore(t).Create(c)
		require.Error(t, err)
		assert.Contains(t, err.Error(), want)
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

// spawned writes an open delegation record for c, as a worker spawn does.
func spawned(t *testing.T, s *Store, c *Contract) {
	t.Helper()
	_, err := WriteDelegationSkeleton(s.repoRoot, c.MissionID, "dlg-test-1", DelegationSkeleton{
		Tier:      TierB,
		AgentType: c.Worker,
	})
	require.NoError(t, err)
}

// A spawned worker whose mission the guard blocks can never submit a result,
// so abandon retires it. The same delegation still blocks abandon once the
// dependency is satisfied.
func TestStore_AbandonSpawnedDependent(t *testing.T) {
	for name, verdict := range map[string]string{"blocked": VerdictFail, "not blocked": VerdictPass} {
		t.Run(name, func(t *testing.T) {
			s := testStore(t).WithRepoRoot(t.TempDir())
			dep := runMission(t, s, "m-2026-04-07-001", "run-1", "")
			c := runMission(t, s, "m-2026-04-07-002", "run-1", "", dep.MissionID)
			spawned(t, s, c)
			finish(t, s, dep, verdict, StatusClosed)

			_, err := s.Abandon(c.MissionID, "blocked")
			if verdict == VerdictPass {
				require.Error(t, err)
				assert.Contains(t, err.Error(), "delegation record(s) exist")
				return
			}
			require.NoError(t, err)
		})
	}
}

// A dependency that cannot be read is not a refusal by the guard, so it does
// not lift the delegation gate.
func TestStore_AbandonSpawnedDependentUnreadable(t *testing.T) {
	s := testStore(t).WithRepoRoot(t.TempDir())
	dep := runMission(t, s, "m-2026-04-07-001", "run-1", "")
	c := runMission(t, s, "m-2026-04-07-002", "run-1", "", dep.MissionID)
	spawned(t, s, c)
	path, err := s.contractPath(dep.MissionID)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, []byte("not: [a contract"), 0o600))

	_, err = s.Abandon(c.MissionID, "blocked")
	require.Error(t, err)
	assert.Contains(t, err.Error(), `checking depends_on "`+dep.MissionID+`"`)
}

// Only a dependency that ended without a pass makes the guard read the other
// missions. With the store unlistable, a passed and an open dependency are
// still answered, and a failed one is not.
func TestStore_DependsOnScansOnlyForUnpassed(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a directory that cannot be listed")
	}
	for name, tc := range map[string]struct {
		verdict string // empty leaves the dependency open
		want    string // empty means the result is accepted
	}{
		"passed": {VerdictPass, ""},
		"open":   {"", "is open"},
		"failed": {VerdictFail, "listing missions"},
	} {
		t.Run(name, func(t *testing.T) {
			s := testStore(t)
			dep := runMission(t, s, "m-2026-04-07-001", "run-1", "")
			c := runMission(t, s, "m-2026-04-07-002", "run-1", "", dep.MissionID)
			if tc.verdict != "" {
				finish(t, s, dep, tc.verdict, StatusClosed)
			}
			require.NoError(t, os.Chmod(s.missionsDir(), 0o300))
			t.Cleanup(func() { assert.NoError(t, os.Chmod(s.missionsDir(), 0o700)) })

			err := s.AppendResult(c.MissionID, resultFor(c, VerdictPass))
			if tc.want == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}

func TestStore_ReplacedBy(t *testing.T) {
	const (
		dep   = "m-2026-04-07-002"
		next  = "m-2026-04-07-003"
		never = "m-2026-04-07-099"
	)
	s := testStore(t).WithRepoRoot(t.TempDir())
	ask := func(id string) ([]Replacement, string) {
		c, err := s.Load(id)
		require.NoError(t, err)
		return s.ReplacedBy(c)
	}
	corrupt := func(path string, err error) {
		require.NoError(t, err)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, []byte("not: [a contract"), 0o600))
	}

	passed := runMission(t, s, "m-2026-04-07-001", "run-1", "")
	finish(t, s, passed, VerdictPass, StatusClosed)
	old := runMission(t, s, dep, "run-1", "")
	abandon(t, s, old)
	repl := runMission(t, s, next, "run-1", dep)

	by, problem := ask(dep)
	assert.Equal(t, []Replacement{{MissionID: next, Status: StatusOpen}}, by)
	assert.Empty(t, problem)

	finish(t, s, repl, VerdictFail, StatusClosed)
	by, problem = ask(dep)
	assert.Equal(t, []Replacement{{MissionID: next, Status: StatusClosed, Verdict: VerdictFail}}, by)
	assert.Empty(t, problem)

	corrupt(s.contractPath(never))
	for _, id := range []string{passed.MissionID, next} {
		by, problem = ask(id)
		assert.Empty(t, by, id)
		if id == passed.MissionID {
			assert.Empty(t, problem, "a passed mission searches no other mission")
		} else {
			assert.Contains(t, problem, never)
		}
	}

	// A replacement whose results cannot be read is still named.
	corrupt(s.resultsPath(next))
	by, problem = ask(dep)
	assert.Equal(t, []Replacement{{MissionID: next, Status: StatusClosed}}, by)
	assert.Contains(t, problem, next)

	// So is the reason the shown mission's own state is unknown.
	by, problem = ask(next)
	assert.Empty(t, by)
	assert.Contains(t, problem, next)
}
