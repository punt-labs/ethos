//go:build linux || darwin

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/punt-labs/ethos/v4/internal/seed/sidecar"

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

	stdout, stderr, code = runCLI(t, se, "pipeline", "start", "roled", "--leader", "claude", "--worker", "other",
		"--dry-run", "--json")
	require.Equal(t, 0, code, "start --worker: %s", stderr)
	assert.Contains(t, stdout, `"worker": "other"`)
	assert.Contains(t, stdout, `"evaluator": "djb"`)

	stdout, stderr, code = runCLI(t, se, "pipeline", "show", "roled")
	require.Equal(t, 0, code, "show: %s", stderr)
	assert.Contains(t, stdout, "worker_role: builder (test-agent)")
	assert.Contains(t, stdout, "evaluator_role: checker (djb)")

	stdout, stderr, code = runCLI(t, se, "pipeline", "start", "roled", "--leader", "claude")
	require.Equal(t, 0, code, "real start: %s", stderr)
	assert.Regexp(t, `(?m)^only\s+\S+\s+implement\s+test-agent\s+djb\s+\(none\)$`, stdout)
}

// Every built-in template starts in a fresh repository with the foundation
// bundle and no worker or evaluator flags: the bundle's team fills each role,
// and every stage passes the start checks.
func TestCLI_PipelineRolesFoundationBundle(t *testing.T) {
	se := setupCLISubprocessEnv(t)
	_, stderr, code := runCLI(t, se, "seed")
	require.Equal(t, 0, code, "seed: %s", stderr)
	require.NoError(t, os.WriteFile(filepath.Join(se.repo, ".punt-labs", "ethos.yaml"),
		[]byte("active_bundle: foundation\n"), 0o600))

	stdout, stderr, code := runCLI(t, se, "pipeline", "show", "build")
	require.Equal(t, 0, code, "show: %s", stderr)
	assert.Contains(t, stdout, "worker_role: implementer (foundation-implementer)")

	templates, err := sidecar.Pipelines.ReadDir("pipelines")
	require.NoError(t, err)
	require.Len(t, templates, 13)
	for _, f := range templates {
		name := strings.TrimSuffix(f.Name(), ".yaml")
		_, stderr, code := runCLI(t, se, "pipeline", "start", name, "--leader", "foundation-coo",
			"--ticket", "PL-1", "--var", "feature=f", "--var", "target=a.md",
			"--var", "period=1h", "--var", "signals=error rate", "--dry-run")
		assert.Equal(t, 0, code, "%s: %s", name, stderr)
	}
}

func TestCLI_PipelineRolesOutsideARepository(t *testing.T) {
	se := pipelineRolesEnv(t)
	global := filepath.Join(se.home, ".punt-labs", "ethos", "pipelines")
	require.NoError(t, os.MkdirAll(global, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(global, "roled.yaml"), []byte("name: roled\nstages:\n  - name: only\n"+
		"    archetype: implement\n    worker_role: builder\n    write_set: [a.go]\n    success_criteria: [ok]\n"), 0o600))
	se.repo = t.TempDir()

	stdout, stderr, code := runCLI(t, se, "pipeline", "show", "roled")
	require.Equal(t, 0, code, "show: %s", stderr)
	assert.Contains(t, stdout, "(this is not in a repository, so no team is set)")

	_, stderr, code = runCLI(t, se, "pipeline", "start", "roled", "--leader", "claude", "--evaluator", "djb", "--dry-run")
	assert.NotEqual(t, 0, code)
	assert.Contains(t, stderr, `for role "builder": this is not in a repository`)
}

func TestCLI_PipelineRefusesABlankHandle(t *testing.T) {
	se := pipelineRolesEnv(t)
	for _, flag := range []string{"--worker", "--evaluator"} {
		_, stderr, code := runCLI(t, se, "pipeline", "start", "roled", "--leader", "claude", flag, "", "--dry-run")
		assert.NotEqual(t, 0, code, flag)
		assert.Contains(t, stderr, flag+" is empty; name an identity or leave it out")
	}
}

// The refusals and show, through the real command with a team of several
// members.
func TestCLI_PipelineRolesSeveralMembers(t *testing.T) {
	se := pipelineRolesEnv(t)
	global := filepath.Join(se.home, ".punt-labs", "ethos")
	for _, h := range []string{"w2", "e2"} {
		require.NoError(t, os.WriteFile(filepath.Join(global, "identities", h+".yaml"),
			[]byte("name: "+h+"\nhandle: "+h+"\nkind: agent\n"), 0o600))
	}
	crew := func(members ...string) {
		body := "name: crew\nmembers:\n"
		for _, m := range members {
			handle, role, _ := strings.Cut(m, ":")
			body += "  - identity: " + handle + "\n    role: " + role + "\n"
		}
		require.NoError(t, os.WriteFile(filepath.Join(se.repo, ".punt-labs", "ethos", "teams", "crew.yaml"), []byte(body), 0o600))
	}
	start := []string{"pipeline", "start", "roled", "--leader", "claude", "--dry-run"}

	crew("test-agent:builder", "test-agent:checker", "w2:builder", "e2:checker")
	_, stderr, code := runCLI(t, se, start...)
	assert.NotEqual(t, 0, code)
	assert.Contains(t, stderr, "pass --stage-worker only=w2 and --stage-evaluator only=e2")
	_, stderr, code = runCLI(t, se, append(start, "--stage-worker", "only=w2", "--stage-evaluator", "only=e2")...)
	assert.Equal(t, 0, code, "the suggested flags pass every check: %s", stderr)

	stdout, stderr, code := runCLI(t, se, "pipeline", "show", "roled")
	require.Equal(t, 0, code, "show: %s", stderr)
	assert.Contains(t, stdout, "worker_role: builder (test-agent; also w2)")
	stdout, stderr, code = runCLI(t, se, "pipeline", "show", "roled", "--json")
	require.Equal(t, 0, code, "show: %s", stderr)
	assert.Contains(t, stdout, `"role_members"`)

	crew("ghost:builder", "djb:checker")
	_, stderr, code = runCLI(t, se, start...)
	assert.NotEqual(t, 0, code)
	assert.Contains(t, stderr, `team "crew" gives role "builder" to "ghost", which is not an identity here`)
}
