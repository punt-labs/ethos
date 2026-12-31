package mission

import (
	"os"
	"path/filepath"
	"slices"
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
		"the run-wide flag beats a role":  {"", nil, "dflt"},
		"the stage's handle beats both":   {"own", nil, "own"},
		"the stage flag beats the handle": {"own", map[string]string{"a": "flag"}, "flag"},
		"the stage flag beats both":       {"", map[string]string{"a": "flag"}, "flag"},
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

func TestExpandPipeline_RoleDecidesWithoutFlags(t *testing.T) {
	got, err := ExpandPipeline(rolesPipeline(), PipelineParams{Leader: "claude", Team: rolesTeam(fullCrew...)}, nil, time.Now())
	require.NoError(t, err)
	assert.Equal(t, "bwk", got[0].Worker)
	assert.Equal(t, "rsc", got[0].Evaluator.Handle)
}

func TestExpandPipeline_RoleRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		params PipelineParams
		want   []string
	}{
		"no member": {
			PipelineParams{Team: rolesTeam(fullCrew[0])},
			[]string{`stage "a"`, `no member of team "crew" holds role "reviewer"`, "stage_evaluators"},
		},
		"one identity for both": {
			PipelineParams{Team: rolesTeam(team.Member{Identity: "bwk", Role: "implementer"}, team.Member{Identity: "bwk", Role: "reviewer"})},
			[]string{`stage "a"`, `"bwk" is both worker (role "implementer") and evaluator (role "reviewer")`},
		},
		"a flag equal to the role's member": {
			PipelineParams{StageWorkers: map[string]string{"a": "rsc"}, Team: rolesTeam(fullCrew...)},
			[]string{`stage "a"`, `"rsc" is both worker (from stage_workers) and evaluator (role "reviewer")`},
		},
		"the run-wide flag equal to the role's member": {
			PipelineParams{ArgPrefix: "--", Worker: "rsc", Team: rolesTeam(fullCrew...)},
			[]string{`stage "a"`, `"rsc" is both worker (from --worker) and evaluator (role "reviewer")`},
		},
		"the role's member equal to the evaluator flag": {
			PipelineParams{ArgPrefix: "--", Evaluator: "bwk", Team: rolesTeam(fullCrew...)},
			[]string{`stage "a"`, `"bwk" is both worker (role "implementer") and evaluator (from --evaluator)`},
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

func TestBindTeam(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "teams"), 0o700))
	write := func(name, body string) {
		require.NoError(t, os.WriteFile(filepath.Join(root, "teams", name+".yaml"), []byte(body), 0o600))
	}
	write("crew", "name: crew\nmembers:\n  - identity: bwk\n    role: implementer\n")
	write("bundled", "name: bundled\nmembers:\n  - identity: rsc\n    role: implementer\n")
	write("damaged", "name: [\n")
	teams := team.NewLayeredStore(root, t.TempDir())

	for name, tc := range map[string]struct {
		config, bundle string
		holder         string
		missing        []string
	}{
		"the configured team":             {config: "crew", holder: "bwk"},
		"the configured team wins":        {config: "crew", bundle: "bundled", holder: "bwk"},
		"the bundle's name":               {bundle: "bundled", holder: "rsc"},
		"no name":                         {missing: []string{"no team is set", "team: <name>", ".punt-labs/ethos.yaml"}},
		"a team that does not exist":      {config: "nobody", missing: []string{`team "nobody": team not found`, "teams/nobody.yaml", "or change team: in"}},
		"a bundle with no team":           {bundle: "nobody", missing: []string{`team "nobody": team not found`, "or add team: <name> to"}},
		"a team file that cannot be read": {config: "damaged", missing: []string{`team "damaged" cannot be read`, filepath.Join(root, "teams", "damaged.yaml")}},
	} {
		t.Run(name, func(t *testing.T) {
			b := BindTeam(tc.config, tc.bundle, teams)
			assert.Equal(t, tc.holder, b.Holder("implementer"))
			assert.Equal(t, tc.missing == nil, b.Team != nil)
			if tc.missing == nil {
				assert.Empty(t, b.Missing)
			}
			for _, want := range tc.missing {
				assert.Contains(t, b.Missing, want)
			}
		})
	}
}

func TestTeamBindingHolder(t *testing.T) {
	b := rolesTeam(fullCrew...)
	assert.Equal(t, "bwk", b.Holder("implementer"), "the first member listed")
	assert.Equal(t, "rsc", b.Holder("reviewer"))
	assert.Empty(t, b.Holder("architect"), "no member")
	assert.Empty(t, b.Holder(""), "no role")
	assert.Empty(t, TeamBinding{}.Holder("implementer"), "no team")
}

func TestShow(t *testing.T) {
	p := rolesPipeline()

	got := Show(p, rolesTeam(fullCrew[0]))
	assert.Equal(t, "crew", got.Team)
	assert.Empty(t, got.Missing)
	require.Len(t, got.Stages, 1)
	assert.Equal(t, "implementer", got.Stages[0].WorkerRole)
	assert.Equal(t, "bwk", got.Stages[0].WorkerRoleMember)
	assert.Empty(t, got.Stages[0].EvaluatorRoleMember, "no member holds reviewer")

	got = Show(p, TeamBinding{Missing: "why not"})
	assert.Empty(t, got.Team)
	assert.Equal(t, "why not", got.Missing)
	assert.Empty(t, got.Stages[0].WorkerRoleMember)

	plain := twoStagePipeline()
	for _, b := range []TeamBinding{rolesTeam(fullCrew...), {Missing: "why not"}} {
		got = Show(plain, b)
		assert.Empty(t, got.Team, "a template with no role has no use for a team")
		assert.Empty(t, got.Missing)
		assert.Len(t, got.Stages, 2)
	}
}

func TestNamesRoles(t *testing.T) {
	assert.False(t, twoStagePipeline().NamesRoles())
	assert.True(t, (&Pipeline{Stages: []Stage{{WorkerRole: "a"}}}).NamesRoles())
	assert.True(t, (&Pipeline{Stages: []Stage{{}, {EvaluatorRole: "a"}}}).NamesRoles())
}

func TestRoleLine(t *testing.T) {
	assert.Equal(t, "reviewer (rsc)", RoleLine("reviewer", "rsc", nil, true))
	assert.Equal(t, "reviewer (rsc; also bob, cy)", RoleLine("reviewer", "rsc", []string{"bob", "cy"}, true))
	assert.Equal(t, "reviewer (no member)", RoleLine("reviewer", "", nil, true))
	assert.Equal(t, "reviewer", RoleLine("reviewer", "", nil, false))
}

// Each refusal names the stage and what to change, in the caller's spelling.
func TestResolveStagesRefusals(t *testing.T) {
	bare := Stage{Name: "a"}
	roled := rolesPipeline().Stages[0]
	for name, tc := range map[string]struct {
		stage  Stage
		params PipelineParams
		want   []string
	}{
		"neither handle nor role": {bare, PipelineParams{}, []string{
			`stage "a" has no worker (set stage.worker or pass worker)`,
			`stage "a" has no evaluator (set stage.evaluator or pass evaluator)`,
		}},
		"a role and no team": {roled, PipelineParams{ArgPrefix: "--", Team: TeamBinding{Missing: "why not"}}, []string{
			`stage "a" has no worker for role "implementer": why not (or pass --worker)`,
			`stage "a" has no evaluator for role "reviewer": why not (or pass --evaluator)`,
		}},
		"a role no member holds": {roled, PipelineParams{ArgPrefix: "--", Team: rolesTeam(fullCrew[2])}, []string{
			`stage "a": no member of team "crew" holds role "implementer" for its worker (add one to the team, or pass --stage-worker)`,
		}},
		"both from roles": {roled, PipelineParams{Team: rolesTeam(
			team.Member{Identity: "x", Role: "implementer"}, team.Member{Identity: "x", Role: "reviewer"})}, []string{
			`stage "a": "x" is both worker (role "implementer") and evaluator (role "reviewer"); give one role to another identity and take it from "x"`,
		}},
		"the template's handle and a role": {
			Stage{Name: "a", Worker: "rsc", EvaluatorRole: "reviewer"},
			PipelineParams{Team: rolesTeam(fullCrew...)},
			[]string{`stage "a": "rsc" is both worker and evaluator (role "reviewer"); name another identity`},
		},
		"a stage flag and a role": {
			roled,
			PipelineParams{ArgPrefix: "--", StageEvaluators: map[string]string{"a": "bwk"}, Team: rolesTeam(fullCrew...)},
			[]string{`stage "a": "bwk" is both worker (role "implementer") and evaluator (from --stage-evaluator); name another identity`},
		},
		"a run-wide argument and a role": {
			roled,
			PipelineParams{Worker: "rsc", Team: rolesTeam(fullCrew...)},
			[]string{`stage "a": "rsc" is both worker (from worker) and evaluator (role "reviewer"); name another identity`},
		},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := resolveStages(&Pipeline{Name: "p", Stages: []Stage{tc.stage}}, tc.params)
			require.Error(t, err)
			assert.Nil(t, got)
			for _, want := range tc.want {
				assert.Contains(t, err.Error(), want)
			}
		})
	}
}

// One identity for both with no role involved is left to the store's own
// self-verification check.
func TestResolveStagesLeavesSameHandlesWithoutRoles(t *testing.T) {
	got, err := resolveStages(twoStagePipeline(), PipelineParams{Worker: "w", Evaluator: "w"})
	require.NoError(t, err)
	assert.Equal(t, "w", got.Stages[0].Worker)
	assert.Equal(t, "w", got.Stages[0].Evaluator)
}

func TestShowSeveralMembersAndOwnHandles(t *testing.T) {
	p := rolesPipeline()
	p.Stages[0].Evaluator = "own"
	got := Show(p, rolesTeam(fullCrew...))
	assert.Equal(t, "bwk", got.Stages[0].WorkerRoleMember)
	assert.Equal(t, []string{"second"}, got.Stages[0].WorkerRoleOthers)
	assert.Empty(t, got.Stages[0].EvaluatorRoleMember, "the stage names its own evaluator")
	assert.Empty(t, got.Stages[0].EvaluatorRoleOthers)
}

// A handle a role gives must be an identity; one the caller names is left to
// the checks every contract gets.
func TestExpandPipeline_RoleHolderMustExist(t *testing.T) {
	params := PipelineParams{Leader: "claude", ArgPrefix: "--", Team: rolesTeam(fullCrew...),
		Exists: func(h string) bool { return h == "rsc" }}
	_, err := ExpandPipeline(rolesPipeline(), params, nil, time.Now())
	require.Error(t, err)
	assert.Contains(t, err.Error(), `stage "a": team "crew" gives role "implementer" to "bwk", which is not an identity here`)
	assert.Contains(t, err.Error(), "--stage-worker")

	params.Worker = "typed"
	_, err = ExpandPipeline(rolesPipeline(), params, nil, time.Now())
	require.NoError(t, err)
}

// Replacing one side cannot work while one identity holds both roles, so the
// refusal names two other members, one for each.
func TestExpandPipeline_SameIdentityNamesOtherHolders(t *testing.T) {
	both := []team.Member{{Identity: "x", Role: "implementer"}, {Identity: "x", Role: "reviewer"}}
	with := func(more ...team.Member) PipelineParams {
		return PipelineParams{ArgPrefix: "--", Team: rolesTeam(append(slices.Clone(both), more...)...)}
	}
	worker := team.Member{Identity: "w", Role: "implementer"}
	evaluator := team.Member{Identity: "e", Role: "reviewer"}

	_, err := resolveStages(rolesPipeline(), with(worker, evaluator))
	require.Error(t, err)
	assert.Contains(t, err.Error(), `"w" and "e" also hold these roles: pass --stage-worker a=w and --stage-evaluator a=e`)

	mcp := with(worker, evaluator)
	mcp.ArgPrefix = ""
	_, err = resolveStages(rolesPipeline(), mcp)
	require.Error(t, err)
	assert.Contains(t, err.Error(), `pass stage_workers {"a": "w"} and stage_evaluators {"a": "e"}`)

	_, err = resolveStages(rolesPipeline(), with(evaluator))
	require.Error(t, err)
	assert.Contains(t, err.Error(), `give one role to another identity and take it from "x"`)
}
