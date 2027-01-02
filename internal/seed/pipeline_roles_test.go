package seed

import (
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// shippedRoles is each template's stages as worker_role/evaluator_role. The
// stages the leader acts in (git, tracker, decide) name coo as worker.
var shippedRoles = map[string]string{
	"accept":    "product/reviewer coo/ceo coo/product",
	"build":     "coo/reviewer implementer/reviewer reviewer/architect implementer/reviewer implementer/product coo/reviewer coo/reviewer",
	"conceive":  "product/architect product/architect architect/reviewer coo/ceo product/architect coo/reviewer coo/product",
	"design":    "architect/reviewer reviewer/implementer coo/ceo architect/reviewer coo/reviewer coo/product",
	"diagnose":  "coo/reviewer implementer/reviewer implementer/reviewer reviewer/architect implementer/reviewer implementer/product coo/reviewer coo/reviewer",
	"document":  "coo/reviewer implementer/reviewer reviewer/architect implementer/reviewer coo/reviewer coo/reviewer",
	"groom":     "product/architect architect/product coo/ceo coo/product",
	"iterate":   "product/architect product/architect coo/ceo architect/product coo/product",
	"monitor":   "implementer/reviewer implementer/reviewer coo/ceo coo/reviewer coo/product",
	"prototype": "designer/product product/architect coo/ceo coo/product",
	"release":   "implementer/reviewer product/reviewer coo/ceo coo/reviewer coo/product",
	"shape":     "product/architect coo/ceo coo/product",
	"spike":     "product/architect architect/reviewer coo/product",
}

// Every stage of every template names two roles, each filled in the
// foundation team by a different member.
func TestShippedPipelineRoles(t *testing.T) {
	var team struct {
		Members []struct{ Identity, Role string } `yaml:"members"`
	}
	data, err := Bundles.ReadFile("sidecar/bundles/foundation/teams/foundation.yaml")
	require.NoError(t, err)
	require.NoError(t, yaml.Unmarshal(data, &team))
	holder := map[string]string{}
	for _, m := range team.Members {
		if holder[m.Role] == "" {
			holder[m.Role] = m.Identity
		}
		_, err := Bundles.ReadFile("sidecar/bundles/foundation/roles/" + m.Role + ".yaml")
		require.NoError(t, err, "role %s", m.Role)
	}
	require.Len(t, shippedRoles, len(shippedPipelines))
	for name, want := range shippedRoles {
		stages, order := stagesOf(t, name)
		var got []string
		for _, id := range order {
			s := stages[id]
			if s.Pipeline != "" {
				continue // its child runs have the roles
			}
			got = append(got, s.WorkerRole+"/"+s.EvaluatorRole)
			assert.NotEmpty(t, holder[s.WorkerRole], "%s %s: worker_role %q", name, id, s.WorkerRole)
			assert.NotEmpty(t, holder[s.EvaluatorRole], "%s %s: evaluator_role %q", name, id, s.EvaluatorRole)
			assert.NotEqual(t, holder[s.WorkerRole], holder[s.EvaluatorRole], "%s %s", name, id)
		}
		assert.Equal(t, want, strings.Join(got, " "), name)
	}
}

// The agent file of a role lists only the role's tools. So whoever works a
// stage needs Bash, to submit its result, and Write when the stage has a
// write set. Both the starter roles and the foundation bundle's must have
// them, and every role a template names must be in both.
func TestShippedRolesCanWorkTheirStages(t *testing.T) {
	layers := map[string]func(string) ([]byte, error){
		"sidecar/roles":                    Roles.ReadFile,
		"sidecar/bundles/foundation/roles": Bundles.ReadFile,
	}
	for dir, read := range layers {
		tools := func(name string) []string {
			var r struct {
				Tools []string `yaml:"tools"`
			}
			data, err := read(dir + "/" + name + ".yaml")
			if !assert.NoError(t, err, "%s has no role %q", dir, name) {
				return nil
			}
			require.NoError(t, yaml.Unmarshal(data, &r))
			return r.Tools
		}
		for name := range shippedPipelines {
			stages, order := stagesOf(t, name)
			for _, id := range order {
				s := stages[id]
				if s.Pipeline != "" {
					continue
				}
				assert.NotEmpty(t, tools(s.EvaluatorRole))
				has := tools(s.WorkerRole)
				assert.Truef(t, slices.Contains(has, "Bash"), "%s: %s cannot submit the result of %s %s", dir, s.WorkerRole, name, id)
				if len(s.WriteSet) > 0 {
					assert.Truef(t, slices.Contains(has, "Write"), "%s: %s cannot write for %s %s", dir, s.WorkerRole, name, id)
				}
			}
		}
	}
}
