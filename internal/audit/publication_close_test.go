package audit

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestIndexTxCloseAfterAFailedStartLeavesAForeignLock: start releases its own
// lock when it fails, and Close, which a deferred call runs again, must not
// remove the lock another process took in between.
func TestIndexTxCloseAfterAFailedStartLeavesAForeignLock(t *testing.T) {
	p, _, index := publicationFixture(t)
	require.NoError(t, os.WriteFile(index, nil, 0o600))
	tx := BeginIndexTx(p)
	_, err := tx.Env()
	require.ErrorContains(t, err, "empty or corrupt")
	require.NoError(t, os.WriteFile(index+".lock", []byte("foreign lock"), 0o600))

	tx.Close()

	lock, err := os.ReadFile(index + ".lock")
	require.NoError(t, err, "a lock that is not ours is left alone")
	require.Equal(t, "foreign lock", string(lock))
}
