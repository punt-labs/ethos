//go:build linux || darwin

package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// pipelineRolesEnv is a repository with two agents, a team that fills two
// roles with them, and a one-stage template that names those roles.
func pipelineRolesEnv(t *testing.T) *cliSubprocessEnv {
	t.Helper()
	se := setupCLISubprocessEnv(t)
	global := filepath.Join(se.home, ".punt-labs", "ethos")
	seedEvaluator(t, global)
	repo := filepath.Join(se.repo, ".punt-labs", "ethos")
	write := func(path, body string) {
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	}
	write(filepath.Join(se.repo, ".punt-labs", "ethos.yaml"), "agent: test-agent\nteam: crew\n")
	write(filepath.Join(global, "roles", "builder.yaml"), "name: builder\n")
	write(filepath.Join(global, "roles", "checker.yaml"), "name: checker\n")
	write(filepath.Join(repo, "teams", "crew.yaml"),
		"name: crew\nmembers:\n  - identity: test-agent\n    role: builder\n  - identity: djb\n    role: checker\n")
	write(filepath.Join(repo, "pipelines", "roled.yaml"),
		"name: roled\nstages:\n  - name: only\n    archetype: implement\n    worker_role: builder\n    evaluator_role: checker\n"+
			"    write_set: [a.go]\n    success_criteria: [ok]\n")
	return se
}

func TestCLI_PipelineRoles(t *testing.T) {
	se := pipelineRolesEnv(t)

	stdout, stderr, code := runCLI(t, se, "pipeline", "start", "roled", "--leader", "claude", "--dry-run", "--json")
	require.Equal(t, 0, code, "start: %s", stderr)
	assert.Contains(t, stdout, `"worker": "test-agent"`)
	assert.Contains(t, stdout, `"evaluator": "djb"`)

	stdout, stderr, code = runCLI(t, se, "pipeline", "show", "roled")
	require.Equal(t, 0, code, "show: %s", stderr)
	assert.Contains(t, stdout, "worker_role: builder (test-agent)")
	assert.Contains(t, stdout, "evaluator_role: checker (djb)")
}
