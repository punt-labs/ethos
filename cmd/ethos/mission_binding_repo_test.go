//go:build linux || darwin

package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/punt-labs/ethos/v4/internal/mission"
	"github.com/punt-labs/ethos/v4/internal/session"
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

// spawnAgent runs the PreToolUse hook for a general-purpose Agent spawn of the
// bound session in se.repo.
func spawnAgent(t *testing.T, se *cliSubprocessEnv) (stdout, stderr string) {
	t.Helper()
	cmd := exec.Command(ethosBinary, "hook", "pre-tool-use")
	cmd.Dir = se.repo
	cmd.Env = append(withForcedNotUnderClaudeCode(se.env), "ETHOS_QUIET_ADVICE=1")
	cmd.Stdin = strings.NewReader(`{"session_id":"` + boundSession +
		`","tool_name":"Agent","tool_input":{"subagent_type":"general-purpose"}}`)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	require.NoError(t, cmd.Run(), errOut.String())
	return out.String(), errOut.String()
}

// A claim on a mission of another repository does not deny a spawn here. A
// contract that is held here and does not load still does.
func TestClaimedMissionOfAnotherRepositoryDoesNotDenySpawns(t *testing.T) {
	a, b := twoRepos(t) // a's contract holds only an ID, so it does not load

	stdout, stderr := spawnAgent(t, b)
	assert.NotContains(t, stdout, `"deny"`)
	assert.NotContains(t, stdout, boundMission)
	assert.Equal(t, 1, strings.Count(stderr, "\n"), stderr)
	assert.Contains(t, stderr, boundMission)
	assert.Contains(t, stderr, "does not hold")

	stdout, stderr = spawnAgent(t, a)
	assert.Contains(t, stdout, `"deny"`, stderr)
	assert.Contains(t, stdout, "failed to load")

	// The claim is still a's: b did not clear it.
	got, err := mission.ReadActiveMission(filepath.Join(a.home, ".punt-labs", "ethos"), boundSession)
	require.NoError(t, err)
	assert.Equal(t, boundMission, got)
}

// A pending dispatch of a mission this repository does not hold neither denies
// a spawn here nor takes it, and stays pending.
func TestPendingDispatchOfAnotherRepositoryLeavesSpawnsAlone(t *testing.T) {
	a, b := twoRepos(t)
	global := filepath.Join(a.home, ".punt-labs", "ethos")
	require.NoError(t, mission.ClearActiveMission(global, boundSession))

	seedEvaluator(t, global)
	id := createMission(t, outside(t, a))

	for _, mid := range []string{boundMission, id} {
		t.Run(mid, func(t *testing.T) {
			require.NoError(t, mission.ClearDispatchPending(global, boundSession))
			require.NoError(t, mission.WriteDispatchPending(global, boundSession, mid, "general-purpose"))

			stdout, stderr := spawnAgent(t, b)
			assert.NotContains(t, stdout, `"deny"`, stderr)
			assert.NotContains(t, stdout, mid)
			assert.Contains(t, stderr, mid)

			pending, _, err := mission.ReadDispatchPending(global, boundSession)
			require.NoError(t, err)
			assert.Len(t, pending, 1)
		})
	}
}

// outside returns se run from a directory in no repository.
func outside(t *testing.T, se *cliSubprocessEnv) *cliSubprocessEnv {
	t.Helper()
	return &cliSubprocessEnv{home: se.home, repo: t.TempDir(), env: se.env}
}

// createMission creates a mission from se.repo and returns its ID. The
// evaluator must be seeded in the global tree first.
func createMission(t *testing.T, se *cliSubprocessEnv) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "contract.yaml")
	require.NoError(t, os.WriteFile(file, []byte(`leader: claude
worker: general-purpose
evaluator:
  handle: djb
write_set:
  - docs/
success_criteria:
  - done
budget:
  rounds: 1
`), 0o600))
	stdout, stderr, code := runCLI(t, se, "--json", "mission", "create", "--file", file)
	require.Zero(t, code, stdout+stderr)
	var c struct {
		MissionID string `json:"mission_id"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &c), stdout)
	require.NotEmpty(t, c.MissionID)
	return c.MissionID
}

// claim succeeds where the mission is held, and outside any repository; it
// refuses in a repository that does not hold the mission.
func TestMissionClaimRefusesARepositoryWithoutTheMission(t *testing.T) {
	a, b := twoRepos(t)
	global := filepath.Join(a.home, ".punt-labs", "ethos")
	require.NoError(t, session.NewStore(global).Create(boundSession,
		session.Participant{AgentID: "jim", Persona: "jim"},
		session.Participant{AgentID: "claude", Persona: "claude", Parent: "jim"},
		"", ""))

	seedEvaluator(t, global)
	held := createMission(t, a)
	nowhere := createMission(t, outside(t, a)) // in the global tree only
	sub := &cliSubprocessEnv{home: a.home, repo: filepath.Join(a.repo, "sub"), env: a.env}
	require.NoError(t, os.MkdirAll(sub.repo, 0o755))

	tests := []struct {
		name    string
		se      *cliSubprocessEnv
		id      string
		refused string // the repository the refusal names; "" when the claim works
	}{
		{"the mission's repository", a, held, ""},
		{"a subdirectory of it", sub, held, ""},
		{"a linked worktree of it", linkedWorktree(t, a), held, ""},
		{"another repository", b, held, b.repo},
		{"a repository, mission in the global tree only", a, nowhere, a.repo},
		{"outside any repository", outside(t, a), nowhere, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.NoError(t, mission.ClearActiveMission(global, boundSession))
			stdout, stderr, code := runCLI(t, tt.se, "mission", "claim", tt.id)
			got, err := mission.ReadActiveMission(global, boundSession)
			require.NoError(t, err)
			if tt.refused == "" {
				require.Zero(t, code, stderr)
				assert.Equal(t, tt.id, got)
				return
			}
			assert.NotZero(t, code, stdout)
			assert.Empty(t, got)
			assert.Contains(t, stderr, tt.id)
			repo, err := filepath.EvalSymlinks(tt.refused)
			require.NoError(t, err)
			assert.Contains(t, stderr, repo)
			assert.Contains(t, stderr, "repository that holds the mission")
		})
	}
}

// claim refuses when the repository cannot be located, names the cause and
// leaves no claim: a failed lookup is not "outside any repository".
func TestMissionClaimRefusesWhenTheRepositoryCannotBeLocated(t *testing.T) {
	a, _ := twoRepos(t)
	global := filepath.Join(a.home, ".punt-labs", "ethos")
	require.NoError(t, session.NewStore(global).Create(boundSession,
		session.Participant{AgentID: "jim", Persona: "jim"},
		session.Participant{AgentID: "claude", Persona: "claude", Parent: "jim"},
		"", ""))
	seedEvaluator(t, global)
	id := createMission(t, outside(t, a))
	require.NoError(t, mission.ClearActiveMission(global, boundSession))

	noStore := t.TempDir() // an override with no .punt-labs/ethos is refused
	broken := &cliSubprocessEnv{home: a.home, repo: a.repo,
		env: append(a.env[:len(a.env):len(a.env)], "ETHOS_REPO_ROOT="+noStore)}
	stdout, stderr, code := runCLI(t, broken, "mission", "claim", id)
	assert.NotZero(t, code, stdout)
	assert.Contains(t, stderr, "ETHOS_REPO_ROOT")
	assert.Contains(t, stderr, noStore)
	got, err := mission.ReadActiveMission(global, boundSession)
	require.NoError(t, err)
	assert.Empty(t, got)
}

// A commit that cannot tell whether the repository holds the claimed mission
// gets no trailer, and says why.
func TestCommitMsgSaysWhyWhenTheContractCannotBeLookedFor(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a directory with no permissions")
	}
	a, _ := twoRepos(t)
	dir := filepath.Join(a.repo, ".punt-labs", "ethos", "missions", boundMission)
	require.NoError(t, os.Chmod(dir, 0))
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })

	p := filepath.Join(a.repo, "MSG")
	require.NoError(t, os.WriteFile(p, []byte("subject\n"), 0o600))
	_, stderr, code := runCLI(t, a, "hook", "commit-msg", p)
	require.Zero(t, code, stderr)
	got, err := os.ReadFile(p)
	require.NoError(t, err)
	assert.Equal(t, "subject\n", string(got))
	assert.Contains(t, stderr, `no trailer added: looking for the contract of mission "`+boundMission+`"`)
	assert.Contains(t, stderr, "permission denied")
}
