//go:build linux || darwin

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// pipelineTopEnv is a repository with the djb evaluator and one template of
// its own that states no when line.
func pipelineTopEnv(t *testing.T) *cliSubprocessEnv {
	t.Helper()
	se := setupCLISubprocessEnv(t)
	seedEvaluator(t, filepath.Join(se.home, ".punt-labs", "ethos"))
	path := filepath.Join(se.repo, ".punt-labs", "ethos", "pipelines", "silent.yaml")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte("name: silent\nstages:\n  - name: only\n    archetype: implement\n"), 0o600))
	return se
}

func TestCLI_PipelineCommandsAreTopLevel(t *testing.T) {
	se := pipelineTopEnv(t)

	stdout, stderr, code := runCLI(t, se, "pipeline", "list")
	require.Equal(t, 0, code, "list: %s", stderr)
	assert.Contains(t, stdout, "build")
	assert.Contains(t, stdout, "silent")

	stdout, stderr, code = runCLI(t, se, "pipeline", "show", "build")
	require.Equal(t, 0, code, "show: %s", stderr)
	assert.Contains(t, stdout, "land")

	stdout, stderr, code = runCLI(t, se, "pipeline", "start", "build",
		"--leader", "claude", "--worker", "bwk", "--evaluator", "djb",
		"--ticket", "PL-1", "--var", "feature=f", "--var", "target=a.go", "--dry-run")
	require.Equal(t, 0, code, "start: %s", stderr)
	assert.Contains(t, stdout, "Dry run pipeline build-")

	_, stderr, code = runCLI(t, se, "pipeline", "start", "nosuch", "--leader", "claude")
	assert.NotEqual(t, 0, code)
	assert.Contains(t, stderr, "pipeline start:")

	for _, args := range [][]string{
		{"mission", "pipeline", "list"},
		{"mission", "pipeline", "show", "build"},
		{"mission", "pipeline", "instantiate", "build"},
		{"pipeline", "instantiate", "build"},
	} {
		stdout, stderr, code = runCLI(t, se, args...)
		assert.Equal(t, 2, code, "%v: %s", args, stdout)
		assert.Contains(t, stderr, "unknown command", "%v", args)
	}
}

// pick prints one row per template that states a when line.
func TestCLI_PipelinePick(t *testing.T) {
	se := pipelineTopEnv(t)

	stdout, stderr, code := runCLI(t, se, "pipeline", "pick")
	require.Equal(t, 0, code, "pick: %s", stderr)
	assert.Regexp(t, `(?m)^SITUATION +PIPELINE$`, stdout)
	assert.Regexp(t, `(?m)^A bug whose cause is unknown +diagnose$`, stdout)
	assert.NotContains(t, stdout, "silent")

	stdout, stderr, code = runCLI(t, se, "pipeline", "pick", "--json")
	require.Equal(t, 0, code, "pick --json: %s", stderr)
	var rows []struct {
		When     string `json:"when"`
		Pipeline string `json:"pipeline"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &rows))
	got := map[string]string{}
	for _, r := range rows {
		got[r.Pipeline] = r.When
	}
	assert.Equal(t, "A bug whose cause is unknown", got["diagnose"])
	assert.NotContains(t, got, "silent")
}

// A template that cannot be read is an error, not a shorter table.
func TestCLI_PipelinePickRefusesABrokenTemplate(t *testing.T) {
	se := pipelineTopEnv(t)
	require.NoError(t, os.WriteFile(
		filepath.Join(se.repo, ".punt-labs", "ethos", "pipelines", "broken.yaml"),
		[]byte("name: [\n"), 0o600))

	stdout, stderr, code := runCLI(t, se, "pipeline", "pick")
	assert.Equal(t, 1, code, "pick: %s", stdout)
	assert.Contains(t, stderr, "pipeline pick:")
	assert.Contains(t, stderr, "broken")
}

// Every command printed in the help of pipeline and its subcommands runs as
// pasted, once its placeholders are real values. A start is run dry. The
// usage lines cobra prints are not examples.
func TestCLI_PipelineHelpExamplesRun(t *testing.T) {
	se := pipelineTopEnv(t)
	// The start example names no worker, so the team fills the roles.
	ethos := filepath.Join(se.repo, ".punt-labs", "ethos")
	write := func(path, body string) {
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	}
	members := ""
	for role, identity := range map[string]string{"coo": "test-agent", "implementer": "test-agent",
		"architect": "test-agent", "reviewer": "djb", "product": "djb"} {
		write(filepath.Join(ethos, "roles", role+".yaml"), "name: "+role+"\n")
		members += "  - identity: " + identity + "\n    role: " + role + "\n"
	}
	write(filepath.Join(ethos, "teams", "crew.yaml"), "name: crew\nmembers:\n"+members)
	write(filepath.Join(se.repo, ".punt-labs", "ethos.yaml"), "agent: test-agent\nteam: crew\n")
	values := strings.NewReplacer("<leader>", "claude", "<worker>", "bwk",
		"<evaluator>", "djb", "<name>", "build")

	ran := map[string]bool{}
	for _, cmd := range append([]*cobra.Command{pipelineCmd}, pipelineCmd.Commands()...) {
		args := append(strings.Fields(cmd.CommandPath())[1:], "--help")
		help, stderr, code := runCLI(t, se, args...)
		require.Equal(t, 0, code, "%v: %s", args, stderr)
		usage := strings.TrimSuffix(cmd.UseLine(), " [flags]")
		for _, line := range strings.Split(help, "\n") {
			line = strings.TrimSpace(line)
			if !strings.HasPrefix(line, "ethos pipeline ") ||
				line == usage+" [flags]" || line == cmd.CommandPath()+" [command]" {
				continue
			}
			example := strings.Fields(values.Replace(line))[1:]
			if example[1] == "start" && !slices.Contains(example, "--dry-run") {
				example = append(example, "--dry-run")
			}
			_, stderr, code := runCLI(t, se, example...)
			assert.Equal(t, 0, code, "%v: %q: %s", args, line, stderr)
			ran[example[1]] = true
		}
	}
	assert.True(t, ran["start"], "no help shows a start example")
}

// A folded when in YAML prints as one row on one line.
func TestCLI_PipelinePickFoldsAMultiLineWhen(t *testing.T) {
	se := pipelineTopEnv(t)
	require.NoError(t, os.WriteFile(
		filepath.Join(se.repo, ".punt-labs", "ethos", "pipelines", "folded.yaml"),
		[]byte("name: folded\nwhen: >\n  The first line of the situation\n\n  and the second line\n"+
			"stages:\n  - name: only\n    archetype: implement\n"), 0o600))

	stdout, stderr, code := runCLI(t, se, "pipeline", "pick")
	require.Equal(t, 0, code, "pick: %s", stderr)
	assert.Regexp(t, `(?m)^The first line of the situation and the second line +folded$`, stdout)
}

// Under resolution: repo-only, pick does not read the home store's templates.
func TestCLI_PipelinePickRepoOnlySkipsTheHomeStore(t *testing.T) {
	se := pipelineTopEnv(t)
	home := filepath.Join(se.home, ".punt-labs", "ethos", "pipelines")
	require.NoError(t, os.MkdirAll(home, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(home, "machine.yaml"),
		[]byte("name: machine\nwhen: Only on this machine\nstages:\n  - name: only\n    archetype: implement\n"), 0o600))

	stdout, stderr, code := runCLI(t, se, "pipeline", "pick")
	require.Equal(t, 0, code, "pick: %s", stderr)
	require.Contains(t, stdout, "Only on this machine", "the home template must be visible without repo-only")

	require.NoError(t, os.WriteFile(filepath.Join(se.repo, ".punt-labs", "ethos.yaml"),
		[]byte("resolution: repo-only\n"), 0o600))
	stdout, stderr, code = runCLI(t, se, "pipeline", "pick")
	require.Equal(t, 0, code, "pick repo-only: %s", stderr)
	assert.Contains(t, stdout, "diagnose")
	assert.NotContains(t, stdout, "Only on this machine")
}
