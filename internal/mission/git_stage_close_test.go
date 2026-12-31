//go:build !windows

package mission

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/testhelpers"
)

// stageFixture is a repository on main and a store with one run, "gs-1", of
// the stages open, pr and land.
type stageFixture struct {
	t     *testing.T
	s     *Store
	repo  string
	stage map[string]string
}

func newStageFixture(t *testing.T) *stageFixture {
	t.Helper()
	f := &stageFixture{t: t, repo: t.TempDir(), stage: map[string]string{}}
	f.git("init", "-q", "-b", "main")
	f.git("config", "user.name", "Fixture")
	f.git("config", "user.email", "fixture@example.invalid")
	f.commit("base")
	f.s = testStore(t).WithCheckoutRoot(f.repo)
	run := &Run{ID: "gs-1", Pipeline: "gs", TemplateHash: "h", CreatedAt: "2026-01-01T00:00:00Z", Leader: "claude"}
	for i, name := range []string{"open", "pr", "land"} {
		c := f.mission("m-2026-01-01-00" + string(rune('1'+i)))
		f.stage[name] = c.MissionID
		run.Stages = append(run.Stages, RunStage{Name: name, Missions: []string{c.MissionID}})
	}
	require.NoError(t, f.s.writeRun(run))
	return f
}

// mission creates a git mission of the run with a passing result.
func (f *stageFixture) mission(id string) *Contract {
	f.t.Helper()
	c := newContract(id)
	c.Type, c.Pipeline = gitStageType, "gs-1"
	c.WriteSet = []string{id + ".txt"}
	require.NoError(f.t, f.s.Create(c))
	result := validResult()
	result.Mission, result.FilesChanged = c.MissionID, []FileChange{{Path: c.WriteSet[0]}}
	require.NoError(f.t, f.s.AppendResult(c.MissionID, &result))
	return c
}

func (f *stageFixture) git(args ...string) string {
	f.t.Helper()
	out, err := testhelpers.GitCommand(append([]string{"-C", f.repo}, args...)...).CombinedOutput()
	require.NoError(f.t, err, "git %v: %s", args, out)
	return strings.TrimSpace(string(out))
}

func (f *stageFixture) commit(message string) string {
	f.t.Helper()
	f.git("commit", "-q", "--allow-empty", "-m", message)
	return f.git("rev-parse", "HEAD")
}

// host gives the repository an origin at url and makes the script body the
// only hosting CLI called name.
func (f *stageFixture) host(name, url, body string) {
	f.t.Helper()
	f.git("remote", "add", "origin", url)
	dir := f.t.TempDir()
	require.NoError(f.t, os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0o700))
	f.t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func (f *stageFixture) answer(rows string) {
	f.host("gh", "https://github.com/o/r.git", "echo '"+rows+"'")
}

// close closes the stage's mission with a pass and returns what it warned.
func (f *stageFixture) close(stage string) (string, error) {
	f.t.Helper()
	_, out, err := f.s.CloseWithOutcome(f.stage[stage], StatusClosed)
	return strings.Join(out.Warnings, "\n"), err
}

func (f *stageFixture) run() *Run {
	f.t.Helper()
	r, err := f.s.LoadRun("gs-1")
	require.NoError(f.t, err)
	return r
}

func verifierReturns(t *testing.T, err error) {
	t.Helper()
	was, kept := commitVerifier, keptVerifier
	SetCommitVerifier(func(context.Context, string, string, bool) error { return err })
	SetKeptVerifier(func(context.Context, string, string, string) error { return nil })
	t.Cleanup(func() { commitVerifier, keptVerifier = was, kept })
}

// publish commits to the checked-out branch a manifest listing the missions,
// with a contract of each naming run, as a publication does.
func (f *stageFixture) publish(run, message string, missions ...string) string {
	f.t.Helper()
	write := func(path, body string) {
		full := filepath.Join(f.repo, path)
		require.NoError(f.t, os.MkdirAll(filepath.Dir(full), 0o700))
		require.NoError(f.t, os.WriteFile(full, []byte(body), 0o600))
		f.git("add", path)
	}
	manifest := EthosRepoStateRoot + "/provenance/m.yaml"
	write(manifest, "missions: ["+strings.Join(missions, ", ")+"]\n")
	for _, id := range missions {
		write(EthosRepoStateRoot+"/missions/"+id+"/contract.yaml", "pipeline: "+run+"\n")
	}
	write("source.txt", message)
	return f.commit(message + "\n\nEthos-Provenance: " + manifest)
}

// wantClose checks a close's refusal, or that it passed, and what it warned.
func wantClose(t *testing.T, f *stageFixture, stage, refusal, warned string) {
	t.Helper()
	said, err := f.close(stage)
	if refusal == "" {
		require.NoError(t, err)
	} else {
		require.ErrorContains(t, err, refusal)
	}
	assert.Contains(t, said, warned)
}

func TestCloseOpenStage(t *testing.T) {
	for name, tc := range map[string]struct {
		setup           func(*stageFixture)
		refusal, warned string
		branch          string
	}{
		"default branch": {setup: func(*stageFixture) {}, refusal: "the default branch"},
		"detached": {setup: func(f *stageFixture) { f.git("switch", "-q", "--detach") },
			refusal: "no branch is checked out"},
		"a branch": {setup: func(f *stageFixture) { f.git("switch", "-q", "-c", "feat/x") },
			warned: "recorded branch feat/x", branch: "feat/x"},
		"origin/HEAD": {setup: func(f *stageFixture) {
			f.git("switch", "-q", "-c", "feat/x")
			f.git("update-ref", "refs/remotes/origin/trunk", "HEAD")
			f.git("symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/trunk")
		}, warned: "recorded branch feat/x", branch: "feat/x"},
		"no default branch": {setup: func(f *stageFixture) {
			f.git("switch", "-q", "-c", "feat/x")
			f.git("branch", "-q", "-D", "main")
		}, warned: "cannot tell which branch", branch: "feat/x"},
		"no repository": {setup: func(f *stageFixture) { f.s.checkoutRoot = "" }, warned: "not in a git repository"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newStageFixture(t)
			tc.setup(f)
			wantClose(t, f, "open", tc.refusal, tc.warned)
			assert.Equal(t, tc.branch, f.run().Branch)
		})
	}
}

func TestClosePRStage(t *testing.T) {
	onBranch := func(f *stageFixture) { f.git("switch", "-q", "-c", "feat/x") }
	answers := func(rows string) func(*stageFixture) {
		return func(f *stageFixture) { onBranch(f); f.answer(rows) }
	}
	// left records feat/left on the run and checks out feat/x.
	left := func(body string) func(*stageFixture) {
		return func(f *stageFixture) {
			r := f.run()
			r.Branch = "feat/left"
			require.NoError(f.t, f.s.writeRun(r))
			onBranch(f)
			f.host("gh", "https://github.com/o/r.git", body)
		}
	}
	gitlab := func(url, rows string) func(*stageFixture) {
		return func(f *stageFixture) { onBranch(f); f.host("glab", url, "echo '"+rows+"'") }
	}
	const gitlabFork = `[{"iid":7,"state":"opened","source_project_id":2,"target_project_id":1,` +
		`"web_url":"https://gitlab.example.com/o/r/-/merge_requests/7"}]`
	for name, tc := range map[string]struct {
		setup           func(*stageFixture)
		refusal, warned string
		pr              int
	}{
		"open": {setup: answers(`[{"number":7,"state":"OPEN"}]`), pr: 7,
			warned: "recorded pull request #7 of branch feat/x"},
		"merged": {setup: answers(`[{"number":7,"state":"MERGED","mergedAt":"2026-02-01T00:00:00Z"}]`), pr: 7},
		"earlier and fork": {setup: answers(`[{"number":3,"state":"MERGED","mergedAt":"2000-01-01T00:00:00Z"},` +
			`{"number":4,"state":"OPEN","isCrossRepository":true}]`), refusal: "no pull request is open or merged"},
		"null":          {setup: answers(`null`), warned: "answered no list"},
		"not JSON":      {setup: answers(`<html>`), warned: "reading what gh answered"},
		"no number":     {setup: answers(`[{}]`), warned: "with no number"},
		"unknown state": {setup: answers(`[{"number":7,"state":"x"}]`), warned: `with the state "x"`},
		"no merge time": {setup: answers(`[{"number":7,"state":"MERGED"}]`), warned: "no time it merged"},
		"own fork": {setup: func(f *stageFixture) {
			onBranch(f)
			f.host("gh", "https://github.com/Me/r.git", `echo '[{"number":7,"state":"OPEN","isCrossRepository":true,`+
				`"headRepositoryOwner":{"login":"me"}}]'`)
		}, pr: 7},
		"stranger's fork": {setup: answers(`[{"number":7,"state":"OPEN","isCrossRepository":true,` +
			`"headRepositoryOwner":{"login":"them"}}]`), refusal: "no pull request is open or merged"},
		"glab own fork": {setup: gitlab("git@gitlab.example.com:me/r.git", gitlabFork), pr: 7},
		"glab stranger's fork": {setup: gitlab("git@gitlab.example.com:o/r.git", gitlabFork),
			refusal: "no pull request is open or merged"},
		"glab fork with no project": {setup: gitlab("git@gitlab.example.com:o/r.git",
			`[{"iid":7,"state":"opened","source_project_id":2,"target_project_id":1}]`), warned: "no web_url"},
		"glab": {setup: func(f *stageFixture) {
			onBranch(f)
			f.host("glab", "git@gitlab.example.com:o/r.git", `echo '[{"iid":7,"state":"opened"}]'`)
		}, pr: 7},
		"glab closed": {setup: func(f *stageFixture) {
			onBranch(f)
			f.host("glab", "git@gitlab.example.com:o/r.git", `echo '[{"iid":7,"state":"closed"}]'`)
		}, refusal: "glab mr create --source-branch feat/x"},
		"CLI fails": {setup: func(f *stageFixture) {
			onBranch(f)
			f.host("gh", "https://github.com/o/r.git", "echo 'no credentials' >&2; exit 1")
		}, warned: "no credentials"},
		"CLI hangs": {setup: func(f *stageFixture) {
			onBranch(f)
			f.host("gh", "https://github.com/o/r.git", "exec sleep 60")
			prev := SetHostTimeout(200 * time.Millisecond)
			f.t.Cleanup(func() { SetHostTimeout(prev) })
		}, warned: "gh did not answer within 200ms"},
		"no remote": {setup: onBranch, warned: "there is no origin remote"},
		"local remote": {setup: func(f *stageFixture) {
			onBranch(f)
			f.git("remote", "add", "origin", "/srv/git/r.git")
		}, warned: "not on a hosting service"},
		"no repository": {setup: func(f *stageFixture) { f.s.checkoutRoot = "" }, warned: "not in a git repository"},
		"no branch":     {setup: func(f *stageFixture) { f.answer(`[]`) }, refusal: "the run has no branch recorded"},
		"checked-out branch": {setup: left(`case "$*" in *feat/x*) echo '[{"number":9,"state":"OPEN"}]';; *) echo '[]';; esac`),
			warned: "took and recorded feat/x, which is checked out\nrecorded pull request #9 of branch feat/x", pr: 9},
		"neither branch has one": {setup: left(`echo '[]'`),
			refusal: "no pull request is open or merged for branch feat/left", warned: "this checkout is on feat/x"},
		"the run's branch is recorded": {setup: left(`echo '[{"number":9,"state":"OPEN"}]'`),
			warned: "recorded pull request #9 of branch feat/left\nthis checkout is on feat/x", pr: 9},
	} {
		t.Run(name, func(t *testing.T) {
			f := newStageFixture(t)
			tc.setup(f)
			wantClose(t, f, "pr", tc.refusal, tc.warned)
			assert.Equal(t, tc.pr, f.run().PullRequest)
		})
	}
}

func TestCloseLandStage(t *testing.T) {
	publishes := func(f *stageFixture, message string, missions ...string) { f.publish("gs-1", message, missions...) }
	recordBranch := func(f *stageFixture) {
		r := f.run()
		r.Branch = "feat/x"
		require.NoError(f.t, f.s.writeRun(r))
	}
	hosted := func(rows string) func(*stageFixture) {
		return func(f *stageFixture) { recordBranch(f); f.answer(rows) }
	}
	const openPR = `[{"number":7,"state":"OPEN"}]`
	for name, tc := range map[string]struct {
		publishes       bool
		setup           func(*stageFixture)
		verify          error
		refusal, warned string
	}{
		"landed": {publishes: true, setup: func(f *stageFixture) { publishes(f, "land", f.stage["open"]) }},
		"landed by a merge": {publishes: true, setup: func(f *stageFixture) {
			f.git("switch", "-q", "-c", "feat/x")
			publishes(f, "land", f.stage["open"])
			f.git("switch", "-q", "main")
			f.git("merge", "-q", "--no-ff", "-m", "merge", "feat/x")
		}},
		"bad manifest": {publishes: true, verify: errors.New("altered"),
			setup:   func(f *stageFixture) { publishes(f, "land", f.stage["open"]) },
			refusal: "carries no verified provenance manifest: altered"},
		"nothing landed": {publishes: true, setup: func(*stageFixture) {}, refusal: "no commit on main brought"},
		"another run's same IDs": {publishes: true, setup: func(f *stageFixture) {
			f.publish("other-1", "theirs", f.stage["open"])
		}, refusal: "no commit on main brought"},
		"nothing fetched": {publishes: true, setup: func(f *stageFixture) {
			f.git("update-ref", "refs/remotes/origin/main", "HEAD")
		}, refusal: "git fetch origin"},
		"unmerged":      {publishes: true, setup: hosted(openPR), refusal: "pull request #7 is not merged"},
		"merged unseen": {publishes: true, setup: hosted(`[]`), refusal: "no commit on main brought"},
		"no host":       {publishes: true, setup: recordBranch, refusal: "no commit", warned: "there is no origin remote"},
		"shallow": {publishes: true, setup: func(f *stageFixture) {
			require.NoError(f.t, os.WriteFile(filepath.Join(f.repo, ".git", "shallow"),
				[]byte(f.git("rev-parse", "HEAD")+"\n"), 0o600))
		}, warned: "this repository is shallow"},
		"never publishes, a mission line": {setup: func(f *stageFixture) { f.commit("land\n\nMission: " + f.stage["open"]) },
			warned: "the merge is not checked"},
		"never publishes, no host": {setup: recordBranch, warned: "the merge is not checked"},
		"never publishes, no branch": {setup: func(f *stageFixture) { f.answer(`[]`) },
			warned: "no branch of its own"},
		"never publishes, merged":       {setup: hosted(`[{"number":7,"state":"MERGED","mergedAt":"2026-02-01T00:00:00Z"}]`)},
		"never publishes, open":         {setup: hosted(openPR), refusal: "gh pr merge 7 --squash"},
		"never publishes, none":         {setup: hosted(`[]`), refusal: "no pull request for branch feat/x is merged"},
		"never publishes, failing host": {setup: hosted(`null`), warned: "gh could not answer"},
		"no default branch": {setup: func(f *stageFixture) {
			f.git("switch", "-q", "-c", "feat/x")
			f.git("branch", "-q", "-D", "main")
		}, warned: "the merge is not checked"},
		"no repository": {setup: func(f *stageFixture) { f.s.checkoutRoot = "" }, warned: "not in a git repository"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newStageFixture(t)
			verifierReturns(t, tc.verify)
			// A repository that publishes holds a manifest from before.
			if tc.publishes {
				f.publish("earlier-run", "earlier", "m-2000-01-01-001")
			}
			tc.setup(f)
			wantClose(t, f, "land", tc.refusal, tc.warned)
		})
	}
}

// A damaged record blocks only the missions it names, and a mission with no
// record says so.
func TestCloseStageWithoutAUsableRecord(t *testing.T) {
	record := func(f *stageFixture) string { return filepath.Join(f.s.runsDir(), "gs-1.yaml") }
	t.Run("damaged", func(t *testing.T) {
		f := newStageFixture(t)
		f.stage["extra"] = f.mission("m-2026-01-01-009").MissionID
		require.NoError(t, os.WriteFile(record(f), []byte("x: [\n"+f.stage["open"]+"\n"), 0o600))
		wantClose(t, f, "open", `decoding run "gs-1"`, "")
		wantClose(t, f, "extra", "", "cannot be decoded")
	})
	t.Run("missing", func(t *testing.T) {
		f := newStageFixture(t)
		require.NoError(t, os.Remove(record(f)))
		wantClose(t, f, "open", "", `run "gs-1" has no record here`)
	})
}

// Damaged missions older than the run are not taken for its own.
func TestRunMissionsSkipsOlderDamage(t *testing.T) {
	f := newStageFixture(t)
	damage := func(id string) {
		path, err := f.s.contractPath(id)
		require.NoError(t, err)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, []byte("x: [\n"), 0o600))
	}
	damage("m-2000-01-01-001")
	_, open, err := f.s.RunMissions("gs-1")
	require.NoError(t, err)
	assert.Len(t, open, 3)
	damage("m-2999-01-01-001")
	_, _, err = f.s.RunMissions("gs-1")
	require.ErrorContains(t, err, "m-2999-01-01-001")
	assert.NotContains(t, err.Error(), "m-2000-01-01-001")
}

func TestWhyNoCLI(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	_, err := exec.LookPath("gh")
	assert.Equal(t, "gh is not installed", whyNoCLI("gh", err))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "gh"), nil, 0o600))
	assert.Contains(t, whyNoCLI("gh", err), "cannot be run")
}

// undo puts back what a close wrote on the record.
func TestRecordStageUndo(t *testing.T) {
	f := newStageFixture(t)
	undo, err := f.s.recordStage(&stageCheck{run: "gs-1", branch: "feat/x", pr: 7}, &MutationOutcome{})
	require.NoError(t, err)
	assert.Equal(t, "feat/x", f.run().Branch)
	require.NoError(t, undo())
	assert.Equal(t, []any{"", 0, 0}, []any{f.run().Branch, f.run().PullRequest, f.run().Revision})

	undo, err = f.s.recordStage(&stageCheck{run: "gs-1", pr: 7}, &MutationOutcome{})
	require.NoError(t, err)
	require.NoError(t, os.Remove(filepath.Join(f.s.runsDir(), "gs-1.yaml")))
	require.ErrorContains(t, undo(), "keeps what this close wrote")
}

func TestHostCommands(t *testing.T) {
	gl := &host{name: "glab"}
	assert.Equal(t, "glab mr create --source-branch feat/x", gl.createCommand("feat/x"))
	assert.Contains(t, gl.notMerged(7).Error(), "glab mr merge 7 --squash")
}

// An earlier merge of the run does not land it while its recorded pull request
// is open.
func TestCloseLandStageWithARecordedPullRequest(t *testing.T) {
	const merged = `{"number":7,"state":"MERGED","mergedAt":"2026-02-01T00:00:00Z","baseRefName":"main"}`
	for name, tc := range map[string]struct {
		rows            string
		refusal, warned string
	}{
		"open":           {rows: `[{"number":8,"state":"OPEN"},` + merged + `]`, refusal: "pull request #8 is not merged"},
		"merged":         {rows: `[{"number":8,"state":"MERGED","mergedAt":"2026-02-01T00:00:00Z","baseRefName":"main"}]`},
		"host fails":     {rows: `null`, warned: "so pull request #8 is not checked"},
		"not of the run": {rows: `[` + merged + `]`, warned: "pull request #8 is not among"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newStageFixture(t)
			verifierReturns(t, nil)
			f.commit("land\n\nMission: " + f.stage["open"])
			r := f.run()
			r.Branch, r.PullRequest = "feat/x", 8
			require.NoError(t, f.s.writeRun(r))
			f.answer(tc.rows)
			wantClose(t, f, "land", tc.refusal, tc.warned)
		})
	}
}

// A pull request merged into another branch has not landed the run.
func TestCloseLandStageMergedElsewhere(t *testing.T) {
	row := func(base string) string {
		return `[{"number":7,"state":"MERGED","mergedAt":"2026-02-01T00:00:00Z"` + base + `}]`
	}
	const refused = "pull request #7 merged into develop, not the default branch main"
	for name, tc := range map[string]struct {
		rows               string
		publishes, carried bool
		recorded           int
		refusal, warned    string
	}{
		"no manifest":   {rows: row(`,"baseRefName":"develop"`), refusal: refused},
		"no commit":     {rows: row(`,"baseRefName":"develop"`), publishes: true, refusal: refused},
		"recorded":      {rows: row(`,"baseRefName":"develop"`), recorded: 7, refusal: refused},
		"arrived later": {rows: row(`,"baseRefName":"develop"`), publishes: true, carried: true, recorded: 7},
		"into default":  {rows: row(`,"baseRefName":"main"`)},
		"no base":       {rows: row(""), warned: "pull request #7 names no base branch"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newStageFixture(t)
			verifierReturns(t, nil)
			if tc.publishes {
				path := filepath.Join(f.repo, EthosRepoStateRoot, "provenance", "m.yaml")
				require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
				require.NoError(t, os.WriteFile(path, []byte("missions: []\n"), 0o600))
				f.git("add", path)
				f.commit("earlier")
			}
			if tc.carried {
				f.publish("gs-1", "land", f.stage["open"])
			}
			r := f.run()
			r.Branch, r.PullRequest = "feat/x", tc.recorded
			require.NoError(t, f.s.writeRun(r))
			f.answer(tc.rows)
			wantClose(t, f, "land", tc.refusal, tc.warned)
		})
	}
}

// GitLab names the branch a merge request went into target_branch.
func TestCloseLandStageMergedElsewhereOnGitLab(t *testing.T) {
	f := newStageFixture(t)
	r := f.run()
	r.Branch = "feat/x"
	require.NoError(t, f.s.writeRun(r))
	f.host("glab", "git@gitlab.example.com:o/r.git", `echo '[{"iid":7,"state":"merged",`+
		`"merged_at":"2026-02-01T00:00:00Z","target_branch":"develop"}]'`)
	wantClose(t, f, "land", "pull request #7 merged into develop", "")
}

// land says what it could not read of the default branch, even when another
// ref answers.
func TestCloseLandStageNotesADamagedOriginHead(t *testing.T) {
	f := newStageFixture(t)
	verifierReturns(t, nil)
	f.commit("land\n\nMission: " + f.stage["open"])
	f.git("update-ref", "refs/remotes/origin/main", "HEAD")
	require.NoError(t, os.WriteFile(filepath.Join(f.repo, ".git", "refs", "remotes", "origin", "HEAD"),
		[]byte("garbage\n"), 0o600))
	wantClose(t, f, "land", "", "reading the default branch: ")
}

// A replacement whose replaced mission has no files here still stands in that
// mission's stage.
func TestCloseStageReplacingAMissingMission(t *testing.T) {
	for name, tc := range map[string]struct {
		kind, refusal, warned string
	}{
		"git":     {kind: gitStageType, refusal: "no branch is checked out", warned: "has no files here"},
		"another": {kind: "implement", warned: "so no git stage is checked"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newStageFixture(t)
			f.git("switch", "-q", "--detach")
			replaced := f.stage["open"]
			c := newContract("m-2026-01-01-009")
			c.Type, c.Pipeline, c.Replaces = tc.kind, "gs-1", replaced
			c.WriteSet = []string{"extra.txt"}
			_, _, err := f.s.CloseWithOutcome(replaced, StatusFailed)
			require.NoError(t, err)
			require.NoError(t, f.s.Create(c))
			result := validResult()
			result.Mission, result.FilesChanged = c.MissionID, []FileChange{{Path: "extra.txt"}}
			require.NoError(t, f.s.AppendResult(c.MissionID, &result))
			path, err := f.s.contractPath(replaced)
			require.NoError(t, err)
			require.NoError(t, os.Remove(path))
			f.stage["extra"] = c.MissionID
			wantClose(t, f, "extra", tc.refusal, tc.warned)
		})
	}
}

// status does not take another run's commit for its own, though the mission
// IDs are the same.
func TestRunStatusSkipsAnotherRunsSameIDs(t *testing.T) {
	f := newStageFixture(t)
	f.publish("other-1", "theirs (#9)", f.stage["open"])
	st := &RunStatus{Run: Run{ID: "gs-1", CreatedAt: "2026-01-01T00:00:00Z"},
		Stages: []StageStatus{{State: RunPassed, Mission: f.stage["open"]}}}
	require.Empty(t, f.s.addMerges(st))
	assert.Empty(t, st.Stages[0].MergeCommit)
	assert.Zero(t, st.Stages[0].PullRequest)
}

// A pull request merged without the ethos message cannot gain a manifest, and
// merging it again is not the way out.
func TestCloseLandStageMergedWithoutAManifest(t *testing.T) {
	for name, tc := range map[string]struct {
		host, url, rows string
		refusal         string
	}{
		"gh": {host: "gh", url: "https://github.com/o/r.git", refusal: "names no manifest",
			rows: `[{"number":7,"state":"MERGED","mergedAt":"2026-02-01T00:00:00Z","baseRefName":"main","mergeCommit":{"oid":"SHA"}}]`},
		"gh, not fetched": {host: "gh", url: "https://github.com/o/r.git", refusal: "git fetch origin",
			rows: `[{"number":7,"state":"MERGED","mergedAt":"2026-02-01T00:00:00Z","baseRefName":"main","mergeCommit":{"oid":"0123456789012345678901234567890123456789"}}]`},
		"glab merge commit": {host: "glab", url: "git@gitlab.example.com:o/r.git", refusal: "names no manifest",
			rows: `[{"iid":7,"state":"merged","merged_at":"2026-02-01T00:00:00Z","target_branch":"main","merge_commit_sha":"SHA"}]`},
		"glab squash commit": {host: "glab", url: "git@gitlab.example.com:o/r.git", refusal: "names no manifest",
			rows: `[{"iid":7,"state":"merged","merged_at":"2026-02-01T00:00:00Z","target_branch":"main","squash_commit_sha":"SHA"}]`},
	} {
		t.Run(name, func(t *testing.T) {
			f := newStageFixture(t)
			f.publish("earlier-run", "earlier", "m-2000-01-01-001")
			sha := f.commit("feat: change (#7)")
			f.git("update-ref", "refs/remotes/origin/main", sha)
			r := f.run()
			r.Branch = "feat/x"
			require.NoError(t, f.s.writeRun(r))
			f.host(tc.host, tc.url, "echo '"+strings.ReplaceAll(tc.rows, "SHA", sha)+"'")
			said, err := f.close("land")
			require.ErrorContains(t, err, tc.refusal, said)
			if tc.refusal == "git fetch origin" {
				return
			}
			assert.ErrorContains(t, err, "--status escalated")
			assert.NotContains(t, err.Error(), "then close again")
			assert.NotContains(t, err.Error(), "git fetch")
		})
	}
}

// With no host to ask about the run's pull request, land names the passed
// missions that are not on the default branch.
func TestCloseLandStageNamesWhatHasNotLanded(t *testing.T) {
	for name, allThere := range map[string]bool{"one missing": false, "all there": true} {
		t.Run(name, func(t *testing.T) {
			f := newStageFixture(t)
			verifierReturns(t, nil)
			extra := f.mission("m-2026-01-01-009").MissionID
			f.stage["extra"] = extra
			_, err := f.close("extra")
			require.NoError(t, err)
			_, err = f.close("pr")
			require.NoError(t, err)
			landed := []string{f.stage["open"]}
			if allThere {
				landed = append(landed, extra)
			}
			f.publish("gs-1", "land", landed...)
			said, err := f.close("land")
			require.NoError(t, err)
			if allThere {
				assert.NotContains(t, said, "not on main")
				return
			}
			assert.Contains(t, said, "passed and are not on main: "+extra)
			assert.NotContains(t, said, f.stage["pr"])
		})
	}
}
