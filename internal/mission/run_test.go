package mission

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/punt-labs/ethos/v4/internal/testhelpers"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// startedRun starts, as run run-1, the two-stage pipeline with neither stage
// waiting on the other, so that start creates both missions, and returns them.
func startedRun(t *testing.T, s *Store, in RunInput) (a, b *Contract) {
	t.Helper()
	p, contracts := expandedTwoStage(t)
	// The variables these tests pass, so that the record keeps them.
	p.Stages[0].Context = "{which} {key} {target}"
	p.Stages[1].InputsFrom = ""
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
	// Created after the run's own missions, as a real dispatch is.
	c := runContract(id, "run-1", old.MissionID)
	c.CreatedAt = time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	c.UpdatedAt = c.CreatedAt
	require.NoError(t, s.Create(c))
	return c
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
			body: "run: run-2\npipeline: build\ntemplate_hash: abc\ncreated_at: \"2026-04-07T10:00:00Z\"\nleader: claude\nstages:\n  - name: a\n    missions: []\n", want: `stage "a" has no mission`},
		"malformed mission": {id: "run-2",
			body: "run: run-2\npipeline: build\ntemplate_hash: abc\ncreated_at: \"2026-04-07T10:00:00Z\"\nleader: claude\nstages:\n  - name: a\n    missions: [../x]\n", want: "invalid mission id"},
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
	// A squash carries the work beside its records.
	require.NoError(t, os.WriteFile(filepath.Join(repo, "b.go"), []byte("package b\n"), 0o600))
	git("add", manifest, "b.go")
	git("commit", "-q", "-m", "feat: b (#13)\n\nEthos-Provenance: "+manifest)
	second := git("rev-parse", "HEAD")

	got := stages()
	assert.Equal(t, first, got[0].MergeCommit)
	assert.Equal(t, 12, got[0].PullRequest)
	assert.Equal(t, second, got[1].MergeCommit)
	assert.Equal(t, 13, got[1].PullRequest)
}

// writeRunFile writes body to path, creating its directory.
func writeRunFile(t *testing.T, path, body string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
}

func TestPublicationRun(t *testing.T) {
	const good = wholeRecord
	for name, tc := range map[string]struct {
		id, body string
		absent   bool
		want     string
	}{
		"found":                {id: "run-1", body: good},
		"no record":            {id: "run-1", absent: true},
		"damaged":              {id: "run-1", body: "run: [", want: `decoding run "run-1"`},
		"not a run id":         {id: "../x", want: "not a run id"},
		"a directory in place": {id: "run-1", body: "dir", want: `run "run-1"`},
		"symlinked record":     {id: "run-1", body: "link", want: `run "run-1"`},
	} {
		t.Run(name, func(t *testing.T) {
			repo := t.TempDir() // no runs directory unless the case writes one
			path := filepath.Join(repo, ".punt-labs", "ethos", "runs", "run-1.yaml")
			switch tc.body {
			case "":
			case "dir":
				require.NoError(t, os.MkdirAll(path, 0o700))
			case "link":
				require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
				require.NoError(t, os.Symlink(filepath.Join(repo, "elsewhere"), path))
			default:
				writeRunFile(t, path, tc.body)
			}

			rec, err := PublicationRun(repo, tc.id)
			switch {
			case tc.absent:
				assert.ErrorIs(t, err, fs.ErrNotExist)
			case tc.want != "":
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.want)
				assert.NotErrorIs(t, err, fs.ErrNotExist, "a damaged record is not a missing one")
			default:
				require.NoError(t, err)
				assert.Equal(t, ".punt-labs/ethos/runs/run-1.yaml", rec.Path)
				r, err := DecodeRun("run-1", rec.Data)
				require.NoError(t, err)
				assert.Equal(t, "a", r.Stages[0].Name)
			}
		})
	}
}

func TestStore_LoadRunWithoutARecord(t *testing.T) {
	s := testStore(t).WithRepoRoot(t.TempDir())
	_, err := s.LoadRun("run-1")
	require.EqualError(t, err, `no run "run-1"`)

	runMission(t, s, "m-2026-04-07-001", "run-1", "")
	_, err = s.LoadRun("run-1")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ethos mission list --pipeline run-1 --status all")

	// The missions cannot be listed, so whether run-1 has any is unknown.
	require.NoError(t, os.RemoveAll(s.missionsDir()))
	writeRunFile(t, s.missionsDir(), "not a directory")
	_, err = s.LoadRun("run-1")
	require.Error(t, err)
	assert.Contains(t, err.Error(), `run "run-1" has no run record: listing missions`)
}

func TestStore_RunsUnreadable(t *testing.T) {
	s := testStore(t)
	ids, err := s.ListRuns()
	require.NoError(t, err)
	assert.Empty(t, ids)

	writeRunFile(t, filepath.Join(s.Root(), "runs"), "not a directory")
	_, err = s.ListRuns()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "listing runs")
	_, err = s.RunStatus("run-1")
	require.Error(t, err)
	assert.Contains(t, err.Error(), `reading run "run-1"`)

	repo := t.TempDir()
	linked := NewStoreWithRoots(repo, t.TempDir())
	require.NoError(t, os.MkdirAll(filepath.Join(repo, ".punt-labs", "ethos"), 0o700))
	require.NoError(t, os.Symlink(t.TempDir(), filepath.Join(repo, ".punt-labs", "ethos", "runs")))
	_, err = linked.LoadRun("run-1")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "symlink")
}

func TestStartRun_Refuses(t *testing.T) {
	start := func(t *testing.T, s *Store, in RunInput) error {
		t.Helper()
		p, contracts := expandedTwoStage(t)
		for _, c := range contracts {
			c.Pipeline = "run-1"
		}
		_, err := StartRun(s, sourcesFor("e"), p, contracts, in, time.Now())
		return err
	}

	t.Run("id already used", func(t *testing.T) {
		s := testStore(t).WithRepoRoot(t.TempDir())
		require.NoError(t, start(t, s, RunInput{}))
		before, err := os.ReadFile(filepath.Join(s.Root(), "runs", "run-1.yaml"))
		require.NoError(t, err)
		err = start(t, s, RunInput{Vars: map[string]string{"second": "yes"}})
		require.Error(t, err)
		assert.Contains(t, err.Error(), `id "run-1" is already the pipeline of a stored mission`)
		after, err := os.ReadFile(filepath.Join(s.Root(), "runs", "run-1.yaml"))
		require.NoError(t, err)
		assert.Equal(t, string(before), string(after))
	})

	t.Run("checkout that is no repository", func(t *testing.T) {
		s := testStore(t).WithCheckoutRoot(t.TempDir())
		t.Setenv("GIT_CEILING_DIRECTORIES", os.TempDir())
		err := start(t, s, RunInput{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "reading the branch")
		ids, err := s.List()
		require.NoError(t, err)
		assert.Empty(t, ids, "a refused start creates nothing")
	})

	t.Run("record cannot be written", func(t *testing.T) {
		s := testStore(t)
		// The directory is taken after the checks passed.
		pipelineCheckedHook = func() { writeRunFile(t, filepath.Join(s.Root(), "runs"), "not a directory") }
		t.Cleanup(func() { pipelineCheckedHook = func() {} })
		err := start(t, s, RunInput{})
		require.Error(t, err)
		ids, listErr := s.List()
		require.NoError(t, listErr)
		require.Len(t, ids, 1)
		assert.Contains(t, err.Error(), `run "run-1" stopped part way and has no record; stored missions: `+ids[0])
		assert.Contains(t, err.Error(), "ethos mission abandon")
	})

	t.Run("the runs directory is a file", func(t *testing.T) {
		s := testStore(t)
		writeRunFile(t, filepath.Join(s.Root(), "runs"), "not a directory")
		require.Error(t, start(t, s, RunInput{}))
		ids, err := s.List()
		require.NoError(t, err)
		assert.Empty(t, ids)
	})

	t.Run("contracts that do not match the stages", func(t *testing.T) {
		p, contracts := expandedTwoStage(t)
		_, err := CheckRun(testStore(t), p, contracts[:1], RunInput{}, time.Now())
		require.EqualError(t, err, "pipeline start: 1 contracts for 2 stages")
	})
}

// Both starts pass the checks before either creates a mission, the widest
// window there is. Exactly one wins; the other stores nothing.
func TestStartRun_SameIDAtOnce(t *testing.T) {
	s := testStore(t).WithRepoRoot(t.TempDir())
	var arrived sync.WaitGroup
	arrived.Add(2)
	pipelineCheckedHook = func() { arrived.Done(); arrived.Wait() }
	t.Cleanup(func() { pipelineCheckedHook = func() {} })

	var wg sync.WaitGroup
	var errs [2]error
	var runs [2]*Run
	for i := range errs {
		p, contracts := expandedTwoStage(t)
		for _, c := range contracts {
			c.Pipeline = "run-1"
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			runs[i], errs[i] = StartRun(s, sourcesFor("e"), p, contracts, RunInput{}, time.Now())
		}()
	}
	wg.Wait()

	won := 0
	if errs[0] != nil {
		won = 1
	}
	require.NoError(t, errs[won])
	require.Error(t, errs[1-won])
	assert.Contains(t, errs[1-won].Error(), "already the pipeline of a stored mission")

	ids, err := s.List()
	require.NoError(t, err)
	assert.Len(t, ids, 1, "only the winner's missions are stored")
	r, err := s.LoadRun("run-1")
	require.NoError(t, err)
	assert.Equal(t, runs[won].Stages, r.Stages)
}

// A replaced stage takes the state of its replacement, whatever that is.
func TestStore_RunStatusFollowsTheReplacementsState(t *testing.T) {
	const id = "m-2026-04-07-004"
	for name, tc := range map[string]struct {
		act  func(t *testing.T, s *Store, next *Contract)
		want string
	}{
		"open":      {func(*testing.T, *Store, *Contract) {}, RunOpen},
		"passed":    {func(t *testing.T, s *Store, c *Contract) { finish(t, s, c, VerdictPass, StatusClosed) }, RunPassed},
		"failed":    {func(t *testing.T, s *Store, c *Contract) { finish(t, s, c, VerdictFail, StatusClosed) }, RunFailed},
		"abandoned": {func(t *testing.T, s *Store, c *Contract) { abandon(t, s, c) }, RunAbandoned},
	} {
		t.Run(name, func(t *testing.T) {
			s := testStore(t).WithRepoRoot(t.TempDir())
			a, _ := startedRun(t, s, RunInput{})
			abandon(t, s, a)
			tc.act(t, s, replacement(t, s, id, a))

			st, err := s.RunStatus("run-1")
			require.NoError(t, err)
			assert.Equal(t, id, st.Stages[0].Mission)
			assert.Equal(t, tc.want, st.Stages[0].State)
		})
	}
}

// A mission or result file that cannot be read fails the status and is named.
func TestStore_RunStatusNamesWhatItCannotRead(t *testing.T) {
	for name, tc := range map[string]struct {
		damage func(t *testing.T, s *Store, a *Contract)
		want   string
	}{
		"a stage's mission": {func(t *testing.T, s *Store, a *Contract) {
			writeRunFile(t, s.pathSetFor(a.MissionID, s.writeLayer()).contract, "mission_id: [")
		}, "loading mission m-"},
		"a finished stage's results": {func(t *testing.T, s *Store, a *Contract) {
			// Closed as failed, so the pass check never reads the results.
			finish(t, s, a, VerdictFail, StatusFailed)
			writeRunFile(t, s.pathSetFor(a.MissionID, s.writeLayer()).results, "results: [")
		}, `stage "a"`},
	} {
		t.Run(name, func(t *testing.T) {
			s := testStore(t).WithRepoRoot(t.TempDir())
			a, _ := startedRun(t, s, RunInput{})
			tc.damage(t, s, a)
			_, err := s.RunStatus("run-1")
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}

// What git's history cannot say is a problem on the status, not a failure.
func TestStore_RunStatusReportsUnreadableHistory(t *testing.T) {
	for name, tc := range map[string]struct{ branch, message, want string }{
		"manifest the commit lacks": {"main",
			"x\n\nEthos-Provenance: .punt-labs/ethos/provenance/gone.yaml", "gone.yaml"},
		"pull request number out of range": {"main",
			"x (#99999999999999999999)\n\nMission: %s", "pull request number"},
		"no default branch": {"topic", "x (#1)\n\nMission: %s", "no default branch"},
	} {
		t.Run(name, func(t *testing.T) {
			repo := t.TempDir()
			git := func(args ...string) {
				t.Helper()
				cmd := testhelpers.GitCommand(append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@example.com",
					"-c", "commit.gpgsign=false"}, args...)...)
				out, err := cmd.CombinedOutput()
				require.NoError(t, err, "git %v: %s", args, out)
			}
			git("init", "-q", "-b", tc.branch)
			git("commit", "-q", "--allow-empty", "-m", "initial")
			s := testStore(t).WithRepoRoot(repo).WithCheckoutRoot(repo)
			a, _ := startedRun(t, s, RunInput{})
			finish(t, s, a, VerdictPass, StatusClosed)
			git("commit", "-q", "--allow-empty", "-m", strings.ReplaceAll(tc.message, "%s", a.MissionID))

			st, err := s.RunStatus("run-1")
			require.NoError(t, err)
			assert.Equal(t, RunPassed, st.Stages[0].State)
			require.Len(t, st.Problems, 1)
			assert.Contains(t, st.Problems[0], tc.want)
		})
	}
}

// removeContract takes a mission out of this copy, as a clone that was never
// sent it has it.
func removeContract(t *testing.T, s *Store, c *Contract) {
	t.Helper()
	require.NoError(t, os.Remove(s.pathSetFor(c.MissionID, s.writeLayer()).contract))
}

func TestStore_RunStatusOfAbsentMissions(t *testing.T) {
	const next = "m-2026-04-07-004"
	for name, tc := range map[string]struct {
		act    func(t *testing.T, s *Store, a, b *Contract)
		run    string
		stages [2]string
	}{
		"a stage not in this copy": {
			act: func(t *testing.T, s *Store, _, b *Contract) { removeContract(t, s, b) },
			run: RunUnknown, stages: [2]string{RunOpen, RunUnknown},
		},
		"the replaced mission is absent and its replacement is open": {
			act: func(t *testing.T, s *Store, a, _ *Contract) {
				abandon(t, s, a)
				replacement(t, s, next, a)
				removeContract(t, s, a)
			},
			run: RunUnknown, stages: [2]string{RunUnknown, RunOpen},
		},
		"the replaced mission is absent and its replacement passed": {
			act: func(t *testing.T, s *Store, a, _ *Contract) {
				abandon(t, s, a)
				finish(t, s, replacement(t, s, next, a), VerdictPass, StatusClosed)
				removeContract(t, s, a)
			},
			run: RunOpen, stages: [2]string{RunPassed, RunOpen},
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := testStore(t).WithRepoRoot(t.TempDir())
			a, b := startedRun(t, s, RunInput{})
			tc.act(t, s, a, b)

			st, err := s.RunStatus("run-1")
			require.NoError(t, err)
			assert.Equal(t, tc.run, st.State)
			assert.Equal(t, tc.stages, [2]string{st.Stages[0].State, st.Stages[1].State})
			problems := strings.Join(st.Problems, "\n")
			if tc.run == RunUnknown {
				assert.Regexp(t, `not in this copy: m-\d{4}-`, problems)
			}

			runs, err := s.RunList()
			require.NoError(t, err)
			require.Len(t, runs, 1)
			assert.Equal(t, tc.run, runs[0].State)
			assert.Equal(t, st.Problems, runs[0].Problems)
		})
	}
}

// A damaged file fails status; the list shows the run unknown and goes on.
func TestStore_RunListWithADamagedMission(t *testing.T) {
	s := testStore(t).WithRepoRoot(t.TempDir())
	a, _ := startedRun(t, s, RunInput{})
	writeRunFile(t, s.pathSetFor(a.MissionID, s.writeLayer()).contract, "mission_id: [")

	_, err := s.RunStatus("run-1")
	require.Error(t, err)

	runs, err := s.RunList()
	require.NoError(t, err)
	require.Len(t, runs, 1)
	assert.Equal(t, RunUnknown, runs[0].State)
	assert.Contains(t, strings.Join(runs[0].Problems, "\n"), a.MissionID)
}

// A mission that ended with its result gone reads as failed, which may be
// wrong, so the status says the result is missing.
func TestStore_RunStatusWithoutAResult(t *testing.T) {
	for name, status := range map[string]string{"closed": StatusClosed, "failed": StatusFailed} {
		t.Run(name, func(t *testing.T) {
			s := testStore(t).WithRepoRoot(t.TempDir())
			a, b := startedRun(t, s, RunInput{})
			finish(t, s, a, VerdictPass, StatusClosed)
			finish(t, s, b, VerdictPass, status)
			require.NoError(t, os.Remove(s.pathSetFor(b.MissionID, s.writeLayer()).results))

			st, err := s.RunStatus("run-1")
			require.NoError(t, err)
			assert.Equal(t, RunFailed, st.Stages[1].State)
			assert.Contains(t, strings.Join(st.Problems, "\n"),
				"mission "+b.MissionID+" ended without a result for round 1")
		})
	}
}

// A mission dispatched into a run without replaces belongs to no stage. It is
// listed apart, and the run is not passed while it is open.
func TestStore_RunStatusOtherMissions(t *testing.T) {
	const extra = "m-2026-04-07-004"
	for name, tc := range map[string]struct {
		end       func(t *testing.T, s *Store, c *Contract)
		run, want string
	}{
		"open":      {func(*testing.T, *Store, *Contract) {}, RunOpen, RunOpen},
		"passed":    {func(t *testing.T, s *Store, c *Contract) { finish(t, s, c, VerdictPass, StatusClosed) }, RunPassed, RunPassed},
		"failed":    {func(t *testing.T, s *Store, c *Contract) { finish(t, s, c, VerdictFail, StatusClosed) }, RunPassed, RunFailed},
		"abandoned": {func(t *testing.T, s *Store, c *Contract) { abandon(t, s, c) }, RunPassed, RunAbandoned},
	} {
		t.Run(name, func(t *testing.T) {
			s := testStore(t).WithRepoRoot(t.TempDir())
			a, b := startedRun(t, s, RunInput{})
			finish(t, s, a, VerdictPass, StatusClosed)
			finish(t, s, b, VerdictPass, StatusClosed)
			tc.end(t, s, runMission(t, s, extra, "run-1", ""))

			st, err := s.RunStatus("run-1")
			require.NoError(t, err)
			assert.Equal(t, tc.run, st.State)
			require.Len(t, st.OtherMissions, 1)
			assert.Equal(t, extra, st.OtherMissions[0].Mission)
			assert.Equal(t, tc.want, st.OtherMissions[0].State)

			runs, err := s.RunList()
			require.NoError(t, err)
			assert.Equal(t, tc.run, runs[0].State)
		})
	}
}

// A replacement whose target is not in this copy cannot be given its stage.
func TestStore_RunStatusReplacementOfAnAbsentMission(t *testing.T) {
	s := testStore(t).WithRepoRoot(t.TempDir())
	a, _ := startedRun(t, s, RunInput{})
	abandon(t, s, a)
	x := replacement(t, s, "m-2026-04-07-004", a)
	abandon(t, s, x)
	y := replacement(t, s, "m-2026-04-07-005", x)
	removeContract(t, s, x)

	st, err := s.RunStatus("run-1")
	require.NoError(t, err)
	assert.Contains(t, strings.Join(st.Problems, "\n"),
		"mission "+y.MissionID+" replaces "+x.MissionID+", which is not in this copy")
}

// The newest mission of a branched chain is the one created last, not the one
// deepest in the chain.
func TestStore_RunStatusNewestByCreation(t *testing.T) {
	s := testStore(t).WithRepoRoot(t.TempDir())
	a, _ := startedRun(t, s, RunInput{})
	abandon(t, s, a)
	x := replacement(t, s, "m-2026-04-07-004", a)
	abandon(t, s, x)
	z := replacement(t, s, "m-2026-04-07-005", x)
	abandon(t, s, z)
	y := replacement(t, s, "m-2026-04-07-006", a)
	finish(t, s, y, VerdictFail, StatusClosed)

	st, err := s.RunStatus("run-1")
	require.NoError(t, err)
	assert.Equal(t, y.MissionID, st.Stages[0].Mission)
	assert.Equal(t, RunFailed, st.Stages[0].State)
	assert.Equal(t, []string{a.MissionID, x.MissionID, z.MissionID, y.MissionID}, st.Stages[0].Missions)
}

// An id whose file name Ethos keeps for another record is refused before any
// mission is created, on the repository store a real start writes.
func TestStartRun_RefusesBeforeCreating(t *testing.T) {
	for _, id := range []string{"contract", "results", "reflections", "record"} {
		t.Run(id, func(t *testing.T) {
			s := NewStoreWithRoots(t.TempDir(), t.TempDir())
			p, contracts := expandedTwoStage(t)
			for _, c := range contracts {
				c.Pipeline = id
			}
			_, checkErr := CheckRun(s, p, contracts, RunInput{}, time.Now())
			require.Error(t, checkErr)
			_, err := StartRun(s, sourcesFor("e"), p, contracts, RunInput{}, time.Now())
			require.Error(t, err)
			assert.Contains(t, err.Error(), "choose another --id")
			ids, err := s.List()
			require.NoError(t, err)
			assert.Empty(t, ids)
		})
	}
}

// A record outlives its missions; a new start must not replace it.
func TestStartRun_KeepsAnExistingRecord(t *testing.T) {
	s := testStore(t).WithRepoRoot(t.TempDir())
	startedRun(t, s, RunInput{Vars: map[string]string{"which": "first"}})
	require.NoError(t, os.RemoveAll(s.missionsDir()))
	p, contracts := expandedTwoStage(t)
	for _, c := range contracts {
		c.Pipeline = "run-1"
	}
	_, err := StartRun(s, sourcesFor("e"), p, contracts, RunInput{Vars: map[string]string{"which": "second"}}, time.Now())
	require.Error(t, err)
	assert.Contains(t, err.Error(), `run id "run-1" already has a run record`)
	r, err := s.LoadRun("run-1")
	require.NoError(t, err)
	assert.Equal(t, "first", r.Vars["which"])
}

func TestStartRun_LeavesOutABranchItCannotStore(t *testing.T) {
	repo := t.TempDir()
	out, err := testhelpers.GitCommand("-C", repo, "init", "-q", "-b", "wip-home-bob-src").CombinedOutput()
	require.NoError(t, err, "%s", out)
	s := NewStoreWithRoots(repo, t.TempDir()).WithCheckoutRoot(repo)
	p, contracts := expandedTwoStage(t)
	for _, c := range contracts {
		c.Pipeline = "run-1"
	}
	run, err := StartRun(s, sourcesFor("e"), p, contracts, RunInput{}, time.Now())
	require.NoError(t, err)
	require.Len(t, run.Notes, 1)
	assert.Contains(t, run.Notes[0], "branch name is left out")
	r, err := s.LoadRun("run-1")
	require.NoError(t, err)
	assert.Empty(t, r.Branch)
}

// A later stage that cannot be stored leaves the earlier ones, and says so.
func TestStartRun_StoppedPartWay(t *testing.T) {
	s := testStore(t).WithRepoRoot(t.TempDir())
	p, contracts := expandedTwoStage(t)
	p.Stages[1].InputsFrom = ""
	for _, c := range contracts {
		c.Pipeline = "run-1"
	}
	pipelineCheckedHook = func() {
		c := runContract("m-2026-04-07-099", "other", "")
		c.WriteSet = []string{contracts[1].WriteSet[0]}
		require.NoError(t, s.Create(c))
	}
	t.Cleanup(func() { pipelineCheckedHook = func() {} })
	_, err := StartRun(s, sourcesFor("e"), p, contracts, RunInput{}, time.Now())
	require.Error(t, err)
	assert.Contains(t, err.Error(), `run "run-1" stopped part way and has no record; stored missions: `+contracts[0].MissionID+";")
}

// wholeRecord is a record with every field a start always writes.
const wholeRecord = "run: run-1\npipeline: build\ntemplate_hash: abc\ncreated_at: \"2026-04-07T10:00:00Z\"\n" +
	"leader: claude\nstages:\n  - name: a\n    missions: [m-2026-04-07-001]\n"

func TestDecodeRun_RequiresWhatStartWrites(t *testing.T) {
	_, err := DecodeRun("run-1", []byte(wholeRecord))
	require.NoError(t, err)
	for field, damage := range map[string][2]string{
		"pipeline":      {"pipeline: build\n", ""},
		"template_hash": {"template_hash: abc\n", ""},
		"created_at":    {"\"2026-04-07T10:00:00Z\"", "garbage"},
		"leader":        {"leader: claude\n", ""},
		"name":          {"name: a", "name: \"\""},
	} {
		t.Run(field, func(t *testing.T) {
			_, err := DecodeRun("run-1", []byte(strings.Replace(wholeRecord, damage[0], damage[1], 1)))
			require.Error(t, err)
			assert.Contains(t, err.Error(), field)
		})
	}
}

// With no record and the run's only mission unreadable, "no run" is a guess.
func TestStore_LoadRunWithAnUnreadableMission(t *testing.T) {
	s := testStore(t).WithRepoRoot(t.TempDir())
	c := runMission(t, s, "m-2026-04-07-001", "run-1", "")
	writeRunFile(t, s.pathSetFor(c.MissionID, s.writeLayer()).contract, "mission_id: [")

	_, err := s.LoadRun("run-1")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "these mission files could not be read, so it may have missions: "+c.MissionID)
}

// A variable no stage takes is in no contract, so the record does not keep it.
func TestStartRun_DropsAnUnusedVariable(t *testing.T) {
	s := testStore(t)
	p, contracts := expandedTwoStage(t)
	for _, c := range contracts {
		c.Pipeline = "run-1"
	}
	p.Stages[0].Context = "work on {which}"
	vars := map[string]string{"which": "a", "typo": "x"}
	_, err := StartRun(s, sourcesFor("e"), p, contracts, RunInput{Vars: vars}, time.Now())
	require.NoError(t, err)
	r, err := s.LoadRun("run-1")
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"which": "a"}, r.Vars)
	notes := UnusedVarNotes(p, vars)
	require.Len(t, notes, 1)
	assert.Contains(t, notes[0], `"typo" is used by no stage`)
}

func TestStore_RunListByDate(t *testing.T) {
	s := testStore(t).WithRepoRoot(t.TempDir())
	for id, at := range map[string]string{"a-new": "2026-05-02T00:00:00Z", "z-old": "2026-04-02T00:00:00Z"} {
		writeRunFile(t, filepath.Join(s.runsDir(), id+".yaml"), strings.NewReplacer(
			"run-1", id, "2026-04-07T10:00:00Z", at).Replace(wholeRecord))
	}
	runs, err := s.RunList()
	require.NoError(t, err)
	require.Len(t, runs, 2)
	assert.Equal(t, "z-old", runs[0].ID)
}

func TestPrintable(t *testing.T) {
	assert.Equal(t, "a b", Printable("a b"))
	assert.Equal(t, `"a\nb\x1b"`, Printable("a\nb\x1b"))
}

// A closed replacement that was not published leaves a row in missions.jsonl,
// which is the only sign of it in a clone.
func TestStore_RunStatusOfAListedMissionNotHere(t *testing.T) {
	s := testStore(t).WithRepoRoot(t.TempDir())
	a, _ := startedRun(t, s, RunInput{})
	abandon(t, s, a)
	writeRunFile(t, RepoStatePath(s.repoRoot, "missions.jsonl"),
		`{"id":"`+a.MissionID+`","pipeline":"run-1"}`+"\n"+
			`{"id":"m-2026-04-07-009","pipeline":"run-1"}`+"\n"+
			`{"id":"m-2026-04-07-010","pipeline":"other"}`+"\n")

	st, err := s.RunStatus("run-1")
	require.NoError(t, err)
	problems := strings.Join(st.Problems, "\n")
	assert.Contains(t, problems, "missions.jsonl lists m-2026-04-07-009 of this run")
	assert.NotContains(t, problems, "m-2026-04-07-010")
}

func TestStore_RunListNamesAFileThatIsNoRun(t *testing.T) {
	s := testStore(t).WithRepoRoot(t.TempDir())
	startedRun(t, s, RunInput{})
	writeRunFile(t, filepath.Join(s.runsDir(), "Not A Run.yaml"), wholeRecord)

	runs, err := s.RunList()
	require.Len(t, runs, 1)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Not A Run.yaml")
}

// A dry run reads the branch, so it fails where the start would.
func TestCheckRun_ReadsTheBranch(t *testing.T) {
	s := testStore(t).WithCheckoutRoot(t.TempDir())
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(s.checkoutRoot))
	p, contracts := expandedTwoStage(t)
	for _, c := range contracts {
		c.Pipeline = "run-1"
	}
	_, err := CheckRun(s, p, contracts, RunInput{}, time.Now())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "reading the branch")
}

// A passed mission decides its stage, though a replacement of an earlier one
// is still open; and any open mission of the chain, not only the last, holds
// the stage open.
func TestStore_RunStatusAcrossAChain(t *testing.T) {
	const old, next = "m-2026-04-07-004", "m-2026-04-07-005"
	for name, tc := range map[string]struct {
		first, last string // how the two replacements of the stage end
		want        string
		mission     string
	}{
		"passed beats open":        {first: "pass", last: "open", want: RunPassed, mission: old},
		"open before an ended":     {first: "open", last: "abandon", want: RunOpen, mission: old},
		"escalated is not dropped": {first: "abandon", last: "escalate", want: RunFailed, mission: next},
	} {
		t.Run(name, func(t *testing.T) {
			s := testStore(t).WithRepoRoot(t.TempDir())
			a, _ := startedRun(t, s, RunInput{})
			abandon(t, s, a)
			for i, step := range []struct{ id, end string }{{old, tc.first}, {next, tc.last}} {
				c := runContract(step.id, "run-1", a.MissionID)
				c.CreatedAt = time.Now().Add(time.Duration(i+1) * time.Hour).UTC().Format(time.RFC3339)
				c.UpdatedAt = c.CreatedAt
				c.WriteSet = []string{step.id}
				require.NoError(t, s.Create(c))
				switch step.end {
				case "pass":
					finish(t, s, c, VerdictPass, StatusClosed)
				case "abandon":
					abandon(t, s, c)
				case "escalate":
					finish(t, s, c, VerdictEscalate, StatusEscalated)
				}
			}
			st, err := s.RunStatus("run-1")
			require.NoError(t, err)
			assert.Equal(t, tc.want, st.Stages[0].State)
			assert.Equal(t, tc.mission, st.Stages[0].Mission)
		})
	}
}

func TestStore_RunStatusShowsTheCurrentRoundsVerdict(t *testing.T) {
	s := testStore(t).WithRepoRoot(t.TempDir())
	a, _ := startedRun(t, s, RunInput{})
	require.NoError(t, s.AppendResult(a.MissionID, resultFor(a, VerdictFail)))
	require.NoError(t, s.AppendReflection(a.MissionID, reflectionFor(a.MissionID, 1, RecommendationContinue)))
	_, err := s.AdvanceRound(a.MissionID, "claude")
	require.NoError(t, err)
	a, err = s.Load(a.MissionID)
	require.NoError(t, err)
	finish(t, s, a, VerdictPass, StatusClosed)

	st, err := s.RunStatus("run-1")
	require.NoError(t, err)
	assert.Equal(t, VerdictPass, st.Stages[0].Verdict)
}

func TestStore_RunStatusReportsAnUnreadableMission(t *testing.T) {
	s := testStore(t).WithRepoRoot(t.TempDir())
	startedRun(t, s, RunInput{})
	other := runMission(t, s, "m-2026-04-07-004", "other", "")
	writeRunFile(t, s.pathSetFor(other.MissionID, s.writeLayer()).contract, "mission_id: [")

	st, err := s.RunStatus("run-1")
	require.NoError(t, err)
	assert.Contains(t, strings.Join(st.Problems, "\n"), "could not be read and were not searched for replacements: "+other.MissionID)
}

// The record's own content is checked before a mission exists.
func TestStartRun_ChecksTheRecordsContentFirst(t *testing.T) {
	s := testStore(t).WithRepoRoot(t.TempDir())
	p, contracts := expandedTwoStage(t)
	p.Name = "wip-home-bob-src"
	for _, c := range contracts {
		c.Pipeline = "run-1"
	}
	_, err := StartRun(s, sourcesFor("e"), p, contracts, RunInput{}, time.Now())
	require.Error(t, err)
	ids, err := s.List()
	require.NoError(t, err)
	assert.Empty(t, ids)
}

// A damaged record is repaired, not stepped over, even where another mission
// of the stage passed; and so is the results file of a mission outside the
// stages.
func TestStore_RunIsUnknownWithADamagedRecord(t *testing.T) {
	for name, damage := range map[string]func(t *testing.T, s *Store, a, b *Contract){
		"replaced mission of a passed stage": func(t *testing.T, s *Store, a, b *Contract) {
			abandon(t, s, a)
			finish(t, s, replacement(t, s, "m-2026-04-07-004", a), VerdictPass, StatusClosed)
			finish(t, s, b, VerdictPass, StatusClosed)
			writeRunFile(t, s.pathSetFor(a.MissionID, s.writeLayer()).contract, "mission_id: [")
		},
		"results of a mission outside the stages": func(t *testing.T, s *Store, a, b *Contract) {
			finish(t, s, a, VerdictPass, StatusClosed)
			finish(t, s, b, VerdictPass, StatusClosed)
			o := runMission(t, s, "m-2026-04-07-004", "run-1", "")
			finish(t, s, o, VerdictPass, StatusClosed)
			writeRunFile(t, s.pathSetFor(o.MissionID, s.writeLayer()).results, "results: [")
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := testStore(t).WithRepoRoot(t.TempDir())
			a, b := startedRun(t, s, RunInput{})
			damage(t, s, a, b)
			_, err := s.RunStatus("run-1")
			require.Error(t, err)
			runs, err := s.RunList()
			require.NoError(t, err)
			require.Len(t, runs, 1)
			assert.Equal(t, RunUnknown, runs[0].State)
		})
	}
}

func TestStore_RunListNamesADamagedMissionOnce(t *testing.T) {
	s := testStore(t).WithRepoRoot(t.TempDir())
	a, _ := startedRun(t, s, RunInput{})
	writeRunFile(t, s.pathSetFor(a.MissionID, s.writeLayer()).contract, "mission_id: [")
	runs, err := s.RunList()
	require.NoError(t, err)
	require.Len(t, runs, 1)
	var naming []string
	for _, p := range runs[0].Problems {
		if strings.Contains(p, a.MissionID) {
			naming = append(naming, p)
		}
	}
	assert.Len(t, naming, 1, "%v", naming)
}

// A mission outside the stages that lost its results says so, as a stage does.
func TestStore_RunStatusOfAnOtherMissionWithoutAResult(t *testing.T) {
	s := testStore(t).WithRepoRoot(t.TempDir())
	a, b := startedRun(t, s, RunInput{})
	finish(t, s, a, VerdictPass, StatusClosed)
	finish(t, s, b, VerdictPass, StatusClosed)
	o := runMission(t, s, "m-2026-04-07-004", "run-1", "")
	finish(t, s, o, VerdictPass, StatusClosed)
	require.NoError(t, os.Remove(s.pathSetFor(o.MissionID, s.writeLayer()).results))

	st, err := s.RunStatus("run-1")
	require.NoError(t, err)
	assert.Contains(t, strings.Join(st.Problems, "\n"), "mission "+o.MissionID+" ended without a result for round 1")
}

// missions.jsonl lists the run, so "no run" would be wrong.
func TestStore_LoadRunOfAListedRunNotHere(t *testing.T) {
	s := testStore(t).WithRepoRoot(t.TempDir())
	writeRunFile(t, RepoStatePath(s.repoRoot, "missions.jsonl"), `{"id":"m-2026-04-07-004","pipeline":"run-1"}`+"\n")

	_, err := s.LoadRun("run-1")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "missions.jsonl lists m-2026-04-07-004 of it, which this copy does not hold")
}

// A stored mission that cannot be read back is still named.
func TestStore_StoppedPartWayNamesAnUnreadableMission(t *testing.T) {
	s := testStore(t).WithRepoRoot(t.TempDir())
	a, b := startedRun(t, s, RunInput{})
	writeRunFile(t, s.pathSetFor(a.MissionID, s.writeLayer()).contract, "mission_id: [")

	err := s.stoppedPartWay("run-1", []*Contract{a, b}, os.ErrPermission)
	assert.Contains(t, err.Error(), "stored missions: "+b.MissionID)
	assert.Contains(t, err.Error(), "may be stored, but cannot be read: "+a.MissionID)
}

// A directory without its contract may be the replacement of a failed stage.
func TestStore_RunStatusOfAReplacementWithoutAContract(t *testing.T) {
	s := testStore(t).WithRepoRoot(t.TempDir())
	s = NewStoreWithRoots(s.repoRoot, s.root)
	a, _ := startedRun(t, s, RunInput{})
	abandon(t, s, a)
	r := replacement(t, s, "m-"+time.Now().Format(time.DateOnly)+"-004", a)
	require.NoError(t, os.Remove(s.pathSetFor(r.MissionID, s.writeLayer()).contract))

	st, err := s.RunStatus("run-1")
	require.NoError(t, err)
	assert.Contains(t, strings.Join(st.Problems, "\n"), "hold no readable contract and may be replacements: "+r.MissionID)
}

// A replacement cannot be older than its run, so an older directory is not
// named. Mission IDs carry the local date and the run a UTC one, hence a day's
// grace; a date that cannot be read is kept.
func TestStore_RunStatusLeavesOutDirectoriesOlderThanTheRun(t *testing.T) {
	s := testStore(t).WithRepoRoot(t.TempDir())
	s = NewStoreWithRoots(s.repoRoot, s.root)
	a, _ := startedRun(t, s, RunInput{})
	abandon(t, s, a)
	day := func(n int) string { return "m-" + time.Now().UTC().AddDate(0, 0, n).Format("2006-01-02") + "-900" }
	kept := []string{day(-1), day(0), day(3), "m-2026-99-99-001"}
	for _, id := range append([]string{day(-2), "m-2000-01-01-001"}, kept...) {
		require.NoError(t, os.MkdirAll(filepath.Join(s.repoMissionsDir(), id), 0o700))
	}
	slices.Sort(kept)

	st, err := s.RunStatus("run-1")
	require.NoError(t, err)
	assert.Contains(t, st.Problems, "these mission directories hold no readable contract and may be replacements: "+
		strings.Join(kept, ", "))
}

// A results file is read for a mission closed with status closed, and for the
// ended mission that decides its stage. Damaged elsewhere, it changes nothing.
// docs/run-record.md states these cases.
func TestStore_RunStatusReadsOnlySomeResultsFiles(t *testing.T) {
	const next = "m-2026-04-07-004"
	damage := func(t *testing.T, s *Store, c *Contract) {
		writeRunFile(t, s.pathSetFor(c.MissionID, s.writeLayer()).results, "results: [")
	}
	for name, tc := range map[string]struct {
		act  func(t *testing.T, s *Store, a *Contract)
		want string
	}{
		"replaced original closed as failed": {func(t *testing.T, s *Store, a *Contract) {
			finish(t, s, a, VerdictFail, StatusFailed)
			finish(t, s, replacement(t, s, next, a), VerdictPass, StatusClosed)
			damage(t, s, a)
		}, RunPassed},
		"replaced original closed as closed": {func(t *testing.T, s *Store, a *Contract) {
			finish(t, s, a, VerdictFail, StatusClosed)
			finish(t, s, replacement(t, s, next, a), VerdictPass, StatusClosed)
			damage(t, s, a)
		}, RunUnknown},
		"open mission": {func(t *testing.T, s *Store, a *Contract) { damage(t, s, a) }, RunOpen},
		"abandoned mission that decides": {func(t *testing.T, s *Store, a *Contract) {
			abandon(t, s, a)
			damage(t, s, a)
		}, RunUnknown},
		"contract of a replacement": {func(t *testing.T, s *Store, a *Contract) {
			finish(t, s, a, VerdictFail, StatusFailed)
			r := replacement(t, s, next, a)
			writeRunFile(t, s.pathSetFor(r.MissionID, s.writeLayer()).contract, "mission_id: [")
		}, RunFailed},
	} {
		t.Run(name, func(t *testing.T) {
			s := testStore(t).WithRepoRoot(t.TempDir())
			a, _ := startedRun(t, s, RunInput{})
			tc.act(t, s, a)
			// RunList states a run it cannot wholly read, where RunStatus fails.
			runs, err := s.RunList()
			require.NoError(t, err)
			require.Len(t, runs, 1)
			assert.Equal(t, tc.want, runs[0].Stages[0].State)
		})
	}
}

// Mission IDs restart every day, so a store can hold another run's mission
// under an ID this run names. It is not this run's: it gives no state, verdict,
// pull request or merge commit, and the run's mission is not in this copy.
func TestStore_RunStatusIgnoresAnotherRunsMission(t *testing.T) {
	s := testStore(t).WithRepoRoot(t.TempDir())
	a, _ := startedRun(t, s, RunInput{})
	removeContract(t, s, a)
	foreign := runMission(t, s, a.MissionID, "run-2", "")
	finish(t, s, foreign, VerdictPass, StatusClosed)
	writeRunFile(t, RepoStatePath(s.repoRoot, "missions.jsonl"), `{"id":"`+a.MissionID+`","pipeline":"run-1"}`+"\n")

	st, err := s.RunStatus("run-1")
	require.NoError(t, err)
	assert.Equal(t, RunUnknown, st.Stages[0].State)
	assert.Empty(t, st.Stages[0].Verdict)
	assert.Contains(t, strings.Join(st.Problems, "\n"), "not in this copy: "+a.MissionID)
}

// The same for the two places that ask whether a mission is here at all.
func TestStore_RunStatusCountsAnotherRunsMissionAsAbsent(t *testing.T) {
	const listed, replaced, other = "m-2026-04-07-008", "m-2026-04-07-009", "m-2026-04-07-010"
	s := testStore(t).WithRepoRoot(t.TempDir())
	startedRun(t, s, RunInput{})
	runMission(t, s, listed, "run-2", "")
	// Dispatched while the replaced mission was here; another run's has its ID now.
	old := runMission(t, s, replaced, "run-1", "")
	abandon(t, s, old)
	runMission(t, s, other, "run-1", replaced)
	removeContract(t, s, old)
	runMission(t, s, replaced, "run-2", "")
	writeRunFile(t, RepoStatePath(s.repoRoot, "missions.jsonl"), `{"id":"`+listed+`","pipeline":"run-1"}`+"\n")

	st, err := s.RunStatus("run-1")
	require.NoError(t, err)
	problems := strings.Join(st.Problems, "\n")
	assert.Contains(t, problems, "missions.jsonl lists "+listed+" of this run")
	assert.Contains(t, problems, "mission "+other+" replaces "+replaced+", which is not in this copy")
}

// A start refused before any ID was assigned returns its cause alone.
func TestStartRun_RefusedStartNamesNoMission(t *testing.T) {
	for name, block := range map[string]func(t *testing.T, s *Store, contracts []*Contract){
		"a write set an open mission claims": func(t *testing.T, s *Store, contracts []*Contract) {
			c := runContract("m-2026-04-07-099", "other", "")
			c.WriteSet = []string{contracts[0].WriteSet[0]}
			require.NoError(t, s.Create(c))
		},
		"an ID counter behind the stored missions": func(t *testing.T, s *Store, _ []*Contract) {
			ids, err := PeekIDsAt(s.Root(), NamespaceMissions, 1, time.Now())
			require.NoError(t, err)
			require.NoError(t, s.Create(runContract(ids[0], "other", "")))
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := testStore(t).WithRepoRoot(t.TempDir())
			p, contracts := expandedTwoStage(t)
			// As Instantiate leaves them.
			for i, c := range contracts {
				c.MissionID, c.Pipeline = fmt.Sprintf("m-placeholder-%03d", i+1), "run-1"
			}
			block(t, s, contracts)
			_, err := StartRun(s, sourcesFor("e"), p, contracts, RunInput{}, time.Now())
			require.Error(t, err)
			assert.NotContains(t, err.Error(), "placeholder")
			assert.NotContains(t, err.Error(), "stopped part way")
		})
	}
}
