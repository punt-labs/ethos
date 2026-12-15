//go:build linux || darwin

package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/audit"
)

// TestSealNeverRestagesAPathHEADHolds: the seal only adds paths absent from both
// the index and HEAD. A user who removes a committed chunk from the index
// (`git rm --cached`, work-tree file kept) finds it still removed after the next
// seal.
func TestSealNeverRestagesAPathHEADHolds(t *testing.T) {
	p, root := stateRepo(t)
	s := audit.Stream{Namespace: audit.SessionNS, Session: "fixture"}
	dir, err := audit.ArchiveDir(p, s, "2026-11-04")
	require.NoError(t, err)
	chunk := userRow(1000, "a.go", false) + "\n" + userRow(2000, "b.go", false) + "\n"
	require.NoError(t, audit.WriteLocalAtomic(p, filepath.Join(dir, audit.SessionChunkFile(1000, 2000)), []byte(chunk)))
	r, err := filepath.Rel(audit.ArchiveRoot(p), dir)
	require.NoError(t, err)
	rel := filepath.ToSlash(relTo(t, root, filepath.Join(p.CheckoutRecordRoot(), r, audit.SessionChunkFile(1000, 2000))))

	withheldCommit(t, root, "a.go")
	require.True(t, headHas(t, root, rel), "first seal publishes the chunk")

	gitIn(t, root, "rm", "--cached", "-q", "--", rel)
	require.Empty(t, strings.TrimSpace(gitIn(t, root, "ls-files", "-s", "--", rel)), "user removed it from the index")

	withheldCommit(t, root, "b.go")

	staged := strings.TrimSpace(gitIn(t, root, "ls-files", "-s", "--", rel))
	assert.Empty(t, staged, "the seal re-staged a path the user removed from the index")
}
