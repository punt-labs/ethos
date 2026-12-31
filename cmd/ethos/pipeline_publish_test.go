//go:build !windows

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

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

// gitStageRepo makes a repository on main with one commit and a run "gs-1" of
// the git-stage pipeline. It returns the missions of the run by stage.
func gitStageRepo(t *testing.T) map[string]string {
	t.Helper()
	home := pipelineInProcessEnv(t)
	seedPipelineYAML(t, home, "gs", gitStagePipeline)
	seedArchetypeYAML(t, home, "git", "name: git\ndescription: git\nbudget_default:\n  rounds: 1\n  reflection_after_each: true\nallow_empty_write_set: true\n")
	gitOut(t, "symbolic-ref", "HEAD", "refs/heads/main")
	gitOut(t, "config", "user.name", "Fixture")
	gitOut(t, "config", "user.email", "fixture@example.invalid")
	require.NoError(t, os.WriteFile("source.txt", []byte("base\n"), 0o600))
	gitOut(t, "add", "source.txt", ".punt-labs/ethos.yaml")
	gitOut(t, "commit", "-m", "base")
	_, stderr, err := execRun(t,
		"pipeline", "start", "gs", "--id", "gs-1",
		"--leader", "claude", "--worker", "bwk", "--evaluator", "djb",
		"--var", "target=source.txt")
	require.NoError(t, err, stderr)
	stages := map[string]string{}
	for _, s := range readRunRecord(t, "gs-1").Stages {
		stages[s.Name] = s.Missions[0]
	}
	return stages
}

func readRunRecord(t *testing.T, id string) mission.Run {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(".punt-labs", "ethos", "runs", id+".yaml"))
	require.NoError(t, err)
	var r mission.Run
	require.NoError(t, yaml.Unmarshal(data, &r))
	return r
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
	assert.Contains(t, stdout, stages["land"])
}

// A second publication of the same run, after the first was committed and the
// run record changed, still gives a head that provenance message accepts.
func TestPipelinePublish_AgainAfterAnEarlierPublication(t *testing.T) {
	stages := gitStageRepo(t)
	gitOut(t, "update-ref", "refs/remotes/origin/main", "HEAD")
	gitOut(t, "switch", "-c", "feat/x")
	submitResult(t, stages["open"])
	_, stderr, err := closeMission(t, stages["open"])
	require.NoError(t, err, stderr)
	first := publishRun(t, "gs-1", "origin/main")
	gitOut(t, "commit", "-m", "publication 1")

	submitResult(t, stages["implement"])
	_, stderr, err = closeMission(t, stages["implement"])
	require.NoError(t, err, stderr)
	// The open stage records its branch on the run record.
	record := readRunRecord(t, "gs-1")
	record.Branch = "feat/x"
	data, err := yaml.Marshal(record)
	require.NoError(t, err)
	path := filepath.Join(".punt-labs", "ethos", "runs", "gs-1.yaml")
	require.NoError(t, os.WriteFile(path, data, 0o600))
	// Rewrite it in the form ethos writes records.
	wd, err := os.Getwd()
	require.NoError(t, err)
	stored, err := mission.PublicationRun(wd, "gs-1")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, stored.Data, 0o600))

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
