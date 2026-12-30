// Package checkset loads and validates project-defined check policies.
package checkset

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"path"
	"reflect"
	"strings"
	"time"

	"github.com/punt-labs/ethos/v4/internal/attribute"
	"gopkg.in/yaml.v3"
)

// HandoffStageBudget leaves time for hook feedback before the wrapper expires.
const HandoffStageBudget = 29 * time.Minute

type Set struct {
	Name        string  `yaml:"name" json:"name"`
	Description string  `yaml:"description,omitempty" json:"description,omitempty"`
	Checks      []Check `yaml:"checks" json:"checks"`

	// InvalidSnapshotSidecarReason is set by LoadForHandoff when the set's
	// snapshot sidecar is rejected, whether or not it attached to a check.
	InvalidSnapshotSidecarReason string `yaml:"-" json:"-"`
}

type Check struct {
	Name         string            `yaml:"name" json:"name"`
	Stage        string            `yaml:"stage" json:"stage"`
	Files        Patterns          `yaml:"files" json:"files"`
	Exclude      Strings           `yaml:"exclude,omitempty" json:"exclude,omitempty"`
	Run          Strings           `yaml:"run,omitempty" json:"run,omitempty"`
	Adapter      string            `yaml:"adapter,omitempty" json:"adapter,omitempty"`
	Go           string            `yaml:"go,omitempty" json:"go,omitempty"`
	Target       string            `yaml:"target,omitempty" json:"target,omitempty"`
	Vars         map[string]string `yaml:"vars,omitempty" json:"vars,omitempty"`
	UV           Strings           `yaml:"uv,omitempty" json:"uv,omitempty"`
	Script       string            `yaml:"script,omitempty" json:"script,omitempty"`
	OnFail       string            `yaml:"on_fail,omitempty" json:"on_fail,omitempty"`
	FailOnOutput bool              `yaml:"fail_on_output,omitempty" json:"fail_on_output,omitempty"`
	// OnUnavailable applies to a handoff gate that cannot run; empty follows on_fail.
	OnUnavailable string    `yaml:"on_unavailable,omitempty" json:"on_unavailable,omitempty"`
	Timeout       string    `yaml:"timeout,omitempty" json:"timeout,omitempty"`
	Cwd           string    `yaml:"cwd,omitempty" json:"cwd,omitempty"`
	Snapshot      *Snapshot `yaml:"snapshot,omitempty" json:"snapshot,omitempty"`
	fields        map[string]bool

	WorktreeSnapshot             *WorktreeSnapshot `yaml:"-" json:"worktree_snapshot,omitempty"`
	InvalidSnapshotSidecar       bool              `yaml:"-" json:"invalid_snapshot_sidecar,omitempty"`
	InvalidSnapshotSidecarReason string            `yaml:"-" json:"invalid_snapshot_sidecar_reason,omitempty"`
	HandoffPolicySlug            string            `yaml:"-" json:"-"`
	HandoffPolicyRevision        string            `yaml:"-" json:"-"`
}

type Snapshot struct {
	Profile string  `yaml:"profile" json:"profile"`
	Inputs  Strings `yaml:"inputs" json:"inputs"`
	Epoch   string  `yaml:"epoch" json:"epoch"`
}

func (c *Check) UnmarshalYAML(node *yaml.Node) error {
	type wire Check
	known := map[string]bool{}
	typ := reflect.TypeFor[Check]()
	for i := range typ.NumField() {
		f := typ.Field(i)
		if f.IsExported() {
			name := strings.Split(f.Tag.Get("yaml"), ",")[0]
			if name != "-" {
				known[name] = true
			}
		}
	}
	var values map[any]yaml.Node
	if err := node.Decode(&values); err != nil {
		return err
	}
	fields := map[string]bool{}
	for field, item := range values {
		key, ok := field.(string)
		if !ok {
			return fmt.Errorf("invalid check field %v", field)
		}
		if !known[key] {
			return fmt.Errorf("unknown check field %q", key)
		}
		value := &item
		if value.Kind == yaml.AliasNode {
			value = value.Alias
		}
		switch key {
		case "go", "target", "script", "adapter":
			if value.Tag != "!!str" {
				return fmt.Errorf("%s must be a string", key)
			}
		case "vars":
			if value.Kind != yaml.MappingNode {
				return fmt.Errorf("vars must be a map of strings")
			}
			for _, item := range value.Content {
				if item.ShortTag() != "!!str" {
					return fmt.Errorf("vars keys and values must be strings")
				}
			}
		}
		fields[key] = true
	}
	if s := values["snapshot"]; s.Kind != 0 {
		if s.Kind != yaml.MappingNode {
			return fmt.Errorf("snapshot must be a mapping")
		}
		for i := 0; i < len(s.Content); i += 2 {
			switch s.Content[i].Value {
			case "inputs":
			case "profile", "epoch":
				if s.Content[i+1].ShortTag() != "!!str" {
					return fmt.Errorf("snapshot %s must be a string", s.Content[i].Value)
				}
			default:
				return fmt.Errorf("unknown snapshot field %q", s.Content[i].Value)
			}
		}
	}
	if err := node.Decode((*wire)(c)); err != nil {
		return err
	}
	c.fields = fields
	return nil
}

// Patterns accepts a list of globs or the scalar "all".
type Patterns struct {
	All   bool     `yaml:"-" json:"-"`
	Globs []string `yaml:"-" json:"-"`
}

func (p Patterns) MarshalYAML() (any, error) {
	if p.All {
		return "all", nil
	}
	return p.Globs, nil
}

func (p Patterns) MarshalJSON() ([]byte, error) {
	value, err := p.MarshalYAML()
	if err != nil {
		return nil, err
	}
	return json.Marshal(value)
}

func (p *Patterns) UnmarshalJSON(data []byte) error {
	var scalar string
	if json.Unmarshal(data, &scalar) == nil {
		if scalar != "all" {
			return fmt.Errorf("files must be a glob list or all")
		}
		*p = Patterns{All: true}
		return nil
	}
	var globs []string
	if err := json.Unmarshal(data, &globs); err != nil {
		return err
	}
	*p = Patterns{Globs: globs}
	return nil
}

// Strings rejects YAML coercions such as an integer argv element.
type Strings []string

func (s *Strings) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.SequenceNode {
		return fmt.Errorf("expected a list of strings")
	}
	values := make(Strings, 0, len(node.Content))
	for _, item := range node.Content {
		if item.Kind != yaml.ScalarNode || item.Tag != "!!str" {
			return fmt.Errorf("list elements must be strings")
		}
		values = append(values, item.Value)
	}
	*s = values
	return nil
}

func (p *Patterns) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode && node.Tag == "!!str" && node.Value == "all" {
		*p = Patterns{All: true}
		return nil
	}
	var values Strings
	if err := values.UnmarshalYAML(node); err != nil {
		return fmt.Errorf("files must be a glob list or all: %w", err)
	}
	*p = Patterns{Globs: []string(values)}
	return nil
}

func Decode(data []byte) (*Set, error) {
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	var set Set
	if err := decoder.Decode(&set); err != nil {
		return nil, fmt.Errorf("decoding check set: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("check set must contain exactly one YAML document")
	}
	if err := set.Validate(); err != nil {
		return nil, err
	}
	return &set, nil
}

func ValidateReference(ref string) error {
	if ref == "" || ref == "none" {
		return nil
	}
	if err := attribute.ValidateSlug(ref); err != nil {
		return fmt.Errorf("checks reference %q: %w", ref, err)
	}
	return nil
}

func (s *Set) Validate() error {
	if err := attribute.ValidateSlug(s.Name); err != nil {
		return fmt.Errorf("check set name: %w", err)
	}
	if s.Checks == nil {
		return fmt.Errorf("check set %q: checks is required", s.Name)
	}
	seen := make(map[string]bool)
	for i := range s.Checks {
		c := &s.Checks[i]
		if seen[c.Name] {
			return fmt.Errorf("check set %q: duplicate check name %q", s.Name, c.Name)
		}
		seen[c.Name] = true
		if err := c.validate(); err != nil {
			return fmt.Errorf("check set %q, check %q: %w", s.Name, c.Name, err)
		}
	}
	return nil
}

func (c *Check) validate() error {
	if err := attribute.ValidateSlug(c.Name); err != nil {
		return fmt.Errorf("name: %w", err)
	}
	defaults := map[string]time.Duration{"edit": 10 * time.Second, "commit": 120 * time.Second, "handoff": 10 * time.Minute}
	budget, ok := defaults[c.Stage]
	if !ok {
		return fmt.Errorf("unknown stage %q", c.Stage)
	}
	if !c.Files.All && len(c.Files.Globs) == 0 {
		return fmt.Errorf("files is required")
	}
	if c.Files.All && (c.Stage == "edit" || len(c.Files.Globs) != 0) {
		return fmt.Errorf("files: all is only supported alone at commit or handoff")
	}
	for _, glob := range c.Files.Globs {
		if err := validateGlob(glob); err != nil {
			return err
		}
	}
	for _, glob := range c.Exclude {
		if err := validateGlob(glob); err != nil {
			return err
		}
	}
	argv, err := c.Argv()
	if err != nil {
		return err
	}
	if len(argv) == 0 || strings.TrimSpace(argv[0]) == "" {
		return fmt.Errorf("run must be a non-empty argv")
	}
	if s := c.Snapshot; s != nil {
		if c.Stage != "handoff" || s.Profile != "linux-shell-v1" || argv[0] != "/bin/sh" {
			return fmt.Errorf("snapshot profile must be linux-shell-v1 with run starting with /bin/sh at handoff")
		}
		if strings.TrimSpace(s.Epoch) == "" || len(s.Epoch) > 128 || len(s.Inputs) == 0 {
			return fmt.Errorf("snapshot requires an epoch (at most 128 bytes) and input paths")
		}
		for _, input := range s.Inputs {
			if input == "." || path.Clean(input) != input || strings.ContainsAny(input, "\\:*?[]{}\x00") || strings.HasPrefix(input, "/") {
				return fmt.Errorf("snapshot inputs must be literal checkout-relative file paths")
			}
			for _, part := range strings.Split(input, "/") {
				if part == ".." || part == ".git" || part == ".tmp" || part == "" {
					return fmt.Errorf("invalid snapshot input path %q", input)
				}
			}
			if strings.HasPrefix(input+"/", ".punt-labs/local/") || strings.HasPrefix(input+"/", ".punt-labs/ethos/sessions/") {
				return fmt.Errorf("snapshot inputs cannot include local Ethos state")
			}
		}
	}
	for _, arg := range argv {
		if !strings.ContainsAny(arg, "{}") {
			continue
		}
		switch arg {
		case "{file}":
			if c.Stage != "edit" {
				return fmt.Errorf("{file} is only valid at edit; use {files}")
			}
		case "{files}", "{package_dir}", "{root}":
		default:
			if c.Stage == "handoff" && c.Snapshot == nil &&
				!strings.ContainsAny(worktreeArgRoots.Replace(arg), "{}") {
				continue
			}
			return fmt.Errorf("unknown or spliced placeholder %q; placeholders must be whole argv elements", arg)
		}
	}
	if c.OnFail == "" {
		c.OnFail = "block"
		if c.Stage == "edit" {
			c.OnFail = "advisory"
		}
	}
	if c.OnFail != "advisory" && c.OnFail != "block" {
		return fmt.Errorf("unknown on_fail %q", c.OnFail)
	}
	if c.fields["on_unavailable"] || c.OnUnavailable != "" {
		if c.Stage != "handoff" {
			return fmt.Errorf("on_unavailable is only valid at handoff")
		}
		switch c.OnUnavailable {
		case "block", "advise", "skip":
		default:
			return fmt.Errorf("unknown on_unavailable %q; want block, advise or skip", c.OnUnavailable)
		}
	}
	if c.Cwd == "" {
		c.Cwd = "root"
	}
	if c.Cwd != "root" && c.Cwd != "file_dir" && c.Cwd != "package_dir" {
		return fmt.Errorf("unknown cwd %q", c.Cwd)
	}
	if c.Timeout == "" {
		c.Timeout = budget.String()
	}
	duration, err := time.ParseDuration(c.Timeout)
	cap := map[string]time.Duration{"edit": time.Minute, "commit": 15 * time.Minute, "handoff": 30 * time.Minute}[c.Stage]
	if err != nil || duration <= 0 || duration > cap {
		return fmt.Errorf("timeout %q must be a positive duration within the %s %s stage cap", c.Timeout, c.Stage, cap)
	}
	if c.Stage == "handoff" && duration > HandoffStageBudget {
		c.Timeout = HandoffStageBudget.String()
	}
	c.Exclude = append(c.Exclude, ".tmp/**", ".punt-labs/local/**")
	return nil
}

var worktreeArgRoots = strings.NewReplacer("{root}", "", "{runtime}", "", "{scratch}", "")

// Duration is defined for validated checks.
func (c Check) Duration() time.Duration {
	duration, _ := time.ParseDuration(c.Timeout)
	return duration
}

func (c Check) Matches(file string) bool {
	for _, glob := range c.Exclude {
		if Match(glob, file) {
			return false
		}
	}
	if c.Files.All {
		return true
	}
	for _, glob := range c.Files.Globs {
		if Match(glob, file) {
			return true
		}
	}
	return false
}

func validateGlob(glob string) error {
	if glob == "" || path.IsAbs(glob) {
		return fmt.Errorf("invalid relative glob %q", glob)
	}
	for _, segment := range strings.Split(glob, "/") {
		if segment == ".." || (strings.Contains(segment, "**") && segment != "**") {
			return fmt.Errorf("invalid glob %q: ** must be a whole path segment", glob)
		}
		if _, err := path.Match(segment, ""); err != nil {
			return fmt.Errorf("invalid glob %q: %w", glob, err)
		}
	}
	return nil
}

// Match adds zero-or-more-directory ** segments to path.Match's glob syntax.
func Match(pattern, file string) bool {
	patterns, parts := strings.Split(pattern, "/"), strings.Split(file, "/")
	type position struct{ pattern, file int }
	seen, results := make(map[position]bool), make(map[position]bool)
	var match func(int, int) bool
	match = func(p, f int) bool {
		key := position{p, f}
		if seen[key] {
			return results[key]
		}
		seen[key] = true
		ok := false
		switch {
		case p == len(patterns):
			ok = f == len(parts)
		case patterns[p] == "**":
			ok = match(p+1, f) || (f < len(parts) && match(p, f+1))
		case f < len(parts):
			segment, _ := path.Match(patterns[p], parts[f])
			ok = segment && match(p+1, f+1)
		}
		results[key] = ok
		return ok
	}
	return match(0, 0)
}
