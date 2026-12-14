package hook

import (
	"context"
	"errors"
	"os/exec"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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
