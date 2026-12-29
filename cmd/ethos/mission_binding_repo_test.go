//go:build linux || darwin

package main

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/punt-labs/ethos/v4/internal/mission"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	boundSession = "sess-binding-repo"
	boundMission = "m-2026-12-29-901"
	boundDeleg   = "d-2026-12-29-901"
)

// twoRepos returns repository a, which holds the contract of boundMission, and
// repository b, which does not. Both share one HOME, and the one session is
// claimed to boundMission with a delegation bound under it.
func twoRepos(t *testing.T) (a, b *cliSubprocessEnv) {
	t.Helper()
	a = enabledHookRepo(t)
	other := enabledHookRepo(t)
	a.env = append(a.env, "ETHOS_SESSION="+boundSession)
	b = &cliSubprocessEnv{home: a.home, repo: other.repo, env: a.env}

	contract := filepath.Join(a.repo, ".punt-labs", "ethos", "missions", boundMission, "contract.yaml")
	require.NoError(t, os.MkdirAll(filepath.Dir(contract), 0o755))
	require.NoError(t, os.WriteFile(contract, []byte("mission_id: "+boundMission+"\n"), 0o644))

	global := filepath.Join(a.home, ".punt-labs", "ethos")
	require.NoError(t, mission.WriteActiveMission(global, boundSession, boundMission))
	require.NoError(t, mission.WriteDelegationBinding(global, boundSession, mission.DelegationBinding{
		DelegationID:  boundDeleg,
		MissionID:     boundMission,
		ParentSession: boundSession,
	}))
	return a, b
}

// linkedWorktree commits in se.repo and returns a linked worktree of it.
func linkedWorktree(t *testing.T, se *cliSubprocessEnv) *cliSubprocessEnv {
	t.Helper()
	wt := se.repo + "-wt" // the message file and the store share a filesystem
	t.Cleanup(func() { _ = os.RemoveAll(wt) })
	for _, args := range [][]string{
		{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "core.hooksPath=/dev/null", "commit", "--allow-empty", "-qm", "init"},
		{"-c", "core.hooksPath=/dev/null", "worktree", "add", "-q", wt},
	} {
		cmd := exec.Command("git", append([]string{"-C", se.repo}, args...)...)
		cmd.Env = se.env
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
	}
	markHookFixtureEnabled(t, wt)
	return &cliSubprocessEnv{home: se.home, repo: wt, env: se.env}
}

// A commit gets the session's Mission and Delegation trailers only in the
// repository that holds the mission's contract.
func TestCommitTrailersStayInTheMissionsRepository(t *testing.T) {
	a, b := twoRepos(t)
	tests := []struct {
		name string
		se   *cliSubprocessEnv
		want bool
	}{
		{"the mission's repository", a, true},
		{"a linked worktree of it", linkedWorktree(t, a), true},
		{"another repository", b, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := filepath.Join(tt.se.repo, "MSG")
			require.NoError(t, os.WriteFile(p, []byte("subject\n"), 0o600))
			_, stderr, code := runCLI(t, tt.se, "hook", "commit-msg", p)
			require.Zero(t, code, stderr)
			got, err := os.ReadFile(p)
			require.NoError(t, err)
			if !tt.want {
				assert.Equal(t, "subject\n", string(got))
				return
			}
			assert.Contains(t, string(got), "Mission: "+boundMission)
			assert.Contains(t, string(got), "Delegation: "+boundDeleg)
		})
	}
}

// Audit lines carry the session's mission and delegation only in the
// repository that holds the mission's contract.
func TestAuditLinesStayInTheMissionsRepository(t *testing.T) {
	a, b := twoRepos(t)
	tests := []struct {
		name  string
		se    *cliSubprocessEnv
		store string // whose local zone the line lands in
		env   []string
		want  bool
	}{
		{"the mission's repository", a, a.repo, nil, true},
		{"a linked worktree of it", linkedWorktree(t, a), a.repo, nil, true},
		{"another repository", b, b.repo, nil, false},
		{"another repository, IDs in the environment", b, b.repo,
			[]string{"MISSION_ID=" + boundMission, "DELEGATION_ID=" + boundDeleg}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			live := filepath.Join(tt.store, ".punt-labs", "local", "ethos", "sessions", boundSession+".audit.jsonl")
			require.NoError(t, os.RemoveAll(live))

			cmd := exec.Command(ethosBinary, "hook", "audit-log")
			cmd.Dir = tt.se.repo
			cmd.Env = append(withForcedNotUnderClaudeCode(tt.se.env), tt.env...)
			stdin, err := cmd.StdinPipe()
			require.NoError(t, err)
			var out bytes.Buffer
			cmd.Stdout, cmd.Stderr = &out, &out
			require.NoError(t, cmd.Start())
			_, err = io.WriteString(stdin, `{"session_id":"`+boundSession+`","tool_name":"Bash","tool_input":{"command":"true"}}`)
			require.NoError(t, err)
			require.NoError(t, stdin.Close())
			require.NoError(t, cmd.Wait(), out.String())

			line, err := os.ReadFile(live)
			require.NoError(t, err, out.String())
			if !tt.want {
				assert.NotContains(t, string(line), boundMission)
				assert.NotContains(t, string(line), boundDeleg)
				return
			}
			assert.Contains(t, string(line), `"contract_id":"`+boundMission+`"`)
			assert.Contains(t, string(line), `"delegation_id":"`+boundDeleg+`"`)
		})
	}
}

// A session bound to a mission in the global tree that another repository
// owns does work in b. Neither import nor migrate in b then copies it.
func TestImportAndMigrateLeaveAForeignMission(t *testing.T) {
	_, b := twoRepos(t)
	const foreign = "m-2026-12-29-902"
	global := filepath.Join(b.home, ".punt-labs", "ethos")
	require.NoError(t, os.MkdirAll(filepath.Join(global, "missions"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(global, "missions", foreign+".yaml"),
		[]byte("mission_id: "+foreign+"\n"), 0o600))
	require.NoError(t, mission.WriteActiveMission(global, boundSession, foreign))
	require.NoError(t, mission.WriteDelegationBinding(global, boundSession, mission.DelegationBinding{
		DelegationID: boundDeleg, MissionID: foreign, ParentSession: boundSession,
	}))

	cmd := exec.Command(ethosBinary, "hook", "audit-log")
	cmd.Dir = b.repo
	cmd.Env = withForcedNotUnderClaudeCode(b.env)
	stdin, err := cmd.StdinPipe()
	require.NoError(t, err)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	require.NoError(t, cmd.Start())
	_, err = io.WriteString(stdin, `{"session_id":"`+boundSession+`","tool_name":"Bash","tool_input":{"command":"true"}}`)
	require.NoError(t, err)
	require.NoError(t, stdin.Close())
	require.NoError(t, cmd.Wait(), out.String())

	res, err := mission.ImportGlobalMissions(global, b.repo, b.repo)
	require.NoError(t, err)
	assert.Empty(t, res.Imported)
	var migrated bytes.Buffer
	require.NoError(t, mission.MigrateMission(global, b.repo, b.repo, foreign, false, &migrated))
	assert.Equal(t, "skip "+foreign+": no repo session\n", migrated.String())
	assert.NoDirExists(t, filepath.Join(b.repo, ".punt-labs", "ethos", "missions", foreign))
}
