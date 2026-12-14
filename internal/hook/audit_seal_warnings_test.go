package hook

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/audit"
	"github.com/punt-labs/ethos/v4/internal/layout"
)

// TestDamagedWithheldRecordIsInTheSealResult: callers other than the CLI (the MCP
// mission tools) never see stderr, so a damaged withheld-row record must reach
// them in SealResult.Warnings, and so Notice, not only a diagnostic stream.
func TestDamagedWithheldRecordIsInTheSealResult(t *testing.T) {
	f := newBlockFixture(t)
	require.NoError(t, audit.WriteLocalAtomic(f.p, filepath.Join(f.archiveDir, audit.SessionChunkFile(50, 50)), []byte(addressRow(50))))
	opts := SealOptions{StartDate: func(string) string { return "2026-11-04" }}
	res, err := SealRepoWithPolicy(f.p, f.now, opts)
	require.NoError(t, err)
	require.NoError(t, res.Acknowledge())
	records, err := filepath.Glob(filepath.Join(f.p.LocalRoot(), "cursors", "withheld-*.json"))
	require.NoError(t, err)
	require.Len(t, records, 1)
	require.NoError(t, os.WriteFile(records[0], []byte("{not json"), 0o600))

	res, err = SealRepoWithPolicy(f.p, f.now, opts)

	require.NoError(t, err)
	assert.Contains(t, res.Notice(), records[0], "the warning names the damaged record")
}

// TestRowsOnlyInAWorkTreeCopyAreReportedOnce: a flagged row in an unpublished
// work-tree copy is not archived and not published, so it exists in that file
// alone. The seal says so once, naming the file, and stays quiet afterwards.
func TestRowsOnlyInAWorkTreeCopyAreReportedOnce(t *testing.T) {
	f := newBlockFixture(t)
	file, _ := f.publication(t, "2026-11-04", audit.SessionChunkFile(300, 300))
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o700))
	require.NoError(t, os.WriteFile(file, []byte(addressRow(300)), 0o600))

	res, err := f.seal()
	require.NoError(t, err)

	n := res.Notice()
	assert.Contains(t, n, "not archived", "the row is in no archive")
	assert.Contains(t, n, file, "the notice names the file that holds it")
	require.NoError(t, res.Acknowledge())

	res, err = f.seal()
	require.NoError(t, err)
	assert.NotContains(t, res.Notice(), "not archived", "reported once")
}

// TestNoticeEscapesControlCharactersInPaths: a path put into a notice may carry
// terminal escapes or newlines (the checkout directory is the user's to name), and
// every consumer of the result, the MCP tool included, must get it escaped.
func TestNoticeEscapesControlCharactersInPaths(t *testing.T) {
	root := filepath.Join(t.TempDir(), "w\x1b[31mred\nline")
	require.NoError(t, os.MkdirAll(root, 0o700))
	gitOK(t, root, "init", "-q", "-b", "main")
	f := blockFixture{root: root, p: hookPolicy(t, root, root, layout.RecordFull), s: audit.Stream{Namespace: audit.SessionNS, Session: "s"}, now: time.Date(2026, 11, 4, 0, 0, 0, 0, time.UTC)}
	file, _ := f.publication(t, "2026-11-04", audit.SessionChunkFile(300, 300))
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o700))
	require.NoError(t, os.WriteFile(file, []byte(addressRow(300)), 0o600))

	res, err := f.seal()
	require.NoError(t, err)
	res.warn("path " + file)

	n := res.Notice()
	require.Contains(t, n, "not archived")
	assert.NotContains(t, n, "\x1b", "no raw escape reaches the terminal")
	assert.Equal(t, 0, strings.Count(strings.ReplaceAll(n, "\n", "\x00"), "\x00line"), "the name's newline does not start a line")
	for _, l := range strings.Split(strings.TrimSpace(n), "\n") {
		assert.True(t, strings.HasPrefix(l, "ethos: audit seal: "), "every line is the seal's own: %q", l)
	}
}

// TestRowsOnlyInAFrozenLegacyWorkTreeLogAreReportedOnce: a flagged row of a
// frozen legacy audit.jsonl in the publication tree is not carried into the
// private archive either. The seal says it exists only in that file, once.
func TestRowsOnlyInAFrozenLegacyWorkTreeLogAreReportedOnce(t *testing.T) {
	f := newBlockFixture(t)
	file := filepath.Join(f.p.CheckoutRecordRoot(), "sessions", "2026-11-04-s", "audit.jsonl")
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o700))
	require.NoError(t, os.WriteFile(file, []byte(addressRow(300)), 0o600))

	res, err := f.seal()
	require.NoError(t, err)

	n := res.Notice()
	assert.Contains(t, n, "not archived")
	assert.Contains(t, n, "exist only in the work-tree copy "+file)
	require.NoError(t, res.Acknowledge())

	res, err = f.seal()
	require.NoError(t, err)
	assert.NotContains(t, res.Notice(), "not archived", "reported once")
}

// TestUnarchivedRowsAtOneTimestampAreCountedAndAcknowledgedApart: a frozen legacy
// log can hold different rows at one timestamp. Each is its own row: the count is
// 2, and acknowledging the report hides neither's later change.
func TestUnarchivedRowsAtOneTimestampAreCountedAndAcknowledgedApart(t *testing.T) {
	f := newBlockFixture(t)
	file := filepath.Join(f.p.CheckoutRecordRoot(), "sessions", "2026-11-04-s", "audit.jsonl")
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o700))
	other := strings.Replace(addressRow(300), "alice@example.com", "bob@example.com", 1)
	require.NoError(t, os.WriteFile(file, []byte(addressRow(300)+other), 0o600))

	res, err := f.seal()
	require.NoError(t, err)
	assert.Contains(t, res.Notice(), "2 audit row(s) were not archived")
	require.NoError(t, res.Acknowledge())

	third := strings.Replace(addressRow(300), "alice@example.com", "carol@example.com", 1)
	require.NoError(t, os.WriteFile(file, []byte(addressRow(300)+other+third), 0o600))
	res, err = f.seal()
	require.NoError(t, err)
	assert.Contains(t, res.Notice(), "1 audit row(s) were not archived", "only the new row at that timestamp is reported")
}

// TestFlaggedLegacyRowsHEADHoldsAreHistoryNotWorkTreeOnly: a frozen legacy row
// that a commit already holds is in history, and the seal says so as it does for
// a published chunk, not that it exists in the work tree alone.
func TestFlaggedLegacyRowsHEADHoldsAreHistoryNotWorkTreeOnly(t *testing.T) {
	f := newBlockFixture(t)
	file := filepath.Join(f.p.CheckoutRecordRoot(), "sessions", "2026-11-04-s", "audit.jsonl")
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o700))
	require.NoError(t, os.WriteFile(file, []byte(addressRow(300)), 0o600))
	rel, err := filepath.Rel(f.root, file)
	require.NoError(t, err)
	gitOK(t, f.root, "add", "-f", "--", filepath.ToSlash(rel))
	gitOK(t, f.root, "-c", "user.name=t", "-c", "user.email=t@example.org", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "legacy log")

	res, err := f.seal()
	require.NoError(t, err)

	n := res.Notice()
	assert.Contains(t, n, "published before the current guard")
	assert.NotContains(t, n, "not archived")
}
