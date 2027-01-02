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
)

const itemChildPipeline = `name: item-child
description: one piece of work
stages:
  - name: work
    archetype: implement
    budget: {rounds: 1}
    worker: bwk
    evaluator: djb
    write_set: ["{dir}/"]
    success_criteria: ["done"]
`

const itemParentPipeline = `name: item-parent
description: plans, then starts one run for each item
stages:
  - name: plan
    archetype: implement
    budget: {rounds: 1}
    write_set: ["plan.md"]
    success_criteria: ["listed"]
  - name: deliver
    inputs_from: plan
    pipeline: item-child
    description: one item-child run for each item
`

// deliveryRepo starts run d-1 of item-parent with its plan stage passed, and
// writes an items file of two items, whose path it returns.
func deliveryRepo(t *testing.T) string {
	t.Helper()
	home := pipelineInProcessEnv(t)
	seedPipelineYAML(t, home, "item-child", itemChildPipeline)
	seedPipelineYAML(t, home, "item-parent", itemParentPipeline)
	_, stderr, err := execRun(t, "pipeline", "start", "item-parent", "--id", "d-1",
		"--leader", "claude", "--worker", "bwk", "--evaluator", "djb")
	require.NoError(t, err, stderr)
	plan := stageMissions(t, "d-1")["plan"]
	submitResult(t, plan)
	closePasses(t, plan)
	items := filepath.Join(t.TempDir(), "items.yaml")
	require.NoError(t, os.WriteFile(items, []byte("- ticket: PL-1\n  vars: {dir: one}\n"+
		"- ticket: PL-2\n  vars: {dir: two}\n"), 0o600))
	return items
}

func TestPipelineNext_Items(t *testing.T) {
	items := deliveryRepo(t)

	_, _, err := execRun(t, "pipeline", "next", "d-1")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--items <file>")
	assert.Contains(t, err.Error(), "vars:\n    dir: <dir>\n")

	// Each stage of a child has its handles from the items' run, which
	// takes none: the template's roles or handles fill them.
	stdout, stderr, err := execRun(t, "pipeline", "next", "d-1", "--items", items)
	require.NoError(t, err, stderr)
	stages := readRunRecord(t, "d-1").Stages
	require.Len(t, stages[1].Items, 2)
	for _, item := range stages[1].Items {
		assert.Contains(t, stdout, "ethos pipeline next "+item.Run)
		assert.Equal(t, "d-1", readRunRecord(t, item.Run).ParentRun)
	}

	stdout, stderr, err = execRun(t, "pipeline", "status", "d-1")
	require.NoError(t, err, stderr)
	assert.Regexp(t, `(?m)^deliver\s+open\s+\(runs of item-child\)`, stdout)
	assert.Regexp(t, `(?m)^deliver\s+PL-1\s+`+stages[1].Items[0].Run+`\s+open\s+work$`, stdout)

	stdout, stderr, err = execRun(t, "pipeline", "next", "d-1", "--json")
	require.NoError(t, err, stderr)
	var plan struct {
		Missions []any `json:"missions"`
		Children []struct {
			Stage, Ticket, Run string
		} `json:"children"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &plan))
	assert.Empty(t, plan.Missions)
	require.Len(t, plan.Children, 2)
	assert.Equal(t, "PL-1", plan.Children[0].Ticket)
}

func TestPipelineNext_ItemsFileRefused(t *testing.T) {
	items := deliveryRepo(t)
	require.NoError(t, os.WriteFile(items, []byte("- ticket: PL-1\n  worker: x\n"), 0o600))
	for _, tc := range []struct{ file, want string }{
		{items, "field worker not found"},
		{filepath.Join(t.TempDir(), "absent.yaml"), "--items"},
		{"", "--items is empty"},
	} {
		_, _, err := execRun(t, "pipeline", "next", "d-1", "--items", tc.file)
		require.Error(t, err)
		assert.Contains(t, err.Error(), tc.want)
	}
}

// A parent run publishes its own missions and record, with its child runs on
// it, and again after next has written the record since.
func TestPipelinePublish_ARunWithChildRuns(t *testing.T) {
	gitStageRepo(t)
	home := os.Getenv("HOME")
	seedPipelineYAML(t, home, "item-child", itemChildPipeline)
	seedPipelineYAML(t, home, "item-parent", itemParentPipeline)
	base := gitOut(t, "rev-parse", "HEAD")
	gitOut(t, "update-ref", "refs/remotes/origin/main", base)
	gitOut(t, "switch", "-c", "feat/d")
	_, stderr, err := execRun(t, "pipeline", "start", "item-parent", "--id", "d-1",
		"--leader", "claude", "--worker", "bwk", "--evaluator", "djb")
	require.NoError(t, err, stderr)
	plan := stageMissions(t, "d-1")["plan"]
	submitResult(t, plan)
	closePasses(t, plan)
	publishRun(t, "d-1", "origin/main")
	gitOut(t, "commit", "-m", "publication 1")

	items := filepath.Join(t.TempDir(), "items.yaml")
	require.NoError(t, os.WriteFile(items, []byte("- ticket: PL-1\n  vars: {dir: one}\n"), 0o600))
	_, stderr, err = execRun(t, "pipeline", "next", "d-1", "--items", items)
	require.NoError(t, err, stderr)
	child := readRunRecord(t, "d-1").Stages[1].Items[0].Run
	work := stageMissions(t, child)["work"]
	submitResult(t, work)
	closePasses(t, work)

	second := publishRun(t, "d-1", "origin/main")
	gitOut(t, "commit", "-m", "publication 2")
	published := gitOut(t, "ls-files", ".punt-labs/ethos/runs", ".punt-labs/ethos/missions")
	assert.Contains(t, published, "d-1.yaml")
	assert.NotContains(t, published, child+".yaml", "a child publishes itself")
	assert.NotContains(t, published, work)
	stdout, stderr, err := execRunCapturingStderr(t, "provenance", "message", "HEAD", "--json")
	require.NoError(t, err, stderr)
	assert.Contains(t, stdout, second.Manifest)
}

// An item that is not started fails the command after it has said what did
// start.
func TestPipelineNext_AStuckItemExitsWithAnError(t *testing.T) {
	items := deliveryRepo(t)
	require.NoError(t, os.WriteFile(items, []byte("- ticket: PL-1\n  vars: {dir: one}\n"), 0o600))
	_, stderr, err := execRun(t, "pipeline", "next", "d-1", "--items", items)
	require.NoError(t, err, stderr)
	child := readRunRecord(t, "d-1").Stages[1].Items[0].Run

	// Leave PL-1 as a stopped call would, with a mission of no stage.
	runs := filepath.Join(".punt-labs", "ethos", "runs")
	parent, err := os.ReadFile(filepath.Join(runs, "d-1.yaml"))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(runs, "d-1.yaml"),
		[]byte(strings.ReplaceAll(string(parent), "started: true", "started: false")), 0o600))
	require.NoError(t, os.Remove(filepath.Join(runs, child+".yaml")))
	seedPipelineYAML(t, os.Getenv("HOME"), "item-child",
		strings.Replace(itemChildPipeline, `["{dir}/"]`, `["{dir}/new/"]`, 1))

	require.NoError(t, os.WriteFile(items, []byte("- ticket: PL-2\n  vars: {dir: two}\n"), 0o600))
	stdout, _, err := execRun(t, "pipeline", "next", "d-1", "--items", items)
	require.ErrorContains(t, err, "item PL-1")
	assert.ErrorContains(t, err, "matches no stage")
	assert.Contains(t, stdout, "PL-2")
}

// A child run takes no budget, worker or evaluator from its parent's start,
// which says so.
func TestPipelineStart_SaysWhatChildRunsDoNotTake(t *testing.T) {
	home := pipelineInProcessEnv(t)
	seedPipelineYAML(t, home, "item-child", itemChildPipeline)
	seedPipelineYAML(t, home, "item-parent", itemParentPipeline)
	want := `stage "deliver": its child runs of item-child do not take the budget, worker, evaluator given here`
	for _, extra := range [][]string{{"--dry-run"}, nil} {
		args := append([]string{"pipeline", "start", "item-parent", "--leader", "claude",
			"--worker", "bwk", "--evaluator", "djb", "--budget-minutes", "5"}, extra...)
		_, stderr, err := execRunCapturingStderr(t, args...)
		require.NoError(t, err, stderr)
		assert.Contains(t, stderr, want)
		resetPipelineFlags(t)
	}
}

func TestPipelineNext_ItemsNeedAStageWhenSeveralStartPipelines(t *testing.T) {
	home := pipelineInProcessEnv(t)
	seedPipelineYAML(t, home, "item-child", itemChildPipeline)
	seedPipelineYAML(t, home, "item-parent", itemParentPipeline+
		"  - name: accept\n    inputs_from: deliver\n    pipeline: item-child\n")
	_, stderr, err := execRun(t, "pipeline", "start", "item-parent", "--id", "d-1",
		"--leader", "claude", "--worker", "bwk", "--evaluator", "djb")
	require.NoError(t, err, stderr)
	plan := stageMissions(t, "d-1")["plan"]
	submitResult(t, plan)
	closePasses(t, plan)
	items := filepath.Join(t.TempDir(), "items.yaml")
	require.NoError(t, os.WriteFile(items, []byte("[]\n"), 0o600))

	_, _, err = execRun(t, "pipeline", "next", "d-1")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--stage deliver --items <file>")

	_, _, err = execRun(t, "pipeline", "next", "d-1", "--items", items)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "name one with --stage; can take items now: deliver")

	_, stderr, err = execRun(t, "pipeline", "next", "d-1", "--stage", "deliver", "--items", items)
	require.NoError(t, err, stderr)
}
