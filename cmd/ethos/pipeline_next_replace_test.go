//go:build !windows

package main

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/punt-labs/ethos/v4/internal/mission"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// abandonAndRunPrinted abandons stage's mission, runs the replacement command
// that next then prints, as a shell reads it, and returns both contracts.
func abandonAndRunPrinted(t *testing.T, run, stage string) (old, replacement *mission.Contract) {
	t.Helper()
	old = loadStage(t, run, stage)
	_, stderr, err := execRun(t, "mission", "abandon", old.MissionID, "--reason", "wrong scope")
	require.NoError(t, err, stderr)
	_, _, err = execRun(t, "pipeline", "next", run)
	require.Error(t, err)
	return old, runPrinted(t, run, old, err)
}

// runPrinted runs the replacement command that refusal prints for old, as a
// shell reads it, and returns the replacement.
func runPrinted(t *testing.T, run string, old *mission.Contract, refusal error) *mission.Contract {
	t.Helper()
	_, command, found := strings.Cut(refusal.Error(), "\nethos ")
	require.True(t, found, "no command on a line of its own in %q", refusal)

	out, err := exec.Command("sh", "-c", `printf '%s\0' `+command).Output()
	require.NoError(t, err, command)
	resetPipelineFlags(t)
	_, stderr, err := execRun(t, strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")...)
	require.NoError(t, err, "%s\n%s", command, stderr)

	ids, _, err := mission.RunMissionIDs(mustGetwd(t), run)
	require.NoError(t, err)
	replacement, err := missionStore().Load(ids[len(ids)-1])
	require.NoError(t, err)
	require.NotEqual(t, old.MissionID, replacement.MissionID)
	assert.Equal(t, old.MissionID, replacement.Replaces)
	return replacement
}

func assertSameTerms(t *testing.T, old, replacement *mission.Contract) {
	t.Helper()
	assert.Equal(t, old.Type, replacement.Type)
	assert.Equal(t, old.Worker, replacement.Worker)
	assert.Equal(t, old.Evaluator.Handle, replacement.Evaluator.Handle)
	assert.Equal(t, old.WriteSet, replacement.WriteSet)
	assert.Equal(t, old.SuccessCriteria, replacement.SuccessCriteria)
	assert.Equal(t, old.DependsOn, replacement.DependsOn)
	assert.Equal(t, old.Inputs.Ticket, replacement.Inputs.Ticket)
	assert.Equal(t, old.Budget, replacement.Budget)
}

func TestPipelineNext_PrintedReplacementRuns(t *testing.T) {
	tests := []struct {
		name    string
		context string
		want    func(old *mission.Contract) string
	}{
		{
			name:    "a short context is printed",
			context: "it's $HOME",
			want:    func(old *mission.Contract) string { return old.Context },
		},
		{
			name:    "a long context is pointed at",
			context: strings.Repeat("read all of this. ", 40),
			want: func(old *mission.Contract) string {
				return "Read the context of mission " + old.MissionID +
					" first: ethos mission show " + old.MissionID
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runStart(t)
			first := passFirst(t)
			_, stderr, err := execRun(t, "pipeline", "next", "q-1",
				"--context", tt.context, "--criteria", `the "findings" aren't lost`, "--budget-minutes", "9")
			require.NoError(t, err, stderr)

			old, replacement := abandonAndRunPrinted(t, "q-1", "review")
			assertSameTerms(t, old, replacement)
			assert.Equal(t, []string{first}, replacement.DependsOn)
			assert.Equal(t, tt.want(old), replacement.Context)
		})
	}
}

// The refusal of a mission whose dependency failed prints the same command.
func TestMissionClose_PrintedReplacementOfAFailedDependencyRuns(t *testing.T) {
	runStart(t)
	old := loadStage(t, "q-1", "implement")
	_, stderr, err := execRun(t, "mission", "dispatch", "--pipeline", "q-1", "--depends-on", old.MissionID,
		"--worker", "bwk", "--evaluator", "djb", "--write-set", "late.md", "--criteria", "done")
	require.NoError(t, err, stderr)
	ids, _, err := mission.RunMissionIDs(mustGetwd(t), "q-1")
	require.NoError(t, err)
	late := ids[len(ids)-1]
	_, stderr, err = execRun(t, "mission", "abandon", old.MissionID, "--reason", "wrong scope")
	require.NoError(t, err, stderr)

	_, _, err = execRun(t, "mission", "close", late)
	require.Error(t, err)
	resetPipelineFlags(t)
	replacement := runPrinted(t, "q-1", old, err)
	assertSameTerms(t, old, replacement)
}

// A git stage claims no files, and its replacement command must still run.
func TestPipelineNext_PrintedReplacementOfAStageWithNoWriteSet(t *testing.T) {
	gitStageRepo(t)
	old, replacement := abandonAndRunPrinted(t, "gs-1", "open")
	require.Empty(t, old.WriteSet)
	assertSameTerms(t, old, replacement)
}

func TestPipeline_SessionThatDoesNotResolveNamesTheClaim(t *testing.T) {
	for _, verb := range []string{"start", "next"} {
		t.Run(verb, func(t *testing.T) {
			home := pipelineInProcessEnv(t)
			seedPipelineYAML(t, home, "quick-test", quickPipeline)
			t.Setenv("ETHOS_SESSION", "")
			start := []string{
				"pipeline", "start", "quick-test", "--id", "q-1", "--leader", "claude",
				"--worker", "bwk", "--evaluator", "djb", "--var", "target=internal/foo/",
			}
			args, stage := start, "implement"
			if verb == "next" {
				_, stderr, err := execRun(t, start...)
				require.NoError(t, err, stderr)
				passFirst(t)
				args, stage = []string{"pipeline", "next", "q-1"}, "review"
			}
			t.Setenv("ETHOS_SESSION", "stale-session")

			_, stderr, err := execRunCapturingStderr(t, args...)
			require.NoError(t, err, stderr)
			id := stageMissions(t, "q-1")[stage]
			assert.NotContains(t, stderr, "mission pipeline")
			assert.Regexp(t, `ethos: pipeline `+verb+`: .*ethos mission claim `+id+`.*: .*stale-session`, stderr)
		})
	}
}
