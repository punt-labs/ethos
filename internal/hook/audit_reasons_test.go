package hook

import (
	"bytes"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/audit"
	"github.com/punt-labs/ethos/v4/internal/layout"
)

// TestNoticeNamesEachWithholdingReason: a row withheld because its payload
// cannot be read is reported with that cause, apart from the rows the guard
// would change and the rows whose name is taken.
func TestNoticeNamesEachWithholdingReason(t *testing.T) {
	res := SealResult{
		Withheld: 3,
		WithheldRows: []WithheldRow{
			{Stream: "session s", TS: 1},
			{Stream: "session s", TS: 2, Reason: withheldNameTaken},
			{Stream: "session s", TS: 3, Reason: "payload unreadable: audit payload has duplicate object keys"},
		},
	}

	n := res.Notice()

	assert.Contains(t, n, "payload unreadable: audit payload has duplicate object keys; they stay in the local archive (session s at "+audit.FormatLineTS(3)+")")
	assert.Contains(t, n, withheldNameTaken+"; they stay in the local archive (session s at "+audit.FormatLineTS(2)+")")
	assert.Contains(t, n, "content the current redaction would change; they stay in the local archive (session s at "+audit.FormatLineTS(1)+")")
}

// TestUnreadableRecordIsAWarningNotAFailure: a withheld-row record that cannot
// be read is a warning naming the record, every row is reported, and no cursor
// is kept, so the rows come again.
func TestUnreadableRecordIsAWarningNotAFailure(t *testing.T) {
	root := t.TempDir()
	p := hookPolicy(t, root, root, layout.RecordFull)
	s := audit.Stream{Namespace: audit.SessionNS, Session: "s"}
	_, cursor, err := pendingWithheld(p, s, []int64{1})
	require.NoError(t, err)
	// A directory where the record should be makes it unreadable.
	require.NoError(t, os.MkdirAll(cursor.path, 0o700))
	var diag bytes.Buffer
	old := sealDiag
	sealDiag = &diag
	t.Cleanup(func() { sealDiag = old })

	fresh, c := pendingOrWarn(p, s, "withheld", []int64{1, 2})

	assert.Equal(t, []int64{1, 2}, fresh)
	assert.Nil(t, c)
	assert.Contains(t, diag.String(), cursor.path)
}
