//go:build linux || darwin

package hook

import (
	"os/exec"
	"testing"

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

	list, err := run("mission", "pipeline", "list")
	require.NoError(t, err, list)
	t.Log(list)

	for _, name := range []string{
		"conceive", "groom", "shape", "prototype", "design", "spike",
		"iterate", "build", "diagnose", "document", "accept", "release",
	} {
		out, err := run("mission", "pipeline", "instantiate", name, "--dry-run",
			"--var", "feature=demo", "--var", "target=internal/demo/demo.go",
			"--leader", "claude", "--worker", "bwk", "--evaluator", "test-agent")
		assert.NoError(t, err, "%s: %s", name, out)
		t.Logf("%s:\n%s", name, out)
	}
}
