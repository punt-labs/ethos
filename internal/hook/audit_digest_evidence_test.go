package hook

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/audit"
	"github.com/punt-labs/ethos/v4/internal/layout"
)

// TestMissionDigestsReadOnlyTheStreamsOwnSession: a mission directory holds the
// chunks of every session that worked the mission. A row of session sa that
// shares a timestamp with a different row of session sb does not conflict: the
// streams are different, as the normal reader's session filter has it.
func TestMissionDigestsReadOnlyTheStreamsOwnSession(t *testing.T) {
	root := t.TempDir()
	gitOK(t, root, "init", "-q", "-b", "main")
	p := hookPolicy(t, root, root, layout.RecordFull)
	const mission = "m-2026-01-01-001"
	a := audit.Stream{Namespace: audit.MissionNS, Mission: mission, Session: "sa"}
	b := audit.Stream{Namespace: audit.MissionNS, Mission: mission, Session: "sb"}
	dir, err := audit.ArchiveDir(p, b, "2026-11-04")
	require.NoError(t, err)
	require.NoError(t, audit.WriteLocalAtomic(p, filepath.Join(dir, audit.MissionChunkFile("sb", 100, 100)), []byte(toolRow(100, "Write"))))

	d, err := readDigests(p, a)
	require.NoError(t, err)

	_, digest, ok := rowTSDigest([]byte(strings.TrimSpace(toolRow(100, "Read"))))
	require.True(t, ok)
	assert.False(t, d.disagrees(100, digest), "a row of another session is not this stream's row")

	d, err = readDigests(p, b)
	require.NoError(t, err)
	assert.True(t, d.disagrees(100, digest), "premise: session sb's own chunk is read")
}

// TestUnstagedWorkTreeCopyIsNotArchiveEvidence: a clean staged row is judged
// against the stream's local archive and live log. A work-tree file with
// unstaged edits is neither, and the commit does not take it.
func TestUnstagedWorkTreeCopyIsNotArchiveEvidence(t *testing.T) {
	f := newBlockFixture(t)
	file, _ := f.publication(t, "2026-11-02", audit.SessionChunkFile(300, 300))
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o700))
	require.NoError(t, os.WriteFile(file, []byte(toolRow(300, "Write")), 0o600))

	d, err := readDigests(f.p, f.s)
	require.NoError(t, err)

	_, digest, ok := rowTSDigest([]byte(strings.TrimSpace(toolRow(300, "Read"))))
	require.True(t, ok)
	assert.False(t, d.disagrees(300, digest), "a work-tree file of the tracked tree holds no archived row")
	_, digest, _ = rowTSDigest([]byte(strings.TrimSpace(toolRow(100, "Write"))))
	assert.True(t, d.disagrees(100, digest), "premise: the local archive is read")
}

// TestUnterminatedLiveTailIsNotArchiveEvidence: the live log's last row, when it
// has no newline, is still being written; readers leave it in place and do not
// count it, so a clean staged row at its timestamp does not conflict.
func TestUnterminatedLiveTailIsNotArchiveEvidence(t *testing.T) {
	f := newBlockFixture(t)
	require.NoError(t, audit.ReplaceLocalFile(f.p, f.s.LivePath(f.p), []byte(strings.TrimSuffix(toolRow(200, "Read"), "\n"))))
	f.stageCopy(t, "2026-11-02", 200, toolRow(200, "Write"))

	_, err := f.seal()

	require.NoError(t, err)
}
