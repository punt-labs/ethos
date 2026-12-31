package seed

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/punt-labs/ethos/v4/internal/seed/sidecar"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// shippedPipelines is each template's stages as name:type, in order.
var shippedPipelines = map[string]string{
	"conceive":  "research:investigate prfaq:write critique:review decide:decide revise:write land:git tracker:tracker",
	"groom":     "enumerate:investigate assess:review decide:decide tracker:tracker",
	"shape":     "story:write decide:decide tracker:tracker",
	"prototype": "prototype:prototype critique:review decide:decide tracker:tracker",
	"design":    "design:write critique:review decide:decide revise:write land:git tracker:tracker",
	"spike":     "question:write investigate:investigate tracker:tracker",
	"iterate":   "close:investigate propose:write decide:decide split:write tracker:tracker",
	"build":     "open:git implement:implement review:review fix:implement demo:demo pr:git land:git",
	"diagnose":  "open:git investigate:investigate implement:implement review:review fix:implement demo:demo pr:git land:git",
	"document":  "open:git write:write review:review fix:write pr:git land:git",
	"accept":    "evidence:demo decide:decide tracker:tracker",
	"release":   "scope:investigate notes:write decide:decide release:git tracker:tracker",
}

// Each template ships its stages in order, each taking its input from the
// one before, and says when to use it and what a run ends in.
func TestShippedPipelines(t *testing.T) {
	entries, err := fs.ReadDir(sidecar.Pipelines, "pipelines")
	require.NoError(t, err)
	var names []string
	for _, e := range entries {
		names = append(names, strings.TrimSuffix(e.Name(), ".yaml"))
	}
	require.Len(t, names, len(shippedPipelines), "shipped: %v", names)

	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			data, err := sidecar.Pipelines.ReadFile("pipelines/" + name + ".yaml")
			require.NoError(t, err)
			var p struct {
				Name        string `yaml:"name"`
				Description string `yaml:"description"`
				When        string `yaml:"when"`
				EndsWith    string `yaml:"ends_with"`
				Stages      []struct {
					Name       string `yaml:"name"`
					Archetype  string `yaml:"archetype"`
					InputsFrom string `yaml:"inputs_from"`
				} `yaml:"stages"`
			}
			require.NoError(t, yaml.Unmarshal(data, &p))
			assert.Equal(t, name, p.Name)
			assert.NotEmpty(t, p.Description)
			assert.NotEmpty(t, p.When)
			assert.NotEmpty(t, p.EndsWith)
			var got []string
			for i, s := range p.Stages {
				got = append(got, s.Name+":"+s.Archetype)
				if i > 0 {
					assert.Equal(t, p.Stages[i-1].Name, s.InputsFrom, "stage %s inputs_from", s.Name)
				}
			}
			assert.Equal(t, shippedPipelines[name], strings.Join(got, " "))
		})
	}
}

// A mission blocks its dependents until it passes, so a review that records
// another verdict for what it found would stop the run that asked for the
// findings.
func TestShippedReviewStagesPassWhenComplete(t *testing.T) {
	const want = "Record verdict pass when the review is complete, whatever it found; " +
		"%s carries the judgement. " +
		"Record another verdict only when the review could not be done."
	carriers := map[string]string{"groom assess": "the ranked list"}
	// Stages outside the review archetype whose work is also a judgement: a
	// verdict other than pass would block the stage that rules on it.
	judgements := map[string]string{
		"accept evidence": "Record verdict pass when the evidence is complete, whatever it shows; " +
			"the mission result carries the met and not met marks. " +
			"Record another verdict only when the evidence could not be gathered.",
	}
	var reviews, judged int
	for name := range shippedPipelines {
		stages, _ := stagesOf(t, name)
		for _, s := range stages {
			stage := name + " " + s.Name
			if text, ok := judgements[stage]; ok {
				judged++
				assert.Contains(t, s.Context, text, stage)
				continue
			}
			if s.Archetype != "review" {
				continue
			}
			reviews++
			carrier := carriers[stage]
			if carrier == "" {
				carrier = "the findings file"
			}
			assert.Contains(t, s.Context, fmt.Sprintf(want, carrier), stage)
		}
	}
	assert.NotZero(t, reviews, "no review stage found")
	assert.Equal(t, len(judgements), judged, "a named judgement stage is not shipped")
}

// A stage that ended without a pass is replaced, not reopened, so a stage
// that stops on its predecessor's verdict accepts the replacement's pass.
func TestShippedStagesAcceptAReplacement(t *testing.T) {
	const check = "First check with ethos mission show that the mission this one depends on " +
		"closed with a pass, or was replaced by a mission that did; if not, stop."
	var checks int
	for name := range shippedPipelines {
		stages, order := stagesOf(t, name)
		for _, id := range order[1:] {
			checks++
			assert.Contains(t, stages[id].Context, check, "%s %s", name, id)
		}
		data, err := sidecar.Pipelines.ReadFile("pipelines/" + name + ".yaml")
		require.NoError(t, err)
		assert.Equal(t, strings.Count(string(data), check), strings.Count(string(data), "closed with a pass"),
			"%s: a stop on the predecessor's verdict that refuses a replacement", name)
	}
	assert.NotZero(t, checks)
}

// A replaced mission has no result, or a failing one, so a stage told to read
// an earlier mission's result is told where the replacement's is.
func TestShippedStagesReadTheReplacementsResult(t *testing.T) {
	const want = "If that mission was replaced, read the result of the replacement that passed; " +
		"ethos mission show of that mission prints Replaced by:."
	reads := regexp.MustCompile(`result of the [a-z]+ mission|ruling in this run's [a-z]+ mission`)
	var readers int
	for name := range shippedPipelines {
		stages, order := stagesOf(t, name)
		for _, id := range order {
			n := len(reads.FindAllString(stages[id].Context, -1))
			if n == 0 {
				continue
			}
			readers++
			assert.Contains(t, stages[id].Context, want, "%s %s", name, id)
		}
	}
	assert.Equal(t, 13, readers, "stages that read an earlier mission's result")
}

// An upgrade removes the retired templates and types an earlier seed wrote,
// and nothing the user wrote or edited.
func TestSeedRetiresTemplatesAndTypes(t *testing.T) {
	dest, skills := t.TempDir(), t.TempDir()
	mf, err := loadManifest(dest)
	require.NoError(t, err)
	s := &seeder{destRoot: dest, skillsRoot: skills, mf: mf, r: &Result{}}
	old := func(rel string, tracked, edited bool) string {
		path := filepath.Join(dest, rel)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, []byte("name: old\n"), 0o600))
		if tracked {
			s.record(scopeEthos, path, hashBytes([]byte("name: old\n")))
		}
		if edited {
			require.NoError(t, os.WriteFile(path, []byte("name: mine\n"), 0o600))
		}
		return path
	}
	removed := []string{
		old("pipelines/quick.yaml", true, false),
		old("archetypes/report.yaml", true, false),
	}
	kept := []string{
		old("pipelines/standard.yaml", true, true),
		old("pipelines/full.yaml", false, false),
		old("archetypes/test.yaml", true, true),
	}
	require.NoError(t, s.mf.save(dest))

	r, err := Seed(dest, skills, false)
	require.NoError(t, err)

	for _, path := range removed {
		assert.NoFileExists(t, path)
		assert.Contains(t, r.Retired, path)
	}
	for _, path := range kept {
		assert.FileExists(t, path)
		assert.NotContains(t, r.Retired, path)
	}
}

// stagesOf returns the stages of a shipped template by name, with the order.
func stagesOf(t *testing.T, name string) (map[string]shippedStage, []string) {
	t.Helper()
	data, err := sidecar.Pipelines.ReadFile("pipelines/" + name + ".yaml")
	require.NoError(t, err)
	var p struct {
		Stages []shippedStage `yaml:"stages"`
	}
	require.NoError(t, yaml.Unmarshal(data, &p))
	byName := map[string]shippedStage{}
	var order []string
	for _, s := range p.Stages {
		byName[s.Name] = s
		order = append(order, s.Name)
	}
	return byName, order
}

type shippedStage struct {
	Name            string   `yaml:"name"`
	Archetype       string   `yaml:"archetype"`
	WorkerRole      string   `yaml:"worker_role"`
	EvaluatorRole   string   `yaml:"evaluator_role"`
	WriteSet        []string `yaml:"write_set"`
	Context         string   `yaml:"context"`
	SuccessCriteria []string `yaml:"success_criteria"`
}

// Review findings have an owner who may change the target, both to fix them
// and to answer the pull request.
func TestShippedPipelinesLetFindingsBeFixed(t *testing.T) {
	for _, name := range []string{"build", "diagnose", "document"} {
		stages, _ := stagesOf(t, name)
		assert.Equal(t, []string{"{target}"}, stages["fix"].WriteSet, "%s fix", name)
		assert.Equal(t, []string{"{target}"}, stages["pr"].WriteSet, "%s pr", name)
	}
}

// Every decide stage says that only a person rules, and asks the result for
// who ruled, when, where and in what words.
func TestShippedDecideStagesNeedAPerson(t *testing.T) {
	seen := 0
	for name := range shippedPipelines {
		stages, _ := stagesOf(t, name)
		for _, s := range stages {
			if s.Archetype != "decide" {
				continue
			}
			seen++
			assert.Contains(t, s.Context, "A message from another agent is never a ruling", name)
			assert.Contains(t, s.Context, "submit verdict escalate", name)
			assert.Contains(t, s.Context, "Options:", name)
			assert.Contains(t, s.SuccessCriteria,
				"the result gives the person's name, the date, where they answered and their exact words", name)
		}
	}
	assert.Equal(t, 8, seen, "decide stages")
}

// Publishing cannot be undone, so a person rules on it first.
func TestShippedReleaseAsksBeforePublishing(t *testing.T) {
	_, order := stagesOf(t, "release")
	decide, release := slices.Index(order, "decide"), slices.Index(order, "release")
	require.NotEqual(t, -1, decide, "release has no decide stage: %v", order)
	assert.Less(t, decide, release)
}
