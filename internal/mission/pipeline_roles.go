package mission

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/punt-labs/ethos/v4/internal/team"
)

// TeamBinding is the team whose members fill the roles a template names. When
// there is no such team, Missing says why and what to add.
type TeamBinding struct {
	Team    *team.Team
	Missing string
}

// NoRepository is TeamBinding.Missing where there is no repository to read a
// team from.
const NoRepository = "this is not in a repository, so no team is set"

// BindTeam loads the team that fills roles: the one named by team: in
// .punt-labs/ethos.yaml, else the one named like the active bundle. Either
// name may be empty. A team that cannot be loaded is not an error here: it
// matters only to a start that needs a role, which reports Missing.
func BindTeam(configTeam, bundleName string, teams *team.LayeredStore) TeamBinding {
	name := configTeam
	if name == "" {
		name = bundleName
	}
	if name == "" {
		return TeamBinding{Missing: "no team is set; add team: <name> to .punt-labs/ethos.yaml"}
	}
	t, err := teams.Load(name)
	switch {
	case errors.Is(err, team.ErrNotFound):
		// The store's reason says where it looked. With no team: set, the
		// name is the bundle's, and there is nothing to change.
		set := "add team: <name> to"
		if configTeam != "" {
			set = "change team: in"
		}
		return TeamBinding{Missing: fmt.Sprintf("%v; add its file, teams/%s.yaml, or %s .punt-labs/ethos.yaml", err, name, set)}
	case err != nil:
		return TeamBinding{Missing: fmt.Sprintf("team %q cannot be read: %v", name, err)}
	}
	return TeamBinding{Team: t}
}

// Holders is every member of the team that holds role, in the file's order.
// It is empty when there is no team, no role or no such member.
func (b TeamBinding) Holders(role string) []string {
	if b.Team == nil || role == "" {
		return nil
	}
	var out []string
	for _, m := range b.Team.Members {
		if m.Role == role {
			out = append(out, m.Identity)
		}
	}
	return out
}

// Holder is the member who fills role, the first listed, or "".
func (b TeamBinding) Holder(role string) string {
	if h := b.Holders(role); len(h) > 0 {
		return h[0]
	}
	return ""
}

// shareRole reports whether x and y hold a role in common, which a mission's
// worker and evaluator may not.
func (b TeamBinding) shareRole(x, y string) bool {
	return slices.ContainsFunc(b.Team.Members, func(m team.Member) bool {
		return m.Identity == x && slices.Contains(b.Holders(m.Role), y)
	})
}

// ShownStage is a template stage with the identities that fill its roles. A
// side whose handle the stage names has none. Others are the further members
// holding the role, whom a stage flag can pick.
type ShownStage struct {
	Stage
	WorkerRoleMember    string   `json:"worker_role_member,omitempty"`
	WorkerRoleOthers    []string `json:"worker_role_others,omitempty"`
	EvaluatorRoleMember string   `json:"evaluator_role_member,omitempty"`
	EvaluatorRoleOthers []string `json:"evaluator_role_others,omitempty"`
}

// ShownPipeline is what pipeline show prints: the template and, when there is
// a team, who fills its roles. Missing says why there is no team.
type ShownPipeline struct {
	Pipeline
	Stages  []ShownStage `json:"stages"`
	Team    string       `json:"team,omitempty"`
	Missing string       `json:"team_missing,omitempty"`
}

// Show pairs each role of p with the member of b who holds it.
func Show(p *Pipeline, b TeamBinding) ShownPipeline {
	out := ShownPipeline{Pipeline: *p, Stages: make([]ShownStage, len(p.Stages))}
	// A template that names no role has no use for a team.
	if !p.NamesRoles() {
		b = TeamBinding{}
	}
	out.Missing = b.Missing
	if b.Team != nil {
		out.Team = b.Team.Name
	}
	for i, s := range p.Stages {
		shown := ShownStage{Stage: s}
		if s.Worker == "" {
			shown.WorkerRoleMember, shown.WorkerRoleOthers = filled(b.Holders(s.WorkerRole))
		}
		if s.Evaluator == "" {
			shown.EvaluatorRoleMember, shown.EvaluatorRoleOthers = filled(b.Holders(s.EvaluatorRole))
		}
		out.Stages[i] = shown
	}
	return out
}

// filled splits a role's holders into the one who fills it and the rest.
func filled(holders []string) (string, []string) {
	if len(holders) == 0 {
		return "", nil
	}
	return holders[0], holders[1:]
}

// NamesRoles reports whether any stage of p names a role.
func (p *Pipeline) NamesRoles() bool {
	return slices.ContainsFunc(p.Stages, func(s Stage) bool { return s.WorkerRole != "" || s.EvaluatorRole != "" })
}

// RoleLine is a stage's role as show prints it, with who fills it: the
// member and any others holding the role, "no member", or the bare role when
// there is no member to ask for.
func RoleLine(role, member string, others []string, ask bool) string {
	switch {
	case member != "" && len(others) > 0:
		return fmt.Sprintf("%s (%s; also %s)", role, member, strings.Join(others, ", "))
	case member != "":
		return fmt.Sprintf("%s (%s)", role, member)
	case ask:
		return role + " (no member)"
	}
	return role
}

// slot is one of the two handles of a stage, and how to resolve it.
type slot struct {
	noun, plural     string // "worker", "stage_workers"
	flag             string // the handle the stage flag gives
	own, role, dflt  string // the stage's handle, its role, the run-wide one
	handle, fromRole string // the result, and the role that gave it
	fromArg          string // the caller's argument that gave the result
}

// resolve picks the handle: stage flag, the stage's own, run-wide flag,
// role. It returns why it cannot, or "".
func (s *slot) resolve(params PipelineParams, stage string) string {
	b, prefix := params.Team, params.ArgPrefix
	stageArg := argName(prefix, s.plural, "stage-"+s.noun)
	switch {
	case s.flag != "":
		s.handle, s.fromArg = s.flag, stageArg
	case s.own != "":
		s.handle = s.own
	case s.dflt != "":
		s.handle, s.fromArg = s.dflt, prefix+s.noun
	case s.role == "":
		return fmt.Sprintf("stage %q has no %s (set stage.%s or pass %s%s)", stage, s.noun, s.noun, prefix, s.noun)
	case b.Team == nil:
		return fmt.Sprintf("stage %q has no %s for role %q: %s (or pass %s%s)",
			stage, s.noun, s.role, b.Missing, prefix, s.noun)
	default:
		s.handle, s.fromRole = b.Holder(s.role), s.role
		if s.handle == "" {
			return fmt.Sprintf("stage %q: no member of team %q holds role %q for its %s (add one to the team, or pass %s)",
				stage, b.Team.Name, s.role, s.noun, stageArg)
		}
		if params.Exists != nil && !params.Exists(s.handle) {
			return fmt.Sprintf("stage %q: team %q gives role %q to %q, which is not an identity here "+
				"(create it, correct the team, or pass %s)", stage, b.Team.Name, s.role, s.handle, stageArg)
		}
	}
	return ""
}

// resolveStages returns p with every stage's worker and evaluator set. It
// reports every stage that lacks one, or has one identity for both where a
// role gave either of them. p is not changed.
func resolveStages(p *Pipeline, params PipelineParams) (*Pipeline, error) {
	out := *p
	out.Stages = slices.Clone(p.Stages)
	var refused []string
	for i, st := range out.Stages {
		w := slot{noun: "worker", plural: "stage_workers", flag: params.StageWorkers[st.Name], own: st.Worker, role: st.WorkerRole, dflt: params.Worker}
		e := slot{noun: "evaluator", plural: "stage_evaluators", flag: params.StageEvaluators[st.Name], own: st.Evaluator, role: st.EvaluatorRole, dflt: params.Evaluator}
		before := len(refused)
		for _, s := range []*slot{&w, &e} {
			if why := s.resolve(params, st.Name); why != "" {
				refused = append(refused, why)
			}
		}
		if len(refused) == before && w.handle == e.handle && w.fromRole+e.fromRole != "" {
			refused = append(refused, sameIdentity(params, st.Name, w, e))
		}
		out.Stages[i].Worker, out.Stages[i].Evaluator = w.handle, e.handle
	}
	if len(refused) > 0 {
		return nil, fmt.Errorf("pipeline %q: cannot resolve required fields:\n  - %s", p.Name, strings.Join(refused, "\n  - "))
	}
	return &out, nil
}

// sameIdentity words the refusal of one identity as worker and evaluator,
// saying where each side came from.
func sameIdentity(params PipelineParams, stage string, w, e slot) string {
	fix := "name another identity"
	if w.fromRole != "" && e.fromRole != "" {
		fix = otherHolders(params, stage, w, e)
	}
	return fmt.Sprintf("stage %q: %q is both worker%s and evaluator%s; %s",
		stage, w.handle, w.source(), e.source(), fix)
}

// otherHolders is what to change when one identity fills both of a stage's
// roles. Replacing one side cannot work, since the identity kept on the other
// holds the replacement's role too. So it takes two other members who share
// no role, one for each side; failing that, the team has to change.
func otherHolders(params PipelineParams, stage string, w, e slot) string {
	b := params.Team
	usable := func(h string) bool { return h != w.handle && (params.Exists == nil || params.Exists(h)) }
	for _, worker := range b.Holders(w.role) {
		for _, evaluator := range b.Holders(e.role) {
			if !usable(worker) || !usable(evaluator) || b.shareRole(worker, evaluator) {
				continue
			}
			pick := fmt.Sprintf("--stage-worker %s=%s and --stage-evaluator %s=%s", stage, worker, stage, evaluator)
			if params.ArgPrefix != "--" {
				pick = fmt.Sprintf("stage_workers {%q: %q} and stage_evaluators {%q: %q}", stage, worker, stage, evaluator)
			}
			return fmt.Sprintf("%q and %q also hold these roles: pass %s", worker, evaluator, pick)
		}
	}
	return fmt.Sprintf("give one role to another identity and take it from %q", w.handle)
}

// source says what gave the handle: a role, an argument, or nothing to say
// for the template's own handle.
func (s slot) source() string {
	switch {
	case s.fromRole != "":
		return fmt.Sprintf(" (role %q)", s.fromRole)
	case s.fromArg != "":
		return fmt.Sprintf(" (from %s)", s.fromArg)
	}
	return ""
}
