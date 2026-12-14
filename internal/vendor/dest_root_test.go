package vendor

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// An explicit destination that is itself a symlink would send every write, the
// snapshot included, to wherever the link points.
func TestVendorRefusesADestinationRootThatIsASymlink(t *testing.T) {
	f, _ := snapshotFixture(t)
	f.writeGlobal(t, "checks/portable.yaml", handoffChecks)
	f.writeGlobal(t, "checks/snapshots/portable.yaml", validSnapshot)
	outside := t.TempDir()
	link := filepath.Join(t.TempDir(), "dest")
	require.NoError(t, os.Symlink(outside, link))

	for _, apply := range []bool{false, true} {
		_, err := f.run(t, Options{Handles: []string{"agent"}, Dest: link, Apply: apply})
		require.Error(t, err)
		require.Contains(t, err.Error(), link)
	}
	require.NoFileExists(t, filepath.Join(outside, "checks/snapshots/portable.yaml"))
}

// For the default destination the checkout root is known: a link anywhere
// between it and the store root, such as a linked .punt-labs, is refused too.
func TestVendorRefusesALinkBetweenTheCheckoutAndTheDestination(t *testing.T) {
	f, _ := snapshotFixture(t)
	f.writeGlobal(t, "checks/portable.yaml", handoffChecks)
	f.writeGlobal(t, "checks/snapshots/portable.yaml", validSnapshot)
	checkout, outside := t.TempDir(), t.TempDir()
	require.NoError(t, os.Symlink(outside, filepath.Join(checkout, ".punt-labs")))
	dest := filepath.Join(checkout, ".punt-labs", "ethos")

	_, err := f.run(t, Options{Handles: []string{"agent"}, Dest: dest, DestBoundary: checkout, Apply: true})
	require.Error(t, err)
	require.Contains(t, err.Error(), filepath.Join(checkout, ".punt-labs"))
	require.NoFileExists(t, filepath.Join(outside, "ethos/checks/snapshots/portable.yaml"))
}
