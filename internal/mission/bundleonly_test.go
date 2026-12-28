package mission_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/punt-labs/ethos/v4/internal/testhelpers"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A repo-only repository may hold its team in a bundle and have no
// .punt-labs/ethos folder. The machine store answers for nothing there.
func TestBundleOnlyRepoOnlyRepoDoesNotReadTheMachineStore(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "ethos")
	out, err := exec.Command("go", testhelpers.CoverBuild("-o", bin, "../../cmd/ethos")...).CombinedOutput()
	require.NoError(t, err, "%s", out)

	repo, home := t.TempDir(), t.TempDir()
	out, err = exec.Command("git", "-C", repo, "init", "-q").CombinedOutput()
	require.NoError(t, err, "%s", out)
	write := func(path, body string) {
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	}
	write(filepath.Join(repo, ".punt-labs", "ethos.yaml"), "resolution: repo-only\nactive_bundle: ops\n")
	bundle := filepath.Join(repo, ".punt-labs", "ethos-bundles", "ops")
	write(filepath.Join(bundle, "bundle.yaml"), "name: ops\nversion: 1\n")
	write(filepath.Join(bundle, "pipelines", "typed.yaml"),
		"name: typed\nstages:\n  - name: one\n    archetype: machine-type\n    write_set: [a.go]\n    success_criteria: [done]\n    budget: {rounds: 1}\n")
	for _, handle := range []string{"claude", "bwk", "rsc"} {
		write(filepath.Join(bundle, "identities", handle+".yaml"),
			"name: "+handle+"\nhandle: "+handle+"\nkind: agent\n")
	}
	machine := filepath.Join(home, ".punt-labs", "ethos")
	write(filepath.Join(machine, "pipelines", "machine-only.yaml"),
		"name: machine-only\nstages:\n  - name: one\n    archetype: implement\n")
	write(filepath.Join(machine, "archetypes", "machine-type.yaml"), "name: machine-type\n")

	run := func(args ...string) (string, error) {
		cmd := exec.Command(bin, args...)
		cmd.Dir = repo
		cmd.Env = testhelpers.CoverEnv(append(os.Environ(), "HOME="+home, "USERPROFILE="+home, "ETHOS_REPO_ROOT="))
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	listed, err := run("mission", "pipeline", "list")
	require.NoError(t, err, listed)
	assert.Contains(t, listed, "typed", "the bundle's template is listed")
	assert.NotContains(t, listed, "machine-only", "a machine template is listed")

	started, err := run("mission", "pipeline", "instantiate", "typed",
		"--leader", "claude", "--worker", "bwk", "--evaluator", "rsc", "--dry-run")
	assert.Error(t, err, "a machine mission type is accepted: %s", started)
	assert.Contains(t, started, "machine-type")
}
