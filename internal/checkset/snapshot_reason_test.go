package checkset

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// A sidecar beside a set with no handoff check attaches to nothing, so no
// Check carries the invalid flag; the set records the rejection instead, or the
// sidecar would pass unnoticed.
func TestSnapshotSidecarOnASetWithNoHandoffCheckIsRecorded(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "checks")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "snapshots"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "project.yaml"),
		[]byte(`name: project
checks:
  - name: format
    stage: edit
    files: ['**']
    run: ['true']
`), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "snapshots", "project.yaml"),
		[]byte("checks:\n  format:\n    profile: linux-worktree-v1\n    epoch: test\n    sources: {mode: worktree}\n"), 0o600))

	set, err := NewLayeredStoreWithBundle(root, "", "", true).LoadForHandoff("project")
	require.NoError(t, err)
	require.Contains(t, set.InvalidSnapshotSidecarReason, filepath.Join(dir, "snapshots", "project.yaml"))
	require.Contains(t, set.InvalidSnapshotSidecarReason, "format")
}

// The rejection text can quote values from the sidecar; the message that reaches
// the agent is bounded and has its control characters escaped.
func TestInvalidSnapshotSidecarMessageIsBoundedAndEscaped(t *testing.T) {
	c := Check{InvalidSnapshotSidecarReason: "/repo/checks/snapshots/p.yaml: bad\n\x1b[31m" + strings.Repeat("y", 1000)}
	msg := c.InvalidSnapshotSidecarMessage()
	require.NotContains(t, msg, "\n")
	require.NotContains(t, msg, "\x1b")
	require.LessOrEqual(t, len(msg), 400)
	require.Contains(t, msg, "/repo/checks/snapshots/p.yaml")
}
