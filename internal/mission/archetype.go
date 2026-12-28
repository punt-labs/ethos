package mission

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/punt-labs/ethos/v4/internal/seed/sidecar"
	"gopkg.in/yaml.v3"
)

// ErrArchetypeNotFound is returned when an archetype name has no YAML file.
var ErrArchetypeNotFound = errors.New("archetype not found")

// Archetype is a named set of constraints applied on top of the base
// Contract.Validate rules. Archetypes are YAML files discovered from
// the filesystem, not registered in Go code.
type Archetype struct {
	Name                string   `yaml:"name" json:"name"`
	Description         string   `yaml:"description" json:"description"`
	BudgetDefault       Budget   `yaml:"budget_default" json:"budget_default"`
	AllowEmptyWriteSet  bool     `yaml:"allow_empty_write_set" json:"allow_empty_write_set"`
	RequiredFields      []string `yaml:"required_fields,omitempty" json:"required_fields,omitempty"`
	WriteSetConstraints []string `yaml:"write_set_constraints,omitempty" json:"write_set_constraints,omitempty"`
	// ExtractIntoConstraints parallels WriteSetConstraints for the
	// extract_into axis (DES-052). Same glob-style enforcement: every
	// extract_into entry must match at least one pattern, or the
	// archetype check rejects the contract. Empty is the
	// backward-compatible default — archetypes that omit the field
	// authorize any extract_into directory the leader names.
	ExtractIntoConstraints []string `yaml:"extract_into_constraints,omitempty" json:"extract_into_constraints,omitempty"`
	// RequireDelegatedWorker forbids leader == worker for this archetype:
	// the leader specifies and reviews the work but does not execute it as
	// its own worker. Set on code archetypes (implement, test) so shipped
	// code is always written by a delegated specialist and stays traceable
	// to a distinct worker. False is the backward-compatible default —
	// non-code archetypes (e.g., design, report, review) may name the
	// leader as worker.
	RequireDelegatedWorker bool `yaml:"require_delegated_worker,omitempty" json:"require_delegated_worker,omitempty"`
}

// ArchetypeStore discovers archetype YAML files from two directories
// (repo-local and global), with repo-local overriding global.
type ArchetypeStore struct {
	repo   string // repo archetypes dir, may be empty
	global string // global archetypes dir
}

// NewArchetypeStore creates a layered archetype store. repoRoot is the
// ethos root within the repo (e.g. ".punt-labs/ethos"); globalRoot is
// the user-global ethos root (e.g. "~/.punt-labs/ethos"). Either may
// be empty, in which case that layer is skipped. A repo-only repository
// skips the global layer.
func NewArchetypeStore(repoRoot, globalRoot string) *ArchetypeStore {
	var repo, global string
	globalRoot = machineLayer(repoRoot, globalRoot)
	if repoRoot != "" {
		repo = filepath.Join(repoRoot, "archetypes")
	}
	if globalRoot != "" {
		global = filepath.Join(globalRoot, "archetypes")
	}
	return &ArchetypeStore{repo: repo, global: global}
}

// Load reads an archetype by name. The repo layer is checked first;
// if not found, the global layer is checked.
func (s *ArchetypeStore) Load(name string) (*Archetype, error) {
	a, _, err := s.LoadLayer(name)
	return a, err
}

// LoadLayer behaves like Load but also reports which layer answered:
// "repo-local" or "global". A caller that needs to tell an operator WHERE a
// stale or shadowing archetype lives (e.g. `ethos doctor`'s
// require_delegated_worker check, ethos-e05k) needs this; Load alone only
// says what resolved, not from where.
func (s *ArchetypeStore) LoadLayer(name string) (*Archetype, string, error) {
	if err := checkFileName("archetype", name); err != nil {
		return nil, "", err
	}
	if s.repo != "" {
		a, err := loadArchetype(s.repo, name)
		if err == nil {
			return a, "repo-local", nil
		}
		if !errors.Is(err, ErrArchetypeNotFound) {
			return nil, "", err
		}
	}
	if s.global != "" {
		a, err := loadArchetype(s.global, name)
		if err == nil {
			return a, "global", nil
		}
		if !errors.Is(err, ErrArchetypeNotFound) {
			return nil, "", err
		}
	}
	// The archetypes ethos ships are the third layer. A contract on disk
	// keeps the rules its type carried when it was created: a closed
	// report mission with no write_set still loads on a host whose
	// repository and global trees never seeded that archetype.
	if a, err := loadEmbeddedArchetype(name); err == nil {
		return a, "embedded", nil
	} else if !errors.Is(err, ErrArchetypeNotFound) {
		return nil, "", err
	}
	return nil, "", fmt.Errorf("archetype %q: %w", name, ErrArchetypeNotFound)
}

// embeddedArchetypes is the archetypes compiled into the binary, registered
// by internal/seed at init. mission cannot import seed (seed's tests import
// mission), so seed hands the filesystem over instead.
var embeddedArchetypes fs.FS

// SetEmbeddedArchetypes registers the archetypes the binary ships, rooted so
// that sidecar/archetypes/<name>.yaml resolves. internal/seed calls it at init.
func SetEmbeddedArchetypes(fsys fs.FS) { embeddedArchetypes = fsys }

// loadEmbeddedArchetype reads one of the archetypes compiled into the binary.
func loadEmbeddedArchetype(name string) (*Archetype, error) {
	if embeddedArchetypes == nil {
		return nil, fmt.Errorf("archetype %q: %w", name, ErrArchetypeNotFound)
	}
	data, err := fs.ReadFile(embeddedArchetypes, path.Join("sidecar", "archetypes", name+".yaml"))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("archetype %q: %w", name, ErrArchetypeNotFound)
		}
		return nil, fmt.Errorf("reading embedded archetype %q: %w", name, err)
	}
	var a Archetype
	if err := yaml.Unmarshal(data, &a); err != nil {
		return nil, fmt.Errorf("parsing embedded archetype %q: %w", name, err)
	}
	if a.Name == "" {
		a.Name = name
	}
	return &a, nil
}

// List returns the names of all discovered archetypes, each once: the
// repo-local ones, then the global ones, then those ethos ships.
func (s *ArchetypeStore) List() ([]string, error) {
	repoNames, err := listDir(s.repo)
	if err != nil {
		return nil, err
	}
	globalNames, err := listDir(s.global)
	if err != nil {
		return nil, err
	}
	builtinNames, err := listEmbeddedArchetypes()
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool)
	var merged []string
	for _, n := range slices.Concat(repoNames, globalNames, builtinNames) {
		if !seen[n] {
			seen[n] = true
			merged = append(merged, n)
		}
	}
	return merged, nil
}

// listEmbeddedArchetypes names the types compiled into the binary that a new
// mission may use.
func listEmbeddedArchetypes() ([]string, error) {
	if embeddedArchetypes == nil {
		return nil, nil
	}
	entries, err := fs.ReadDir(embeddedArchetypes, path.Join("sidecar", "archetypes"))
	if err != nil {
		return nil, fmt.Errorf("listing embedded archetypes: %w", err)
	}
	var names []string
	for _, e := range entries {
		if name, ok := strings.CutSuffix(e.Name(), ".yaml"); ok && !slices.Contains(sidecar.RetiredArchetypes, name) {
			names = append(names, name)
		}
	}
	return names, nil
}

// Exists reports whether a new mission may use the named type: a file in the
// repo or global tree, or a built-in type that is not retired. Load also
// reads the retired ones, for missions already stored.
func (s *ArchetypeStore) Exists(name string) bool {
	if !ArchetypeNameValid(name) {
		return false
	}
	for _, dir := range []string{s.repo, s.global} {
		if dir == "" {
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, name+".yaml")); err == nil {
			return true
		}
	}
	if embeddedArchetypes == nil || slices.Contains(sidecar.RetiredArchetypes, name) {
		return false
	}
	_, err := fs.Stat(embeddedArchetypes, path.Join("sidecar", "archetypes", name+".yaml"))
	return err == nil
}

// loadArchetype reads and parses a single archetype YAML file from dir.
func loadArchetype(dir, name string) (*Archetype, error) {
	p := filepath.Join(dir, name+".yaml")
	data, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("archetype %q: %w", name, ErrArchetypeNotFound)
		}
		return nil, fmt.Errorf("reading archetype %q: %w", name, err)
	}
	var a Archetype
	if err := yaml.Unmarshal(data, &a); err != nil {
		return nil, fmt.Errorf("parsing archetype %q: %w", name, err)
	}
	if a.Name == "" {
		a.Name = name
	}
	return &a, nil
}

// listDir returns archetype names from a single directory.
func listDir(dir string) ([]string, error) {
	if dir == "" {
		return nil, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("reading archetypes directory %q: %w", dir, err)
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".yaml") {
			continue
		}
		// Load refuses a name that could leave the directory, so a listed
		// name that Load refuses would be one nobody can show.
		name := strings.TrimSuffix(e.Name(), ".yaml")
		if !ArchetypeNameValid(name) {
			continue
		}
		names = append(names, name)
	}
	return names, nil
}
