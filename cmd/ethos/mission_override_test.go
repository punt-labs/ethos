//go:build linux || darwin

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A mission created under a repository's or a bundle's own version of a
// shipped type is read back under that version. The override relaxes a rule
// of the built-in type, so reading with the built-in one refuses the mission.
func TestMissionUnderAnOverriddenTypeIsReadBack(t *testing.T) {
	const override = "name: review\nallow_empty_write_set: true\nbudget_default:\n  rounds: 1\n"
	const template = "name: ro\nstages:\n  - name: only\n    archetype: review\n" +
		"    success_criteria: [done]\n    budget: {rounds: 1}\n"

	tests := []struct {
		name  string
		files map[string]string
	}{
		{"repository override", map[string]string{
			".punt-labs/ethos/archetypes/review.yaml": override,
		}},
		{"bundle override", map[string]string{
			".punt-labs/ethos.yaml":                               "agent: test-agent\nactive_bundle: ops\n",
			".punt-labs/ethos-bundles/ops/bundle.yaml":            "name: ops\nversion: 1\n",
			".punt-labs/ethos-bundles/ops/archetypes/review.yaml": override,
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			se := setupCLISubprocessEnv(t)
			seedEvaluator(t, filepath.Join(se.home, ".punt-labs", "ethos"))
			tt.files[".punt-labs/ethos/pipelines/ro.yaml"] = template
			for rel, body := range tt.files {
				path := filepath.Join(se.repo, rel)
				require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
				require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
			}

			stdout, stderr, code := runCLI(t, se, "mission", "pipeline", "instantiate", "ro",
				"--leader", "claude", "--worker", "bwk", "--evaluator", "djb", "--json")
			require.Equal(t, 0, code, "instantiate: %s%s", stdout, stderr)
			var created struct {
				Missions []struct {
					ID string `json:"id"`
				} `json:"missions"`
			}
			require.NoError(t, json.Unmarshal([]byte(stdout), &created))
			require.Len(t, created.Missions, 1)
			id := created.Missions[0].ID

			stdout, stderr, code = runCLI(t, se, "mission", "show", id)
			assert.Equal(t, 0, code, "show: %s%s", stdout, stderr)
			stdout, stderr, code = runCLI(t, se, "mission", "list")
			assert.Equal(t, 0, code, "list: %s%s", stdout, stderr)
			assert.Contains(t, stdout, id, "list: %s", stderr)
		})
	}
}

// A mission whose type allows an empty write set is publishable, whether the
// type is built in or the repository's own version of one.
func TestMissionWithEmptyWriteSetIsPublished(t *testing.T) {
	tests := []struct {
		name     string
		typ      string
		bundle   bool
		override string
	}{
		{name: "built-in type", typ: "git"},
		{name: "repository override", typ: "review", override: "name: review\nallow_empty_write_set: true\nbudget_default:\n  rounds: 1\n"},
		{name: "bundle override", typ: "review", bundle: true, override: "name: review\nallow_empty_write_set: true\nbudget_default:\n  rounds: 1\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			se := setupCLISubprocessEnv(t)
			seedEvaluator(t, filepath.Join(se.home, ".punt-labs", "ethos"))
			write := func(rel, body string) {
				path := filepath.Join(se.repo, rel)
				require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
				require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
			}
			switch {
			case tt.bundle:
				write(".punt-labs/ethos.yaml", "agent: test-agent\nactive_bundle: ops\n")
				write(".punt-labs/ethos-bundles/ops/bundle.yaml", "name: ops\nversion: 1\n")
				write(".punt-labs/ethos-bundles/ops/archetypes/"+tt.typ+".yaml", tt.override)
			case tt.override != "":
				write(".punt-labs/ethos/archetypes/"+tt.typ+".yaml", tt.override)
			}
			publicationGitCLI(t, se, "config", "user.name", "Fixture")
			publicationGitCLI(t, se, "config", "user.email", "fixture@example.invalid")
			write("source.txt", "base\n")
			publicationGitCLI(t, se, "add", "source.txt")
			publicationGitCLI(t, se, "commit", "-m", "base")
			base := publicationGitCLI(t, se, "rev-parse", "HEAD")

			write("contract.yaml", "type: "+tt.typ+"\nleader: claude\nworker: bwk\ncontext: publish\n"+
				"evaluator:\n  handle: djb\nwrite_set: []\n"+
				"success_criteria:\n  - done\nbudget:\n  rounds: 1\n")
			stdout, stderr, code := runCLI(t, se, "mission", "create", "--file", "contract.yaml", "--json")
			require.Equal(t, 0, code, "create: %s%s", stdout, stderr)
			var created struct {
				ID string `json:"mission_id"`
			}
			require.NoError(t, json.Unmarshal([]byte(stdout), &created))
			require.NotEmpty(t, created.ID, "create: %s", stdout)

			write("result.yaml", "mission: "+created.ID+"\nround: 1\nauthor: bwk\n"+
				"verdict: pass\nconfidence: 1\nfiles_changed: []\n"+
				"evidence:\n  - name: check\n    status: pass\n")
			stdout, stderr, code = runCLI(t, se, "mission", "result", created.ID, "--file", "result.yaml")
			require.Equal(t, 0, code, "result: %s%s", stdout, stderr)
			stdout, stderr, code = runCLI(t, se, "mission", "close", created.ID)
			require.Equal(t, 0, code, "close: %s%s", stdout, stderr)

			stdout, stderr, code = runCLI(t, se, "mission", "publish", created.ID, "--base", base)
			require.Equal(t, 0, code, "publish: %s%s", stdout, stderr)
			assert.Contains(t, stdout, "Actual index installed: true")
		})
	}
}
