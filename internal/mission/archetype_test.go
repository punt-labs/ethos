package mission

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func writeArchetypeFile(t *testing.T, dir, name, content string) {
	t.Helper()
	arcDir := filepath.Join(dir, "archetypes")
	if err := os.MkdirAll(arcDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(arcDir, name+".yaml"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

const designYAML = `name: blueprint
description: "Design mission"
budget_default:
  rounds: 2
  reflection_after_each: true
allow_empty_write_set: false
required_fields:
  - context
write_set_constraints:
  - "*.md"
  - "docs/**"
`

const implementYAML = `name: assemble
description: "Implementation mission"
budget_default:
  rounds: 3
  reflection_after_each: true
`

const inboxYAML = `name: mailbox
description: "Process unread email"
budget_default:
  rounds: 1
  reflection_after_each: false
allow_empty_write_set: true
`

// withoutBuiltins drops the built-in types from a listing, leaving the ones
// the test's own layers supply.
func withoutBuiltins(t *testing.T, names []string) []string {
	t.Helper()
	shipped, err := shippedArchetypes()
	if err != nil {
		t.Fatal(err)
	}
	return slices.DeleteFunc(names, func(n string) bool { return slices.Contains(shipped, n) })
}

func TestArchetypeStore_Load(t *testing.T) {
	tests := []struct {
		name       string
		setupRepo  func(t *testing.T, dir string)
		setupGlob  func(t *testing.T, dir string)
		loadName   string
		wantName   string
		wantDesc   string
		wantRounds int
		wantErr    bool
		wantNotF   bool
	}{
		{
			name:      "load from global",
			setupRepo: func(t *testing.T, dir string) {},
			setupGlob: func(t *testing.T, dir string) {
				writeArchetypeFile(t, dir, "blueprint", designYAML)
			},
			loadName:   "blueprint",
			wantName:   "blueprint",
			wantDesc:   "Design mission",
			wantRounds: 2,
		},
		{
			name: "load from repo",
			setupRepo: func(t *testing.T, dir string) {
				writeArchetypeFile(t, dir, "blueprint", designYAML)
			},
			setupGlob:  func(t *testing.T, dir string) {},
			loadName:   "blueprint",
			wantName:   "blueprint",
			wantDesc:   "Design mission",
			wantRounds: 2,
		},
		{
			name: "repo overrides global",
			setupRepo: func(t *testing.T, dir string) {
				writeArchetypeFile(t, dir, "blueprint", `name: blueprint
description: "Repo design"
budget_default:
  rounds: 4
  reflection_after_each: false
`)
			},
			setupGlob: func(t *testing.T, dir string) {
				writeArchetypeFile(t, dir, "blueprint", designYAML)
			},
			loadName:   "blueprint",
			wantName:   "blueprint",
			wantDesc:   "Repo design",
			wantRounds: 4,
		},
		{
			name:      "not found",
			setupRepo: func(t *testing.T, dir string) {},
			setupGlob: func(t *testing.T, dir string) {},
			loadName:  "nonexistent",
			wantErr:   true,
			wantNotF:  true,
		},
		{
			name:      "malformed YAML",
			setupRepo: func(t *testing.T, dir string) {},
			setupGlob: func(t *testing.T, dir string) {
				writeArchetypeFile(t, dir, "bad", "{{not yaml")
			},
			loadName: "bad",
			wantErr:  true,
		},
		{
			name:      "name defaults to filename",
			setupRepo: func(t *testing.T, dir string) {},
			setupGlob: func(t *testing.T, dir string) {
				writeArchetypeFile(t, dir, "critique", `description: "Review mission"
budget_default:
  rounds: 1
  reflection_after_each: false
`)
			},
			loadName:   "critique",
			wantName:   "critique",
			wantDesc:   "Review mission",
			wantRounds: 1,
		},
		{
			name:      "allow_empty_write_set true",
			setupRepo: func(t *testing.T, dir string) {},
			setupGlob: func(t *testing.T, dir string) {
				writeArchetypeFile(t, dir, "mailbox", inboxYAML)
			},
			loadName:   "mailbox",
			wantName:   "mailbox",
			wantDesc:   "Process unread email",
			wantRounds: 1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			repo := t.TempDir()
			global := t.TempDir()
			tc.setupRepo(t, repo)
			tc.setupGlob(t, global)

			s := NewArchetypeStore(repo, global)
			a, err := s.Load(tc.loadName)

			if tc.wantErr {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				if tc.wantNotF && !errors.Is(err, ErrArchetypeNotFound) {
					t.Errorf("expected ErrArchetypeNotFound, got: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if a.Name != tc.wantName {
				t.Errorf("Name = %q, want %q", a.Name, tc.wantName)
			}
			if a.Description != tc.wantDesc {
				t.Errorf("Description = %q, want %q", a.Description, tc.wantDesc)
			}
			if a.BudgetDefault.Rounds != tc.wantRounds {
				t.Errorf("BudgetDefault.Rounds = %d, want %d", a.BudgetDefault.Rounds, tc.wantRounds)
			}
		})
	}
}

func TestArchetypeStore_Load_Fields(t *testing.T) {
	global := t.TempDir()
	writeArchetypeFile(t, global, "blueprint", designYAML)

	s := NewArchetypeStore("", global)
	a, err := s.Load("blueprint")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if !a.BudgetDefault.ReflectionAfterEach {
		t.Error("BudgetDefault.ReflectionAfterEach = false, want true")
	}
	if a.AllowEmptyWriteSet {
		t.Error("AllowEmptyWriteSet = true, want false")
	}
	if len(a.RequiredFields) != 1 || a.RequiredFields[0] != "context" {
		t.Errorf("RequiredFields = %v, want [context]", a.RequiredFields)
	}
	if len(a.WriteSetConstraints) != 2 {
		t.Errorf("WriteSetConstraints = %v, want 2 entries", a.WriteSetConstraints)
	}
}

func TestArchetypeStore_List(t *testing.T) {
	tests := []struct {
		name      string
		setupRepo func(t *testing.T, dir string)
		setupGlob func(t *testing.T, dir string)
		want      []string
	}{
		{
			name:      "empty both",
			setupRepo: func(t *testing.T, dir string) {},
			setupGlob: func(t *testing.T, dir string) {},
			want:      nil,
		},
		{
			name:      "global only",
			setupRepo: func(t *testing.T, dir string) {},
			setupGlob: func(t *testing.T, dir string) {
				writeArchetypeFile(t, dir, "blueprint", designYAML)
				writeArchetypeFile(t, dir, "assemble", implementYAML)
			},
			want: []string{"blueprint", "assemble"},
		},
		{
			name: "repo only",
			setupRepo: func(t *testing.T, dir string) {
				writeArchetypeFile(t, dir, "blueprint", designYAML)
			},
			setupGlob: func(t *testing.T, dir string) {},
			want:      []string{"blueprint"},
		},
		{
			name: "merged deduplicated",
			setupRepo: func(t *testing.T, dir string) {
				writeArchetypeFile(t, dir, "blueprint", designYAML)
			},
			setupGlob: func(t *testing.T, dir string) {
				writeArchetypeFile(t, dir, "blueprint", designYAML)
				writeArchetypeFile(t, dir, "mailbox", inboxYAML)
			},
			want: []string{"blueprint", "mailbox"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			repo := t.TempDir()
			global := t.TempDir()
			tc.setupRepo(t, repo)
			tc.setupGlob(t, global)

			s := NewArchetypeStore(repo, global)
			got, err := s.List()
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			got = withoutBuiltins(t, got)

			if len(got) != len(tc.want) {
				t.Fatalf("List() = %v, want %v", got, tc.want)
			}

			// Build set for order-independent comparison.
			wantSet := make(map[string]bool, len(tc.want))
			for _, w := range tc.want {
				wantSet[w] = true
			}
			for _, g := range got {
				if !wantSet[g] {
					t.Errorf("unexpected name %q in List()", g)
				}
			}
		})
	}
}

func TestArchetypeStore_Exists(t *testing.T) {
	tests := []struct {
		name      string
		setupRepo func(t *testing.T, dir string)
		setupGlob func(t *testing.T, dir string)
		query     string
		want      bool
	}{
		{
			name:      "exists in global",
			setupRepo: func(t *testing.T, dir string) {},
			setupGlob: func(t *testing.T, dir string) {
				writeArchetypeFile(t, dir, "blueprint", designYAML)
			},
			query: "blueprint",
			want:  true,
		},
		{
			name: "exists in repo",
			setupRepo: func(t *testing.T, dir string) {
				writeArchetypeFile(t, dir, "blueprint", designYAML)
			},
			setupGlob: func(t *testing.T, dir string) {},
			query:     "blueprint",
			want:      true,
		},
		{
			name:      "does not exist",
			setupRepo: func(t *testing.T, dir string) {},
			setupGlob: func(t *testing.T, dir string) {},
			query:     "nonexistent",
			want:      false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			repo := t.TempDir()
			global := t.TempDir()
			tc.setupRepo(t, repo)
			tc.setupGlob(t, global)

			s := NewArchetypeStore(repo, global)
			got := exists(t, s, tc.query)
			if got != tc.want {
				t.Errorf("Exists(%q) = %v, want %v", tc.query, got, tc.want)
			}
		})
	}
}

func TestArchetypeStore_EmptyRepoRoot(t *testing.T) {
	global := t.TempDir()
	writeArchetypeFile(t, global, "blueprint", designYAML)

	s := NewArchetypeStore("", global)

	a, err := s.Load("blueprint")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if a.Name != "blueprint" {
		t.Errorf("Name = %q, want design", a.Name)
	}

	names, err := s.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	names = withoutBuiltins(t, names)
	if len(names) != 1 || names[0] != "blueprint" {
		t.Errorf("List = %v, want [blueprint]", names)
	}

	if !exists(t, s, "blueprint") {
		t.Error("Exists(blueprint) = false, want true")
	}
}

// TestArchetype_RequireDelegatedWorkerYAML pins the require_delegated_worker
// YAML tag to the struct field. The field is consumed only from archetype
// YAML, so a struct-tag typo would silently unmarshal to false and disable
// the delegated-worker guard. The test loads through the real Load path
// (yaml.Unmarshal in loadArchetype), asserts the field, then confirms the
// unmarshaled archetype drives enforceArchetypeConstraints — and that an
// archetype omitting the field defaults to false (backward compatible).
func TestArchetype_RequireDelegatedWorkerYAML(t *testing.T) {
	const codeYAML = `name: assemble
description: "Implementation mission"
budget_default:
  rounds: 3
  reflection_after_each: true
require_delegated_worker: true
`

	global := t.TempDir()
	writeArchetypeFile(t, global, "assemble", codeYAML)
	writeArchetypeFile(t, global, "blueprint", designYAML)
	s := NewArchetypeStore("", global)

	code, err := s.Load("assemble")
	if err != nil {
		t.Fatalf("Load assemble: %v", err)
	}
	if !code.RequireDelegatedWorker {
		t.Fatal("RequireDelegatedWorker = false, want true after YAML unmarshal")
	}

	// Enforcement wires through: leader == worker under this archetype
	// is rejected.
	c := validContract()
	c.Leader = "claude"
	c.Worker = "claude"
	err = enforceArchetypeConstraints(&c, code)
	if err == nil {
		t.Fatal("enforceArchetypeConstraints = nil, want delegated-worker error")
	}
	if !strings.Contains(err.Error(), "requires a delegated worker") {
		t.Errorf("error = %q, want it to contain %q", err, "requires a delegated worker")
	}

	// An archetype omitting the field defaults to false.
	design, err := s.Load("blueprint")
	if err != nil {
		t.Fatalf("Load blueprint: %v", err)
	}
	if design.RequireDelegatedWorker {
		t.Error("RequireDelegatedWorker = true, want false when field omitted")
	}
}

func TestArchetypeStore_NonYAMLIgnored(t *testing.T) {
	global := t.TempDir()
	arcDir := filepath.Join(global, "archetypes")
	if err := os.MkdirAll(arcDir, 0o700); err != nil {
		t.Fatal(err)
	}
	// Write a non-YAML file and a subdirectory.
	if err := os.WriteFile(filepath.Join(arcDir, "README.md"), []byte("# hi"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(arcDir, "subdir"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeArchetypeFile(t, global, "blueprint", designYAML)

	s := NewArchetypeStore("", global)
	names, err := s.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	names = withoutBuiltins(t, names)
	if len(names) != 1 || names[0] != "blueprint" {
		t.Errorf("List = %v, want [blueprint]", names)
	}
}

// TestArchetypeStore_LoadLayer pins the layer-reporting Load builds on
// (ethos-e05k): a caller that needs to tell an operator WHICH file to fix —
// `ethos doctor`'s require_delegated_worker check, specifically — needs to
// know whether repo-local or global resolved, not just what resolved.
func TestArchetypeStore_LoadLayer(t *testing.T) {
	repo := t.TempDir()
	global := t.TempDir()
	writeArchetypeFile(t, repo, "assemble", implementYAML)
	writeArchetypeFile(t, global, "assemble", implementYAML)
	writeArchetypeFile(t, global, "blueprint", designYAML)
	s := NewArchetypeStore(repo, global)

	t.Run("repo-local shadows global and is reported as repo-local", func(t *testing.T) {
		a, layer, err := s.LoadLayer("assemble")
		if err != nil {
			t.Fatalf("LoadLayer: %v", err)
		}
		if layer != "repo-local" {
			t.Errorf("layer = %q, want %q", layer, "repo-local")
		}
		if a.Name != "assemble" {
			t.Errorf("Name = %q, want %q", a.Name, "assemble")
		}
	})

	t.Run("global-only archetype is reported as global", func(t *testing.T) {
		a, layer, err := s.LoadLayer("blueprint")
		if err != nil {
			t.Fatalf("LoadLayer: %v", err)
		}
		if layer != "global" {
			t.Errorf("layer = %q, want %q", layer, "global")
		}
		if a.Name != "blueprint" {
			t.Errorf("Name = %q, want %q", a.Name, "blueprint")
		}
	})

	t.Run("not found in either layer returns ErrArchetypeNotFound and no layer", func(t *testing.T) {
		a, layer, err := s.LoadLayer("nope")
		if !errors.Is(err, ErrArchetypeNotFound) {
			t.Errorf("err = %v, want ErrArchetypeNotFound", err)
		}
		if layer != "" {
			t.Errorf("layer = %q, want empty on not-found", layer)
		}
		if a != nil {
			t.Errorf("archetype = %+v, want nil on not-found", a)
		}
	})

	t.Run("Load still returns just the archetype, unaffected by the new layer return", func(t *testing.T) {
		a, err := s.Load("assemble")
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if a.Name != "assemble" {
			t.Errorf("Name = %q, want %q", a.Name, "assemble")
		}
	})
}

// An archetype file named Survey.yaml loaded before the name check existed.
func TestArchetypeStore_LoadsFileNamesThatAreNotSlugs(t *testing.T) {
	global := t.TempDir()
	writeArchetypeFile(t, global, "Survey", surveyYAML)
	s := NewArchetypeStore("", global)

	a, err := s.Load("Survey")
	if err != nil {
		t.Fatalf("Load(Survey): %v", err)
	}
	if !a.AllowEmptyWriteSet {
		t.Errorf("Load(Survey) did not read the file")
	}
	if !exists(t, s, "Survey") {
		t.Error("Exists(Survey) = false for a file that loads")
	}
}

const surveyYAML = `name: Survey
description: "Upper-case file name"
budget_default:
  rounds: 1
  reflection_after_each: true
allow_empty_write_set: true
`

func TestArchetypeStore_RefusedNameIsNotReportedNotFound(t *testing.T) {
	s := NewArchetypeStore("", t.TempDir())
	for _, name := range []string{"", ".", "..", ".hidden", "a/b", `a\b`, "../x", "a\x00b"} {
		_, _, err := s.LoadLayer(name)
		if err == nil {
			t.Errorf("LoadLayer(%q): want an error", name)
			continue
		}
		if !errors.Is(err, ErrInvalidName) {
			t.Errorf("LoadLayer(%q) = %v, want ErrInvalidName", name, err)
		}
		if errors.Is(err, ErrArchetypeNotFound) {
			t.Errorf("LoadLayer(%q) = %v, must not wrap ErrArchetypeNotFound", name, err)
		}
	}
}

func TestArchetypeStore_ListNamesAllLoad(t *testing.T) {
	global := t.TempDir()
	writeArchetypeFile(t, global, "Survey", surveyYAML)
	writeArchetypeFile(t, global, ".hidden", surveyYAML)
	writeArchetypeFile(t, global, "assemble", implementYAML)
	s := NewArchetypeStore("", global)

	names, err := s.List()
	require.ErrorContains(t, err, ".hidden.yaml")
	names = withoutBuiltins(t, names)
	if len(names) != 2 {
		t.Fatalf("List() = %v, want Survey and assemble only", names)
	}
	for _, n := range names {
		if _, err := s.Load(n); err != nil {
			t.Errorf("listed %q does not load: %v", n, err)
		}
	}
}
