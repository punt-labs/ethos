package hook

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/audit"
	"github.com/punt-labs/ethos/v4/internal/gitenv"
)

// TestRecordedDiffersReturnsAnIndexListingFailure: a failed `git ls-files` is
// never read as "the path does not differ". A git that exits with a status is an
// index it cannot read; a timeout or an interrupt stops the seal as it is.
func TestRecordedDiffersReturnsAnIndexListingFailure(t *testing.T) {
	exit := exec.Command("false").Run()
	var ee *exec.ExitError
	require.ErrorAs(t, exit, &ee)
	for _, tc := range []struct {
		name       string
		err        error
		unreadable bool
	}{
		{"exit status", exit, true},
		{"timeout", gitenv.ErrTimeout, false},
		{"interrupt", gitenv.ErrInterrupted, false},
		{"other failure", errors.New("fork failed"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			orig := gitRun
			gitRun = func(gitenv.Spec) ([]byte, error) { return nil, tc.err }
			defer func() { gitRun = orig }()

			differs, err := recordedDiffers(nil, t.TempDir(), "a/b.jsonl", []byte("x"))

			require.Error(t, err, "a failed listing is not 'does not differ'")
			assert.False(t, differs)
			var unreadable *indexUnreadable
			assert.Equal(t, tc.unreadable, errors.As(err, &unreadable))
			assert.ErrorIs(t, err, tc.err)
		})
	}
}

// TestScanReturnsAnIndexEnvFailureUnchanged: a failure to find the index (a busy
// lock, a rev-parse timeout) is not an index git cannot read, and the seal must
// not turn it into success.
func TestScanReturnsAnIndexEnvFailureUnchanged(t *testing.T) {
	f := newBlockFixture(t)
	busy := errors.Join(gitenv.ErrIndexBusy, errors.New("index.lock exists"))

	err := refuseDirtyStaged(context.Background(), f.p, func() ([]string, error) { return nil, busy })

	require.ErrorIs(t, err, gitenv.ErrIndexBusy)
	var unreadable *indexUnreadable
	assert.False(t, errors.As(err, &unreadable))
}

// TestRecordedDiffersJudgesTheModesTheScanDoes: the name check and the scan judge the same modes.
// A staged copy with the executable bit and exactly the bytes the seal would
// write is that copy, not a different entry; a symlink is different.
func TestRecordedDiffersJudgesTheModesTheScanDoes(t *testing.T) {
	f := newBlockFixture(t)
	data := []byte(toolRow(10, "Read"))
	name := ".punt-labs/ethos/sessions/2026-11-02-x/" + audit.SessionChunkFile(10, 10)
	path := filepath.Join(f.root, filepath.FromSlash(name))
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, data, 0o755))
	gitOK(t, f.root, "add", "-f", "--", name)
	require.Contains(t, gitOK(t, f.root, "ls-files", "-s", "--", name), "100755")
	env, err := gitenv.ActualIndexEnv()
	require.NoError(t, err)

	differs, err := recordedDiffers(env, f.root, name, data)

	require.NoError(t, err)
	assert.False(t, differs, "an executable copy with the same bytes is the same copy")
	assert.True(t, regularMode("100644") && regularMode("100755"))
	assert.False(t, regularMode("120000") || regularMode("160000"))
}
