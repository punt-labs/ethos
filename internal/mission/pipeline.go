package mission

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/punt-labs/ethos/v4/internal/seed/sidecar"
	"gopkg.in/yaml.v3"
)

// ErrPipelineNotFound is returned when a pipeline name has no YAML file.
var ErrPipelineNotFound = errors.New("pipeline not found")

// Stage is a single step in a pipeline declaration.
type Stage struct {
	Name            string   `yaml:"name" json:"name"`
	Archetype       string   `yaml:"archetype" json:"archetype"`
	Description     string   `yaml:"description,omitempty" json:"description,omitempty"`
	Worker          string   `yaml:"worker,omitempty" json:"worker,omitempty"`
	WorkerRole      string   `yaml:"worker_role,omitempty" json:"worker_role,omitempty"`
	WriteSet        []string `yaml:"write_set,omitempty" json:"write_set,omitempty"`
	InputsFrom      string   `yaml:"inputs_from,omitempty" json:"inputs_from,omitempty"`
	Evaluator       string   `yaml:"evaluator,omitempty" json:"evaluator,omitempty"`
	EvaluatorRole   string   `yaml:"evaluator_role,omitempty" json:"evaluator_role,omitempty"`
	Budget          *Budget  `yaml:"budget,omitempty" json:"budget,omitempty"`
	SuccessCriteria []string `yaml:"success_criteria,omitempty" json:"success_criteria,omitempty"`
	Context         string   `yaml:"context,omitempty" json:"context,omitempty"`
	// Pipeline names the template a stage starts runs of, one for each item
	// next is given, in place of a mission of Archetype.
	Pipeline string `yaml:"pipeline,omitempty" json:"pipeline,omitempty"`
}

// Pipeline is a named sequence of stages loaded from a YAML file.
type Pipeline struct {
	Name        string `yaml:"name" json:"name"`
	Description string `yaml:"description" json:"description"`
	// When is the situation the template fits; EndsWith is the
	// deliverable a run ends in. Both are optional single lines.
	When     string  `yaml:"when,omitempty" json:"when,omitempty"`
	EndsWith string  `yaml:"ends_with,omitempty" json:"ends_with,omitempty"`
	Stages   []Stage `yaml:"stages" json:"stages"`
}

// PipelineStore discovers pipeline YAML files in the repository, the active
// bundle, the binary's built-in set and the machine store, in that order.
// The machine store supplies only names the binary does not ship.
type PipelineStore struct {
	layers
}

// NewPipelineStore creates a pipeline store with no bundle layer.
// Equivalent to NewPipelineStoreWithBundle(repoRoot, "", globalRoot).
func NewPipelineStore(repoRoot, globalRoot string) *PipelineStore {
	return NewPipelineStoreWithBundle(repoRoot, "", globalRoot)
}

// NewPipelineStoreWithBundle creates a pipeline store: repo first, then
// bundle, then built-in, then global. Any root may be empty, in which case
// that layer is skipped, and a repo-only repository skips the global one.
// The bundle layer is read-only by convention.
func NewPipelineStoreWithBundle(repoRoot, bundleRoot, globalRoot string) *PipelineStore {
	return &PipelineStore{layers{sub: "pipelines", repoRoot: repoRoot, bundleRoot: bundleRoot, globalRoot: globalRoot}}
}

// Load reads a pipeline by name. Checks repo, then bundle, then the built-in
// set, then global. The templates its pipeline stages name are loaded too, so
// that a missing one or a cycle refuses it here.
func (s *PipelineStore) Load(name string) (*Pipeline, error) {
	p, err := s.load(name)
	if err != nil {
		return nil, err
	}
	if err := s.follow(p, []string{name}); err != nil {
		return nil, err
	}
	return p, nil
}

// follow loads what the pipeline stages of p name, and what those name. path
// is the names that led to p, ending in its own.
func (s *PipelineStore) follow(p *Pipeline, path []string) error {
	for _, stage := range p.Stages {
		if stage.Pipeline == "" {
			continue
		}
		next := append(slices.Clip(path), stage.Pipeline)
		if slices.Contains(path, stage.Pipeline) {
			return fmt.Errorf("pipeline %q: pipeline stages make a cycle: %s", path[0], strings.Join(next, " -> "))
		}
		child, err := s.load(stage.Pipeline)
		if err != nil {
			// %v: the template that was asked for is there.
			return fmt.Errorf("pipeline %q: stage %q starts %q: %v", p.Name, stage.Name, stage.Pipeline, err)
		}
		if err := s.follow(child, next); err != nil {
			return err
		}
	}
	return nil
}

// load reads one template, without what its pipeline stages name.
func (s *PipelineStore) load(name string) (*Pipeline, error) {
	if err := checkFileName("pipeline", name); err != nil {
		return nil, err
	}
	bundleDir, err := s.bundleDir()
	if err != nil {
		return nil, fmt.Errorf("pipeline %q: %w", name, err)
	}
	for _, dir := range []string{s.repoDir(), bundleDir} {
		if dir == "" {
			continue
		}
		p, err := loadPipeline(dir, name)
		if err == nil {
			return p, nil
		}
		if !errors.Is(err, ErrPipelineNotFound) {
			return nil, err
		}
	}
	data, err := fs.ReadFile(sidecar.Pipelines, builtinPipeline(name))
	if err == nil {
		pl, err := parsePipeline(name, data)
		if err != nil {
			return nil, fmt.Errorf("built-in template: %w", err)
		}
		return pl, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("reading built-in pipeline %q: %w", name, err)
	}
	global, err := s.machineDir()
	if err != nil {
		return nil, fmt.Errorf("pipeline %q: %w", name, err)
	}
	if global == "" {
		return nil, fmt.Errorf("pipeline %q: %w", name, ErrPipelineNotFound)
	}
	shipped, err := shippedPipelines()
	if err != nil {
		return nil, err
	}
	return fromMachine("pipeline", name, shipped, ErrPipelineNotFound, func(n string) (*Pipeline, error) {
		return loadPipeline(global, n)
	})
}

// shippedPipelines names the templates compiled into the binary.
func shippedPipelines() ([]string, error) {
	return builtinNames(sidecar.Pipelines, "pipelines")
}

// builtinPipeline is the path of a template inside sidecar.Pipelines.
func builtinPipeline(name string) string {
	return path.Join("pipelines", name+".yaml")
}

// List returns the names of all discovered pipelines, each once: repo,
// bundle, the built-in ones, then global. A YAML file it will not read is
// reported in the error beside the names of the rest; names is nil only when
// a layer cannot be listed at all.
func (s *PipelineStore) List() ([]string, error) {
	global, err := s.machineDir()
	if err != nil {
		return nil, err
	}
	bundleDir, err := s.bundleDir()
	if err != nil {
		return nil, err
	}
	var all []string
	var refused []error
	for _, dir := range []string{s.repoDir(), bundleDir} {
		names, bad, err := yamlNames("pipeline", dir)
		if err != nil {
			return nil, err
		}
		all, refused = append(all, names...), append(refused, bad...)
	}
	shipped, err := shippedPipelines()
	if err != nil {
		return nil, err
	}
	machine, bad, err := yamlNames("pipeline", global)
	if err != nil {
		return nil, err
	}
	refused = append(refused, bad...)
	machine = slices.DeleteFunc(machine, func(n string) bool {
		_, ok := shippedAs(n, shipped)
		return ok
	})
	return unique(slices.Concat(all, shipped, machine)), errors.Join(refused...)
}

// Exists reports whether a pipeline with the given name exists in any layer.
// A layer that cannot be examined is an error.
func (s *PipelineStore) Exists(name string) (bool, error) {
	if checkFileName("pipeline", name) != nil {
		return false, nil
	}
	bundleDir, err := s.bundleDir()
	if err != nil {
		return false, err
	}
	found, err := hasFile(name, s.repoDir(), bundleDir)
	if found || err != nil {
		return found, err
	}
	shipped, err := shippedPipelines()
	if err != nil {
		return false, err
	}
	if real, ok := shippedAs(name, shipped); ok {
		return real == name, nil
	}
	global, err := s.machineDir()
	if err != nil {
		return false, err
	}
	return hasFile(name, global)
}

// loadPipeline reads and parses a single pipeline YAML file from dir.
func loadPipeline(dir, name string) (*Pipeline, error) {
	p := filepath.Join(dir, name+".yaml")
	data, err := readLayerFile(p)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			if yml := ymlInstead(dir, name); yml != nil {
				return nil, yml
			}
			return nil, fmt.Errorf("pipeline %q: %w", name, ErrPipelineNotFound)
		}
		return nil, fmt.Errorf("reading pipeline %q: %w", name, err)
	}
	pl, err := parsePipeline(name, data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	return pl, nil
}

// parsePipeline parses the template file name.yaml, and validates that the
// pipeline name is slug-safe and matches the file name, and that stage names
// are unique within it.
func parsePipeline(name string, data []byte) (*Pipeline, error) {
	var pl Pipeline
	if err := yaml.Unmarshal(data, &pl); err != nil {
		return nil, fmt.Errorf("parsing pipeline %q: %w", name, err)
	}
	if pl.Name == "" {
		pl.Name = name
	}
	// Every surface prints these on one line, so a YAML block scalar is
	// folded here. The description shares the list table with the other
	// two, and a newline in it splits the row.
	pl.Description = strings.Join(strings.Fields(pl.Description), " ")
	pl.When = strings.Join(strings.Fields(pl.When), " ")
	pl.EndsWith = strings.Join(strings.Fields(pl.EndsWith), " ")
	if !pipelineIDPattern.MatchString(pl.Name) {
		return nil, fmt.Errorf("pipeline %q (file %s): name is not a valid slug: must match ^[a-z0-9][a-z0-9-]*$", pl.Name, name+".yaml")
	}
	// A template is found by its file name and listed by its name: line, so
	// the two must agree. This is the only place that compares them.
	if pl.Name != name {
		return nil, fmt.Errorf("name %q differs from the file name; make them match (rename the file to %s.yaml)", pl.Name, pl.Name)
	}
	if len(pl.Stages) == 0 {
		return nil, fmt.Errorf("pipeline %q: stages list is empty", pl.Name)
	}
	for i, s := range pl.Stages {
		if strings.TrimSpace(s.Name) == "" {
			return nil, fmt.Errorf("pipeline %q: stage[%d] has empty name", pl.Name, i)
		}
	}
	if err := checkStageKinds(&pl, data); err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(pl.Stages))
	for _, s := range pl.Stages {
		if seen[s.Name] {
			return nil, fmt.Errorf("pipeline %q: duplicate stage name %q", pl.Name, s.Name)
		}
		seen[s.Name] = true
	}
	return &pl, nil
}

// pipelineStageKeys are the keys a stage that starts pipelines may have.
var pipelineStageKeys = []string{"name", "description", "inputs_from", "pipeline"}

// checkStageKinds refuses a stage that does not name exactly one of archetype
// and pipeline, and a pipeline stage with a mission field or no inputs_from.
// data is read again for the keys, since a field given empty is still given.
func checkStageKinds(pl *Pipeline, data []byte) error {
	var raw struct {
		Stages []map[string]any `yaml:"stages"`
	}
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return fmt.Errorf("parsing pipeline %q: %w", pl.Name, err)
	}
	for i, s := range pl.Stages {
		_, archetype := raw.Stages[i]["archetype"]
		_, pipeline := raw.Stages[i]["pipeline"]
		switch {
		case archetype && pipeline:
			return fmt.Errorf("pipeline %q: stage %q has both archetype and pipeline; give one", pl.Name, s.Name)
		case !pipeline && strings.TrimSpace(s.Archetype) == "":
			return fmt.Errorf("pipeline %q: stage %q has empty archetype", pl.Name, s.Name)
		case !pipeline:
			continue
		case strings.TrimSpace(s.Pipeline) == "":
			return fmt.Errorf("pipeline %q: stage %q has empty pipeline", pl.Name, s.Name)
		}
		for _, key := range slices.Sorted(maps.Keys(raw.Stages[i])) {
			if !slices.Contains(pipelineStageKeys, key) {
				return fmt.Errorf("pipeline %q: stage %q starts pipelines, so it takes no %s (only %s)",
					pl.Name, s.Name, key, strings.Join(pipelineStageKeys, ", "))
			}
		}
		if s.InputsFrom == "" {
			return fmt.Errorf("pipeline %q: stage %q has no inputs_from: start has no items to give it", pl.Name, s.Name)
		}
	}
	return nil
}

// InstantiateOptions controls pipeline instantiation.
type InstantiateOptions struct {
	PipelineID string            // If empty, auto-generated as <name>-<YYYY-MM-DD>-<6 hex>.
	Vars       map[string]string // Template variables for {key} substitution.
	Leader     string            // Required. Sets Contract.Leader for every stage.
	Evaluator  string            // Default evaluator handle. Stage.Evaluator overrides.
	Worker     string            // Default worker handle. Stage.Worker overrides.
	Now        time.Time         // Timestamp for ID generation and contract fields.
	Archetypes *ArchetypeStore   // Optional. When set, applies archetype budget defaults.
}

// Instantiate produces one unsaved Contract per stage in the pipeline.
// Each contract has its Type set to the stage archetype, Pipeline set to
// the resolved pipeline ID, DependsOn populated from InputsFrom, and
// template variables expanded in WriteSet, Context, and SuccessCriteria.
//
// Returns the slice of unsaved contracts in stage order. The caller
// saves them via Store.Create.
func Instantiate(p *Pipeline, opts InstantiateOptions) ([]*Contract, error) {
	if p == nil {
		return nil, fmt.Errorf("pipeline is nil")
	}
	if strings.TrimSpace(opts.Leader) == "" {
		return nil, fmt.Errorf("start %q: leader is required", p.Name)
	}
	if opts.Now.IsZero() {
		opts.Now = time.Now()
	}

	pipelineID := opts.PipelineID
	if pipelineID == "" {
		id, err := generatePipelineID(p.Name, opts.Now)
		if err != nil {
			return nil, fmt.Errorf("start %q: generating pipeline ID: %w", p.Name, err)
		}
		pipelineID = id
	}

	// Build stage name → index map for InputsFrom resolution.
	stageIndex := make(map[string]int, len(p.Stages))
	for i, s := range p.Stages {
		stageIndex[s.Name] = i
	}

	contracts := make([]*Contract, len(p.Stages))
	for i, stage := range p.Stages {
		// Always use synthetic placeholder IDs. Real IDs are assigned
		// later by ApplyServerFields in the CLI save loop, so Instantiate
		// never burns counter slots.
		missionID := fmt.Sprintf("m-placeholder-%03d", i+1)

		// Resolve worker: stage > opts > "".
		worker := opts.Worker
		if stage.Worker != "" {
			worker = stage.Worker
		}

		// Resolve evaluator: stage > opts > "".
		evaluator := opts.Evaluator
		if stage.Evaluator != "" {
			evaluator = stage.Evaluator
		}

		// Expand template variables in write_set, context, success_criteria.
		ws, err := expandPathSlice(stage.WriteSet, opts.Vars, p.Name, stage.Name, "write_set")
		if err != nil {
			return nil, err
		}
		ctx, err := ExpandVars(stage.Context, opts.Vars)
		if err != nil {
			return nil, fmt.Errorf("start %q stage %q context: %w", p.Name, stage.Name, err)
		}
		sc, err := expandSlice(stage.SuccessCriteria, opts.Vars, p.Name, stage.Name, "success_criteria")
		if err != nil {
			return nil, err
		}

		// A pipeline stage has no mission; its contract only keeps the
		// contracts in step with the stages.
		if stage.Pipeline != "" {
			contracts[i] = &Contract{MissionID: missionID, Leader: opts.Leader, Pipeline: pipelineID}
			continue
		}

		// Resolve DependsOn from InputsFrom.
		var dependsOn []string
		if stage.InputsFrom != "" {
			upIdx, ok := stageIndex[stage.InputsFrom]
			if !ok {
				return nil, fmt.Errorf("start %q: stage %q references unknown stage %q via inputs_from",
					p.Name, stage.Name, stage.InputsFrom)
			}
			if contracts[upIdx] == nil {
				return nil, fmt.Errorf("start %q: stage %q depends on %q which has not been assigned an ID yet",
					p.Name, stage.Name, stage.InputsFrom)
			}
			dependsOn = []string{contracts[upIdx].MissionID}
		}

		// Budget: stage override > archetype default > zero (will fail
		// validation if neither is set).
		var budget Budget
		if stage.Budget != nil {
			budget = *stage.Budget
		} else if opts.Archetypes != nil {
			a, err := opts.Archetypes.Load(stage.Archetype)
			switch {
			case err == nil:
				budget = a.BudgetDefault
			case !errors.Is(err, ErrArchetypeNotFound):
				return nil, fmt.Errorf("start %q stage %q: %w", p.Name, stage.Name, err)
			}
		}

		now := opts.Now.UTC().Format(time.RFC3339)
		c := &Contract{
			MissionID: missionID,
			Status:    StatusOpen,
			Type:      stage.Archetype,
			CreatedAt: now,
			UpdatedAt: now,
			Leader:    opts.Leader,
			Worker:    worker,
			Evaluator: Evaluator{
				Handle:   evaluator,
				PinnedAt: now,
			},
			WriteSet:        ws,
			SuccessCriteria: sc,
			Budget:          budget,
			CurrentRound:    1,
			Context:         ctx,
			Pipeline:        pipelineID,
			DependsOn:       dependsOn,
		}
		contracts[i] = c
	}
	return contracts, nil
}

// generatePipelineID produces a pipeline ID of the form
// <name>-<YYYY-MM-DD>-<6 hex chars>. Returns an error if name is
// not a valid slug.
func generatePipelineID(name string, now time.Time) (string, error) {
	if !pipelineIDPattern.MatchString(name) {
		return "", fmt.Errorf("pipeline name %q is not a valid slug: must match ^[a-z0-9][a-z0-9-]*$", name)
	}
	b := make([]byte, 3)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generating random suffix: %w", err)
	}
	day := now.UTC().Format("2006-01-02")
	id := fmt.Sprintf("%s-%s-%x", name, day, b)
	if len(id) > maxPipelineIDLen {
		return "", fmt.Errorf("pipeline name %q produces ID of length %d (max %d): shorten the pipeline name", name, len(id), maxPipelineIDLen)
	}
	return id, nil
}

// ExpandVars replaces {key} tokens with their values from vars.
// Double braces escape: {{ becomes literal {, }} becomes literal }.
// An empty placeholder {} is rejected, and so is a variable whose value is
// blank. The error names the first such token.
func ExpandVars(s string, vars map[string]string) (string, error) {
	var result strings.Builder
	for i := 0; i < len(s); {
		// Escaped open brace: {{ → literal {
		if i+1 < len(s) && s[i] == '{' && s[i+1] == '{' {
			result.WriteByte('{')
			i += 2
			continue
		}
		// Escaped close brace: }} → literal }
		if i+1 < len(s) && s[i] == '}' && s[i+1] == '}' {
			result.WriteByte('}')
			i += 2
			continue
		}
		if s[i] != '{' {
			result.WriteByte(s[i])
			i++
			continue
		}
		// Single open brace: look for the matching close.
		close := strings.IndexByte(s[i+1:], '}')
		if close < 0 {
			// No closing brace; write the rest literally.
			result.WriteString(s[i:])
			break
		}
		key := s[i+1 : i+1+close]
		if key == "" {
			return "", fmt.Errorf("empty template variable placeholder \"{}\"")
		}
		val, ok := vars[key]
		if !ok {
			return "", fmt.Errorf("unknown template variable {%s}", key)
		}
		if strings.TrimSpace(val) == "" {
			return "", fmt.Errorf("template variable {%s} is empty", key)
		}
		result.WriteString(val)
		i = i + 1 + close + 1
	}
	return result.String(), nil
}

// expandPathSlice expands template variables in a path list, then
// splits each expanded entry with SplitPathList so a variable holding
// several paths produces several write_set entries.
//
// A stage entry of `{target}` with `--var target="docs/a.md
// docs/b.md"` substituted the whole value into one entry, and the
// resulting path named no file: the write_set claimed nothing real
// and every edit the worker made fell outside it (ethos-t2lb). Each
// path must stand alone so admission control and the runtime gate
// check it individually.
// The split happens PER PATH, before substitution, so a template that
// wraps its variable keeps the wrapping on every path it produces:
// `docs/{target}` with two paths yields `docs/a.md` and `docs/b.md`.
// Splitting the expanded string instead produced `docs/a.md` and a
// bare `b.md` — the prefix silently fell off the second path, and the
// write_set claimed a top-level file nobody meant (Bugbot on PR #415).
//
// One multi-path variable per entry is the limit. Two would describe a
// cartesian product, which no leader writing a write_set means; the
// error names both variables and the entry rather than guessing.
func expandPathSlice(ss []string, vars map[string]string, pipeline, stage, field string) ([]string, error) {
	if len(ss) == 0 {
		return nil, nil
	}
	var out []string
	for i, entry := range ss {
		expanded, err := expandPathEntry(entry, vars)
		if err != nil {
			return nil, fmt.Errorf("start %q stage %q %s[%d]: %w", pipeline, stage, field, i, err)
		}
		out = append(out, expanded...)
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

// expandPathEntry expands one path-list template entry into the paths
// it names. A variable holding several paths is substituted one path
// at a time, so the rest of the entry is repeated around each.
//
// An entry that names no path at all is an ERROR, never an omission.
// SplitPathList drops empty results, so a template like `{target}`
// with an empty variable used to vanish from the write_set instead of
// reaching the contract validator, which rejects an empty entry
// (Bugbot on PR #415). A leader who wrote an entry is owed either the
// paths it names or a refusal naming the entry — silently shipping a
// contract with a narrower write_set than its author wrote is the
// worst of the three.
func expandPathEntry(entry string, vars map[string]string) ([]string, error) {
	paths, err := expandPathEntryParts(entry, vars)
	if err != nil {
		return nil, err
	}
	if len(paths) == 0 {
		return nil, fmt.Errorf(
			"entry %q expanded to no path; a variable it uses is empty", entry)
	}
	return paths, nil
}

// expandPathEntryParts does the expansion itself; expandPathEntry owns
// the empty-result rule.
func expandPathEntryParts(entry string, vars map[string]string) ([]string, error) {
	multi := multiPathKeys(entry, vars)
	switch len(multi) {
	case 0:
		expanded, err := ExpandVars(entry, vars)
		if err != nil {
			return nil, err
		}
		// The template itself may carry separators even when no
		// variable does, so split here too.
		return SplitPathList(expanded), nil
	case 1:
		key := multi[0]
		parts := SplitPathList(vars[key])
		out := make([]string, 0, len(parts))
		// Substituting one path at a time needs its own copy of the
		// variable map — mutating the caller's would leak the last
		// path into every later stage.
		per := make(map[string]string, len(vars))
		for k, v := range vars {
			per[k] = v
		}
		for _, p := range parts {
			per[key] = p
			expanded, err := ExpandVars(entry, per)
			if err != nil {
				return nil, err
			}
			out = append(out, SplitPathList(expanded)...)
		}
		return out, nil
	default:
		return nil, fmt.Errorf(
			"entry %q references %d multi-path variables (%s); use one entry per variable",
			entry, len(multi), strings.Join(multi, ", "))
	}
}

// multiPathKeys returns, in order of first appearance, the template
// variables referenced by entry whose values name more than one path.
func multiPathKeys(entry string, vars map[string]string) []string {
	var keys []string
	seen := make(map[string]struct{})
	for _, k := range templateKeys(entry) {
		if _, dup := seen[k]; dup {
			continue
		}
		if len(SplitPathList(vars[k])) > 1 {
			seen[k] = struct{}{}
			keys = append(keys, k)
		}
	}
	return keys
}

// templateKeys returns the `{key}` placeholders in s, honoring the same
// `{{`/`}}` escapes ExpandVars applies. An unterminated `{` yields no
// key, matching ExpandVars, which writes the remainder literally.
func templateKeys(s string) []string {
	var keys []string
	for i := 0; i < len(s); {
		if i+1 < len(s) && (s[i] == '{' && s[i+1] == '{' || s[i] == '}' && s[i+1] == '}') {
			i += 2
			continue
		}
		if s[i] != '{' {
			i++
			continue
		}
		end := strings.IndexByte(s[i+1:], '}')
		if end < 0 {
			break
		}
		if key := s[i+1 : i+1+end]; key != "" {
			keys = append(keys, key)
		}
		i = i + 1 + end + 1
	}
	return keys
}

// expandSlice applies ExpandVars to each entry in ss. Errors name the
// pipeline, stage, and field for diagnostics.
func expandSlice(ss []string, vars map[string]string, pipeline, stage, field string) ([]string, error) {
	if len(ss) == 0 {
		return nil, nil
	}
	out := make([]string, len(ss))
	for i, s := range ss {
		expanded, err := ExpandVars(s, vars)
		if err != nil {
			return nil, fmt.Errorf("start %q stage %q %s[%d]: %w", pipeline, stage, field, i, err)
		}
		out[i] = expanded
	}
	return out, nil
}
