package hook

import (
	"context"
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/gitenv"
)

// adviceLines are the command lines a refusal prints: the indented ones.
func adviceLines(err error) []string {
	var lines []string
	for _, l := range strings.Split(err.Error(), "\n") {
		if strings.HasPrefix(l, "  ") {
			lines = append(lines, strings.TrimPrefix(l, "  "))
		}
	}
	return lines
}

// unstageCommands are the advice lines that do more than make a directory.
func unstageCommands(err error) []string {
	var cmds []string
	for _, l := range adviceLines(err) {
		if !strings.HasPrefix(l, "mkdir -p ") {
			cmds = append(cmds, l)
		}
	}
	return cmds
}

// runAdvice pastes each advice line into a shell at root, one after another,
// and returns the first failure.
func runAdvice(t *testing.T, root string, lines []string) error {
	t.Helper()
	for _, l := range lines {
		sh := exec.Command("sh", "-c", l)
		sh.Dir = root
		if out, err := sh.CombinedOutput(); err != nil {
			t.Logf("advice line failed: %s\n%s", l, out)
			return err
		}
	}
	return nil
}

// TestStagedAdviceKeepsANewerVersionStaged: the advice names the blob it
// scanned. If another version of the path is staged between the diagnostic and
// the paste, the unstage must not drop it: its bytes were never saved.
func TestStagedAdviceKeepsANewerVersionStaged(t *testing.T) {
	f := newBlockFixture(t)
	rel := f.stageIndexOnly(t, "elsewhere", addressRow(10))
	err := refuseDirtyStaged(context.Background(), f.p, gitenv.ActualIndexEnv)
	require.Error(t, err)
	f.stageIndexOnly(t, "elsewhere", toolRow(10, "Read")) // the newer version
	newer := gitOK(t, f.root, "ls-files", "-s", "--", ":(top,literal)"+rel)

	adviceErr := runAdvice(t, f.root, adviceLines(err))

	assert.Error(t, adviceErr, "the guard stops the chain on a blob it did not scan")
	assert.Equal(t, newer, gitOK(t, f.root, "ls-files", "-s", "--", ":(top,literal)"+rel), "the newer entry stays staged")
}

// TestStagedAdviceStillUnstagesTheScannedBlob: with nothing staged in between,
// the guarded advice unstages the path.
func TestStagedAdviceStillUnstagesTheScannedBlob(t *testing.T) {
	f := newBlockFixture(t)
	rel := f.stageIndexOnly(t, "elsewhere", addressRow(10))
	err := refuseDirtyStaged(context.Background(), f.p, gitenv.ActualIndexEnv)
	require.Error(t, err)

	require.NoError(t, runAdvice(t, f.root, adviceLines(err)))

	assert.Empty(t, gitOK(t, f.root, "ls-files", "-s", "--", ":(top,literal)"+rel))
}
