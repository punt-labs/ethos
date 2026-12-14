package vendor

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// handoffChecks is a check set with a handoff check, the only kind whose
// snapshot LoadForHandoff validates.
const handoffChecks = "name: portable\nchecks:\n  - name: full-gate\n    stage: handoff\n    files: all\n    adapter: make\n    target: check\n"

const validSnapshot = "checks:\n  full-gate:\n    profile: linux-worktree-v1\n    epoch: test\n    sources: {mode: worktree}\n"

// snapshotFixture is a fixture that vendors check set "portable" into a
// destination of its own, so the destination is not also a source layer.
func snapshotFixture(t *testing.T) (*fixture, string) {
	t.Helper()
	f := newFixture(t)
	f.src.Checks = "portable"
	f.writeGlobal(t, "identities/agent.yaml", "name: Agent\nhandle: agent\nkind: agent\n")
	return f, t.TempDir()
}

func (f *fixture) vendorTo(t *testing.T, dest string, prune bool) error {
	t.Helper()
	_, err := f.run(t, Options{Handles: []string{"agent"}, Dest: dest, Apply: true, Prune: prune})
	return err
}

// LoadForHandoff reads the snapshot from the layer that holds the check set, so
// vendor must too: a snapshot in another layer is not the set's snapshot.
func TestVendorSnapshotComesFromTheSetsLayer(t *testing.T) {
	f, dest := snapshotFixture(t)
	writeCheckFixture(t, f.repo, "checks/portable.yaml", handoffChecks)
	f.writeGlobal(t, "checks/snapshots/portable.yaml", validSnapshot)

	require.NoError(t, f.vendorTo(t, dest, false))
	require.FileExists(t, filepath.Join(dest, "checks/portable.yaml"))
	require.NoFileExists(t, filepath.Join(dest, "checks/snapshots/portable.yaml"))
}

// The set is in the repo layer with no snapshot; the global layer has the same
// set and a snapshot. The repo layer wins for the set, so no snapshot is written.
func TestVendorSnapshotIgnoredWhenAnotherLayerHasTheSameSet(t *testing.T) {
	f, dest := snapshotFixture(t)
	writeCheckFixture(t, f.repo, "checks/portable.yaml", handoffChecks)
	f.writeGlobal(t, "checks/portable.yaml", handoffChecks)
	f.writeGlobal(t, "checks/snapshots/portable.yaml", validSnapshot)

	require.NoError(t, f.vendorTo(t, dest, false))
	require.FileExists(t, filepath.Join(dest, "checks/portable.yaml"))
	require.NoFileExists(t, filepath.Join(dest, "checks/snapshots/portable.yaml"))
}

// The project check set is looked up in ProjectChecksRoots, not Roots, and its
// snapshot beside it: the repo layer holds a copy of the set without one.
func TestVendorProjectCheckSnapshotComesFromProjectRoots(t *testing.T) {
	f, dest := snapshotFixture(t)
	project := t.TempDir()
	f.src.ProjectChecksRoots = []string{project}
	writeCheckFixture(t, f.repo, "checks/portable.yaml", handoffChecks)
	writeCheckFixture(t, project, "checks/portable.yaml", handoffChecks)
	writeCheckFixture(t, project, "checks/snapshots/portable.yaml", validSnapshot)

	require.NoError(t, f.vendorTo(t, dest, false))
	require.FileExists(t, filepath.Join(dest, "checks/snapshots/portable.yaml"))
}

// A snapshot the source deleted is pruned from the destination like any other
// managed file whose source is gone.
func TestVendorPrunesASnapshotTheSourceDeleted(t *testing.T) {
	f, dest := snapshotFixture(t)
	f.writeGlobal(t, "checks/portable.yaml", handoffChecks)
	f.writeGlobal(t, "checks/snapshots/portable.yaml", validSnapshot)
	require.NoError(t, f.vendorTo(t, dest, true))
	require.FileExists(t, filepath.Join(dest, "checks/snapshots/portable.yaml"))

	require.NoError(t, os.Remove(filepath.Join(f.global, "checks/snapshots/portable.yaml")))
	require.NoError(t, f.vendorTo(t, dest, true))
	require.NoFileExists(t, filepath.Join(dest, "checks/snapshots/portable.yaml"))
}

// Only a missing file means "no snapshot". A directory, a link, or a link in
// the path is an error that names the path.
func TestVendorSnapshotErrorsAreNotAbsence(t *testing.T) {
	outside := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(outside, "portable.yaml"), []byte(validSnapshot), 0o644))
	cases := map[string]func(t *testing.T, f *fixture){
		"directory": func(t *testing.T, f *fixture) {
			require.NoError(t, os.MkdirAll(filepath.Join(f.global, "checks/snapshots/portable.yaml"), 0o755))
		},
		"symlink file": func(t *testing.T, f *fixture) {
			require.NoError(t, os.MkdirAll(filepath.Join(f.global, "checks/snapshots"), 0o755))
			require.NoError(t, os.Symlink(filepath.Join(outside, "portable.yaml"), filepath.Join(f.global, "checks/snapshots/portable.yaml")))
		},
		"symlink directory": func(t *testing.T, f *fixture) {
			require.NoError(t, os.Symlink(outside, filepath.Join(f.global, "checks/snapshots")))
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			f, dest := snapshotFixture(t)
			f.writeGlobal(t, "checks/portable.yaml", handoffChecks)
			setup(t, f)
			err := f.vendorTo(t, dest, false)
			require.Error(t, err)
			require.Contains(t, err.Error(), filepath.Join(f.global, "checks/snapshots"))
		})
	}
}

// A vendored snapshot that LoadForHandoff rejects fails the run, and nothing is
// written.
func TestVendorRejectsAnInvalidSnapshot(t *testing.T) {
	f, dest := snapshotFixture(t)
	f.writeGlobal(t, "checks/portable.yaml", handoffChecks)
	f.writeGlobal(t, "checks/snapshots/portable.yaml", "checks: {full-gate: {unknown: true}}\n")

	err := f.vendorTo(t, dest, false)
	require.Error(t, err)
	require.Contains(t, err.Error(), "invalid snapshot sidecar")
	require.Contains(t, err.Error(), "checks/snapshots/portable.yaml")
	require.NoFileExists(t, filepath.Join(dest, "checks/portable.yaml"))
}

// A sidecar for a set with no handoff check attaches to nothing and is still
// refused: shipping it would ship a file the loader rejects.
func TestVendorRejectsASidecarThatAttachesToNoCheck(t *testing.T) {
	f, dest := snapshotFixture(t)
	f.writeGlobal(t, "checks/portable.yaml", portableChecks)
	f.writeGlobal(t, "checks/snapshots/portable.yaml", "checks:\n  format:\n    profile: linux-worktree-v1\n    epoch: test\n    sources: {mode: worktree}\n")

	err := f.vendorTo(t, dest, false)
	require.Error(t, err)
	require.Contains(t, err.Error(), "invalid snapshot sidecar")
	require.NoFileExists(t, filepath.Join(dest, "checks/portable.yaml"))
}

// A dry run reports what --apply would refuse.
func TestVendorDryRunChecksTheSnapshotDestination(t *testing.T) {
	f, dest := snapshotFixture(t)
	f.writeGlobal(t, "checks/portable.yaml", handoffChecks)
	f.writeGlobal(t, "checks/snapshots/portable.yaml", validSnapshot)
	require.NoError(t, os.MkdirAll(filepath.Join(dest, "checks"), 0o755))
	require.NoError(t, os.Symlink(t.TempDir(), filepath.Join(dest, "checks/snapshots")))

	_, err := f.run(t, Options{Handles: []string{"agent"}, Dest: dest})
	require.Error(t, err)
	require.Contains(t, err.Error(), filepath.Join(dest, "checks/snapshots"))
}

// The completeness check that doctor runs loads each vendored set's sidecar, so
// a corrupt snapshot in a repo-only checkout is reported.
func TestVerifyRejectsACorruptVendoredSnapshot(t *testing.T) {
	f, dest := snapshotFixture(t)
	f.writeGlobal(t, "identities/agent.yaml", "name: Agent\nhandle: agent\nkind: agent\nchecks: portable\n")
	f.writeGlobal(t, "checks/portable.yaml", handoffChecks)
	f.writeGlobal(t, "checks/snapshots/portable.yaml", validSnapshot)
	require.NoError(t, f.vendorTo(t, dest, false))
	require.NoError(t, Verify(dest))

	require.NoError(t, os.WriteFile(filepath.Join(dest, "checks/snapshots/portable.yaml"), []byte("checks: {full-gate: {unknown: true}}\n"), 0o644))
	err := Verify(dest)
	require.Error(t, err)
	require.Contains(t, err.Error(), "invalid snapshot sidecar")
}

// The destination's path is checked as the source's is: a link in it could
// send the write outside the destination.
func TestVendorRefusesALinkInTheSnapshotDestination(t *testing.T) {
	f, dest := snapshotFixture(t)
	f.writeGlobal(t, "checks/portable.yaml", handoffChecks)
	f.writeGlobal(t, "checks/snapshots/portable.yaml", validSnapshot)
	outside := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dest, "checks"), 0o755))
	require.NoError(t, os.Symlink(outside, filepath.Join(dest, "checks/snapshots")))

	err := f.vendorTo(t, dest, false)
	require.Error(t, err)
	require.Contains(t, err.Error(), filepath.Join(dest, "checks/snapshots"))
	require.NoFileExists(t, filepath.Join(outside, "portable.yaml"))
}
