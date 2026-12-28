//go:build linux || darwin

package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A layered repository's machine store still holds the files an earlier
// ethos seeded there. They do not replace the ones the binary ships.
func TestMachineStoreDoesNotReplaceShippedNames(t *testing.T) {
	build := []string{"mission", "pipeline", "instantiate", "build",
		"--leader", "claude", "--worker", "bwk", "--evaluator", "djb",
		"--ticket", "PL-1", "--var", "feature=f", "--var", "target=a.go", "--dry-run"}

	t.Run("old seeded mission type", func(t *testing.T) {
		home := pipelineInProcessEnv(t)
		// review.yaml as ethos seeded it before the types changed: it
		// requires inputs.files, which the shipped templates do not give.
		seedArchetypeYAML(t, home, "review", "name: review\nbudget_default:\n  rounds: 1\n"+
			"required_fields:\n  - inputs.files\n")

		out, _, err := execPipelineHandler(t, build...)
		require.NoError(t, err, out)
	})

	t.Run("machine template with a shipped name", func(t *testing.T) {
		home := pipelineInProcessEnv(t)
		seedPipelineYAML(t, home, "build", "name: build\nstages:\n  - name: only\n    archetype: implement\n")

		out, _, err := execPipelineHandler(t, build...)
		require.NoError(t, err, out)
		assert.Contains(t, out, "land", "the shipped build template has a land stage")
	})

	t.Run("machine-only names still work", func(t *testing.T) {
		home := pipelineInProcessEnv(t)
		seedPipelineYAML(t, home, "mine", "name: mine\nstages:\n  - name: only\n    archetype: mine-type\n"+
			"    write_set: [a.go]\n    success_criteria: [done]\n    budget: {rounds: 1}\n")
		seedArchetypeYAML(t, home, "mine-type", "name: mine-type\n")

		out, _, err := execPipelineHandler(t, "mission", "pipeline", "instantiate", "mine",
			"--leader", "claude", "--worker", "bwk", "--evaluator", "djb", "--dry-run")
		require.NoError(t, err, out)
		assert.Contains(t, out, "mine-type")
	})

	t.Run("a bundle file changes a shipped type", func(t *testing.T) {
		pipelineInProcessEnv(t)
		write := func(path, body string) {
			require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
			require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
		}
		write(".punt-labs/ethos.yaml", "agent: claude\nactive_bundle: ops\n")
		write(".punt-labs/ethos-bundles/ops/bundle.yaml", "name: ops\nversion: 1\n")
		write(".punt-labs/ethos-bundles/ops/archetypes/review.yaml", "name: review\nbudget_default:\n  rounds: 1\nrequired_fields:\n  - inputs.files\n")

		out, _, err := execPipelineHandler(t, build...)
		require.Error(t, err, out)
		assert.Contains(t, err.Error(), "inputs.files")
	})
}
