//go:build linux || darwin

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/punt-labs/ethos/v4/internal/identity"
	"github.com/punt-labs/ethos/v4/internal/mission"
	"github.com/punt-labs/ethos/v4/internal/seed/sidecar"
	"github.com/punt-labs/ethos/v4/internal/testhelpers"
	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// seedPipelineYAML writes a pipeline YAML file into the global pipelines
// directory under home. The caller supplies raw YAML content so tests
// control the exact shape.
func seedPipelineYAML(t *testing.T, home, name, content string) {
	t.Helper()
	dir := filepath.Join(home, ".punt-labs", "ethos", "pipelines")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(
		filepath.Join(dir, name+".yaml"),
		[]byte(content), 0o644))
}

// seedArchetypeYAML writes an archetype YAML file into the global
// archetypes directory under home. Like seedPipelineYAML, the caller
// controls content.
func seedArchetypeYAML(t *testing.T, home, name, content string) {
	t.Helper()
	dir := filepath.Join(home, ".punt-labs", "ethos", "archetypes")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(
		filepath.Join(dir, name+".yaml"),
		[]byte(content), 0o644))
}

// pipelineTestEnv creates a temp HOME seeded with:
//   - djb evaluator identity (personality, writing-style, talent)
//   - "implement" and "review" archetypes
//
// Returns the HOME path. Pipeline and archetype YAML files for
// specific tests are seeded by the caller.
func pipelineTestEnv(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	root := filepath.Join(home, ".punt-labs", "ethos")
	seedEvaluator(t, root) // djb identity + implement archetype
	seedArchetypeYAML(t, home, "review", `name: review
description: test review archetype
budget_default:
  rounds: 1
  reflection_after_each: true
`)
	return home
}

// isolatedRepo is an empty git repository for a CLI subprocess to run in, so
// it never resolves the repository the tests themselves run inside (whose
// real mission store would otherwise decide what the command sees).
func isolatedRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, exec.Command("git", "-C", dir, "init", "-q").Run())
	return dir
}

// pipelineInProcessEnv sets HOME to a temp directory seeded with the
// djb evaluator, archetypes, and a git-initialized repo with
// ethos.yaml. It resets all pipeline and mission flag state so tests
// don't leak into each other. Returns the HOME path.
func pipelineInProcessEnv(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	root := filepath.Join(home, ".punt-labs", "ethos")
	seedEvaluator(t, root)
	seedArchetypeYAML(t, home, "review", "name: review\ndescription: test review archetype\nbudget_default:\n  rounds: 1\n  reflection_after_each: true\n")

	// Create repo with ethos.yaml and git init.
	repo := filepath.Join(home, "repo")
	require.NoError(t, os.MkdirAll(filepath.Join(repo, ".punt-labs"), 0o755))
	require.NoError(t, os.WriteFile(
		filepath.Join(repo, ".punt-labs", "ethos.yaml"),
		[]byte("agent: claude\n"), 0o644))
	cmd := testhelpers.GitCommand("init", repo)
	cmd.Env = []string{
		"HOME=" + home,
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_SYSTEM=/dev/null",
		"PATH=" + os.Getenv("PATH"),
	}
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git init: %s", out)

	t.Setenv("HOME", home)
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_SYSTEM", "/dev/null")
	t.Chdir(repo)

	resetPipelineFlags(t)
	return home
}

// resetPipelineFlags zeroes all package-level flag state that pipeline
// and mission commands bind via cobra. Without this, a --json or
// --dry-run from one test leaks into the next.
func resetPipelineFlags(t *testing.T) {
	t.Helper()
	// cobra keeps Changed across executions in one process.
	pipelineStartCmd.Flags().VisitAll(func(f *pflag.Flag) { f.Changed = false })
	jsonOutput = false
	pipelineStartVars = nil
	pipelineStartLeader = ""
	pipelineStartEvaluator = ""
	pipelineStartWorker = ""
	pipelineStartID = ""
	pipelineStartDryRun = false
	pipelineStartStageWorkers = nil
	pipelineStartStageEvaluators = nil
	pipelineStartContext = ""
	pipelineStartTicket = ""
	pipelineStartBudgetMinutes = 0
	missionListStatus = "open"
	missionListPipeline = ""
	missionCreateFile = ""
	missionCloseStatus = mission.StatusClosed
	missionResultFile = ""
	missionResultVerify = false
	missionResultBase = "main"
	missionExportDir = ""
	t.Cleanup(func() {
		pipelineStartStageWorkers = nil
		pipelineStartStageEvaluators = nil
		pipelineStartContext = ""
		pipelineStartTicket = ""
		pipelineStartBudgetMinutes = 0
		jsonOutput = false
		pipelineStartVars = nil
		pipelineStartLeader = ""
		pipelineStartEvaluator = ""
		pipelineStartWorker = ""
		pipelineStartID = ""
		pipelineStartDryRun = false
		missionListStatus = "open"
		missionListPipeline = ""
		missionCreateFile = ""
		missionCloseStatus = mission.StatusClosed
		missionResultFile = ""
		missionResultVerify = false
		missionResultBase = "main"
		missionExportDir = ""
	})
}

// execPipelineHandler runs a cobra command in-process, capturing
// os.Stdout (which pipeline handlers write to directly via
// fmt.Println and printJSON) as well as rootCmd.SetErr. Returns
// captured stdout, the cobra error message (if any), and the error.
func execPipelineHandler(t *testing.T, args ...string) (stdout string, errMsg string, err error) {
	t.Helper()
	resetPipelineFlags(t)

	// Capture os.Stdout — pipeline handlers write there directly.
	oldStdout := os.Stdout
	pr, pw, pipeErr := os.Pipe()
	require.NoError(t, pipeErr)
	os.Stdout = pw

	var errBuf bytes.Buffer
	rootCmd.SetErr(&errBuf)
	rootCmd.SetArgs(args)
	defer func() {
		os.Stdout = oldStdout
		rootCmd.SetOut(nil)
		rootCmd.SetErr(nil)
		rootCmd.SetArgs(nil)
	}()

	err = rootCmd.Execute()

	require.NoError(t, pw.Close())
	var outBuf bytes.Buffer
	_, copyErr := io.Copy(&outBuf, pr)
	require.NoError(t, copyErr)
	require.NoError(t, pr.Close())

	return outBuf.String(), errBuf.String(), err
}

// =====================================================================
// In-process handler tests — visible to go test -coverprofile
// =====================================================================

// --- pipeline list (in-process) ---

func TestPipelineHandler_List(t *testing.T) {
	home := pipelineInProcessEnv(t)
	seedPipelineYAML(t, home, "quick-test", quickPipeline)
	seedPipelineYAML(t, home, "docs-test", docsPipeline)

	stdout, _, err := execPipelineHandler(t, "pipeline", "list")
	require.NoError(t, err)
	assert.Contains(t, stdout, "quick-test")
	assert.Contains(t, stdout, "docs-test")
}

func TestPipelineHandler_ListJSON(t *testing.T) {
	home := pipelineInProcessEnv(t)
	seedPipelineYAML(t, home, "quick-test", quickPipeline)
	seedPipelineYAML(t, home, "docs-test", docsPipeline)

	stdout, _, err := execPipelineHandler(t, "pipeline", "list", "--json")
	require.NoError(t, err)

	var entries []struct {
		Name   string `json:"name"`
		Stages int    `json:"stages"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &entries))
	assert.Len(t, entries, 14, "the two seeded and the twelve built-in")

	names := map[string]int{}
	for _, e := range entries {
		names[e.Name] = e.Stages
	}
	assert.Equal(t, 2, names["quick-test"])
	assert.Equal(t, 1, names["docs-test"])
}

func TestPipelineHandler_ListNamesAnUnreadableTemplate(t *testing.T) {
	home := pipelineInProcessEnv(t)
	seedPipelineYAML(t, home, "quick-test", quickPipeline)
	seedPipelineYAML(t, home, "broken", "name: broken\nstages: [x: y\n")

	stdout, _, err := execPipelineHandler(t, "pipeline", "list")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "broken.yaml")
	assert.Contains(t, stdout, "quick-test", "the templates that load are still printed")
}

// --- pipeline pick (in-process) ---

func TestPipelineHandler_Pick(t *testing.T) {
	_ = pipelineInProcessEnv(t)

	stdout, _, err := execPipelineHandler(t, "pipeline", "pick")
	require.NoError(t, err)
	assert.Contains(t, stdout, "SITUATION")
	assert.Contains(t, stdout, "PIPELINE")
	assert.Contains(t, stdout, "A bug whose cause is unknown")
	assert.Contains(t, stdout, "diagnose")
}

func TestPipelineHandler_PickJSON(t *testing.T) {
	_ = pipelineInProcessEnv(t)

	stdout, _, err := execPipelineHandler(t, "pipeline", "pick", "--json")
	require.NoError(t, err)

	var rows []struct {
		When     string `json:"when"`
		Pipeline string `json:"pipeline"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &rows))
	assert.Len(t, rows, 12, "one row per built-in template")
	for _, r := range rows {
		assert.NotEmpty(t, r.When, "pipeline %q has no situation", r.Pipeline)
	}
}

func TestPipelineHandler_PickRefusesAnUnreadableTemplate(t *testing.T) {
	home := pipelineInProcessEnv(t)
	seedPipelineYAML(t, home, "broken", "name: broken\nstages: [x: y\n")

	stdout, _, err := execPipelineHandler(t, "pipeline", "pick")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "pipeline pick")
	assert.Contains(t, err.Error(), "broken.yaml")
	assert.Empty(t, stdout, "a table without the broken template would be incomplete")
}

// --- pipeline show (in-process) ---

func TestPipelineHandler_Show(t *testing.T) {
	home := pipelineInProcessEnv(t)
	seedPipelineYAML(t, home, "quick-test", quickPipeline)

	stdout, _, err := execPipelineHandler(t, "pipeline", "show", "quick-test")
	require.NoError(t, err)
	assert.Contains(t, stdout, "implement")
	assert.Contains(t, stdout, "review")
	assert.Contains(t, stdout, "Quick test pipeline")
}

func TestPipelineHandler_ShowNotFound(t *testing.T) {
	_ = pipelineInProcessEnv(t)

	_, _, err := execPipelineHandler(t, "pipeline", "show", "nonexistent")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not found")
}

// --- pipeline start (in-process) ---

func TestPipelineHandler_StartDryRun(t *testing.T) {
	home := pipelineInProcessEnv(t)
	seedPipelineYAML(t, home, "quick-test", quickPipeline)

	stdout, _, err := execPipelineHandler(t,
		"pipeline", "start", "quick-test",
		"--leader", "claude",
		"--worker", "bwk",
		"--evaluator", "djb",
		"--var", "target=internal/foo/",
		"--dry-run",
	)
	require.NoError(t, err)
	assert.Contains(t, stdout, "Dry run")
	assert.Contains(t, stdout, "implement")
	assert.Contains(t, stdout, "review")

	// No mission files should exist.
	missionsDir := filepath.Join(home, ".punt-labs", "ethos", "missions")
	entries, dirErr := os.ReadDir(missionsDir)
	if dirErr == nil {
		var yamls []string
		for _, e := range entries {
			if filepath.Ext(e.Name()) == ".yaml" {
				yamls = append(yamls, e.Name())
			}
		}
		assert.Empty(t, yamls, "dry-run must not create mission files")
	}
}

func TestPipelineHandler_StartReal(t *testing.T) {
	home := pipelineInProcessEnv(t)
	seedPipelineYAML(t, home, "quick-test", quickPipeline)

	stdout, _, err := execPipelineHandler(t,
		"pipeline", "start", "quick-test",
		"--leader", "claude",
		"--worker", "bwk",
		"--evaluator", "djb",
		"--var", "target=internal/foo/",
	)
	require.NoError(t, err)
	assert.Contains(t, stdout, "Created pipeline")

	// Verify mission files on disk. With DES-054 two-tree storage
	// active, missions land in the per-mission directories under the
	// repo tree, one contract.yaml per <id> directory.
	repoRoot, err := os.Getwd()
	require.NoError(t, err)
	missionsDir := filepath.Join(repoRoot, ".punt-labs", "ethos", "missions")
	entries, err := os.ReadDir(missionsDir)
	require.NoError(t, err)

	var contractDirs []string
	for _, e := range entries {
		if e.IsDir() {
			contractDirs = append(contractDirs, e.Name())
		}
	}
	require.Len(t, contractDirs, 2, "start should create 2 mission directories")
	// Each must hold a contract.yaml.
	for _, d := range contractDirs {
		_, statErr := os.Stat(filepath.Join(missionsDir, d, "contract.yaml"))
		require.NoError(t, statErr, "expected contract.yaml in %s", d)
	}
	_ = home
}

func TestPipelineHandler_StartMissingVar(t *testing.T) {
	home := pipelineInProcessEnv(t)
	seedPipelineYAML(t, home, "quick-test", quickPipeline)

	_, _, err := execPipelineHandler(t,
		"pipeline", "start", "quick-test",
		"--leader", "claude",
		"--worker", "bwk",
		"--evaluator", "djb",
		// omit --var target=...
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown template variable")
}

func TestPipelineHandler_StartMissingWorker(t *testing.T) {
	home := pipelineInProcessEnv(t)
	seedPipelineYAML(t, home, "quick-test", quickPipeline)

	_, _, err := execPipelineHandler(t,
		"pipeline", "start", "quick-test",
		"--leader", "claude",
		"--evaluator", "djb",
		"--var", "target=internal/foo/",
		// omit --worker
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no worker")
}

func TestPipelineHandler_StartInvalidID(t *testing.T) {
	home := pipelineInProcessEnv(t)
	seedPipelineYAML(t, home, "quick-test", quickPipeline)

	_, _, err := execPipelineHandler(t,
		"pipeline", "start", "quick-test",
		"--leader", "claude",
		"--worker", "bwk",
		"--evaluator", "djb",
		"--var", "target=internal/foo/",
		"--id", "has spaces",
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "must match")
}

func TestPipelineHandler_StartUnknownPipeline(t *testing.T) {
	_ = pipelineInProcessEnv(t)
	_, _, err := execPipelineHandler(t, "pipeline", "start", "nonexistent",
		"--leader", "claude", "--worker", "bwk", "--evaluator", "djb")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "pipeline start:")
	assert.Contains(t, err.Error(), "not found")
}

func TestPipelineHandler_StartMalformedVar(t *testing.T) {
	home := pipelineInProcessEnv(t)
	seedPipelineYAML(t, home, "quick-test", quickPipeline)
	for _, bad := range []string{"target", "=x"} {
		_, _, err := execPipelineHandler(t, "pipeline", "start", "quick-test",
			"--leader", "claude", "--worker", "bwk", "--evaluator", "djb", "--var", bad)
		require.Error(t, err, "--var %q", bad)
		assert.Contains(t, err.Error(), "invalid --var")
	}
}

// An open mission already claims the files, so the second start is
// refused before it creates anything, and the error names every stage that
// conflicts, never a stand-in mission ID.
func TestPipelineHandler_StartRefusesWriteSetOverlap(t *testing.T) {
	home := pipelineInProcessEnv(t)
	seedPipelineYAML(t, home, "quick-test", quickPipeline)
	args := []string{
		"pipeline", "start", "quick-test",
		"--leader", "claude", "--worker", "bwk", "--evaluator", "djb",
		"--var", "target=internal/foo/",
	}
	_, _, err := execPipelineHandler(t, args...)
	require.NoError(t, err)

	_, _, err = execPipelineHandler(t, args...)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "write_set conflict")
	assert.Contains(t, err.Error(), `stage "implement"`)
	assert.Contains(t, err.Error(), `stage "review"`)
	assert.NotContains(t, err.Error(), "1970")
}

// A refusal that prints the contract's own ID would print the stand-in the
// check gave it. Dry run and real start name the stage instead.
func TestPipelineHandler_StartRefusalNamesStageNotStandInID(t *testing.T) {
	home := pipelineInProcessEnv(t)
	seedPipelineYAML(t, home, "quick-test", quickPipeline)
	for _, dry := range []bool{true, false} {
		args := []string{
			"pipeline", "start", "quick-test",
			"--leader", "claude", "--worker", "djb", "--evaluator", "djb",
			"--var", "target=internal/foo/",
		}
		if dry {
			args = append(args, "--dry-run")
		}
		_, _, err := execPipelineHandler(t, args...)
		require.Error(t, err, "dry run %v", dry)
		assert.Contains(t, err.Error(), `stage "implement"`)
		assert.Contains(t, err.Error(), "cannot also be evaluator")
		assert.NotContains(t, err.Error(), "1970", "dry run %v", dry)
	}
}

// --- mission list --pipeline (in-process) ---

func TestPipelineHandler_MissionListByPipeline(t *testing.T) {
	home := pipelineInProcessEnv(t)
	seedPipelineYAML(t, home, "quick-test", quickPipeline)

	// Start to create 2 missions.
	stdout, _, err := execPipelineHandler(t,
		"pipeline", "start", "quick-test",
		"--leader", "claude",
		"--worker", "bwk",
		"--evaluator", "djb",
		"--var", "target=internal/foo/",
		"--id", "test-filter-ip",
		"--json",
	)
	require.NoError(t, err)

	var instOut struct {
		Pipeline string `json:"pipeline"`
		Missions []struct {
			ID string `json:"id"`
		} `json:"missions"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &instOut))
	require.Len(t, instOut.Missions, 2)
	pipelineID := instOut.Pipeline

	// List with pipeline filter — should match 2.
	filtered, _, err := execPipelineHandler(t,
		"mission", "list", "--json", "--pipeline", pipelineID,
	)
	require.NoError(t, err)
	var filteredEntries []map[string]any
	require.NoError(t, json.Unmarshal([]byte(filtered), &filteredEntries))
	assert.Len(t, filteredEntries, 2)

	// Non-matching pipeline — should match 0.
	empty, _, err := execPipelineHandler(t,
		"mission", "list", "--json", "--pipeline", "nonexistent-pipeline",
	)
	require.NoError(t, err)
	var emptyEntries []map[string]any
	require.NoError(t, json.Unmarshal([]byte(empty), &emptyEntries))
	assert.Empty(t, emptyEntries)
}

// =====================================================================
// Subprocess tests (not visible to coverprofile — kept for exit-code
// and stderr assertions that require a real process boundary)
// =====================================================================

const quickPipeline = `name: quick-test
description: "Quick test pipeline"
stages:
  - name: implement
    archetype: implement
    write_set:
      - "{target}"
    success_criteria:
      - "make check passes"
    context: "Implement in {target}"
    budget:
      rounds: 2
      reflection_after_each: true
  - name: review
    archetype: review
    write_set:
      - ".tmp/review.md"
    success_criteria:
      - "findings reported"
    context: "Review changes"
    inputs_from: implement
    budget:
      rounds: 1
      reflection_after_each: true
`

const docsPipeline = `name: docs-test
description: "Docs test pipeline"
stages:
  - name: write-docs
    archetype: implement
    write_set:
      - "docs/"
    success_criteria:
      - "docs updated"
    context: "Write documentation"
    budget:
      rounds: 1
      reflection_after_each: true
`

// --- pipeline list ---

func TestPipelineCLI_List(t *testing.T) {
	if ethosBinary == "" {
		t.Skip("ethos binary not built")
	}
	home := pipelineTestEnv(t)
	seedPipelineYAML(t, home, "quick-test", quickPipeline)
	seedPipelineYAML(t, home, "docs-test", docsPipeline)

	env := append(os.Environ(), "HOME="+home)
	stdout, _, exitCode := runCLI(t, &cliSubprocessEnv{home: home, env: env}, "pipeline", "list")

	assert.Equal(t, 0, exitCode)
	assert.Contains(t, stdout, "quick-test")
	assert.Contains(t, stdout, "docs-test")
}

func TestPipelineCLI_ListJSON(t *testing.T) {
	if ethosBinary == "" {
		t.Skip("ethos binary not built")
	}
	home := pipelineTestEnv(t)
	seedPipelineYAML(t, home, "quick-test", quickPipeline)
	seedPipelineYAML(t, home, "docs-test", docsPipeline)

	env := append(os.Environ(), "HOME="+home)
	stdout, _, exitCode := runCLI(t, &cliSubprocessEnv{home: home, env: env}, "pipeline", "list", "--json")

	assert.Equal(t, 0, exitCode)
	var entries []struct {
		Name   string `json:"name"`
		Stages int    `json:"stages"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &entries))
	assert.Len(t, entries, 14, "the two seeded and the twelve built-in")

	names := map[string]int{}
	for _, e := range entries {
		names[e.Name] = e.Stages
	}
	assert.Equal(t, 2, names["quick-test"])
	assert.Equal(t, 1, names["docs-test"])
}

func TestPipelineCLI_ListBuiltinsOnly(t *testing.T) {
	if ethosBinary == "" {
		t.Skip("ethos binary not built")
	}
	home := pipelineTestEnv(t)
	// No pipelines seeded.

	env := append(os.Environ(), "HOME="+home)
	stdout, _, exitCode := runCLI(t, &cliSubprocessEnv{home: home, env: env}, "pipeline", "list")

	assert.Equal(t, 0, exitCode)
	assert.Regexp(t, `(?m)^build +7 `, stdout)
}

// --- pipeline show ---

func TestPipelineCLI_Show(t *testing.T) {
	if ethosBinary == "" {
		t.Skip("ethos binary not built")
	}
	home := pipelineTestEnv(t)
	seedPipelineYAML(t, home, "quick-test", quickPipeline)

	env := append(os.Environ(), "HOME="+home)
	stdout, _, exitCode := runCLI(t, &cliSubprocessEnv{home: home, env: env}, "pipeline", "show", "quick-test")

	assert.Equal(t, 0, exitCode)
	assert.Contains(t, stdout, "implement")
	assert.Contains(t, stdout, "review")
	assert.Contains(t, stdout, "Quick test pipeline")
}

func TestPipelineCLI_ShowJSON(t *testing.T) {
	if ethosBinary == "" {
		t.Skip("ethos binary not built")
	}
	home := pipelineTestEnv(t)
	seedPipelineYAML(t, home, "quick-test", quickPipeline)

	env := append(os.Environ(), "HOME="+home)
	stdout, _, exitCode := runCLI(t, &cliSubprocessEnv{home: home, env: env}, "pipeline", "show", "quick-test", "--json")

	assert.Equal(t, 0, exitCode)
	var p struct {
		Name   string `json:"name"`
		Stages []struct {
			Name string `json:"name"`
		} `json:"stages"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &p))
	assert.Equal(t, "quick-test", p.Name)
	require.Len(t, p.Stages, 2)
	assert.Equal(t, "implement", p.Stages[0].Name)
	assert.Equal(t, "review", p.Stages[1].Name)
}

func TestPipelineCLI_ShowNotFound(t *testing.T) {
	if ethosBinary == "" {
		t.Skip("ethos binary not built")
	}
	home := pipelineTestEnv(t)

	env := append(os.Environ(), "HOME="+home)
	_, stderr, exitCode := runCLI(t, &cliSubprocessEnv{home: home, env: env}, "pipeline", "show", "nonexistent")

	assert.Equal(t, 1, exitCode)
	assert.Contains(t, stderr, "not found")
}

// --- pipeline start ---

func TestPipelineCLI_StartDryRun(t *testing.T) {
	if ethosBinary == "" {
		t.Skip("ethos binary not built")
	}
	home := pipelineTestEnv(t)
	seedPipelineYAML(t, home, "quick-test", quickPipeline)

	env := append(os.Environ(), "HOME="+home)
	stdout, stderr, exitCode := runCLI(t, &cliSubprocessEnv{home: home, repo: isolatedRepo(t), env: env},
		"pipeline", "start", "quick-test",
		"--leader", "claude",
		"--worker", "bwk",
		"--evaluator", "djb",
		"--var", "target=internal/foo/",
		"--dry-run",
	)

	assert.Equal(t, 0, exitCode, stderr)
	assert.Contains(t, stdout, "Dry run")
	assert.Contains(t, stdout, "implement")
	assert.Contains(t, stdout, "review")
	assert.Contains(t, stdout, "m-placeholder")

	// No mission files should exist on disk.
	missionsDir := filepath.Join(home, ".punt-labs", "ethos", "missions")
	entries, err := os.ReadDir(missionsDir)
	if err == nil {
		// Filter out non-YAML files (counter, lock files, etc).
		var yamls []string
		for _, e := range entries {
			if filepath.Ext(e.Name()) == ".yaml" {
				yamls = append(yamls, e.Name())
			}
		}
		assert.Empty(t, yamls, "dry-run must not create mission files")
	}
}

func TestPipelineCLI_StartDryRunJSON(t *testing.T) {
	if ethosBinary == "" {
		t.Skip("ethos binary not built")
	}
	home := pipelineTestEnv(t)
	seedPipelineYAML(t, home, "quick-test", quickPipeline)

	env := append(os.Environ(), "HOME="+home)
	stdout, stderr, exitCode := runCLI(t, &cliSubprocessEnv{home: home, repo: isolatedRepo(t), env: env},
		"pipeline", "start", "quick-test",
		"--leader", "claude",
		"--worker", "bwk",
		"--evaluator", "djb",
		"--var", "target=internal/foo/",
		"--dry-run",
		"--json",
	)

	assert.Equal(t, 0, exitCode, stderr)
	var out struct {
		Pipeline string `json:"pipeline"`
		DryRun   bool   `json:"dry_run"`
		Missions []struct {
			Stage     string   `json:"stage"`
			ID        string   `json:"id"`
			Type      string   `json:"type"`
			DependsOn []string `json:"depends_on"`
		} `json:"missions"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &out))
	assert.NotEmpty(t, out.Pipeline)
	assert.True(t, out.DryRun)
	require.Len(t, out.Missions, 2)
	assert.Equal(t, "implement", out.Missions[0].Stage)
	assert.Equal(t, "review", out.Missions[1].Stage)
	assert.Equal(t, "implement", out.Missions[0].Type)
	assert.Equal(t, "review", out.Missions[1].Type)
}

func TestPipelineCLI_StartReal(t *testing.T) {
	if ethosBinary == "" {
		t.Skip("ethos binary not built")
	}
	home := pipelineTestEnv(t)
	seedPipelineYAML(t, home, "quick-test", quickPipeline)
	// Fake repo so CheckoutRootIfAny stops here rather than walking up
	// to the real ethos repo (TMPDIR points at <repo>/.tmp).
	testhelpers.MakeGitDir(t, home)

	env := append(os.Environ(), "HOME="+home)
	stdout, stderr, exitCode := runCLI(t, &cliSubprocessEnv{home: home, repo: home, env: env},
		"pipeline", "start", "quick-test",
		"--leader", "claude",
		"--worker", "bwk",
		"--evaluator", "djb",
		"--var", "target=internal/foo/",
	)
	t.Logf("stdout: %s", stdout)
	t.Logf("stderr: %s", stderr)

	assert.Equal(t, 0, exitCode)
	assert.Contains(t, stdout, "Created pipeline")

	// Verify mission files on disk. DES-054 two-tree storage lands
	// contracts under <repoRoot>/.punt-labs/ethos/missions/<id>/contract.yaml.
	missionsDir := filepath.Join(home, ".punt-labs", "ethos", "missions")
	entries, err := os.ReadDir(missionsDir)
	require.NoError(t, err)

	var contractDirs []string
	for _, e := range entries {
		if e.IsDir() {
			contractDirs = append(contractDirs, e.Name())
		}
	}
	require.Len(t, contractDirs, 2, "start should create 2 mission directories")

	// Parse each contract and verify Pipeline field and DependsOn wiring.
	var pipelineIDs []string
	var dependsOns [][]string
	for _, f := range contractDirs {
		data, readErr := os.ReadFile(filepath.Join(missionsDir, f, "contract.yaml"))
		require.NoError(t, readErr)
		var c map[string]any
		require.NoError(t, yaml.Unmarshal(data, &c))

		pid, _ := c["pipeline"].(string)
		assert.NotEmpty(t, pid, "mission file %s must have a pipeline field", f)
		pipelineIDs = append(pipelineIDs, pid)

		mid, _ := c["mission_id"].(string)
		assert.NotEmpty(t, mid, "mission file %s must have a mission_id", f)

		// DependsOn is []any from YAML.
		if dep, ok := c["depends_on"].([]any); ok {
			var ds []string
			for _, d := range dep {
				ds = append(ds, d.(string))
			}
			dependsOns = append(dependsOns, ds)
		} else {
			dependsOns = append(dependsOns, nil)
		}
	}

	// All missions share the same pipeline ID.
	assert.Equal(t, pipelineIDs[0], pipelineIDs[1],
		"both missions must share the same pipeline ID")

	// Exactly one mission should depend on the other (review depends
	// on implement via inputs_from).
	hasDep := false
	for _, dep := range dependsOns {
		if len(dep) > 0 {
			hasDep = true
			// The dependency should reference a real mission ID, not a placeholder.
			assert.NotContains(t, dep[0], "placeholder",
				"real instantiation must not use placeholder IDs")
		}
	}
	assert.True(t, hasDep, "review stage must depend on implement stage")
}

func TestPipelineCLI_StartMissingVar(t *testing.T) {
	if ethosBinary == "" {
		t.Skip("ethos binary not built")
	}
	home := pipelineTestEnv(t)
	seedPipelineYAML(t, home, "quick-test", quickPipeline)

	env := append(os.Environ(), "HOME="+home)
	_, stderr, exitCode := runCLI(t, &cliSubprocessEnv{home: home, env: env},
		"pipeline", "start", "quick-test",
		"--leader", "claude",
		"--worker", "bwk",
		"--evaluator", "djb",
		// omit --var target=...
	)

	assert.Equal(t, 1, exitCode)
	assert.Contains(t, stderr, "unknown template variable")
}

func TestPipelineCLI_StartMissingWorker(t *testing.T) {
	if ethosBinary == "" {
		t.Skip("ethos binary not built")
	}
	home := pipelineTestEnv(t)
	seedPipelineYAML(t, home, "quick-test", quickPipeline)

	env := append(os.Environ(), "HOME="+home)
	_, stderr, exitCode := runCLI(t, &cliSubprocessEnv{home: home, env: env},
		"pipeline", "start", "quick-test",
		"--leader", "claude",
		"--evaluator", "djb",
		"--var", "target=internal/foo/",
		// omit --worker
	)

	assert.Equal(t, 1, exitCode)
	assert.Contains(t, stderr, "no worker")
}

func TestPipelineCLI_StartMissingLeader(t *testing.T) {
	if ethosBinary == "" {
		t.Skip("ethos binary not built")
	}
	home := pipelineTestEnv(t)
	seedPipelineYAML(t, home, "quick-test", quickPipeline)

	env := append(os.Environ(), "HOME="+home)
	_, stderr, exitCode := runCLI(t, &cliSubprocessEnv{home: home, env: env},
		"pipeline", "start", "quick-test",
		"--worker", "bwk",
		"--evaluator", "djb",
		"--var", "target=internal/foo/",
		// omit --leader
	)

	// Cobra returns exit code 2 for usage errors (missing required flags).
	assert.Equal(t, 2, exitCode)
	assert.Contains(t, stderr, "required flag")
}

func TestPipelineCLI_StartInvalidID(t *testing.T) {
	if ethosBinary == "" {
		t.Skip("ethos binary not built")
	}
	home := pipelineTestEnv(t)
	seedPipelineYAML(t, home, "quick-test", quickPipeline)

	env := append(os.Environ(), "HOME="+home)
	_, stderr, exitCode := runCLI(t, &cliSubprocessEnv{home: home, env: env},
		"pipeline", "start", "quick-test",
		"--leader", "claude",
		"--worker", "bwk",
		"--evaluator", "djb",
		"--var", "target=internal/foo/",
		"--id", "has spaces",
	)

	assert.Equal(t, 1, exitCode)
	assert.Contains(t, stderr, "must match")
}

// --- mission list --pipeline ---

func TestPipelineCLI_ListByPipeline(t *testing.T) {
	if ethosBinary == "" {
		t.Skip("ethos binary not built")
	}
	home := pipelineTestEnv(t)
	seedPipelineYAML(t, home, "quick-test", quickPipeline)
	// Fake repo so CheckoutRootIfAny stops here, not the surrounding repo.
	testhelpers.MakeGitDir(t, home)

	env := append(os.Environ(), "HOME="+home)
	se := &cliSubprocessEnv{home: home, repo: home, env: env}

	// Start a pipeline to create 2 missions with the same pipeline ID.
	stdout, stderr, exitCode := runCLI(t, se,
		"pipeline", "start", "quick-test",
		"--leader", "claude",
		"--worker", "bwk",
		"--evaluator", "djb",
		"--var", "target=internal/foo/",
		"--id", "test-pipeline-filter",
		"--json",
	)
	t.Logf("start stdout: %s", stdout)
	t.Logf("start stderr: %s", stderr)
	require.Equal(t, 0, exitCode)

	var instOut struct {
		Pipeline string `json:"pipeline"`
		Missions []struct {
			ID string `json:"id"`
		} `json:"missions"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &instOut))
	require.Len(t, instOut.Missions, 2)
	pipelineID := instOut.Pipeline

	// List all missions (no filter) — should have 2.
	allOut, _, allCode := runCLI(t, se,
		"mission", "list", "--json",
	)
	require.Equal(t, 0, allCode)
	var allEntries []map[string]any
	require.NoError(t, json.Unmarshal([]byte(allOut), &allEntries))
	assert.Len(t, allEntries, 2)

	// List with --pipeline filter — should have exactly 2.
	filteredOut, _, filteredCode := runCLI(t, se,
		"mission", "list", "--json", "--pipeline", pipelineID,
	)
	require.Equal(t, 0, filteredCode)
	var filteredEntries []map[string]any
	require.NoError(t, json.Unmarshal([]byte(filteredOut), &filteredEntries))
	assert.Len(t, filteredEntries, 2)

	// List with a non-matching pipeline — should have 0.
	emptyOut, _, emptyCode := runCLI(t, se,
		"mission", "list", "--json", "--pipeline", "nonexistent-pipeline",
	)
	require.Equal(t, 0, emptyCode)
	var emptyEntries []map[string]any
	require.NoError(t, json.Unmarshal([]byte(emptyOut), &emptyEntries))
	assert.Empty(t, emptyEntries)
}

// The id is checked before the vars, as it was before ExpandPipeline took
// over: a bad --id with a malformed --var reports the id.
func TestPipelineHandler_StartReportsBadIDBeforeBadVar(t *testing.T) {
	home := pipelineInProcessEnv(t)
	seedPipelineYAML(t, home, "quick-test", quickPipeline)

	_, _, err := execPipelineHandler(t,
		"pipeline", "start", "quick-test",
		"--leader", "claude", "--worker", "bwk", "--evaluator", "djb",
		"--id", "Bad", "--var", "x",
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), `--id "Bad"`)
	assert.NotContains(t, err.Error(), "invalid --var")
}

// seedSecondEvaluator adds an evaluator identity "ev2" next to djb, so a test
// can tell a stage's evaluator from the default.
func seedSecondEvaluator(t *testing.T, home string) {
	t.Helper()
	root := filepath.Join(home, ".punt-labs", "ethos")
	require.NoError(t, identity.NewStore(root).Save(&identity.Identity{
		Name: "Second Evaluator", Handle: "ev2", Kind: "agent",
		Personality: "bernstein", WritingStyle: "bernstein-prose", Talents: []string{"security"},
	}))
}

// startedContracts runs `start --json` with args and returns the
// stored contracts by stage name.
func startedContracts(t *testing.T, args ...string) map[string]*mission.Contract {
	t.Helper()
	base := []string{
		"pipeline", "start", "quick-test",
		"--leader", "claude", "--worker", "bwk", "--evaluator", "djb",
		"--var", "target=internal/foo/", "--json",
	}
	stdout, _, err := execPipelineHandler(t, append(base, args...)...)
	require.NoError(t, err)
	var out struct {
		Missions []struct{ Stage, ID string } `json:"missions"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &out))
	got := map[string]*mission.Contract{}
	for _, m := range out.Missions {
		c, lerr := missionStore().Load(m.ID)
		require.NoError(t, lerr)
		got[m.Stage] = c
	}
	return got
}

func TestPipelineHandler_StartStageOverrides(t *testing.T) {
	home := pipelineInProcessEnv(t)
	seedPipelineYAML(t, home, "quick-test", quickPipeline)
	seedSecondEvaluator(t, home)

	got := startedContracts(t,
		"--stage-worker", "review=mdm",
		"--stage-evaluator", "review=ev2",
		"--context", "the widget must ship",
		"--ticket", "PL-9",
		"--budget-minutes", "30",
	)
	require.Len(t, got, 2)
	assert.Equal(t, "bwk", got["implement"].Worker)
	assert.Equal(t, "djb", got["implement"].Evaluator.Handle)
	assert.Equal(t, "mdm", got["review"].Worker)
	assert.Equal(t, "ev2", got["review"].Evaluator.Handle)
	for stage, c := range got {
		assert.Equal(t, "PL-9", c.Inputs.Ticket, stage)
		assert.Equal(t, 30, c.Budget.Minutes, stage)
		assert.Contains(t, c.Context, "the widget must ship", stage)
	}
	assert.Equal(t, "Implement in internal/foo/\n\nthe widget must ship", got["implement"].Context,
		"the stage's own context stays first")
	assert.Equal(t, 2, got["implement"].Budget.Rounds)
	assert.Equal(t, 1, got["review"].Budget.Rounds)
}

// Without the new flags the contracts carry no ticket and no time box, and
// each stage's context is its own.
func TestPipelineHandler_StartWithoutNewFlagsIsUnchanged(t *testing.T) {
	home := pipelineInProcessEnv(t)
	seedPipelineYAML(t, home, "quick-test", quickPipeline)
	got := startedContracts(t)
	for stage, c := range got {
		assert.Empty(t, c.Inputs.Ticket, stage)
		assert.Zero(t, c.Budget.Minutes, stage)
	}
	assert.Equal(t, "Implement in internal/foo/", got["implement"].Context)
}

func TestPipelineHandler_StartRefusesBadOverrides(t *testing.T) {
	for name, tc := range map[string]struct {
		args []string
		want string
	}{
		"unknown worker stage":    {[]string{"--stage-worker", "deploy=bwk"}, `--stage-worker: unknown stage "deploy"`},
		"unknown evaluator stage": {[]string{"--stage-evaluator", "deploy=djb"}, `--stage-evaluator: unknown stage "deploy"`},
		"same handle on a stage":  {[]string{"--stage-worker", "review=djb"}, `stage "review"`},
		"no equals":               {[]string{"--stage-worker", "review"}, `invalid --stage-worker "review"`},
		"empty stage":             {[]string{"--stage-evaluator", "=djb"}, `invalid --stage-evaluator "=djb"`},
		"stage given twice":       {[]string{"--stage-worker", "review=a", "--stage-worker", "review=b"}, `--stage-worker "review" given twice`},
		"negative minutes":        {[]string{"--budget-minutes", "-4"}, "--budget-minutes"},
	} {
		for _, dry := range []bool{false, true} {
			t.Run(name, func(t *testing.T) {
				home := pipelineInProcessEnv(t)
				seedPipelineYAML(t, home, "quick-test", quickPipeline)
				args := append([]string{
					"pipeline", "start", "quick-test",
					"--leader", "claude", "--worker", "bwk", "--evaluator", "djb",
					"--var", "target=internal/foo/",
				}, tc.args...)
				if dry {
					args = append(args, "--dry-run")
				}
				_, _, err := execPipelineHandler(t, args...)
				require.Error(t, err, "dry-run=%v", dry)
				assert.Contains(t, err.Error(), tc.want)
				assert.Empty(t, contractDirs(t), "a refused start must create nothing")
			})
		}
	}
}

// contractDirs lists the mission directories under the test repo.
func contractDirs(t *testing.T) []string {
	t.Helper()
	repo, err := os.Getwd()
	require.NoError(t, err)
	entries, err := os.ReadDir(filepath.Join(repo, ".punt-labs", "ethos", "missions"))
	if os.IsNotExist(err) {
		return nil
	}
	require.NoError(t, err)
	var dirs []string
	for _, e := range entries {
		if e.IsDir() {
			dirs = append(dirs, e.Name())
		}
	}
	return dirs
}

// An open mission from another run claims the review stage's file. The first
// stage is fine, but the refusal must come before it is stored, and --dry-run
// must refuse too.
func TestPipelineHandler_LaterStageOverlapCreatesNothing(t *testing.T) {
	home := pipelineInProcessEnv(t)
	seedPipelineYAML(t, home, "quick-test", quickPipeline)
	base := []string{
		"pipeline", "start", "quick-test",
		"--leader", "claude", "--worker", "bwk", "--evaluator", "djb",
	}
	_, _, err := execPipelineHandler(t, append(base, "--var", "target=internal/foo/")...)
	require.NoError(t, err)
	before := contractDirs(t)
	require.Len(t, before, 2)

	for _, extra := range [][]string{nil, {"--dry-run"}} {
		args := append(append([]string{}, base...), "--var", "target=internal/bar/")
		_, _, err = execPipelineHandler(t, append(args, extra...)...)
		require.Error(t, err, "%v", extra)
		assert.Contains(t, err.Error(), `stage "review"`, "%v", extra)
		assert.Contains(t, err.Error(), "write_set conflict", "%v", extra)
		assert.Equal(t, before, contractDirs(t), "%v: a refused run must add no mission", extra)
	}
}

// --- when / ends_with ---

const guidedPipeline = `name: guided
description: Guided pipeline
when: A bug whose cause is known
ends_with: A merged fix
stages:
  - name: implement
    archetype: implement
`

const plainPipeline = `name: plain
description: Plain pipeline
stages:
  - name: implement
    archetype: implement
`

func TestPipelineHandler_ShowWhenAndEndsWith(t *testing.T) {
	home := pipelineInProcessEnv(t)
	seedPipelineYAML(t, home, "guided", guidedPipeline)

	stdout, _, err := execPipelineHandler(t, "pipeline", "show", "guided")
	require.NoError(t, err)
	assert.Contains(t, stdout, "Description:  Guided pipeline\n"+
		"When:         A bug whose cause is known\n"+
		"Ends with:    A merged fix\n"+
		"Stages:       1\n")

	stdout, _, err = execPipelineHandler(t, "pipeline", "show", "guided", "--json")
	require.NoError(t, err)
	assert.Contains(t, stdout, `"when": "A bug whose cause is known"`)
	assert.Contains(t, stdout, `"ends_with": "A merged fix"`)
}

func TestPipelineHandler_ListWhenAndEndsWith(t *testing.T) {
	home := pipelineInProcessEnv(t)
	seedPipelineYAML(t, home, "guided", guidedPipeline)
	seedPipelineYAML(t, home, "plain", plainPipeline)

	stdout, _, err := execPipelineHandler(t, "pipeline", "list")
	require.NoError(t, err)
	assert.Regexp(t, "guided +1 +Guided pipeline\n"+
		" +when: A bug whose cause is known\n"+
		" +ends_with: A merged fix\n"+
		"plain +1 +Plain pipeline\n", stdout)

	stdout, _, err = execPipelineHandler(t, "pipeline", "list", "--json")
	require.NoError(t, err)
	var entries []map[string]any
	require.NoError(t, json.Unmarshal([]byte(stdout), &entries))
	builtin := len(shippedTemplates(t))
	require.Len(t, entries, builtin+2)
	// guided and plain are the machine's own, listed after the built-in ones.
	guided, plain := entries[builtin], entries[builtin+1]
	require.Equal(t, "guided", guided["name"])
	require.Equal(t, "plain", plain["name"])
	assert.Equal(t, "A bug whose cause is known", guided["when"])
	assert.Equal(t, "A merged fix", guided["ends_with"])
	assert.NotContains(t, plain, "when")
	assert.NotContains(t, plain, "ends_with")
}

// A template without the two fields prints exactly as it did before them.
func TestPipelineHandler_WithoutWhenAndEndsWithIsUnchanged(t *testing.T) {
	home := pipelineInProcessEnv(t)
	seedPipelineYAML(t, home, "plain", plainPipeline)

	stdout, _, err := execPipelineHandler(t, "pipeline", "list")
	require.NoError(t, err)
	assert.Regexp(t, "\nplain +1 +Plain pipeline\n$", stdout, "no when or ends_with line under the last row")

	stdout, _, err = execPipelineHandler(t, "pipeline", "show", "plain")
	require.NoError(t, err)
	assert.Equal(t, "Pipeline:     plain\n"+
		"Description:  Plain pipeline\n"+
		"Stages:       1\n\n"+
		"  1. implement (implement)\n", stdout)

	stdout, _, err = execPipelineHandler(t, "pipeline", "show", "plain", "--json")
	require.NoError(t, err)
	assert.NotContains(t, stdout, "when")
	assert.NotContains(t, stdout, "ends_with")
}

// A host that upgraded the binary and never ran seed has every shipped
// template and can start one, its built-in mission types included.
func TestPipelineBuiltinsNeedNoSeed(t *testing.T) {
	se := setupCLISubprocessEnv(t)
	root := filepath.Join(se.home, ".punt-labs", "ethos")
	seedEvaluator(t, root)
	// The fixture's stub implement type would shadow the built-in one.
	require.NoError(t, os.RemoveAll(filepath.Join(root, "archetypes")))

	stdout, stderr, code := runCLI(t, se, "--json", "pipeline", "list")
	require.Equal(t, 0, code, stderr)
	var list []struct {
		Name string `json:"name"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &list))
	var listed []string
	for _, p := range list {
		listed = append(listed, p.Name)
	}
	require.Equal(t, shippedTemplates(t), listed)

	for _, name := range listed {
		_, stderr, code = runCLI(t, se, "pipeline", "show", name)
		assert.Equal(t, 0, code, "show %s: %s", name, stderr)
		_, stderr, code = runCLI(t, se, "pipeline", "start", name, "--dry-run",
			"--leader", "test-agent", "--worker", "bwk", "--evaluator", "djb",
			"--var", "feature=x", "--var", "target=a.go", "--ticket", "PL-1")
		assert.Equal(t, 0, code, "start %s: %s", name, stderr)
	}
}

// shippedTemplates names the templates built into the binary.
func shippedTemplates(t *testing.T) []string {
	t.Helper()
	entries, err := sidecar.Pipelines.ReadDir("pipelines")
	require.NoError(t, err)
	var names []string
	for _, e := range entries {
		names = append(names, strings.TrimSuffix(e.Name(), ".yaml"))
	}
	require.NotEmpty(t, names)
	return names
}

// In a repo-only repository a template or mission type that only the machine
// store holds is not listed and cannot be started.
func TestPipelineRepoOnlyIgnoresTheMachineStore(t *testing.T) {
	se := setupCLISubprocessEnv(t)
	repoEthos := filepath.Join(se.repo, ".punt-labs", "ethos")
	seedEvaluator(t, repoEthos)
	// The fixture's stub implement type would shadow the built-in one.
	require.NoError(t, os.RemoveAll(filepath.Join(repoEthos, "archetypes")))
	require.NoError(t, os.WriteFile(filepath.Join(se.repo, ".punt-labs", "ethos.yaml"),
		[]byte("agent: test-agent\nresolution: repo-only\n"), 0o644))
	stage := "stages:\n  - name: one\n    archetype: %s\n    write_set: [a.md]\n    success_criteria: [done]\n"
	seedPipelineYAML(t, se.home, "machine-only", fmt.Sprintf("name: machine-only\n"+stage, "implement"))
	seedArchetypeYAML(t, se.home, "machine-type", "name: machine-type\nbudget_default:\n  rounds: 1\n")
	require.NoError(t, os.MkdirAll(filepath.Join(repoEthos, "pipelines"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(repoEthos, "pipelines", "wants-type.yaml"),
		fmt.Appendf(nil, "name: wants-type\n"+stage, "machine-type"), 0o644))
	args := []string{"--leader", "test-agent", "--worker", "bwk", "--evaluator", "djb", "--dry-run"}

	stdout, stderr, code := runCLI(t, se, "pipeline", "list")
	require.Equal(t, 0, code, stderr)
	assert.NotContains(t, stdout, "machine-only")

	_, stderr, code = runCLI(t, se, append([]string{"pipeline", "start", "machine-only"}, args...)...)
	assert.NotEqual(t, 0, code)
	assert.Contains(t, stderr, "pipeline not found")

	_, stderr, code = runCLI(t, se, append([]string{"pipeline", "start", "wants-type"}, args...)...)
	assert.NotEqual(t, 0, code)
	assert.Contains(t, stderr, `unknown mission type "machine-type"`)
}

// A start refused before any mission exists says why and nothing else: the
// contracts still carry stand-in IDs, which name no mission to abandon.
func TestPipelineHandler_RefusedStartNamesNoMission(t *testing.T) {
	home := pipelineInProcessEnv(t)
	seedPipelineYAML(t, home, "quick-test", quickPipeline)
	_, _, err := execPipelineHandler(t, "pipeline", "start", "quick-test",
		"--leader", "claude", "--worker", "bwk", "--evaluator", "djb",
		"--var", "target=/home/x/thing")
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "placeholder")
	assert.NotContains(t, err.Error(), "stopped part way")
}

// runQuickDryRun dry-runs quickPipeline with every per-stage field set.
func runQuickDryRun(t *testing.T, extra ...string) string {
	t.Helper()
	if ethosBinary == "" {
		t.Skip("ethos binary not built")
	}
	home := pipelineTestEnv(t)
	seedPipelineYAML(t, home, "quick-test", quickPipeline)
	env := append(os.Environ(), "HOME="+home)
	args := append([]string{"pipeline", "start", "quick-test",
		"--leader", "claude", "--worker", "bwk", "--evaluator", "djb",
		"--var", "target=internal/foo/", "--ticket", "PL-7", "--budget-minutes", "30",
		"--context", "Shared rules.", "--dry-run"}, extra...)
	stdout, stderr, code := runCLI(t, &cliSubprocessEnv{home: home, repo: isolatedRepo(t), env: env}, args...)
	require.Equal(t, 0, code, stderr)
	return stdout
}

func TestPipelineCLI_StartDryRunShowsContracts(t *testing.T) {
	out := runQuickDryRun(t)

	assert.Regexp(t, `(?m)^STAGE\s+MISSION_ID\s+TYPE\s+WORKER\s+EVALUATOR\s+DEPENDS_ON$`, out)
	assert.Regexp(t, `(?m)^implement\s+m-placeholder-001\s+implement\s+bwk\s+djb\s+\(none\)$`, out)
	assert.Regexp(t, `(?m)^review\s+m-placeholder-002\s+review\s+bwk\s+djb\s+m-placeholder-001$`, out)
	for _, want := range []string{
		"implement (m-placeholder-001)\n  worker: bwk\n  evaluator: djb\n  ticket: PL-7\n  time box: 30 minutes\n" +
			"  write set:\n    - internal/foo/\n  success criteria:\n    - make check passes\n" +
			"  context:\n    Implement in internal/foo/\n",
		"context of every stage:\n    Shared rules.\n\nimplement (m-placeholder-001)\n",
		"review (m-placeholder-002)\n",
		"    - findings reported\n",
	} {
		assert.Contains(t, out, want)
	}
}

func TestPipelineCLI_StartDryRunJSONCarriesContracts(t *testing.T) {
	out := runQuickDryRun(t, "--json")

	var got struct {
		Missions []map[string]any `json:"missions"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &got))
	require.Len(t, got.Missions, 2)
	m := got.Missions[0]
	assert.Equal(t, "bwk", m["worker"])
	assert.Equal(t, "djb", m["evaluator"])
	assert.Equal(t, []any{"internal/foo/"}, m["write_set"])
	assert.Equal(t, []any{"make check passes"}, m["success_criteria"])
	assert.Equal(t, "Implement in internal/foo/\n\nShared rules.", m["context"])
	assert.Equal(t, "PL-7", m["ticket"])
	assert.EqualValues(t, 30, m["budget_minutes"])
}

// startQuick runs a start of quickPipeline with a home path in --context.
func startQuick(t *testing.T, extra ...string) (run func(args ...string) string, stdout string) {
	t.Helper()
	if ethosBinary == "" {
		t.Skip("ethos binary not built")
	}
	home := pipelineTestEnv(t)
	seedPipelineYAML(t, home, "quick-test", quickPipeline)
	se := &cliSubprocessEnv{home: home, repo: isolatedRepo(t), env: append(os.Environ(), "HOME="+home)}
	run = func(args ...string) string {
		t.Helper()
		out, stderr, code := runCLI(t, se, args...)
		require.Equal(t, 0, code, stderr)
		return out
	}
	return run, run(append([]string{"pipeline", "start", "quick-test",
		"--leader", "claude", "--worker", "bwk", "--evaluator", "djb",
		"--var", "target=internal/foo/", "--ticket", "PL-7", "--budget-minutes", "30",
		"--context", "See " + home + "/notes.md"}, extra...)...)
}

func TestPipelineCLI_StartDryRunShowsStoredContext(t *testing.T) {
	_, out := startQuick(t, "--dry-run", "--json")
	assert.Contains(t, out, "See ~/notes.md")
	assert.NotContains(t, out, "/notes.md\\n")
	assert.NotContains(t, out, "home/.punt")
	assert.Equal(t, 2, strings.Count(out, "See ~/notes.md"))
}

func TestPipelineCLI_StartDryRunPrintsSharedContextOnce(t *testing.T) {
	_, out := startQuick(t, "--dry-run")
	assert.Equal(t, 1, strings.Count(out, "See ~/notes.md"), out)
	assert.Contains(t, out, "context of every stage:\n    See ~/notes.md\n")
	assert.Contains(t, out, "  context:\n    Implement in internal/foo/\n")
}

func TestPipelineCLI_StartRealTextStaysShort(t *testing.T) {
	_, out := startQuick(t)
	assert.Contains(t, out, "Created pipeline run")
	assert.Regexp(t, `(?m)^implement\s+\S+\s+implement\s+bwk\s+djb\s+\(none\)$`, out, "a real start says whom it assigned")
	for _, block := range []string{"context", "write set", "worker:", "notes.md"} {
		assert.NotContains(t, out, block)
	}
}

func TestPipelineCLI_StartRealJSONMatchesStoredContracts(t *testing.T) {
	run, out := startQuick(t, "--json")
	var got struct {
		Missions []map[string]any `json:"missions"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &got))
	require.Len(t, got.Missions, 2)
	for i, stage := range []string{"implement", "review"} {
		id, _ := got.Missions[i]["id"].(string)
		var c mission.Contract
		require.NoError(t, json.Unmarshal([]byte(run("mission", "show", id, "--json")), &c))
		assert.Equal(t, storedAsPlanned(t, stage, &c), got.Missions[i])
		assert.Contains(t, c.Context, "See ~/notes.md")
	}
}

// storedAsPlanned is the 11 fields a start's JSON gives for a stored contract.
func storedAsPlanned(t *testing.T, stage string, c *mission.Contract) map[string]any {
	t.Helper()
	data, err := json.Marshal(map[string]any{
		"stage": stage, "id": c.MissionID, "type": c.Type,
		"depends_on": append([]string{}, c.DependsOn...), "worker": c.Worker, "evaluator": c.Evaluator.Handle,
		"write_set": c.WriteSet, "success_criteria": c.SuccessCriteria, "context": c.Context,
		"ticket": c.Inputs.Ticket, "budget_minutes": c.Budget.Minutes,
	})
	require.NoError(t, err)
	out := map[string]any{}
	require.NoError(t, json.Unmarshal(data, &out))
	return out
}

// A home path in the ticket or a criterion is shown as it is stored.
func TestPipelineCLI_StartShowsStoredTicketAndCriteria(t *testing.T) {
	if ethosBinary == "" {
		t.Skip("ethos binary not built")
	}
	for name, extra := range map[string][]string{"dry run": {"--dry-run"}, "real start": nil} {
		t.Run(name, func(t *testing.T) {
			home := pipelineTestEnv(t)
			seedPipelineYAML(t, home, "noted", strings.Replace(strings.Replace(quickPipeline,
				"name: quick-test", "name: noted", 1), `"make check passes"`, `"{note}"`, 1))
			se := &cliSubprocessEnv{home: home, repo: isolatedRepo(t), env: append(os.Environ(), "HOME="+home)}
			out, stderr, code := runCLI(t, se, append([]string{"pipeline", "start", "noted", "--json",
				"--leader", "claude", "--worker", "bwk", "--evaluator", "djb",
				"--var", "target=internal/foo/", "--var", "note=" + home + "/criteria.md",
				"--ticket", home + "/ticket.md"}, extra...)...)
			require.Equal(t, 0, code, stderr)

			var got mission.PipelinePlan
			require.NoError(t, json.Unmarshal([]byte(out), &got))
			require.Len(t, got.Missions, 2)
			assert.Equal(t, "~/ticket.md", got.Missions[0].Ticket)
			assert.Equal(t, []string{"~/criteria.md"}, got.Missions[0].SuccessCriteria)
		})
	}
}
