//go:build linux || darwin

package autorepair

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/gitenv"
)

// A root .ethos/ folder is deleted by hand, never read, moved or repaired:
// the whole upgrade, every step, leaves each of its files byte-identical and
// in place.
func TestEnsureUnboundedLeavesRootEthosFolderAlone(t *testing.T) {
	env := corpusEnv(t, "v3.12.0")
	_, err := gitenv.Output(env.Roots.Store, "git", "add", "-A", "-f")
	require.NoError(t, err)
	_, err = gitenv.Output(env.Roots.Store, "git", "-c", "user.name=t", "-c", "user.email=t@x", "commit", "-q", "-m", "corpus")
	require.NoError(t, err)
	old := env.Roots.Store + "/.ethos"
	before := hashFiles(t, old)
	require.NotEmpty(t, before, "the v3.12.0 corpus holds a root .ethos/ folder")

	_, err = EnsureUnbounded(context.Background(), env.Roots, env.Global)
	require.NoError(t, err)

	assert.Equal(t, before, hashFiles(t, old), "every .ethos/ file is byte-identical and in place")
}
