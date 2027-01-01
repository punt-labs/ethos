//go:build !windows

package main

import (
	"encoding/json"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/punt-labs/ethos/v4/internal/mission"
	"github.com/punt-labs/ethos/v4/internal/provenance"
	"github.com/punt-labs/ethos/v4/internal/testhelpers"
)

const gitStagePipeline = `name: gs
description: "git stages"
stages:
  - name: open
    archetype: git
    success_criteria: ["branch exists"]
    context: "open the branch"
  - name: implement
    archetype: implement
    write_set: ["{target}"]
    success_criteria: ["checks pass"]
    context: "implement {target}"
    inputs_from: open
  - name: pr
    archetype: git
    success_criteria: ["pull request open"]
    context: "open the pull request"
    inputs_from: implement
  - name: land
    archetype: git
    success_criteria: ["merged"]
    context: "merge it"
    inputs_from: pr
`

// gitOut runs git in the current directory and returns its trimmed output.
func gitOut(t *testing.T, args ...string) string {
	t.Helper()
	out, err := testhelpers.GitCommand(args...).CombinedOutput()
	require.NoError(t, err, "git %v: %s", args, out)
	return strings.TrimSpace(string(out))
}

// resetHelpFlags clears a --help an earlier test left set: cobra keeps flag
// values on the shared command tree, and a command with it set only prints help.
func resetHelpFlags(c *cobra.Command) {
	if f := c.Flags().Lookup("help"); f != nil {
		f.Changed = false
		_ = f.Value.Set("false")
	}
	for _, sub := range c.Commands() {
		resetHelpFlags(sub)
	}
}

const earlierManifest = ".punt-labs/ethos/provenance/earlier.yaml"

// gitStageRepo makes a repository on main with one commit and a run "gs-1" of
// the git-stage pipeline. It returns the missions of the run by stage.
func gitStageRepo(t *testing.T) map[string]string {
	t.Helper()
	resetHelpFlags(rootCmd)
	home := pipelineInProcessEnv(t)
	seedPipelineYAML(t, home, "gs", gitStagePipeline)
	seedArchetypeYAML(t, home, "git", "name: git\ndescription: git\nbudget_default:\n  rounds: 1\n  reflection_after_each: true\nallow_empty_write_set: true\n")
	gitOut(t, "symbolic-ref", "HEAD", "refs/heads/main")
	gitOut(t, "config", "user.name", "Fixture")
	gitOut(t, "config", "user.email", "fixture@example.invalid")
	require.NoError(t, os.WriteFile("source.txt", []byte("base\n"), 0o600))
	// A repository that has published before: main holds a manifest.
	require.NoError(t, os.MkdirAll(filepath.Dir(earlierManifest), 0o755))
	require.NoError(t, os.WriteFile(earlierManifest, []byte("earlier: true\n"), 0o600))
	gitOut(t, "add", "source.txt", ".punt-labs/ethos.yaml", earlierManifest)
	gitOut(t, "commit", "-m", "base")
	_, stderr, err := execRun(t,
		"pipeline", "start", "gs", "--id", "gs-1",
		"--leader", "claude", "--worker", "bwk", "--evaluator", "djb",
		"--var", "target=source.txt")
	require.NoError(t, err, stderr)
	return stageMissions(t, "gs-1")
}

func readRunRecord(t *testing.T, id string) mission.Run {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(".punt-labs", "ethos", "runs", id+".yaml"))
	require.NoError(t, err)
	var r mission.Run
	require.NoError(t, yaml.Unmarshal(data, &r))
	return r
}

// nextStage creates the ready stages of run and adds them to stages.
func nextStage(t *testing.T, run string, stages map[string]string) {
	t.Helper()
	_, stderr, err := execRun(t, "pipeline", "next", run)
	require.NoError(t, err, stderr)
	maps.Copy(stages, stageMissions(t, run))
}

// submitResult submits a passing result for round 1 of the mission.
func submitResult(t *testing.T, id string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "result.yaml")
	body := "mission: " + id + "\nround: 1\nauthor: bwk\nverdict: pass\nconfidence: 0.9\n" +
		"files_changed: []\nevidence:\n  - name: check\n    status: pass\nprose: done\n"
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	_, stderr, err := execRun(t, "mission", "result", id, "--file", path)
	require.NoError(t, err, stderr)
}

// closeMission closes the mission with its own extra arguments and returns
// what it printed and its error.
func closeMission(t *testing.T, id string, extra ...string) (string, string, error) {
	t.Helper()
	return execRunCapturingStderr(t, append([]string{"mission", "close", id}, extra...)...)
}

func missionStatus(t *testing.T, id string) string {
	t.Helper()
	c, err := missionStore().Load(id)
	require.NoError(t, err)
	return c.Status
}

func publishRun(t *testing.T, run, base string) provenance.Receipt {
	t.Helper()
	stdout, stderr, err := execRunCapturingStderr(t, "pipeline", "publish", run, "--base", base, "--json")
	require.NoError(t, err, "%s%s", stdout, stderr)
	var out struct {
		Receipt provenance.Receipt `json:"receipt"`
		Open    []string           `json:"missions_open"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &out), stdout)
	return out.Receipt
}

// pipeline publish takes no list of ids: it publishes each ended mission of the
// run, the ones outside its stages included, with the run record.
func TestPipelinePublish_PublishesEveryEndedMissionOfTheRun(t *testing.T) {
	stages := gitStageRepo(t)
	base := gitOut(t, "rev-parse", "HEAD")
	gitOut(t, "switch", "-c", "feat/x")
	submitResult(t, stages["open"])
	_, stderr, err := closeMission(t, stages["open"])
	require.NoError(t, err, stderr)
	nextStage(t, "gs-1", stages)

	_, stderr, err = execRun(t, "mission", "dispatch", "--pipeline", "gs-1", "--worker", "bwk",
		"--evaluator", "djb", "--write-set", "extra.txt", "--criteria", "done")
	require.NoError(t, err, stderr)
	wd, err := os.Getwd()
	require.NoError(t, err)
	ids, _, err := mission.RunMissionIDs(wd, "gs-1")
	require.NoError(t, err)
	extra := ids[len(ids)-1]
	_, stderr, err = execRun(t, "mission", "abandon", extra, "--reason", "not needed")
	require.NoError(t, err, stderr)

	receipt := publishRun(t, "gs-1", base)
	manifest, err := provenance.Repository{Root: ".", Env: os.Environ()}.LoadManifest(t.Context(), ":", receipt.Manifest)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{stages["open"], extra}, manifest.Missions)
	assert.Contains(t, gitOut(t, "ls-files", ".punt-labs/ethos/runs"), "gs-1.yaml")

	stdout, stderr, err := execRunCapturingStderr(t, "pipeline", "publish", "gs-1", "--base", base)
	require.NoError(t, err, stderr)
	assert.Contains(t, stdout, "Still open, not published: ")
	assert.Contains(t, stdout, stages["implement"])
}

// A second publication of the same run, after the first was committed and the
// run record changed, still gives a head that provenance message accepts.
func TestPipelinePublish_AgainAfterAnEarlierPublication(t *testing.T) {
	stages := gitStageRepo(t)
	base := gitOut(t, "rev-parse", "HEAD")
	gitOut(t, "update-ref", "refs/remotes/origin/main", base)
	gitOut(t, "switch", "-c", "feat/x")
	submitResult(t, stages["open"])
	_, stderr, err := closeMission(t, stages["open"])
	require.NoError(t, err, stderr)
	first := publishRun(t, "gs-1", "origin/main")
	gitOut(t, "commit", "-m", "publication 1")

	nextStage(t, "gs-1", stages)
	submitResult(t, stages["implement"])
	_, stderr, err = closeMission(t, stages["implement"])
	require.NoError(t, err, stderr)
	// The pr stage records its pull request on the run record.
	fakeHost(t, "gh", "https://github.com/o/r.git", `[{"number":7,"state":"OPEN"}]`)
	gitOut(t, "update-ref", "refs/remotes/origin/main", base)
	nextStage(t, "gs-1", stages)
	submitResult(t, stages["pr"])
	closePasses(t, stages["pr"])
	require.Equal(t, 7, readRunRecord(t, "gs-1").PullRequest)

	second := publishRun(t, "gs-1", "origin/main")
	assert.NotEqual(t, first.Manifest, second.Manifest)
	gitOut(t, "commit", "-m", "publication 2")
	stdout, stderr, err := execRunCapturingStderr(t, "provenance", "message", "HEAD", "--json")
	require.NoError(t, err, stderr)
	assert.Contains(t, stdout, second.Manifest)
}

func TestPipelinePublish_NothingEnded(t *testing.T) {
	gitStageRepo(t)
	_, stderr, err := execRunCapturingStderr(t, "pipeline", "publish", "gs-1", "--base", "HEAD")
	require.Error(t, err, stderr)
	assert.Contains(t, err.Error(), "no ended mission")
}

// closeIsRefused closes the mission, wants a refusal that says each of want,
// and wants the mission left open.
func closeIsRefused(t *testing.T, id string, want ...string) {
	t.Helper()
	_, _, err := closeMission(t, id)
	require.Error(t, err)
	for _, w := range want {
		assert.Contains(t, err.Error(), w)
	}
	assert.Equal(t, mission.StatusOpen, missionStatus(t, id))
}

func closePasses(t *testing.T, id string) string {
	t.Helper()
	_, stderr, err := closeMission(t, id)
	require.NoError(t, err, stderr)
	assert.Equal(t, mission.StatusClosed, missionStatus(t, id))
	return stderr
}

func TestGitStageOpen_RefusesTheDefaultBranchAndADetachedHead(t *testing.T) {
	stages := gitStageRepo(t)
	submitResult(t, stages["open"])
	closeIsRefused(t, stages["open"], "main, the default branch", "git switch -c <branch>")
	gitOut(t, "switch", "--detach")
	closeIsRefused(t, stages["open"], "no branch is checked out", "git switch -c <branch>")
}

func TestGitStageOpen_RecordsTheBranch(t *testing.T) {
	stages := gitStageRepo(t)
	submitResult(t, stages["open"])
	gitOut(t, "switch", "-c", "feat/x")
	closePasses(t, stages["open"])
	assert.Equal(t, "feat/x", readRunRecord(t, "gs-1").Branch)
}

func TestGitStageOpen_InALinkedWorktreeAndAShallowRepository(t *testing.T) {
	stages := gitStageRepo(t)
	submitResult(t, stages["open"])
	main, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(".git", "shallow"), []byte(gitOut(t, "rev-parse", "HEAD")+"\n"), 0o600))
	require.Equal(t, "true", gitOut(t, "rev-parse", "--is-shallow-repository"))
	linked := filepath.Join(t.TempDir(), "linked")
	gitOut(t, "worktree", "add", "-b", "feat/linked", linked)
	t.Chdir(linked)
	closePasses(t, stages["open"])
	t.Chdir(main)
	assert.Equal(t, "feat/linked", readRunRecord(t, "gs-1").Branch)
}

// Only a pass on a git stage of a run with a record is checked.
func TestGitStageOpen_OtherClosesAreNotChecked(t *testing.T) {
	t.Run("failed", func(t *testing.T) {
		stages := gitStageRepo(t)
		submitResult(t, stages["open"])
		_, stderr, err := closeMission(t, stages["open"], "--status", "failed")
		require.NoError(t, err, stderr)
		assert.Equal(t, mission.StatusFailed, missionStatus(t, stages["open"]))
	})
	t.Run("no run record", func(t *testing.T) {
		stages := gitStageRepo(t)
		submitResult(t, stages["open"])
		require.NoError(t, os.Remove(filepath.Join(".punt-labs", "ethos", "runs", "gs-1.yaml")))
		closePasses(t, stages["open"])
	})
}

// fakeHost gives the repository an origin at url and puts a stand-in for the
// hosting CLI name first on PATH. It answers each call with answer and returns
// the file that lists the calls. An answer of "fail" makes it exit 1.
func fakeHost(t *testing.T, name, url, answer string) string {
	t.Helper()
	gitOut(t, "remote", "add", "origin", url)
	dir := t.TempDir()
	log := filepath.Join(dir, "calls")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "answer"), []byte(answer), 0o600))
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >>'" + log + "'\n" +
		"read -r first <'" + filepath.Join(dir, "answer") + "'\n" +
		"case $first in fail) echo 'no credentials' >&2; exit 1;; hang) exec sleep 60;; esac\n" +
		"cat '" + filepath.Join(dir, "answer") + "'\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(script), 0o700))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return log
}

// toPRStage passes the open and implement stages on branch feat/x and submits
// the pr stage's result.
func toPRStage(t *testing.T) map[string]string {
	t.Helper()
	stages := gitStageRepo(t)
	gitOut(t, "switch", "-c", "feat/x")
	submitResult(t, stages["open"])
	closePasses(t, stages["open"])
	nextStage(t, "gs-1", stages)
	submitResult(t, stages["implement"])
	closePasses(t, stages["implement"])
	nextStage(t, "gs-1", stages)
	submitResult(t, stages["pr"])
	return stages
}

func TestGitStagePR_RecordsThePullRequestAndStatusShowsIt(t *testing.T) {
	for _, tc := range []struct{ cli, url, answer, call string }{
		{"gh", "https://github.com/o/r.git", `[{"number":7,"state":"OPEN"}]`, "pr list --head feat/x --state all"},
		{"glab", "git@gitlab.example.com:o/r.git", `[{"iid":7,"state":"opened"}]`, "mr list --source-branch feat/x --all"},
	} {
		t.Run(tc.cli, func(t *testing.T) {
			stages := toPRStage(t)
			calls := fakeHost(t, tc.cli, tc.url, tc.answer)
			// The recorded branch is enough on a detached HEAD.
			gitOut(t, "switch", "--detach")
			closePasses(t, stages["pr"])
			assert.Equal(t, 7, readRunRecord(t, "gs-1").PullRequest)
			data, err := os.ReadFile(calls)
			require.NoError(t, err)
			assert.Contains(t, string(data), tc.call)

			stdout, stderr, err := execRun(t, "pipeline", "status", "gs-1")
			require.NoError(t, err, stderr)
			assert.Regexp(t, `(?m)^pr\s.*#7\b`, stdout)
		})
	}
}

func TestGitStagePR_RefusesWhenThereIsNoPullRequest(t *testing.T) {
	for name, answer := range map[string]string{"none": `[]`, "closed unmerged": `[{"number":3,"state":"CLOSED"}]`} {
		t.Run(name, func(t *testing.T) {
			stages := toPRStage(t)
			fakeHost(t, "gh", "https://github.com/o/r.git", answer)
			closeIsRefused(t, stages["pr"], "no pull request", "feat/x", "gh pr create --head feat/x")
			assert.Zero(t, readRunRecord(t, "gs-1").PullRequest)
		})
	}
}

// With no hosting CLI that can answer, the close passes and says so.
func TestGitStagePR_PassesOnTheLeadersEvidence(t *testing.T) {
	t.Run("no remote", func(t *testing.T) {
		stages := toPRStage(t)
		assert.Contains(t, closePasses(t, stages["pr"]), "pull request is not checked")
	})
	t.Run("the CLI fails", func(t *testing.T) {
		stages := toPRStage(t)
		fakeHost(t, "gh", "https://github.com/o/r.git", "fail")
		said := closePasses(t, stages["pr"])
		assert.Contains(t, said, "gh could not answer")
		assert.Contains(t, said, "no credentials")
	})
	t.Run("the CLI hangs", func(t *testing.T) {
		stages := toPRStage(t)
		fakeHost(t, "gh", "https://github.com/o/r.git", "hang")
		prev := mission.SetHostTimeout(200 * time.Millisecond)
		t.Cleanup(func() { mission.SetHostTimeout(prev) })
		assert.Contains(t, closePasses(t, stages["pr"]), "gh could not answer")
	})
}

// toLandStage passes the stages before land on branch feat/x, publishes the run
// and commits it, and submits the land stage's result. It returns the message
// a squash merge of the branch takes.
func toLandStage(t *testing.T) (map[string]string, string) {
	t.Helper()
	stages := toPRStage(t)
	require.NoError(t, os.WriteFile("source.txt", []byte("changed\n"), 0o600))
	gitOut(t, "commit", "-m", "change", "source.txt")
	closePasses(t, stages["pr"])
	nextStage(t, "gs-1", stages)
	publishRun(t, "gs-1", "main")
	gitOut(t, "commit", "-m", "publication")
	stdout, stderr, err := execRunCapturingStderr(t, "provenance", "message", "HEAD", "--json")
	require.NoError(t, err, stderr)
	var message struct {
		Body string `json:"body"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &message))
	submitResult(t, stages["land"])
	return stages, message.Body
}

// squashMerge lands feat/x on main with the given message, in a worktree of
// its own as a hosting service would, and returns the merge commit.
func squashMerge(t *testing.T, message string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "main")
	gitOut(t, "worktree", "add", dir, "main")
	gitOut(t, "-C", dir, "merge", "--squash", "feat/x")
	gitOut(t, "-C", dir, "commit", "-m", message)
	return gitOut(t, "rev-parse", "main")
}

// Without a hosting service the merge is found in the history of the default
// branch. The land stage's own record is not in the merge and is not asked for.
func TestGitStageLand_PassesAfterAMergeWithItsManifest(t *testing.T) {
	stages, body := toLandStage(t)
	closeIsRefused(t, stages["land"], "no commit on main brought")
	squashMerge(t, "feat: change (#7)\n\n"+body)
	gitOut(t, "switch", "--detach")
	closePasses(t, stages["land"])
}

func TestGitStageLand_RefusesAMergeWithoutAManifest(t *testing.T) {
	stages, _ := toLandStage(t)
	sha := squashMerge(t, "feat: change (#7)\n\nMission: "+stages["implement"])
	closeIsRefused(t, stages["land"], "no verified provenance manifest", "ethos provenance verify "+sha)
}

func TestGitStageLand_AsksTheHostingService(t *testing.T) {
	merged := func(sha string) string {
		return `[{"number":7,"state":"MERGED","mergeCommit":{"oid":"` + sha + `"}}]`
	}
	for _, tc := range []struct {
		name   string
		merge  bool
		answer func(sha string) string
		want   []string // nil: the close passes
	}{
		{name: "merged", merge: true, answer: merged},
		{name: "not merged", answer: func(string) string { return `[{"number":7,"state":"OPEN"}]` },
			want: []string{"pull request #7 is not merged", "gh pr merge 7 --squash"}},
		{name: "merged and not fetched", answer: func(string) string { return merged(strings.Repeat("a", 40)) },
			want: []string{"no commit on main brought"}},
		// The history names the merge, so the host's answer is not needed.
		{name: "the CLI fails", merge: true, answer: func(string) string { return "fail" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stages, body := toLandStage(t)
			var sha string
			if tc.merge {
				sha = squashMerge(t, "feat: change (#7)\n\n"+body)
			}
			fakeHost(t, "gh", "https://github.com/o/r.git", tc.answer(sha))
			if tc.want != nil {
				closeIsRefused(t, stages["land"], tc.want...)
				return
			}
			closePasses(t, stages["land"])
		})
	}
}

// A shallow history that does not show the merge cannot answer.
func TestGitStageLand_ShallowRepository(t *testing.T) {
	stages, _ := toLandStage(t)
	require.NoError(t, os.WriteFile(filepath.Join(".git", "shallow"), []byte(gitOut(t, "rev-parse", "main")+"\n"), 0o600))
	assert.Contains(t, closePasses(t, stages["land"]), "shallow")
}

// startSecondRun starts run gs-2 beside gs-1 and passes the stages before land.
func startSecondRun(t *testing.T) map[string]string {
	t.Helper()
	_, stderr, err := execRun(t, "pipeline", "start", "gs", "--id", "gs-2",
		"--leader", "claude", "--worker", "bwk", "--evaluator", "djb", "--var", "target=other.txt")
	require.NoError(t, err, stderr)
	stages := stageMissions(t, "gs-2")
	for _, name := range []string{"open", "implement", "pr"} {
		submitResult(t, stages[name])
		closePasses(t, stages[name])
		nextStage(t, "gs-2", stages)
	}
	submitResult(t, stages["land"])
	return stages
}

// Another run's merge never passes land, whether the branch name is reused
// after that merge or two runs share the branch and one of them published.
func TestGitStageLand_RefusesAnotherRunsMerge(t *testing.T) {
	for _, when := range []string{"started after the merge", "started before the merge"} {
		t.Run(when, func(t *testing.T) {
			_, body := toLandStage(t)
			var two map[string]string
			if when == "started before the merge" {
				two = startSecondRun(t)
			}
			sha := squashMerge(t, "feat: change (#7)\n\n"+body)
			if two == nil {
				two = startSecondRun(t)
			}
			fakeHost(t, "gh", "https://github.com/o/r.git",
				`[{"number":7,"state":"MERGED","mergeCommit":{"oid":"`+sha+`"}}]`)
			closeIsRefused(t, two["land"], "no commit on main brought a mission of this run")
		})
	}
}

// GitLab lands a squash commit, which holds the message, and a merge commit
// around it. The commit that names the manifest is the one to verify.
func TestGitStageLand_SquashCommitInsideAMergeCommit(t *testing.T) {
	stages, body := toLandStage(t)
	dir := filepath.Join(t.TempDir(), "main")
	gitOut(t, "worktree", "add", dir, "main")
	gitOut(t, "-C", dir, "switch", "-c", "squash")
	gitOut(t, "-C", dir, "merge", "--squash", "feat/x")
	gitOut(t, "-C", dir, "commit", "-m", "feat: change\n\n"+body)
	squash := gitOut(t, "-C", dir, "rev-parse", "HEAD")
	gitOut(t, "-C", dir, "switch", "main")
	gitOut(t, "-C", dir, "merge", "--no-ff", "-m", "Merge branch 'feat/x' into 'main'", "squash")
	merge := gitOut(t, "-C", dir, "rev-parse", "HEAD")
	fakeHost(t, "glab", "git@gitlab.example.com:o/r.git",
		`[{"iid":7,"state":"merged","merge_commit_sha":"`+merge+`","squash_commit_sha":"`+squash+`"}]`)
	closePasses(t, stages["land"])
}

// forgetProvenance removes every manifest from main, as in a repository that
// has never published.
func forgetProvenance(t *testing.T) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "forget")
	gitOut(t, "worktree", "add", dir, "main")
	gitOut(t, "-C", dir, "rm", "-q", earlierManifest)
	gitOut(t, "-C", dir, "commit", "-m", "no provenance")
	gitOut(t, "worktree", "remove", dir)
}

func TestGitStageLand_RepositoryThatDoesNotPublish(t *testing.T) {
	// land passes the stages before land, lands them or not without a
	// manifest, and submits the land stage's result.
	land := func(t *testing.T, merge bool) map[string]string {
		stages := toPRStage(t)
		require.NoError(t, os.WriteFile("source.txt", []byte("changed\n"), 0o600))
		gitOut(t, "commit", "-m", "change", "source.txt")
		closePasses(t, stages["pr"])
		nextStage(t, "gs-1", stages)
		forgetProvenance(t)
		if merge {
			squashMerge(t, "feat: change (#7)\n\nMission: "+stages["implement"])
		}
		submitResult(t, stages["land"])
		return stages
	}
	t.Run("a mission line on main", func(t *testing.T) {
		said := closePasses(t, land(t, true)["land"])
		assert.Contains(t, said, "provenance is not checked")
		assert.Contains(t, said, "merge is not checked", "without manifests only the host is asked")
	})
	t.Run("no merge found and no host", func(t *testing.T) {
		said := closePasses(t, land(t, false)["land"])
		assert.Contains(t, said, "there is no origin remote, so the merge is not checked")
		assert.Contains(t, said, "provenance is not checked")
	})
	t.Run("host says merged", func(t *testing.T) {
		stages := land(t, false)
		fakeHost(t, "gh", "https://github.com/o/r.git", `[{"number":7,"state":"MERGED","mergedAt":"2999-01-01T00:00:00Z"}]`)
		assert.Contains(t, closePasses(t, stages["land"]), "provenance is not checked")
	})
	t.Run("host says open", func(t *testing.T) {
		stages := land(t, false)
		fakeHost(t, "gh", "https://github.com/o/r.git", `[{"number":7,"state":"OPEN"}]`)
		closeIsRefused(t, stages["land"], "pull request #7 is not merged")
	})
	t.Run("host has none", func(t *testing.T) {
		stages := land(t, false)
		fakeHost(t, "gh", "https://github.com/o/r.git", `[]`)
		closeIsRefused(t, stages["land"], "no pull request for branch feat/x is merged")
	})
}

// A refusal that no action can lift does not ask for another close, and only a
// remote default branch is fetched.
func TestGitStageLand_RefusalWording(t *testing.T) {
	t.Run("no manifest in the merge", func(t *testing.T) {
		stages, _ := toLandStage(t)
		squashMerge(t, "feat: change (#7)\n\nMission: "+stages["implement"])
		_, _, err := closeMission(t, stages["land"])
		require.Error(t, err)
		assert.Contains(t, err.Error(), "close with --status escalated")
		assert.NotContains(t, err.Error(), "then close again")
	})
	t.Run("local default branch", func(t *testing.T) {
		stages, _ := toLandStage(t)
		_, _, err := closeMission(t, stages["land"])
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "git fetch")
		assert.Contains(t, err.Error(), "then close again")
	})
	t.Run("remote default branch", func(t *testing.T) {
		stages, _ := toLandStage(t)
		gitOut(t, "update-ref", "refs/remotes/origin/main", "main")
		closeIsRefused(t, stages["land"], "no commit on origin/main brought", "git fetch origin", "then close again")
	})
}

// A branch name used again, or by a stranger's fork, does not bring an old or
// a foreign pull request with it.
func TestGitStagePR_IgnoresOtherPullRequests(t *testing.T) {
	for name, tc := range map[string]struct{ cli, url, answer string }{
		"gh merged before the run":   {"gh", "https://github.com/o/r.git", `[{"number":3,"state":"MERGED","mergedAt":"2000-01-01T00:00:00Z"}]`},
		"gh from a fork":             {"gh", "https://github.com/o/r.git", `[{"number":3,"state":"OPEN","isCrossRepository":true}]`},
		"glab merged before the run": {"glab", "git@gitlab.example.com:o/r.git", `[{"iid":3,"state":"merged","merged_at":"2000-01-01T00:00:00.000Z"}]`},
		"glab from a fork":           {"glab", "git@gitlab.example.com:o/r.git", `[{"iid":3,"state":"opened","source_project_id":2,"target_project_id":1,"web_url":"https://gitlab.example.com/o/r/-/merge_requests/3"}]`},
	} {
		t.Run(name, func(t *testing.T) {
			stages := toPRStage(t)
			calls := fakeHost(t, tc.cli, tc.url, tc.answer)
			closeIsRefused(t, stages["pr"], "no pull request is open or merged for branch feat/x")
			if tc.cli == "gh" {
				data, err := os.ReadFile(calls)
				require.NoError(t, err)
				assert.Contains(t, string(data), "--json number,state,mergedAt,isCrossRepository,headRepositoryOwner,baseRefName,mergeCommit")
			}
		})
	}
}

// An answer that is not a list of pull requests is no answer, not "none".
func TestGitStagePR_UnreadableAnswers(t *testing.T) {
	for name, answer := range map[string]string{
		"null":                `null`,
		"no number":           `[{"state":"OPEN"}]`,
		"no state":            `[{"number":7}]`,
		"unknown state":       `[{"number":7,"state":"DRAFTED"}]`,
		"merged with no time": `[{"number":7,"state":"MERGED"}]`,
		"not JSON":            `<html>`,
	} {
		t.Run(name, func(t *testing.T) {
			stages := toPRStage(t)
			fakeHost(t, "gh", "https://github.com/o/r.git", answer)
			assert.Contains(t, closePasses(t, stages["pr"]), "gh could not answer")
			assert.Zero(t, readRunRecord(t, "gs-1").PullRequest)
		})
	}
}

// open recorded a branch the work then left: the checked-out branch with the
// pull request is taken instead.
func TestGitStagePR_TakesTheCheckedOutBranch(t *testing.T) {
	stages := toPRStage(t)
	gitOut(t, "switch", "-c", "feat/right")
	calls := fakeHost(t, "gh", "https://github.com/o/r.git", `[]`)
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >>'" + calls + "'\n" +
		"case \"$*\" in *feat/right*) echo '[{\"number\":9,\"state\":\"OPEN\"}]';; *) echo '[]';; esac\n"
	require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(calls), "gh"), []byte(script), 0o700))

	said := closePasses(t, stages["pr"])
	assert.Contains(t, said, "feat/x has no pull request")
	assert.Contains(t, said, "recorded feat/right")
	r := readRunRecord(t, "gs-1")
	assert.Equal(t, "feat/right", r.Branch)
	assert.Equal(t, 9, r.PullRequest)
}

func TestGitStageOpen_SaysWhatItRecorded(t *testing.T) {
	stages := gitStageRepo(t)
	submitResult(t, stages["open"])
	gitOut(t, "switch", "-c", "feat/x")
	wd, err := os.Getwd()
	require.NoError(t, err)
	assert.Contains(t, closePasses(t, stages["open"]), "recorded branch feat/x, checked out in "+wd)
}

// origin/HEAD can name a branch that is gone, as after the default branch was
// renamed. It does not say which branch is the default one.
func TestGitStageOpen_DanglingOriginHead(t *testing.T) {
	stages := gitStageRepo(t)
	submitResult(t, stages["open"])
	gitOut(t, "update-ref", "refs/remotes/origin/main", "HEAD")
	gitOut(t, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/master")
	closeIsRefused(t, stages["open"], "main, the default branch")
}

func TestGitStageOpen_NoDefaultBranchSaysWhy(t *testing.T) {
	stages := gitStageRepo(t)
	submitResult(t, stages["open"])
	gitOut(t, "switch", "-c", "feat/x")
	gitOut(t, "branch", "-D", "main")
	said := closePasses(t, stages["open"])
	assert.Contains(t, said, "cannot tell which branch is the default one")
	assert.Contains(t, said, "none of origin/HEAD, origin/main")
}

// replaceMission abandons old and dispatches its replacement in run gs-1.
func replaceMission(t *testing.T, old string, extra ...string) string {
	t.Helper()
	_, stderr, err := execRun(t, "mission", "abandon", old, "--reason", "redo")
	require.NoError(t, err, stderr)
	return dispatchReplacement(t, old, extra...)
}

// dispatchReplacement dispatches the replacement of old, which has ended.
func dispatchReplacement(t *testing.T, old string, extra ...string) string {
	t.Helper()
	// Flag values outlive a command on the shared tree.
	clearFlags := func() {
		dispatchReplaces, dispatchType = "", mission.DefaultDispatchType
		missionDispatchCmd.Flags().Lookup("replaces").Changed = false
		missionDispatchCmd.Flags().Lookup("type").Changed = false
	}
	defer clearFlags()
	_, stderr, err := execRun(t, append([]string{"mission", "dispatch", "--pipeline", "gs-1", "--replaces", old,
		"--worker", "bwk", "--evaluator", "djb", "--write-set", "extra.txt", "--criteria", "done"}, extra...)...)
	require.NoError(t, err, stderr)
	wd, err := os.Getwd()
	require.NoError(t, err)
	ids, _, err := mission.RunMissionIDs(wd, "gs-1")
	require.NoError(t, err)
	return ids[len(ids)-1]
}

// A replacement stands in the stage of what it replaces, whatever its type.
func TestGitStage_ReplacementOfAnotherTypeIsChecked(t *testing.T) {
	stages := gitStageRepo(t)
	id := replaceMission(t, stages["open"])
	submitResult(t, id)
	closeIsRefused(t, id, `stage "open"`, "main, the default branch")
}

// Each check that does not run says why.
func TestGitStage_SaysWhyACheckDidNotRun(t *testing.T) {
	gitOnly := func(t *testing.T) string {
		git, err := exec.LookPath("git")
		require.NoError(t, err)
		dir := t.TempDir()
		require.NoError(t, os.Symlink(git, filepath.Join(dir, "git")))
		t.Setenv("PATH", dir)
		return dir
	}
	t.Run("CLI not installed", func(t *testing.T) {
		stages := toPRStage(t)
		gitOut(t, "remote", "add", "origin", "https://github.com/o/r.git")
		gitOnly(t)
		assert.Contains(t, closePasses(t, stages["pr"]), "gh is not installed")
	})
	t.Run("CLI that cannot run", func(t *testing.T) {
		stages := toPRStage(t)
		gitOut(t, "remote", "add", "origin", "https://github.com/o/r.git")
		gh := filepath.Join(gitOnly(t), "gh")
		require.NoError(t, os.WriteFile(gh, []byte("#!/bin/sh\n"), 0o600))
		said := closePasses(t, stages["pr"])
		assert.Contains(t, said, "gh at "+gh+" cannot be run")
		assert.NotContains(t, said, "not installed")
	})
	t.Run("timeout", func(t *testing.T) {
		stages := toPRStage(t)
		fakeHost(t, "gh", "https://github.com/o/r.git", "hang")
		prev := mission.SetHostTimeout(200 * time.Millisecond)
		t.Cleanup(func() { mission.SetHostTimeout(prev) })
		said := closePasses(t, stages["pr"])
		assert.Contains(t, said, "gh did not answer within 200ms")
		assert.NotContains(t, said, "git did not answer")
	})
	t.Run("no run record", func(t *testing.T) {
		stages := gitStageRepo(t)
		submitResult(t, stages["open"])
		require.NoError(t, os.Remove(filepath.Join(".punt-labs", "ethos", "runs", "gs-1.yaml")))
		assert.Contains(t, closePasses(t, stages["open"]), `run "gs-1" has no record`)
	})
	t.Run("on a refusal", func(t *testing.T) {
		stages, _ := toLandStage(t)
		fakeHost(t, "gh", "https://github.com/o/r.git", "fail")
		_, stderr, err := closeMission(t, stages["land"])
		require.Error(t, err)
		assert.Contains(t, stderr, "gh could not answer")
	})
}

func damageRunRecord(t *testing.T, line string) {
	t.Helper()
	path := filepath.Join(".punt-labs", "ethos", "runs", "gs-1.yaml")
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, append(data, []byte(line+"\n")...), 0o600))
}

// A run record that cannot be decoded blocks only the missions of its stages.
func TestGitStage_DamagedRunRecord(t *testing.T) {
	for _, damage := range []string{"unknown_field: 1", "mission_id: ["} {
		t.Run(damage, func(t *testing.T) {
			stages := gitStageRepo(t)
			_, stderr, err := execRun(t, "mission", "dispatch", "--pipeline", "gs-1", "--type", "git", "--worker", "bwk",
				"--evaluator", "djb", "--criteria", "tagged", "--context", "tag it", "--write-set", "zz.txt")
			require.NoError(t, err, stderr)
			wd, err := os.Getwd()
			require.NoError(t, err)
			ids, _, err := mission.RunMissionIDs(wd, "gs-1")
			require.NoError(t, err)
			extra := ids[len(ids)-1]
			submitResult(t, extra)
			submitResult(t, stages["open"])
			damageRunRecord(t, damage)

			assert.Contains(t, closePasses(t, extra), "cannot be decoded")
			closeIsRefused(t, stages["open"], `decoding run "gs-1"`)
		})
	}
}

// A close that fails after the run record was written puts it back.
func TestGitStage_FailedCloseLeavesTheRunRecord(t *testing.T) {
	stages := gitStageRepo(t)
	submitResult(t, stages["open"])
	gitOut(t, "switch", "-c", "feat/x")
	path := filepath.Join(".punt-labs", "ethos", "runs", "gs-1.yaml")
	before, err := os.ReadFile(path)
	require.NoError(t, err)
	logs, err := filepath.Glob(filepath.Join(".punt-labs", "local", "ethos", "missions", stages["open"], "*.jsonl"))
	require.NoError(t, err)
	require.NotEmpty(t, logs)
	for _, l := range logs {
		require.NoError(t, os.Remove(l))
		require.NoError(t, os.Mkdir(l, 0o700))
	}
	closeIsRefused(t, stages["open"], "event append failed")
	after, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, string(before), string(after))
}

// publishedPRStage passes the stages before pr, publishes the run without
// committing, and gives the run a host with one open pull request.
func publishedPRStage(t *testing.T) (map[string]string, string, string) {
	t.Helper()
	stages := toPRStage(t)
	base := gitOut(t, "rev-parse", "main")
	require.NoError(t, os.WriteFile("source.txt", []byte("changed\n"), 0o600))
	gitOut(t, "commit", "-m", "change", "source.txt")
	calls := fakeHost(t, "gh", "https://github.com/o/r.git", `[{"number":7,"state":"OPEN"}]`)
	return stages, base, calls
}

// publishedHead commits the staged publication and checks that the message for
// the squash merge accepts it and names the manifest.
func publishedHead(t *testing.T, manifest string) {
	t.Helper()
	gitOut(t, "commit", "-m", "publication")
	stdout, stderr, err := execRunCapturingStderr(t, "provenance", "message", "HEAD", "--json")
	require.NoError(t, err, stderr)
	assert.Contains(t, stdout, manifest)
	assert.Equal(t, 1, strings.Count(stdout, "Ethos-Provenance: "), stdout)
}

// The record changes between two publications and nothing is committed: the
// second one replaces the first.
func TestPipelinePublish_AgainWithoutACommit(t *testing.T) {
	stages, base, _ := publishedPRStage(t)
	first := publishRun(t, "gs-1", base)
	closePasses(t, stages["pr"])
	second := publishRun(t, "gs-1", base)
	assert.NotEqual(t, first.Manifest, second.Manifest)
	assert.NoFileExists(t, first.Manifest)
	publishedHead(t, second.Manifest)
}

// A replaced pr stage passes and publishes over the committed record.
func TestPipelinePublish_ReplacementPRStage(t *testing.T) {
	stages, base, _ := publishedPRStage(t)
	publishRun(t, "gs-1", base)
	gitOut(t, "commit", "-m", "publication 1")
	_, stderr, err := closeMission(t, stages["pr"], "--status", "failed")
	require.NoError(t, err, stderr)
	id := dispatchReplacement(t, stages["pr"], "--type", "git", "--context", "open it")
	submitResult(t, id)
	closePasses(t, id)
	require.Equal(t, 7, readRunRecord(t, "gs-1").PullRequest)

	receipt := publishRun(t, "gs-1", base)
	manifest, err := provenance.Repository{Root: ".", Env: os.Environ()}.LoadManifest(t.Context(), ":", receipt.Manifest)
	require.NoError(t, err)
	assert.Contains(t, manifest.Missions, id)
	assert.Contains(t, manifest.Missions, stages["pr"])
	assert.Contains(t, gitOut(t, "show", ":.punt-labs/ethos/runs/gs-1.yaml"), "pull_request: 7")
	publishedHead(t, receipt.Manifest)
}

// A store that is behind HEAD does not publish its older record over it.
func TestPipelinePublish_OlderRecordThanHead(t *testing.T) {
	stages := gitStageRepo(t)
	base := gitOut(t, "rev-parse", "HEAD")
	path := filepath.Join(".punt-labs", "ethos", "runs", "gs-1.yaml")
	old, err := os.ReadFile(path)
	require.NoError(t, err)
	gitOut(t, "switch", "-c", "feat/x")
	submitResult(t, stages["open"])
	closePasses(t, stages["open"])
	publishRun(t, "gs-1", base)
	gitOut(t, "commit", "-m", "publication")
	require.NoError(t, os.WriteFile(path, old, 0o600))
	_, _, err = execRunCapturingStderr(t, "pipeline", "publish", "gs-1", "--base", base)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "differs from the one HEAD holds")
}

func writeDamagedMission(t *testing.T, id string) {
	t.Helper()
	dir := filepath.Join(".punt-labs", "ethos", "missions", id)
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "contract.yaml"), []byte("mission_id: [\n"), 0o600))
}

// A damaged mission from before the run cannot be one of its missions.
func TestPipelinePublish_UnreadableMissionOlderThanTheRun(t *testing.T) {
	stages := gitStageRepo(t)
	base := gitOut(t, "rev-parse", "HEAD")
	gitOut(t, "switch", "-c", "feat/x")
	submitResult(t, stages["open"])
	closePasses(t, stages["open"])
	writeDamagedMission(t, "m-2020-01-01-001")
	stdout, stderr, err := execRunCapturingStderr(t, "pipeline", "publish", "gs-1", "--base", base)
	require.NoError(t, err, stderr)
	assert.Contains(t, stdout, "Unreadable missions, which may belong to these runs: m-2020-01-01-001")

	writeDamagedMission(t, "m-2999-01-01-001")
	_, _, err = execRunCapturingStderr(t, "pipeline", "publish", "gs-1", "--base", base)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "m-2999-01-01-001")
	assert.NotContains(t, err.Error(), "m-2020-01-01-001")
}

// The merge subject's number is the merge's, not the run's pull request.
func TestPipelineStatus_KeepsTheRecordedPullRequest(t *testing.T) {
	stages, body := toLandStage(t)
	_ = stages
	path := filepath.Join(".punt-labs", "ethos", "runs", "gs-1.yaml")
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, append(data, []byte("pull_request: 7\n")...), 0o600))
	squashMerge(t, "fix: crash on start (#12)\n\n"+body)
	stdout, stderr, err := execRun(t, "pipeline", "status", "gs-1")
	require.NoError(t, err, stderr)
	assert.Regexp(t, `(?m)^pr\s.*#7\b`, stdout)
}

const namesOnlyPipeline = `name: named
description: "stages with the checked names that are not git stages"
stages:
  - name: open
    archetype: implement
    write_set: ["{target}"]
    success_criteria: ["checks pass"]
    context: "implement {target}"
`

// A stage is checked for its type, not for its name alone.
func TestGitStage_OnlyAGitStageIsChecked(t *testing.T) {
	gitStageRepo(t)
	seedPipelineYAML(t, os.Getenv("HOME"), "named", namesOnlyPipeline)
	_, stderr, err := execRun(t, "pipeline", "start", "named", "--id", "named-1",
		"--leader", "claude", "--worker", "bwk", "--evaluator", "djb", "--var", "target=other.txt")
	require.NoError(t, err, stderr)
	id := readRunRecord(t, "named-1").Stages[0].Missions[0]
	submitResult(t, id)
	closePasses(t, id)
}

// A close that carries a verdict other than pass claims no work to check.
func TestGitStage_AFailedVerdictIsNotChecked(t *testing.T) {
	stages := gitStageRepo(t)
	path := filepath.Join(t.TempDir(), "result.yaml")
	require.NoError(t, os.WriteFile(path, []byte("mission: "+stages["open"]+"\nround: 1\nauthor: bwk\n"+
		"verdict: fail\nconfidence: 0.9\nfiles_changed: []\nevidence:\n  - name: check\n    status: fail\nprose: no\n"), 0o600))
	_, stderr, err := execRun(t, "mission", "result", stages["open"], "--file", path)
	require.NoError(t, err, stderr)
	closePasses(t, stages["open"])
}

// Closing an ended mission is refused for that, not for its stage.
func TestGitStage_AnEndedMissionIsNotCheckedAgain(t *testing.T) {
	stages := gitStageRepo(t)
	submitResult(t, stages["open"])
	gitOut(t, "switch", "-c", "feat/x")
	closePasses(t, stages["open"])
	gitOut(t, "switch", "main")
	_, _, err := closeMission(t, stages["open"])
	require.Error(t, err)
	assert.Contains(t, err.Error(), "already in terminal state")
}

// A merge commit's conflict resolution can drop or change what the merged
// commit published, so land also checks the commit that brought it in.
func TestGitStageLand_ChecksTheTreeOfAMergeCommit(t *testing.T) {
	read := func(t *testing.T, path string) []byte {
		t.Helper()
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		return data
	}
	write := func(t *testing.T, path string, data []byte) {
		t.Helper()
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, data, 0o600))
	}
	const summary = ".punt-labs/ethos/missions.jsonl"
	for name, tc := range map[string]struct {
		// resolve changes the merge in dir before it is committed and
		// returns the path a refusal names, or "" for a merge that passes.
		resolve func(t *testing.T, dir, manifest, mission string) string
	}{
		"manifest removed": {func(t *testing.T, dir, manifest, _ string) string {
			gitOut(t, "-C", dir, "rm", "-q", "-f", manifest)
			return manifest
		}},
		"record altered": {func(t *testing.T, dir, _, mission string) string {
			path := ".punt-labs/ethos/missions/" + mission + "/results.yaml"
			write(t, filepath.Join(dir, path), append(read(t, filepath.Join(dir, path)), "# resolved\n"...))
			gitOut(t, "-C", dir, "add", path)
			return path
		}},
		"summary row lost": {func(t *testing.T, dir, _, _ string) string {
			write(t, filepath.Join(dir, summary), nil)
			gitOut(t, "-C", dir, "add", summary)
			return summary
		}},
		"main gained missions": {func(t *testing.T, dir, _, mission string) string {
			rows := read(t, filepath.Join(dir, summary))
			first, _, _ := strings.Cut(string(rows), "\n")
			var row map[string]any
			require.NoError(t, json.Unmarshal([]byte(first), &row))
			other := strings.ReplaceAll(first, row["id"].(string), "m-2000-01-01-001")
			write(t, filepath.Join(dir, summary), append([]byte(other+"\n"), rows...))
			write(t, filepath.Join(dir, ".punt-labs/ethos/missions/m-2000-01-01-001/contract.yaml"), []byte("pipeline: other\n"))
			gitOut(t, "-C", dir, "add", ".punt-labs/ethos")
			return ""
		}},
	} {
		t.Run(name, func(t *testing.T) {
			stages, body := toLandStage(t)
			gitOut(t, "commit", "--amend", "-m", body)
			_, manifest, _ := strings.Cut(body, "Ethos-Provenance: ")
			manifest = strings.TrimSpace(manifest)
			dir := filepath.Join(t.TempDir(), "main")
			gitOut(t, "worktree", "add", dir, "main")
			require.NoError(t, os.WriteFile(filepath.Join(dir, "other.txt"), []byte("main moved\n"), 0o600))
			gitOut(t, "-C", dir, "add", "other.txt")
			gitOut(t, "-C", dir, "commit", "-m", "main moved")
			gitOut(t, "-C", dir, "merge", "--no-ff", "--no-commit", "feat/x")
			path := tc.resolve(t, dir, manifest, stages["implement"])
			gitOut(t, "-C", dir, "commit", "-m", "Merge pull request #7")
			landing := gitOut(t, "rev-parse", "main")
			if path == "" {
				closePasses(t, stages["land"])
				return
			}
			closeIsRefused(t, stages["land"], landing, path, "--status escalated")
		})
	}
}

// A merge commit keeps git's default message, and the publication commit it
// brings changes only records and names nothing in its message.
func TestGitStageLand_FindsAPublicationInsideAMergeCommit(t *testing.T) {
	for name, alreadyThere := range map[string]bool{"with the work": false, "only records": true} {
		t.Run(name, func(t *testing.T) {
			stages, _ := toLandStage(t)
			dir := filepath.Join(t.TempDir(), "main")
			gitOut(t, "worktree", "add", dir, "main")
			if alreadyThere {
				gitOut(t, "-C", dir, "checkout", "feat/x", "--", "source.txt")
				gitOut(t, "-C", dir, "commit", "-m", "the work, by itself")
			}
			gitOut(t, "-C", dir, "merge", "--no-ff", "--no-edit", "feat/x")
			merge := gitOut(t, "rev-parse", "main")

			if alreadyThere {
				closeIsRefused(t, stages["land"], "no commit on main brought a mission of this run")
			} else {
				closePasses(t, stages["land"])
			}

			stdout, stderr, err := execRunCapturingStderr(t, "pipeline", "status", "gs-1", "--json")
			require.NoError(t, err, stderr)
			var status mission.RunStatus
			require.NoError(t, json.Unmarshal([]byte(stdout), &status), stdout)
			i := slices.IndexFunc(status.Stages, func(s mission.StageStatus) bool { return s.Name == "implement" })
			require.GreaterOrEqual(t, i, 0, stdout)
			if alreadyThere {
				assert.Empty(t, status.Stages[i].MergeCommit)
				return
			}
			assert.Equal(t, merge, status.Stages[i].MergeCommit)
		})
	}
}
