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
	"iterate":   "close:investigate propose:write decide:decide split:write tracker:tracker deliver:>build accept:>accept",
	"build":     "open:git implement:implement review:review fix:implement demo:demo pr:git land:git",
	"diagnose":  "open:git investigate:investigate implement:implement review:review fix:implement demo:demo pr:git land:git",
	"document":  "open:git write:write review:review fix:write pr:git land:git",
	"accept":    "evidence:demo decide:decide tracker:tracker",
	"release":   "scope:investigate notes:write decide:decide release:git tracker:tracker",
	"monitor":   "checks:investigate watch:investigate decide:decide act:git tracker:tracker",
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
					Pipeline   string `yaml:"pipeline"`
				} `yaml:"stages"`
			}
			require.NoError(t, yaml.Unmarshal(data, &p))
			assert.Equal(t, name, p.Name)
			assert.NotEmpty(t, p.Description)
			assert.NotEmpty(t, p.When)
			assert.NotEmpty(t, p.EndsWith)
			var got []string
			for i, s := range p.Stages {
				kind := s.Archetype
				if s.Pipeline != "" {
					kind = ">" + s.Pipeline
				}
				got = append(got, s.Name+":"+kind)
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
		"monitor checks": "Record verdict pass once every check has one of the three, whatever it is. " +
			"Record another verdict only when the stage could not run at all.",
		"monitor watch": "Record verdict pass when the watch is complete or ended early, " +
			"including by a failed check or an unread signal, and say which in the file.",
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

// A stage's mission is made only once the stage before it has passed, so no
// stage asks its worker to check that, and none has a mission to abandon when
// the run stops.
func TestShippedStagesLeaveTheOrderToNext(t *testing.T) {
	for name := range shippedPipelines {
		data, err := sidecar.Pipelines.ReadFile("pipelines/" + name + ".yaml")
		require.NoError(t, err)
		for _, stale := range []string{"First check with ethos mission show", "closed with a pass", "abandons its mission"} {
			assert.NotContains(t, string(data), stale, name)
		}
	}
}

// A replaced mission has no result, or a failing one, so a stage told to read
// an earlier mission's result is told where the replacement's is, for every
// result it reads.
func TestShippedStagesReadTheReplacementsResult(t *testing.T) {
	const (
		one = "If that mission was replaced, read the result of the replacement that passed; " +
			"ethos mission show of that mission prints Replaced by:."
		either = "If either mission was replaced, read the result of its replacement that passed; " +
			"ethos mission show of that mission prints Replaced by:."
	)
	reads := regexp.MustCompile(`(?:result of|ruling in this run's) the ([a-z]+) mission|ruling in this run's ([a-z]+) mission`)
	var readers int
	for name := range shippedPipelines {
		stages, order := stagesOf(t, name)
		for _, id := range order {
			read := map[string]bool{}
			for _, m := range reads.FindAllStringSubmatch(stages[id].Context, -1) {
				read[m[1]+m[2]] = true
			}
			if len(read) == 0 {
				continue
			}
			readers++
			want := one
			if len(read) > 1 {
				want = either
			}
			assert.Contains(t, stages[id].Context, want, "%s %s", name, id)
		}
	}
	assert.Equal(t, 15, readers, "stages that read an earlier mission's result")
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
	Pipeline        string   `yaml:"pipeline"`
	InputsFrom      string   `yaml:"inputs_from"`
}

// iterate ends by delivering what it chose and accepting the stories that
// finishes, so its tracker stage must leave both lists of items, apart: a
// ticket each, with the variables the child template takes.
func TestShippedIterateDeliversThenAccepts(t *testing.T) {
	data, err := sidecar.Pipelines.ReadFile("pipelines/iterate.yaml")
	require.NoError(t, err)
	assert.Contains(t, string(data), `ends_with: "The last iteration closed, every chosen issue delivered and `+
		`each finished story accepted or reopened"`)
	stages, order := stagesOf(t, "iterate")
	require.Equal(t, []string{"deliver", "accept"}, order[len(order)-2:])
	assert.Equal(t, "build", stages["deliver"].Pipeline)
	assert.Equal(t, "accept", stages["accept"].Pipeline)
	assert.Equal(t, "deliver", stages["accept"].InputsFrom)

	deliver, accept, ok := strings.Cut(stages["tracker"].Context, "ACCEPT ITEMS:")
	require.True(t, ok, "the accept items have no list of their own")
	_, deliver, ok = strings.Cut(deliver, "DELIVER ITEMS:")
	require.True(t, ok, "the deliver items have no list of their own")
	variable := regexp.MustCompile(`\{([a-z_]+)\}`)
	for _, list := range []struct{ stage, section string }{{"deliver", deliver}, {"accept", accept}} {
		child, _ := stagesOf(t, stages[list.stage].Pipeline)
		var vars []string
		for _, s := range child {
			texts := strings.Join(append(append([]string{s.Context}, s.WriteSet...), s.SuccessCriteria...), "\n")
			for _, m := range variable.FindAllStringSubmatch(texts, -1) {
				vars = append(vars, m[1])
			}
		}
		require.NotEmpty(t, vars, "%s takes variables", list.stage)
		for _, w := range []string{"- ticket:", "context:", "[]", "--stage " + list.stage + " --items"} {
			assert.Contains(t, list.section, w, "%s items", list.stage)
		}
		slices.Sort(vars)
		assert.Equal(t, slices.Compact(vars), itemKeys(t, list.section), "%s items: vars", list.stage)
	}
}

// itemKeys returns the variable names of the vars: {{...}} example in section.
// Placeholders and quoted values are dropped first, since they hold commas.
func itemKeys(t *testing.T, section string) []string {
	t.Helper()
	m := regexp.MustCompile(`vars: \{\{(.*?)\}\}`).FindStringSubmatch(section)
	require.NotNil(t, m, "no vars example")
	bare := regexp.MustCompile(`"[^"]*"|<[^>]*>`).ReplaceAllString(m[1], "")
	var keys []string
	for _, pair := range strings.Split(bare, ",") {
		key, _, _ := strings.Cut(pair, ":")
		keys = append(keys, strings.TrimSpace(key))
	}
	slices.Sort(keys)
	return keys
}

// A story is found by its sub-issues, and only tasks and unsplit issues are
// delivered, so the accept list can be checked against the tracker.
func TestShippedIterateTellsStoriesFromTasks(t *testing.T) {
	stages, _ := stagesOf(t, "iterate")
	text := stages["tracker"].Context
	for _, w := range []string{
		"each task is recorded as a sub-issue of its story",
		"never a split story",
		"every open story whose tasks will all be merged once deliver passes",
		"the leader must check the tracker and give the stories as they stand then",
	} {
		assert.Contains(t, text, w)
	}
	assert.NotContains(t, text, "delivered by this iteration")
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
	assert.Equal(t, 9, seen, "decide stages")
}

// Publishing cannot be undone, so a person rules on it first.
func TestShippedReleaseAsksBeforePublishing(t *testing.T) {
	_, order := stagesOf(t, "release")
	decide, release := slices.Index(order, "decide"), slices.Index(order, "release")
	require.NotEqual(t, -1, decide, "release has no decide stage: %v", order)
	assert.Less(t, decide, release)
}

// A monitor run must always reach a person and the tracker when a release is
// in trouble.
func TestShippedMonitor(t *testing.T) {
	data, err := sidecar.Pipelines.ReadFile("pipelines/monitor.yaml")
	require.NoError(t, err)
	assert.Contains(t, string(data), `when: "A release or deployment has just gone out"`)
	assert.Contains(t, string(data), `ends_with: "The release confirmed healthy for the stated period, `+
		`or an incident issue filed that says what was rolled back or held"`)
	stages, _ := stagesOf(t, "monitor")
	assert.Equal(t, []string{".tmp/{feature}/checks.md"}, stages["checks"].WriteSet)
	assert.Equal(t, []string{".tmp/{feature}/watch.md"}, stages["watch"].WriteSet)
	for stage, sentences := range map[string][]string{
		"checks": {
			"Record each check as passed, failed or not done, with why it was not done.",
			"Overwrite a .tmp/{feature}/checks.md left by another run.",
		},
		"watch": {
			"Watch {feature} for {period}.",
			"{signals}",
			"Before the first reading, state for each signal what counts as bad.",
			"A signal that cannot be read counts as a bad reading.",
			"A bad reading, or a failed check in .tmp/{feature}/checks.md, ends the watch early: record it.",
			"The watch is complete when the first and last readings are at least {period} apart.",
			"Name this run, this mission's pipeline field, in the file. " +
				"Keep readings already there from this run and continue from them; discard any other.",
			"If the time box ends before the watch is complete or ended early, " +
				"submit verdict escalate and say how far the watch got.",
		},
		"decide": {
			"Open the question with every failed or not-done check, bad reading, unread signal " +
				"and any shortfall against {period}.",
			"Options: healthy; hold; roll back.",
			"Offer healthy only when the watch was complete and no check failed.",
		},
		"act": {
			"If the ruling is healthy, change nothing and say so.",
			"Record verdict pass once the ruling is carried out and its effect shown, " +
				"or once it is established that it cannot be: there is no procedure, it failed, " +
				"or it needs repository files. Say which in the result.",
		},
		"tracker": {
			"The release's issue is the one in this mission's ticket field; " +
				"if the ruling is healthy and there is none, stop and ask.",
			"If the ruling is healthy, record that on the release's issue.",
			"Otherwise file an incident issue",
			"what was rolled back or held, or why it could not be",
			"get one approval from the person before writing.",
		},
	} {
		for _, want := range sentences {
			assert.Contains(t, stages[stage].Context, want, stage)
		}
	}
	assert.NotContains(t, stages["act"].Context, "stop and ask")
	assert.NotContains(t, stages["tracker"].Context, "counts as that approval")
}
