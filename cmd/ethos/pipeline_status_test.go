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

	"github.com/punt-labs/ethos/v4/internal/testhelpers"
)

// execRun is execPipelineHandler that also resets the flags this file's
// commands add, which resetPipelineFlags does not know.
func execRun(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	pipelineStartParent, pipelineListRuns = "", false
	t.Cleanup(func() { pipelineStartParent, pipelineListRuns = "", false })
	return execPipelineHandler(t, args...)
}

// runStart starts quick-test as run q-1 in a fresh repository and returns the
// HOME directory.
func runStart(t *testing.T) string {
	t.Helper()
	home := pipelineInProcessEnv(t)
	seedPipelineYAML(t, home, "quick-test", quickPipeline)
	_, stderr, err := execRun(t,
		"pipeline", "start", "quick-test", "--id", "q-1",
		"--leader", "claude", "--worker", "bwk", "--evaluator", "djb",
		"--ticket", "PL-1", "--var", "target=internal/foo/")
	require.NoError(t, err, stderr)
	return home
}

func TestPipelineStatus_StartWritesARunRecordAndStatusReadsIt(t *testing.T) {
	runStart(t)

	data, err := os.ReadFile(filepath.Join(".punt-labs", "ethos", "runs", "q-1.yaml"))
	require.NoError(t, err, "start writes one run record")
	assert.Contains(t, string(data), "pipeline: quick-test")
	assert.Contains(t, string(data), "ticket: PL-1")

	stdout, stderr, err := execRun(t, "pipeline", "status", "q-1")
	require.NoError(t, err, stderr)
	assert.Regexp(t, `(?m)^Run:\s+q-1$`, stdout)
	assert.Regexp(t, `(?m)^State:\s+open$`, stdout)
	assert.Regexp(t, `(?m)^Ticket:\s+PL-1$`, stdout)
}

func TestPipelineList_Runs(t *testing.T) {
	runStart(t)

	stdout, stderr, err := execRun(t, "pipeline", "list", "--runs")
	require.NoError(t, err, stderr)
	assert.Regexp(t, `(?m)^RUN\s+PIPELINE\s+STATE\s+TICKET\s+BRANCH$`, stdout)
	assert.Regexp(t, `(?m)^q-1\s+quick-test\s+open\s+PL-1\s+\S+$`, stdout)

	stdout, stderr, err = execRun(t, "pipeline", "list", "--runs", "--json")
	require.NoError(t, err, stderr)
	var rows []struct {
		Run   string `json:"run"`
		State string `json:"state"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &rows))
	require.Len(t, rows, 1)
	assert.Equal(t, "q-1", rows[0].Run)
	assert.Equal(t, "open", rows[0].State)
}

// A run that cannot be read is named and the exit is non-zero; the others are
// still listed.
func TestPipelineList_RunsNamesABrokenRecord(t *testing.T) {
	runStart(t)
	require.NoError(t, os.WriteFile(filepath.Join(".punt-labs", "ethos", "runs", "bad-1.yaml"), []byte("run: [\n"), 0o600))

	stdout, _, err := execRun(t, "pipeline", "list", "--runs")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "bad-1")
	assert.Contains(t, stdout, "q-1")
}

func TestPipelineStatus_RunWithoutARecord(t *testing.T) {
	runStart(t)
	require.NoError(t, os.Remove(filepath.Join(".punt-labs", "ethos", "runs", "q-1.yaml")))

	_, _, err := execRun(t, "pipeline", "status", "q-1")
	require.Error(t, err)
	assert.Contains(t, err.Error(), `run "q-1" has no run record`)
	assert.Contains(t, err.Error(), "ethos mission list --pipeline q-1 --status all")
	_, stderr, err := execRun(t, "mission", "list", "--pipeline", "q-1", "--status", "all")
	require.NoError(t, err, "the command the error names runs: %s", stderr)

	_, _, err = execRun(t, "pipeline", "status", "nosuch")
	require.Error(t, err)
	assert.Contains(t, err.Error(), `no run "nosuch"`)
}

func TestPipelineStart_Parent(t *testing.T) {
	home := runStart(t)
	seedPipelineYAML(t, home, "one-stage", oneStagePipeline)
	start := func(id, parent string, extra ...string) error {
		args := append([]string{"pipeline", "start", "one-stage", "--id", id, "--parent", parent,
			"--leader", "claude", "--worker", "bwk", "--evaluator", "djb",
			"--var", "target=internal/" + id + "/"}, extra...)
		_, _, err := execRun(t, args...)
		return err
	}

	for _, extra := range [][]string{nil, {"--dry-run"}} {
		err := start("q-2", "nosuch", extra...)
		require.Error(t, err)
		assert.Contains(t, err.Error(), `parent run: no run "nosuch"`)
	}
	assert.Len(t, contractDirs(t), 1, "a refused start creates nothing")

	require.NoError(t, start("q-2", "q-1"))
	stdout, stderr, err := execRun(t, "pipeline", "status", "q-2")
	require.NoError(t, err, stderr)
	assert.Regexp(t, `(?m)^Parent run:\s+q-1$`, stdout)
}

const oneStagePipeline = `name: one-stage
description: one stage
stages:
  - name: only
    archetype: implement
    write_set:
      - "{target}"
    success_criteria:
      - done
`

// A clone that was not sent a stage's mission still shows the run.
func TestPipelineStatus_MissionNotInThisCopy(t *testing.T) {
	runStart(t)
	dirs, err := filepath.Glob(filepath.Join(".punt-labs", "ethos", "missions", "m-*"))
	require.NoError(t, err)
	require.Len(t, dirs, 1)
	require.NoError(t, os.RemoveAll(dirs[0]))

	stdout, stderr, err := execRun(t, "pipeline", "status", "q-1")
	require.NoError(t, err, stderr)
	assert.Regexp(t, `(?m)^State:\s+unknown$`, stdout)

	stdout, stderr, err = execRun(t, "pipeline", "list", "--runs")
	require.NoError(t, err, stderr)
	assert.Regexp(t, `(?m)^q-1\s+quick-test\s+unknown\s`, stdout)
}

// execRunCapturingStderr is execRun with what the command writes to the
// process's stderr.
func execRunCapturingStderr(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	f, ferr := os.CreateTemp(t.TempDir(), "stderr")
	require.NoError(t, ferr)
	old := os.Stderr
	os.Stderr = f
	defer func() { os.Stderr = old }()
	stdout, _, err = execRun(t, args...)
	require.NoError(t, f.Close())
	data, rerr := os.ReadFile(f.Name())
	require.NoError(t, rerr)
	return stdout, string(data), err
}

// The list states its doubts about a run, with the run's ID, as status does.
func TestPipelineList_RunsPrintsProblems(t *testing.T) {
	runStart(t)
	dir := filepath.Join(".punt-labs", "ethos", "missions", "m-2020-01-01-001")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "contract.yaml"), []byte("mission_id: [\n"), 0o600))

	_, stderr, err := execRunCapturingStderr(t, "pipeline", "list", "--runs")
	require.NoError(t, err)
	assert.Regexp(t, `(?m)^ethos: pipeline list: run q-1: .*m-2020-01-01-001`, stderr)

	stdout, _, err := execRunCapturingStderr(t, "pipeline", "list", "--runs", "--json")
	require.NoError(t, err)
	assert.Contains(t, stdout, `"problems"`)
}

func TestPipelineStatus_ListsMissionsOutsideTheStages(t *testing.T) {
	runStart(t)
	_, stderr, err := execRun(t, "mission", "dispatch", "--worker", "bwk", "--evaluator", "djb",
		"--write-set", "extra.txt", "--criteria", "done", "--pipeline", "q-1")
	require.NoError(t, err, stderr)

	stdout, stderr, err := execRun(t, "pipeline", "status", "q-1")
	require.NoError(t, err, stderr)
	assert.Regexp(t, `(?m)^Missions outside the stages:\nMISSION\s+STATE\nm-\S+\s+open$`, stdout)
}

// A record the redactor rewrote says so, as the other writers do.
func TestPipelineStart_AnnouncesARedactedRecord(t *testing.T) {
	home := pipelineInProcessEnv(t)
	seedPipelineYAML(t, home, "quick-test", quickPipeline)
	_, stderr, err := execRunCapturingStderr(t,
		"pipeline", "start", "quick-test", "--id", "q-1",
		"--leader", "claude", "--worker", "bwk", "--evaluator", "djb",
		"--var", "target=internal/foo/", "--ticket", "PL-1 sk-ant-api03-abcdefghijklmnopqrstuvwxyz0123456789ABCD")
	require.NoError(t, err, stderr)
	assert.Contains(t, stderr, "mission.Run record")
}

// A value with a line break must not print as a second line of the report.
func TestPipelineStatus_EscapesControlCharacters(t *testing.T) {
	const pipeline = `name: quick-test
description: two stages
stages:
  - name: design
    archetype: implement
    write_set: ["{target}"]
    context: "{note}"
    success_criteria: ["designed"]
`
	home := pipelineInProcessEnv(t)
	seedPipelineYAML(t, home, "quick-test", pipeline)
	out, stderr, err := execRunCapturingStderr(t,
		"pipeline", "start", "quick-test", "--id", "q-1",
		"--leader", "claude", "--worker", "bwk", "--evaluator", "djb",
		"--var", "target=internal/foo/", "--var", "note=line1\nState:     passed", "--var", "typo=x")
	require.NoError(t, err, stderr)
	assert.Contains(t, out, "Created pipeline run q-1:")
	assert.Contains(t, out, "ethos pipeline status q-1")
	assert.Contains(t, stderr, `"typo" is used by no stage`)

	out, stderr, err = execRunCapturingStderr(t, "pipeline", "status", "q-1")
	require.NoError(t, err, stderr)
	assert.NotContains(t, out, "\nState:     passed")
	assert.Contains(t, out, `note="line1\nState:     passed"`)
}

// status prints its problems, on stderr.
func TestPipelineStatus_PrintsProblems(t *testing.T) {
	runStart(t)
	require.NoError(t, os.WriteFile(filepath.Join(".punt-labs", "ethos", "missions.jsonl"),
		[]byte(`{"id":"m-2026-04-07-009","pipeline":"q-1"}`+"\n"), 0o600))
	_, stderr, err := execRunCapturingStderr(t, "pipeline", "status", "q-1")
	require.NoError(t, err, stderr)
	assert.Contains(t, stderr, "ethos: pipeline status: missions.jsonl lists m-2026-04-07-009")
}

func TestPipelineStart_JSONNamesTheRun(t *testing.T) {
	home := pipelineInProcessEnv(t)
	seedPipelineYAML(t, home, "quick-test", quickPipeline)
	out, stderr, err := execRun(t, "pipeline", "start", "quick-test", "--id", "q-1", "--json",
		"--leader", "claude", "--worker", "bwk", "--evaluator", "djb", "--var", "target=internal/foo/")
	require.NoError(t, err, stderr)
	assert.Contains(t, out, `"run": "q-1"`)
	assert.Contains(t, out, `"pipeline": "q-1"`)
}

// Every line of an error carries the command's name.
func TestPipelineList_RunsPrefixesEveryErrorLine(t *testing.T) {
	runStart(t)
	for _, id := range []string{"bad-1", "bad-2"} {
		require.NoError(t, os.WriteFile(filepath.Join(".punt-labs", "ethos", "runs", id+".yaml"), []byte("run: ["), 0o600))
	}
	_, _, err := execRun(t, "pipeline", "list", "--runs")
	require.Error(t, err)
	lines := strings.Split(err.Error(), "\n")
	require.Greater(t, len(lines), 1)
	for _, line := range lines[1:] {
		assert.True(t, strings.HasPrefix(line, "ethos: pipeline list: "), line)
	}
}

// A dry run says what the start will leave out.
func TestPipelineStart_DryRunNamesTheBranchItWillLeaveOut(t *testing.T) {
	home := pipelineInProcessEnv(t)
	seedPipelineYAML(t, home, "quick-test", quickPipeline)
	out, err := testhelpers.GitCommand("checkout", "-q", "-b", "wip-home-bob-src").CombinedOutput()
	require.NoError(t, err, "%s", out)
	_, stderr, err := execRunCapturingStderr(t, "pipeline", "start", "quick-test", "--id", "q-1", "--dry-run",
		"--leader", "claude", "--worker", "bwk", "--evaluator", "djb", "--var", "target=internal/foo/")
	require.NoError(t, err, stderr)
	assert.Contains(t, stderr, "the branch name is left out")
}
