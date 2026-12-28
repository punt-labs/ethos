//go:build linux || darwin

package autorepair

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// underBundleOnlyType rewrites the contract of mission id as one that only
// the active bundle's version of the review type accepts: the built-in review
// type refuses an empty write set.
func underBundleOnlyType(t *testing.T, env Env, id string) {
	t.Helper()
	write := func(rel, body string) {
		path := filepath.Join(env.Roots.Store, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	}
	write(".punt-labs/ethos.yaml", "agent: test-agent\nactive_bundle: ops\n")
	write(".punt-labs/ethos-bundles/ops/bundle.yaml", "name: ops\nversion: 1\n")
	write(".punt-labs/ethos-bundles/ops/archetypes/review.yaml", "name: review\nallow_empty_write_set: true\n")

	path := filepath.Join(env.Policy.RecordRoot(), "missions", id, "contract.yaml")
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	body := string(data)
	require.Contains(t, body, "type: implement\n")
	require.Contains(t, body, "write_set:\n    - src/\n")
	body = strings.Replace(body, "type: implement\n", "type: review\n", 1)
	body = strings.Replace(body, "write_set:\n    - src/\n", "write_set: []\n", 1)
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
}

func TestRecordTreeTraceReadsABundleOnlyTypeOverride(t *testing.T) {
	env := corpusEnv(t, "v4.22.1")
	agg := importedAggregateFor(t, env)
	underBundleOnlyType(t, env, "m-2026-11-09-001")

	out := run5(t, env)
	assert.Empty(t, out.Residuals)
	assert.NoFileExists(t, agg)
}

func TestRoundDecisionsReadsABundleOnlyTypeOverride(t *testing.T) {
	env := corpusEnv(t, "v4.8.0")
	const id = "m-2026-11-09-001"
	underBundleOnlyType(t, env, id)

	out, err := runRoundDecisions(context.Background(), env)
	require.NoError(t, err)
	for _, r := range out.Residuals {
		assert.NotEqual(t, id, r.ID, "%+v", r)
	}
	data, err := os.ReadFile(filepath.Join(env.Policy.RecordRoot(), "missions", id, "contract.yaml"))
	require.NoError(t, err)
	assert.Contains(t, string(data), "round_decisions:")
}
