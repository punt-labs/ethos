package mission

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/punt-labs/ethos/v4/internal/testhelpers"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// startedRun starts the two-stage pipeline as run run-1 and returns the
// stages' missions.
func startedRun(t *testing.T, s *Store, in RunInput) (a, b *Contract) {
	t.Helper()
	p, contracts := expandedTwoStage(t)
	for _, c := range contracts {
		c.Pipeline = "run-1"
	}
	_, err := StartRun(s, sourcesFor("e"), p, contracts, in, time.Now())
	require.NoError(t, err)
	a, err = s.Load(contracts[0].MissionID)
	require.NoError(t, err)
	b, err = s.Load(contracts[1].MissionID)
	require.NoError(t, err)
	return a, b
}

// replacement dispatches a mission of run-1 that stands in for old.
func replacement(t *testing.T, s *Store, id string, old *Contract) *Contract {
	t.Helper()
	return runMission(t, s, id, "run-1", old.MissionID)
}

func TestStore_RunStatus(t *testing.T) {
	const alt, alt2 = "m-2026-04-07-004", "m-2026-04-07-005"
	pass := func(t *testing.T, s *Store, c *Contract) { finish(t, s, c, VerdictPass, StatusClosed) }
	fail := func(t *testing.T, s *Store, c *Contract) { finish(t, s, c, VerdictFail, StatusClosed) }

	for name, tc := range map[string]struct {
		act    func(t *testing.T, s *Store, a, b *Contract)
		run    string
		stages [2]string
		// verdicts of the deciding missions
		verdicts [2]string
	}{
		"nothing finished": {
			act: func(*testing.T, *Store, *Contract, *Contract) {},
			run: RunOpen, stages: [2]string{RunOpen, RunOpen},
		},
		"first stage passed": {
			act: func(t *testing.T, s *Store, a, _ *Contract) { pass(t, s, a) },
			run: RunOpen, stages: [2]string{RunPassed, RunOpen}, verdicts: [2]string{VerdictPass},
		},
		"all passed": {
			act: func(t *testing.T, s *Store, a, b *Contract) { pass(t, s, a); pass(t, s, b) },
			run: RunPassed, stages: [2]string{RunPassed, RunPassed}, verdicts: [2]string{VerdictPass, VerdictPass},
		},
		"a failed stage with another still open": {
			act: func(t *testing.T, s *Store, a, _ *Contract) { fail(t, s, a) },
			run: RunOpen, stages: [2]string{RunFailed, RunOpen}, verdicts: [2]string{VerdictFail},
		},
		"failed and abandoned": {
			act: func(t *testing.T, s *Store, a, b *Contract) { fail(t, s, a); abandon(t, s, b) },
			run: RunFailed, stages: [2]string{RunFailed, RunAbandoned}, verdicts: [2]string{VerdictFail},
		},
		"abandoned": {
			act: func(t *testing.T, s *Store, a, b *Contract) { pass(t, s, a); abandon(t, s, b) },
			run: RunAbandoned, stages: [2]string{RunPassed, RunAbandoned}, verdicts: [2]string{VerdictPass},
		},
		"closed as failed": {
			act: func(t *testing.T, s *Store, a, b *Contract) {
				finish(t, s, a, VerdictFail, StatusFailed)
				abandon(t, s, b)
			},
			run: RunFailed, stages: [2]string{RunFailed, RunAbandoned}, verdicts: [2]string{VerdictFail},
		},
		"a passed replacement counts for its stage": {
			act: func(t *testing.T, s *Store, a, b *Contract) {
				fail(t, s, a)
				pass(t, s, replacement(t, s, alt, a))
				pass(t, s, b)
			},
			run: RunPassed, stages: [2]string{RunPassed, RunPassed}, verdicts: [2]string{VerdictPass, VerdictPass},
		},
		"a replacement of a replacement": {
			act: func(t *testing.T, s *Store, a, _ *Contract) {
				abandon(t, s, a)
				first := replacement(t, s, alt, a)
				abandon(t, s, first)
				replacement(t, s, alt2, first)
			},
			run: RunOpen, stages: [2]string{RunOpen, RunOpen},
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := testStore(t).WithRepoRoot(t.TempDir()) // abandon needs a repository
			a, b := startedRun(t, s, RunInput{})
			tc.act(t, s, a, b)
			st, err := s.RunStatus("run-1")
			require.NoError(t, err)
			assert.Equal(t, tc.run, st.State)
			assert.Equal(t, tc.stages, [2]string{st.Stages[0].State, st.Stages[1].State})
			assert.Equal(t, tc.verdicts, [2]string{st.Stages[0].Verdict, st.Stages[1].Verdict})
			assert.Empty(t, st.Problems)
		})
	}
}

// The status names the mission that decides the stage and every mission in
// its chain.
func TestStore_RunStatusNamesTheReplacement(t *testing.T) {
	s := testStore(t).WithRepoRoot(t.TempDir()) // abandon needs a repository
	a, _ := startedRun(t, s, RunInput{})
	abandon(t, s, a)
	next := replacement(t, s, "m-2026-04-07-004", a)

	st, err := s.RunStatus("run-1")
	require.NoError(t, err)
	assert.Equal(t, next.MissionID, st.Stages[0].Mission)
	assert.Equal(t, []string{a.MissionID, next.MissionID}, st.Stages[0].Missions)
}

func TestStartRun_Record(t *testing.T) {
	s := testStore(t).WithRepoRoot(t.TempDir()) // abandon needs a repository
	const secret = "sk-ant-api03-abcdefghijklmnopqrstuvwxyz0123456789ABCD"
	a, b := startedRun(t, s, RunInput{Vars: map[string]string{"key": secret, "target": "x"}})

	r, err := s.LoadRun("run-1")
	require.NoError(t, err)
	assert.Equal(t, "claude", r.Leader)
	assert.Len(t, r.TemplateHash, 64)
	assert.Equal(t, []RunStage{{Name: "a", Missions: []string{a.MissionID}}, {Name: "b", Missions: []string{b.MissionID}}}, r.Stages)
	assert.Equal(t, "x", r.Vars["target"])

	data, err := os.ReadFile(filepath.Join(s.Root(), "runs", "run-1.yaml"))
	require.NoError(t, err)
	assert.NotContains(t, string(data), secret, "a credential in a var is redacted")

	ids, err := s.ListRuns()
	require.NoError(t, err)
	assert.Equal(t, []string{"run-1"}, ids)
}

// The hash changes with the template.
func TestTemplateHash(t *testing.T) {
	p := twoStagePipeline()
	before, err := templateHash(p)
	require.NoError(t, err)
	p.Stages[0].Context = "changed"
	after, err := templateHash(p)
	require.NoError(t, err)
	assert.NotEqual(t, before, after)
}

func TestStartRun_RefusedStartWritesNoRecord(t *testing.T) {
	s := testStore(t).WithRepoRoot(t.TempDir()) // abandon needs a repository
	p, contracts := expandedTwoStage(t)
	_, err := StartRun(s, sourcesFor("someone-else"), p, contracts, RunInput{}, time.Now())
	require.Error(t, err)
	ids, err := s.ListRuns()
	require.NoError(t, err)
	assert.Empty(t, ids)
}

func TestStore_LoadRunRefuses(t *testing.T) {
	s := testStore(t).WithRepoRoot(t.TempDir()) // abandon needs a repository
	startedRun(t, s, RunInput{})
	good, err := os.ReadFile(filepath.Join(s.Root(), "runs", "run-1.yaml"))
	require.NoError(t, err)

	for name, tc := range map[string]struct{ id, body, want string }{
		"path in the id":   {id: "../run-1", want: "must match"},
		"unknown field":    {id: "run-2", body: "run: run-2\nextra: 1\n", want: "field extra not found"},
		"another run's id": {id: "run-2", body: string(good), want: `names run "run-1"`},
		"no stages":        {id: "run-2", body: "run: run-2\n", want: "no stages"},
		"stage without a mission": {id: "run-2",
			body: "run: run-2\nstages:\n  - name: a\n    missions: []\n", want: `stage "a" has no mission`},
		"malformed mission": {id: "run-2",
			body: "run: run-2\nstages:\n  - name: a\n    missions: [../x]\n", want: "invalid mission id"},
	} {
		t.Run(name, func(t *testing.T) {
			if tc.body != "" {
				require.NoError(t, os.WriteFile(filepath.Join(s.Root(), "runs", tc.id+".yaml"), []byte(tc.body), 0o600))
			}
			_, err := s.LoadRun(tc.id)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}

// A passed stage shows the commit that brought its mission to the default
// branch, named by a Mission trailer or a provenance manifest, and the pull
// request the subject names. A branch commit is not one.
func TestStore_RunStatusShowsMergeCommitAndPullRequest(t *testing.T) {
	repo := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := testhelpers.GitCommand(append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@example.com",
			"-c", "commit.gpgsign=false"}, args...)...)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "git %v: %s", args, out)
		return strings.TrimSpace(string(out))
	}
	git("init", "-q", "-b", "main")
	git("commit", "-q", "--allow-empty", "-m", "initial")

	s := testStore(t).WithRepoRoot(repo).WithCheckoutRoot(repo)
	a, b := startedRun(t, s, RunInput{})
	finish(t, s, a, VerdictPass, StatusClosed)
	finish(t, s, b, VerdictPass, StatusClosed)

	stages := func() []StageStatus {
		st, err := s.RunStatus("run-1")
		require.NoError(t, err)
		require.Empty(t, st.Problems)
		return st.Stages
	}

	git("checkout", "-q", "-b", "feature")
	git("commit", "-q", "--allow-empty", "-m", "feat: a on the branch\n\nMission: "+a.MissionID)
	assert.Empty(t, stages()[0].MergeCommit, "a commit that is not on the default branch is no merge")
	r, err := s.LoadRun("run-1")
	require.NoError(t, err)
	assert.Equal(t, "main", r.Branch, "the branch is the one checked out at start")

	git("checkout", "-q", "main")
	git("commit", "-q", "--allow-empty", "-m", "feat: a (#12)\n\nMission: "+a.MissionID)
	first := git("rev-parse", "HEAD")

	manifest := ".punt-labs/ethos/provenance/m.yaml"
	require.NoError(t, os.MkdirAll(filepath.Join(repo, filepath.Dir(manifest)), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(repo, manifest), []byte("missions: ["+b.MissionID+"]\n"), 0o600))
	git("add", manifest)
	git("commit", "-q", "-m", "feat: b (#13)\n\nEthos-Provenance: "+manifest)
	second := git("rev-parse", "HEAD")

	got := stages()
	assert.Equal(t, first, got[0].MergeCommit)
	assert.Equal(t, 12, got[0].PullRequest)
	assert.Equal(t, second, got[1].MergeCommit)
	assert.Equal(t, 13, got[1].PullRequest)
}
