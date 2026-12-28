package mission

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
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

const designYAML = `name: design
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

const implementYAML = `name: implement
description: "Implementation mission"
budget_default:
  rounds: 3
  reflection_after_each: true
`

const inboxYAML = `name: inbox
description: "Process unread email"
budget_default:
  rounds: 1
  reflection_after_each: false
allow_empty_write_set: true
`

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
				writeArchetypeFile(t, dir, "design", designYAML)
			},
			loadName:   "design",
			wantName:   "design",
			wantDesc:   "Design mission",
			wantRounds: 2,
		},
		{
			name: "load from repo",
			setupRepo: func(t *testing.T, dir string) {
				writeArchetypeFile(t, dir, "design", designYAML)
			},
			setupGlob:  func(t *testing.T, dir string) {},
			loadName:   "design",
			wantName:   "design",
			wantDesc:   "Design mission",
			wantRounds: 2,
		},
		{
			name: "repo overrides global",
			setupRepo: func(t *testing.T, dir string) {
				writeArchetypeFile(t, dir, "design", `name: design
description: "Repo design"
budget_default:
  rounds: 4
  reflection_after_each: false
`)
			},
			setupGlob: func(t *testing.T, dir string) {
				writeArchetypeFile(t, dir, "design", designYAML)
			},
			loadName:   "design",
			wantName:   "design",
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
				writeArchetypeFile(t, dir, "review", `description: "Review mission"
budget_default:
  rounds: 1
  reflection_after_each: false
`)
			},
			loadName:   "review",
			wantName:   "review",
			wantDesc:   "Review mission",
			wantRounds: 1,
		},
		{
			name:      "allow_empty_write_set true",
			setupRepo: func(t *testing.T, dir string) {},
			setupGlob: func(t *testing.T, dir string) {
				writeArchetypeFile(t, dir, "inbox", inboxYAML)
			},
			loadName:   "inbox",
			wantName:   "inbox",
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
	writeArchetypeFile(t, global, "design", designYAML)

	s := NewArchetypeStore("", global)
	a, err := s.Load("design")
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
				writeArchetypeFile(t, dir, "design", designYAML)
				writeArchetypeFile(t, dir, "implement", implementYAML)
			},
			want: []string{"design", "implement"},
		},
		{
			name: "repo only",
			setupRepo: func(t *testing.T, dir string) {
				writeArchetypeFile(t, dir, "design", designYAML)
			},
			setupGlob: func(t *testing.T, dir string) {},
			want:      []string{"design"},
		},
		{
			name: "merged deduplicated",
			setupRepo: func(t *testing.T, dir string) {
				writeArchetypeFile(t, dir, "design", designYAML)
			},
			setupGlob: func(t *testing.T, dir string) {
				writeArchetypeFile(t, dir, "design", designYAML)
				writeArchetypeFile(t, dir, "inbox", inboxYAML)
			},
			want: []string{"design", "inbox"},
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
				writeArchetypeFile(t, dir, "design", designYAML)
			},
			query: "design",
			want:  true,
		},
		{
			name: "exists in repo",
			setupRepo: func(t *testing.T, dir string) {
				writeArchetypeFile(t, dir, "design", designYAML)
			},
			setupGlob: func(t *testing.T, dir string) {},
			query:     "design",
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
	writeArchetypeFile(t, global, "design", designYAML)

	s := NewArchetypeStore("", global)

	a, err := s.Load("design")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if a.Name != "design" {
		t.Errorf("Name = %q, want design", a.Name)
	}

	names, err := s.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(names) != 1 || names[0] != "design" {
		t.Errorf("List = %v, want [design]", names)
	}

	if !exists(t, s, "design") {
		t.Error("Exists(design) = false, want true")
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
	const codeYAML = `name: implement
description: "Implementation mission"
budget_default:
  rounds: 3
  reflection_after_each: true
require_delegated_worker: true
`

	global := t.TempDir()
	writeArchetypeFile(t, global, "implement", codeYAML)
	writeArchetypeFile(t, global, "design", designYAML)
	s := NewArchetypeStore("", global)

	code, err := s.Load("implement")
	if err != nil {
		t.Fatalf("Load implement: %v", err)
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
	design, err := s.Load("design")
	if err != nil {
		t.Fatalf("Load design: %v", err)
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
	writeArchetypeFile(t, global, "design", designYAML)

	s := NewArchetypeStore("", global)
	names, err := s.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(names) != 1 || names[0] != "design" {
		t.Errorf("List = %v, want [design]", names)
	}
}

// TestArchetypeStore_LoadLayer pins the layer-reporting Load builds on
// (ethos-e05k): a caller that needs to tell an operator WHICH file to fix —
// `ethos doctor`'s require_delegated_worker check, specifically — needs to
// know whether repo-local or global resolved, not just what resolved.
func TestArchetypeStore_LoadLayer(t *testing.T) {
	repo := t.TempDir()
	global := t.TempDir()
	writeArchetypeFile(t, repo, "implement", implementYAML)
	writeArchetypeFile(t, global, "implement", implementYAML)
	writeArchetypeFile(t, global, "design", designYAML)
	s := NewArchetypeStore(repo, global)

	t.Run("repo-local shadows global and is reported as repo-local", func(t *testing.T) {
		a, layer, err := s.LoadLayer("implement")
		if err != nil {
			t.Fatalf("LoadLayer: %v", err)
		}
		if layer != "repo-local" {
			t.Errorf("layer = %q, want %q", layer, "repo-local")
		}
		if a.Name != "implement" {
			t.Errorf("Name = %q, want %q", a.Name, "implement")
		}
	})

	t.Run("global-only archetype is reported as global", func(t *testing.T) {
		a, layer, err := s.LoadLayer("design")
		if err != nil {
			t.Fatalf("LoadLayer: %v", err)
		}
		if layer != "global" {
			t.Errorf("layer = %q, want %q", layer, "global")
		}
		if a.Name != "design" {
			t.Errorf("Name = %q, want %q", a.Name, "design")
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
		a, err := s.Load("implement")
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if a.Name != "implement" {
			t.Errorf("Name = %q, want %q", a.Name, "implement")
		}
	})
}

// An archetype file named Report.yaml loaded before the name check existed.
func TestArchetypeStore_LoadsFileNamesThatAreNotSlugs(t *testing.T) {
	global := t.TempDir()
	writeArchetypeFile(t, global, "Report", reportYAMLForName)
	s := NewArchetypeStore("", global)

	a, err := s.Load("Report")
	if err != nil {
		t.Fatalf("Load(Report): %v", err)
	}
	if !a.AllowEmptyWriteSet {
		t.Errorf("Load(Report) did not read the file")
	}
	if !exists(t, s, "Report") {
		t.Error("Exists(Report) = false for a file that loads")
	}
}

const reportYAMLForName = `name: Report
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
	writeArchetypeFile(t, global, "Report", reportYAMLForName)
	writeArchetypeFile(t, global, ".hidden", reportYAMLForName)
	writeArchetypeFile(t, global, "implement", implementYAML)
	s := NewArchetypeStore("", global)

	names, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(names) != 2 {
		t.Fatalf("List() = %v, want Report and implement only", names)
	}
	for _, n := range names {
		if _, err := s.Load(n); err != nil {
			t.Errorf("listed %q does not load: %v", n, err)
		}
	}
}
