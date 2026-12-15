package hook

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/audit"
	"github.com/punt-labs/ethos/v4/internal/layout"
)

// TestGuardChanges: every row the publication cannot vouch for is changed, so
// it is withheld and counted rather than failing the commit.
func TestGuardChanges(t *testing.T) {
	root := t.TempDir()
	p := hookPolicy(t, root, root, layout.RecordFull)
	guard := LiveLineGuard(p, audit.SessionNS)
	for _, tc := range []struct {
		name, row string
		want      bool
	}{
		{"clean", `{"ts":"2026-11-04T00:00:00.000001Z","session":"s","tool":"Edit","tool_input":{"file_path":"a.go"},"record":"full"}`, false},
		{"address in a pattern", `{"ts":"2026-11-04T00:00:00.000001Z","session":"s","tool":"Grep","tool_input":{"pattern":"mail alice@example.com"},"record":"full"}`, true},
		{"duplicate key has no canonical payload", `{"ts":"2026-11-04T00:00:00.000001Z","session":"s","tool":"Edit","tool":"Edit","tool_input":{"file_path":"a.go"},"record":"full"}`, true},
		{"not JSON", `not json`, true},
		{"string tool_input", `{"ts":"2026-11-04T00:00:00.000001Z","session":"s","tool":"Bash","tool_input":"ls","record":"full"}`, true},
		{"preview with an address", `{"ts":"2026-11-04T00:00:00.000001Z","session":"s","tool":"Bash","tool_input_preview":"git config user.email bob@x.com","record":"full"}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, guardChanges(guard, []byte(tc.row)))
		})
	}
}

// TestPendingWithheld_RecordsOnlyWhenAcknowledged: a caller that discards the
// result must not mark the rows as reported. The first caller that shows them
// acknowledges, and a later seal is quiet.
func TestPendingWithheld_RecordsOnlyWhenAcknowledged(t *testing.T) {
	root := t.TempDir()
	p := hookPolicy(t, root, root, layout.RecordFull)
	s := audit.Stream{Namespace: audit.SessionNS, Session: "s"}

	fresh, cursor, err := pendingWithheld(p, s, []int64{1, 2})
	require.NoError(t, err)
	assert.Equal(t, []int64{1, 2}, fresh)
	require.NotNil(t, cursor)

	fresh, _, err = pendingWithheld(p, s, []int64{1, 2})
	require.NoError(t, err)
	assert.Equal(t, []int64{1, 2}, fresh, "nothing was shown, so the rows are still unreported")

	res := SealResult{cursors: []withheldCursor{*cursor}}
	require.NoError(t, res.Acknowledge())
	fresh, cursor, err = pendingWithheld(p, s, []int64{1, 2, 3})
	require.NoError(t, err)
	assert.Equal(t, []int64{3}, fresh, "only the new row is reported after an acknowledged one")
	require.NotNil(t, cursor)
}

// TestPendingWithheld_NamesADamagedRecord: a damaged record is reset, and the
// reset is not silent.
func TestPendingWithheld_NamesADamagedRecord(t *testing.T) {
	root := t.TempDir()
	p := hookPolicy(t, root, root, layout.RecordFull)
	s := audit.Stream{Namespace: audit.SessionNS, Session: "s"}
	_, cursor, err := pendingWithheld(p, s, []int64{1})
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Dir(cursor.path), 0o700))
	require.NoError(t, os.WriteFile(cursor.path, []byte("{not json"), 0o600))

	var warnings []string

	fresh, _, err := pendingReported(p, s, "withheld", []int64{1}, func(w string) { warnings = append(warnings, w) })
	require.NoError(t, err)
	assert.Equal(t, []int64{1}, fresh)
	assert.Contains(t, strings.Join(warnings, "\n"), cursor.path)
}

// TestSealResultNotice names every kind of row the seal reports.
func TestSealResultNotice(t *testing.T) {
	res := SealResult{
		Withheld:        1,
		WithheldRows:    []WithheldRow{{Stream: "session s", TS: 1000}},
		PublishedBefore: []WithheldRow{{Stream: "session s", TS: 2000}},
	}
	n := res.Notice()
	assert.Contains(t, n, "withheld 1 sealed audit row(s)")
	assert.Contains(t, n, "session s at "+audit.FormatLineTS(1000))
	assert.Contains(t, n, "published before the current guard")
	assert.Contains(t, n, "session s at "+audit.FormatLineTS(2000))
	assert.Empty(t, SealResult{}.Notice())
}

// TestSealFailureShowsTheNoticeWithoutAcknowledging: when the seal fails, the
// commit is blocked, so the withheld rows are shown and stay unreported until a
// seal that succeeds shows them. The notice never says what the commit does,
// because mission close, abandon, correct and export print it too.
func TestSealFailureShowsTheNoticeWithoutAcknowledging(t *testing.T) {
	root := t.TempDir()
	p := hookPolicy(t, root, root, layout.RecordFull)
	s := audit.Stream{Namespace: audit.SessionNS, Session: "s"}
	_, cursor, err := pendingWithheld(p, s, []int64{1})
	require.NoError(t, err)
	res := SealResult{
		Withheld:     1,
		WithheldRows: []WithheldRow{{Stream: "session s", TS: 1}},
		cursors:      []withheldCursor{*cursor},
	}
	assert.NotContains(t, res.Notice(), "commit proceeds")

	var out bytes.Buffer
	require.NoError(t, res.ReportFailed(&out))

	assert.Contains(t, out.String(), "withheld 1 sealed audit row(s)")
	fresh, _, err := pendingWithheld(p, s, []int64{1})
	require.NoError(t, err)
	assert.Equal(t, []int64{1}, fresh, "a failed seal did not mark the row as reported")
}
