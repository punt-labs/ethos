//go:build !windows

package diagnostic

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// diagnose opens the process log and usage capture under the current
// environment, writes one line and one row, and closes both.
func diagnose(t *testing.T) {
	t.Helper()
	logger, closeLog, err := Open("cli")
	require.NoError(t, err)
	logger.Info("Invocation finished", "command", "version")
	u := NewUsage(logger, []Command{"version"}, nil)
	u.Invocation("cli", Invocation{Command: "version", Duration: time.Millisecond})
	u.Close()
	closeLog()
}

// A test run never writes logs or usage rows into a home outside the
// temporary directory: that home stands for the developer's real one.
func TestTestRunWritesNothingToAHomeOutsideTemp(t *testing.T) {
	tmp, home := t.TempDir(), t.TempDir()
	t.Setenv("TMPDIR", tmp)
	t.Setenv("HOME", home)
	t.Setenv("ETHOS_TELEMETRY", "on")
	t.Setenv("PUNT_TELEMETRY", "on")
	diagnose(t)
	_, err := os.Stat(filepath.Join(home, ".punt-labs"))
	require.True(t, os.IsNotExist(err), "a test run wrote diagnostics into a home outside the temp dir: %v", err)
}

// A test that gives the process a home inside the temporary directory still
// gets its logs and usage rows there, so diagnostics stay testable.
func TestTestRunWritesToAHomeInsideTemp(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	require.NoError(t, os.Mkdir(home, 0o700))
	t.Setenv("TMPDIR", tmp)
	t.Setenv("HOME", home)
	t.Setenv("ETHOS_TELEMETRY", "on")
	t.Setenv("PUNT_TELEMETRY", "on")
	diagnose(t)
	require.FileExists(t, filepath.Join(home, ".punt-labs", "ethos", "telemetry.db"))
	logs, err := filepath.Glob(filepath.Join(home, ".punt-labs", "ethos", "logs", "*"))
	require.NoError(t, err)
	require.NotEmpty(t, logs)
}

// A child process started from a test inherits the marker, so it applies the
// same rule even though it is not a test binary.
func TestTestRunMarksItsEnvironment(t *testing.T) {
	require.Equal(t, "1", os.Getenv(UnderTestEnv))
}

// A test's temp dir is never part of an enclosing checkout, even when TMPDIR
// is inside one (the repo's .envrc puts it in .tmp/): git, and every ethos a
// test starts, stop looking for a repository at the temp dir (PL-2233).
func TestTestRunStopsRepositoryDiscoveryAtTheTempDir(t *testing.T) {
	dir := t.TempDir()
	out, err := exec.Command("git", "-C", dir, "rev-parse", "--show-toplevel").CombinedOutput()
	require.Error(t, err, "a test temp dir resolved to the repository %s", out)
}

// A child that is not a test binary is marked only by ETHOS_UNDER_TEST=1; any
// other value leaves a real session's diagnostics on.
func TestOnlyTheMarkerOneMarksAChild(t *testing.T) {
	require.True(t, markedTest(false, "1"))
	for _, value := range []string{"", "0", "false", "yes", " 1"} {
		require.False(t, markedTest(false, value), "%q", value)
	}
	require.True(t, markedTest(true, ""), "a test binary is always under test")
}
