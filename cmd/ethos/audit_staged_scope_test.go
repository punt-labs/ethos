//go:build linux || darwin

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/audit"
)

// TestStagedCopyScanCoversEveryAuditPath: a staged file under the sessions or
// missions audit roots that holds an address blocks the commit, whatever its
// name: the legacy mission log, a retired chunk, a path deeper than a chunk, and
// a near-miss of a chunk name. The file is committed by nothing.
func TestStagedCopyScanCoversEveryAuditPath(t *testing.T) {
	for _, tc := range []struct {
		name string
		rel  func() string // path under the record root
	}{
		{"legacy mission log", func() string { return filepath.Join("missions", stateMission, "log.jsonl") }},
		{"retired mission chunk", func() string {
			return filepath.Join("missions", stateMission, audit.MissionChunkFile("S1", 1000, 1000)+".corrupt")
		}},
		{"deeper than a chunk", func() string { return filepath.Join("missions", stateMission, "old", "log.jsonl") }},
		{"session retired chunk", func() string {
			return filepath.Join("sessions", "2026-11-04-fixture", audit.SessionChunkFile(1000, 1000)+".corrupt-abc")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, root := stateRepo(t)
			path := filepath.Join(p.CheckoutRecordRoot(), tc.rel())
			writeFile(t, path, missionRow(1000, "S1", "mail "+withheldAddr)+"\n")
			rel := filepath.ToSlash(relTo(t, root, path))
			gitIn(t, root, "add", "-f", "--", rel)
			require.NoError(t, os.Remove(path))

			out := requireBlocked(t, root, "a.go", "git rm --cached -f -- ':(top,literal)"+rel+"'")

			assert.True(t, strings.Contains(out, rel), "the advice names the path: %s", out)
		})
	}
}

// TestStagedNearMissAuditNameBlocks: a staged file that carries a chunk prefix
// but is no chunk name is not something the seal recognises, so it blocks with
// advice naming it, whatever it holds.
func TestStagedNearMissAuditNameBlocks(t *testing.T) {
	p, root := stateRepo(t)
	path := filepath.Join(p.CheckoutRecordRoot(), "missions", stateMission, "log-notachunk.jsonl")
	writeFile(t, path, "{}\n")
	rel := filepath.ToSlash(relTo(t, root, path))
	gitIn(t, root, "add", "-f", "--", rel)
	require.NoError(t, os.Remove(path)) // only the index holds it

	out := requireBlocked(t, root, "a.go", "git rm --cached -f -- ':(top,literal)"+rel+"'")

	assert.Contains(t, out, "named like an audit chunk but not one", "its own reason")
	assert.NotContains(t, out, "hold content the current redaction would change", "its content was never scanned")
}
