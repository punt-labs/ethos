package vendor

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// An identity references the set through the canonical layers while the
// checkout supplies the project set of the same slug. Equal YAML is not enough:
// the snapshot is part of what is exported, so a different or one-sided
// snapshot would give the two references different handoff proofs.
func TestVendorSameSlugSnapshotConflict(t *testing.T) {
	other := "checks:\n  full-gate:\n    profile: linux-worktree-v1\n    epoch: other\n    sources: {mode: worktree}\n"
	cases := []struct {
		name              string
		project, canon    string
		wantConflictError bool
	}{
		{"same snapshot", validSnapshot, validSnapshot, false},
		{"neither", "", "", false},
		{"differ", validSnapshot, other, true},
		{"project only", validSnapshot, "", true},
		{"canonical only", "", validSnapshot, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f, dest := snapshotFixture(t)
			f.writeGlobal(t, "identities/agent.yaml", "name: Agent\nhandle: agent\nkind: agent\nchecks: portable\n")
			project := t.TempDir()
			f.src.ProjectChecksRoots = []string{project}
			f.writeGlobal(t, "checks/portable.yaml", handoffChecks)
			writeCheckFixture(t, project, "checks/portable.yaml", handoffChecks)
			if c.canon != "" {
				f.writeGlobal(t, "checks/snapshots/portable.yaml", c.canon)
			}
			if c.project != "" {
				writeCheckFixture(t, project, "checks/snapshots/portable.yaml", c.project)
			}

			err := f.vendorTo(t, dest, false)
			if !c.wantConflictError {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			require.Contains(t, err.Error(), "conflicting")
			require.NoFileExists(t, filepath.Join(dest, "checks/portable.yaml"))
			require.NoFileExists(t, filepath.Join(dest, "identities/agent.yaml"))
		})
	}
}
