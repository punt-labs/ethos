//go:build linux || darwin

package hook

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/punt-labs/ethos/v4/internal/seed/sidecar"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Every template `ethos seed` writes passes the store's create checks, with a
// single file as its target, on a clean host.
func TestSubprocess_SeededPipelinesDryRun(t *testing.T) {
	require.NotEmpty(t, ethosBinary, "ethos binary was not built")
	se := setupSubprocessEnv(t)

	run := func(args ...string) (string, error) {
		cmd := exec.Command(ethosBinary, args...)
		cmd.Dir = se.repo
		cmd.Env = se.env
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	out, err := run("seed")
	require.NoError(t, err, out)

	list, err := run("pipeline", "list")
	require.NoError(t, err, list)
	t.Log(list)

	cases := []struct{ name, stages string }{
		{"conceive", "research prfaq critique decide revise land tracker"},
		{"groom", "enumerate assess decide tracker"},
		{"shape", "story decide tracker"},
		{"prototype", "prototype critique decide tracker"},
		{"design", "design critique decide revise land tracker"},
		{"spike", "question investigate tracker"},
		{"iterate", "close propose decide split tracker deliver accept"},
		{"build", "open implement review fix demo pr land"},
		{"diagnose", "open investigate implement review fix demo pr land"},
		{"document", "open write review fix pr land"},
		{"accept", "evidence decide tracker"},
		{"release", "scope notes decide release tracker"},
		{"monitor", "checks watch decide act tracker"},
	}
	entries, err := sidecar.Pipelines.ReadDir("pipelines")
	require.NoError(t, err)
	var shipped, covered []string
	for _, e := range entries {
		shipped = append(shipped, strings.TrimSuffix(e.Name(), ".yaml"))
	}
	for _, tc := range cases {
		covered = append(covered, tc.name)
	}
	assert.ElementsMatch(t, shipped, covered, "a shipped template is not dry-run here")

	for _, tc := range cases {
		name := tc.name
		out, err := run("pipeline", "start", name, "--dry-run",
			"--var", "feature=demo", "--var", "target=internal/demo/demo.go",
			"--var", "period=1h", "--var", "signals=error rate",
			"--leader", "claude", "--worker", "bwk", "--evaluator", "test-agent")
		assert.NoError(t, err, "%s: %s", name, out)
		t.Logf("%s:\n%s", name, out)
		var stages []string
		for _, line := range strings.Split(out, "\n") {
			if f := strings.Fields(line); len(f) > 1 && (strings.HasPrefix(f[1], "m-placeholder-") || f[1] == "(after") {
				stages = append(stages, f[0])
			}
		}
		assert.Equal(t, tc.stages, strings.Join(stages, " "), name)
	}
}
