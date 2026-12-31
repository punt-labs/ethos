package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSubagentStopWorktreeBashProcessSubstitution(t *testing.T) {
	repo, home := t.TempDir(), t.TempDir()
	runGit(t, repo, "init", "-q")
	markHookFixtureEnabled(t, repo)
	dir := filepath.Join(repo, ".punt-labs", "ethos", "checks")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "snapshots"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(repo, ".punt-labs", "ethos.yaml"), []byte("checks: project\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "project.yaml"), []byte(`name: project
checks:
  - {name: process-substitution, stage: handoff, files: all, run: [bash, -e, gate.sh]}
`), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "snapshots", "project.yaml"), []byte(`checks:
  process-substitution:
    profile: linux-worktree-v1
    epoch: process-substitution-v1
    sources: {mode: worktree}
`), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(repo, "gate.sh"), []byte(`test "$(cat <(echo ok))" = ok`+"\n"), 0o600))
	runGit(t, repo, "add", "--", ".punt-labs/ethos.yaml", ".punt-labs/ethos/checks", "gate.sh")
	runGit(t, repo, "commit", "-qm", "process substitution fixture")
	// Every agent that stops below starts before the change, so each is
	// gated on the same content.
	startSubagents(t, func(name string) *exec.Cmd { return loggingProcess(t, home, repo, "hook", name) },
		"worker", "second", "third", "fourth")
	commitChange(t, repo)

	cmd := loggingProcess(t, home, repo, "hook", "subagent-stop")
	cmd.Stdin = strings.NewReader(`{"session_id":"fixture","agent_id":"worker","agent_type":"implementer"}`)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)
	if strings.Contains(string(out), "isolation unavailable on this host") ||
		strings.Contains(string(out), "make mount propagation private: permission denied") ||
		strings.Contains(string(out), "make mount propagation private: operation not permitted") {
		t.Skipf("sandbox unavailable: %s", out)
	}
	require.NotContains(t, string(out), "systemMessage")
	require.NotContains(t, string(out), `"decision":"block"`)
	require.Regexp(t, `Check finished .*check=process-substitution outcome=completed`, diagnosticLog(t, home))

	t.Run("build identity", func(t *testing.T) {
		run := func(binary, agent string) {
			t.Helper()
			cmd := loggingProcess(t, home, repo, "hook", "subagent-stop")
			cmd.Path = binary
			cmd.Args[0] = binary
			cmd.Stdin = strings.NewReader(`{"session_id":"fixture","agent_id":"` + agent + `","agent_type":"implementer"}`)
			out, err := cmd.CombinedOutput()
			require.NoError(t, err, "%s", out)
			require.NotContains(t, string(out), "systemMessage")
		}
		run(ethosBinary, "second")
		const reused = "check=process-substitution outcome=reused"
		const missed = "check=process-substitution outcome=miss"
		before := diagnosticLog(t, home)
		require.Equal(t, 1, strings.Count(before, reused))
		require.Equal(t, 1, strings.Count(before, missed))

		// Linux ignores trailing bytes when loading ELF. Keep the runner's
		// behavior identical while giving it a distinct executable digest.
		candidate := filepath.Join(t.TempDir(), "ethos")
		executable, err := os.ReadFile(ethosBinary)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(candidate, append(executable, '2'), 0o700))
		run(candidate, "third")
		after := diagnosticLog(t, home)
		require.Equal(t, 1, strings.Count(after, reused))
		require.Equal(t, 2, strings.Count(after, missed))
		run(candidate, "fourth")
		require.Equal(t, 2, strings.Count(diagnosticLog(t, home), reused))
	})
}

// startSubagents starts a session and then each agent through the real hooks:
// a stop says it cannot compare when no start recorded the repository.
func startSubagents(t *testing.T, hook func(name string) *exec.Cmd, agents ...string) {
	t.Helper()
	run := func(name, payload string) {
		cmd := hook(name)
		cmd.Stdin = strings.NewReader(payload)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", out)
		require.NotContains(t, string(out), "handoff state not recorded")
		require.NotContains(t, string(out), "failed to join")
	}
	run("session-start", `{"session_id":"fixture"}`)
	for _, agent := range agents {
		run("subagent-start", `{"session_id":"fixture","agent_id":"`+agent+`","agent_type":"implementer"}`)
	}
}

// commitChange is the change a started subagent answers for. It leaves the
// checkout clean.
func commitChange(t *testing.T, root string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(root, "change.txt"), []byte("change\n"), 0o600))
	runGit(t, root, "add", "--", "change.txt")
	runGit(t, root, "commit", "-qm", "subagent change")
}
