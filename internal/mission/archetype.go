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

// ArchetypeStore discovers archetype YAML files in the repository, the
// active bundle, the binary's built-in set and the machine store, in that
// order. The machine store supplies only names the binary does not ship.
type ArchetypeStore struct {
	repo   string // repo archetypes dir, may be empty
	bundle string // active bundle archetypes dir, may be empty
	global string // machine archetypes dir, may be empty
	// resolveBundle, when set, names the bundle root on each lookup and
	// bundle is not used.
	resolveBundle func() (string, error)
	// globalErr is why the repository's configuration does not say whether
	// the machine store may be read. A lookup that reaches it returns this.
	globalErr error
}

// NewArchetypeStore creates an archetype store with no bundle layer.
// Equivalent to NewArchetypeStoreWithBundle(repoRoot, "", globalRoot).
func NewArchetypeStore(repoRoot, globalRoot string) *ArchetypeStore {
	return NewArchetypeStoreWithBundle(repoRoot, "", globalRoot)
}

// NewArchetypeStoreWithBundle creates an archetype store. repoRoot is the
// ethos root within the repo (<repo>/.punt-labs/ethos, whether or not the
// directory exists), bundleRoot the active bundle and globalRoot the
// machine's ethos root (~/.punt-labs/ethos). Any may be empty, in which
// case that layer is skipped, and a repo-only repository skips the machine
// one.
func NewArchetypeStoreWithBundle(repoRoot, bundleRoot, globalRoot string) *ArchetypeStore {
	s := &ArchetypeStore{}
	globalRoot, s.globalErr = machineLayer(repoRoot, globalRoot)
	if repoRoot != "" {
		s.repo = filepath.Join(repoRoot, "archetypes")
	}
	if bundleRoot != "" {
		s.bundle = filepath.Join(bundleRoot, "archetypes")
	}
	if globalRoot != "" {
		s.global = filepath.Join(globalRoot, "archetypes")
	}
	return s
}

// WithBundleResolver makes every lookup ask resolve for the active bundle's
// root, "" meaning none, in place of the root fixed at construction. Returns
// the receiver.
func (s *ArchetypeStore) WithBundleResolver(resolve func() (string, error)) *ArchetypeStore {
	s.resolveBundle = resolve
	return s
}

// bundleDir is the bundle's archetypes directory, or "".
func (s *ArchetypeStore) bundleDir() (string, error) {
	if s.resolveBundle == nil {
		return s.bundle, nil
	}
	root, err := s.resolveBundle()
	if err != nil || root == "" {
		return "", err
	}
	return filepath.Join(root, "archetypes"), nil
}

// Load reads an archetype by name from the first layer that has it.
func (s *ArchetypeStore) Load(name string) (*Archetype, error) {
	a, _, err := s.LoadLayer(name)
	return a, err
}

// LoadLayer behaves like Load but also reports which layer answered:
// "repo-local", "bundle", "embedded" or "global". A caller that needs to
// tell an operator WHERE a stale or shadowing archetype lives (e.g. `ethos
// doctor`'s require_delegated_worker check, ethos-e05k) needs this; Load
// alone only says what resolved, not from where.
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
	bundleDir, err := s.bundleDir()
	if err != nil {
		return nil, "", fmt.Errorf("archetype %q: %w", name, err)
	}
	if bundleDir != "" {
		a, err := loadArchetype(bundleDir, name)
		if err == nil {
			return a, "bundle", nil
		}
		if !errors.Is(err, ErrArchetypeNotFound) {
			return nil, "", err
		}
	}
	// A name the binary ships is answered here, never by the machine store,
	// whose copy may be one an earlier ethos seeded. Retired types stay
	// compiled in, so a stored mission keeps the rules it was created with.
	a, err := loadEmbeddedArchetype(name)
	if err == nil {
		return a, "embedded", nil
	}
	if !errors.Is(err, ErrArchetypeNotFound) {
		return nil, "", err
	}
	if s.globalErr != nil {
		return nil, "", fmt.Errorf("archetype %q: %w", name, s.globalErr)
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
// repo-local ones, the bundle's, those ethos ships, then the machine's own.
func (s *ArchetypeStore) List() ([]string, error) {
	if s.globalErr != nil {
		return nil, s.globalErr
	}
	repoNames, err := listDir(s.repo)
	if err != nil {
		return nil, err
	}
	bundleDir, err := s.bundleDir()
	if err != nil {
		return nil, err
	}
	bundleNames, err := listDir(bundleDir)
	if err != nil {
		return nil, err
	}
	builtinNames, err := listEmbeddedArchetypes()
	if err != nil {
		return nil, err
	}
	globalNames, err := listDir(s.global)
	if err != nil {
		return nil, err
	}
	globalNames = slices.DeleteFunc(globalNames, shippedArchetype)
	return unique(slices.Concat(repoNames, bundleNames, builtinNames, globalNames)), nil
}

// shippedArchetype reports whether the binary carries the type, retired or not.
func shippedArchetype(name string) bool {
	if embeddedArchetypes == nil {
		return false
	}
	_, err := fs.Stat(embeddedArchetypes, path.Join("sidecar", "archetypes", name+".yaml"))
	return err == nil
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
// repo or bundle, a built-in type that is not retired, or a machine file of
// a name the binary does not ship. Load also reads the retired ones, for
// missions already stored. A layer that cannot be examined is an error.
func (s *ArchetypeStore) Exists(name string) (bool, error) {
	if !ArchetypeNameValid(name) {
		return false, nil
	}
	found, err := hasFile(name, s.repo)
	if found || err != nil {
		return found, err
	}
	bundleDir, err := s.bundleDir()
	if err != nil {
		return false, err
	}
	found, err = hasFile(name, bundleDir)
	if found || err != nil {
		return found, err
	}
	if shippedArchetype(name) {
		return !slices.Contains(sidecar.RetiredArchetypes, name), nil
	}
	if s.globalErr != nil {
		return false, s.globalErr
	}
	return hasFile(name, s.global)
}

// hasFile reports whether any of dirs, skipping the empty ones, holds
// name.yaml.
func hasFile(name string, dirs ...string) (bool, error) {
	for _, dir := range dirs {
		if dir == "" {
			continue
		}
		_, err := os.Stat(filepath.Join(dir, name+".yaml"))
		if err == nil {
			return true, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return false, fmt.Errorf("looking for %s.yaml: %w", name, err)
		}
	}
	return false, nil
}

// unique returns names without repeats, keeping the first of each.
func unique(names []string) []string {
	seen := make(map[string]bool, len(names))
	var out []string
	for _, n := range names {
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	return out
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
