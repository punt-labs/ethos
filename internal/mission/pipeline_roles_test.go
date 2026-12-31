package mission

import (
	"testing"
	"time"

	"github.com/punt-labs/ethos/v4/internal/team"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// rolesPipeline is one stage that names a role for its worker and evaluator.
func rolesPipeline() *Pipeline {
	return &Pipeline{Name: "p", Stages: []Stage{{
		Name: "a", Archetype: "implement", WriteSet: []string{"x/a.go"}, SuccessCriteria: []string{"ok"},
		WorkerRole: "implementer", EvaluatorRole: "reviewer",
	}}}
}

func rolesTeam(members ...team.Member) TeamBinding {
	return TeamBinding{Team: &team.Team{Name: "crew", Members: members}}
}

var fullCrew = []team.Member{
	{Identity: "bwk", Role: "implementer"},
	{Identity: "second", Role: "implementer"},
	{Identity: "rsc", Role: "reviewer"},
}

func TestExpandPipeline_RoleOrder(t *testing.T) {
	for name, tc := range map[string]struct {
		stageWorker string
		flag        map[string]string
		want        string
	}{
		"role beats the run-wide default": {"", nil, "bwk"},
		"the stage's handle beats a role": {"own", nil, "own"},
		"the stage flag beats the handle": {"own", map[string]string{"a": "flag"}, "flag"},
		"the stage flag beats a role":     {"", map[string]string{"a": "flag"}, "flag"},
	} {
		t.Run(name, func(t *testing.T) {
			p := rolesPipeline()
			p.Stages[0].Worker = tc.stageWorker
			got, err := ExpandPipeline(p, PipelineParams{
				Leader: "claude", Worker: "dflt", StageWorkers: tc.flag, Team: rolesTeam(fullCrew...),
			}, nil, time.Now())
			require.NoError(t, err)
			assert.Equal(t, tc.want, got[0].Worker)
			assert.Equal(t, "rsc", got[0].Evaluator.Handle)
			assert.Equal(t, tc.stageWorker, p.Stages[0].Worker, "the caller's template is not changed")
		})
	}
}

func TestExpandPipeline_RoleRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		params PipelineParams
		want   []string
	}{
		"no member, even with a default": {
			PipelineParams{Worker: "w", Evaluator: "e", Team: rolesTeam(fullCrew[0])},
			[]string{`stage "a"`, `no member of team "crew" holds role "reviewer"`, "stage_evaluators"},
		},
		"one identity for both": {
			PipelineParams{Team: rolesTeam(team.Member{Identity: "bwk", Role: "implementer"}, team.Member{Identity: "bwk", Role: "reviewer"})},
			[]string{`stage "a"`, `"bwk" is both worker (role "implementer") and evaluator (role "reviewer")`},
		},
		"a flag equal to the role's member": {
			PipelineParams{StageWorkers: map[string]string{"a": "rsc"}, Team: rolesTeam(fullCrew...)},
			[]string{`stage "a"`, `"rsc" is both worker and evaluator (role "reviewer")`},
		},
		"no team": {
			PipelineParams{Team: TeamBinding{Missing: "set team: <name> in .punt-labs/ethos.yaml"}},
			[]string{`stage "a"`, `role "implementer"`, "set team: <name>", "pass worker"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			tc.params.Leader = "claude"
			_, err := ExpandPipeline(rolesPipeline(), tc.params, nil, time.Now())
			require.Error(t, err)
			for _, want := range tc.want {
				assert.Contains(t, err.Error(), want)
			}
		})
	}
}

func TestExpandPipeline_NoTeamButEveryHandleSupplied(t *testing.T) {
	got, err := ExpandPipeline(rolesPipeline(), PipelineParams{
		Leader: "claude", Worker: "w", Evaluator: "e", Team: TeamBinding{Missing: "no team"},
	}, nil, time.Now())
	require.NoError(t, err)
	assert.Equal(t, "w", got[0].Worker)
	assert.Equal(t, "e", got[0].Evaluator.Handle)
}
