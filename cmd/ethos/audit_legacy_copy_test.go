//go:build linux || darwin

package main

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/audit"
)

// TestCommitSucceedsWithAFlaggedFrozenLegacyLog: a frozen legacy audit.jsonl or
// log.jsonl in the publication tree that the guard flags is a work-tree file,
// whether untracked (after the blocked-commit advice) or already in HEAD. It is
// not ours to rewrite and must not refuse every commit.
func TestCommitSucceedsWithAFlaggedFrozenLegacyLog(t *testing.T) {
	session := `{"ts":"` + audit.FormatLineTS(1000) + `","session":"sessy","tool":"Grep","tool_input":{"pattern":"mail ` + withheldAddr + `"},"record":"full"}`
	mission := missionRow(1000, "S1", "mail "+withheldAddr)
	cases := []struct {
		name, rel, row string
		inHEAD         bool
	}{
		{"session untracked", "sessions/2026-12-14-sessy/audit.jsonl", session, false},
		{"mission untracked", "missions/" + stateMission + "/log.jsonl", mission, false},
		{"session in HEAD", "sessions/2026-12-14-sessy/audit.jsonl", session, true},
		{"mission in HEAD", "missions/" + stateMission + "/log.jsonl", mission, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p, root := stateRepo(t)
			writeFile(t, filepath.Join(root, "base.txt"), "base\n")
			commitPlain(t, root, "base.txt")
			path := filepath.Join(p.CheckoutRecordRoot(), filepath.FromSlash(tc.rel))
			writeFile(t, path, tc.row+"\n")
			if tc.inHEAD {
				rel := filepath.ToSlash(relTo(t, root, path))
				gitIn(t, root, "add", "-f", "--", rel)
				gitIn(t, root, "commit", "-q", "-m", "legacy log")
			}
			out, err := hookCommit(t, root)
			require.NoError(t, err, "the commit succeeds: %s", out)
			out, err = hookCommit(t, root)
			require.NoError(t, err, "and so does the next: %s", out)
		})
	}
}
