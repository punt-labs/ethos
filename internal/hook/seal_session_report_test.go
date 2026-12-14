package hook

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/audit"
	"github.com/punt-labs/ethos/v4/internal/autorepair"
)

// TestRepairSealDoesNotAcknowledgeWhatItWithheld: the repair step seals a dead
// session out of sight (its stderr is a hook's, which the user does not read).
// It must not mark the withheld rows as shown, or the next seal a user sees
// stays silent about them.
func TestRepairSealDoesNotAcknowledgeWhatItWithheld(t *testing.T) {
	f := newBlockFixture(t)
	require.NoError(t, audit.WriteLocalAtomic(f.p, filepath.Join(f.archiveDir, audit.SessionChunkFile(50, 50)), []byte(addressRow(50))))
	var diag bytes.Buffer
	old := sealDiag
	sealDiag = &diag
	t.Cleanup(func() { sealDiag = old })

	_, notes, err := autorepair.SealSession(f.p, "s", "2026-11-04", f.now)
	require.NoError(t, err)
	assert.Contains(t, strings.Join(notes, "\n"), "withheld", "the repair log gets the notice")

	res, err := SealRepoWithPolicy(f.p, f.now, SealOptions{StartDate: func(string) string { return "2026-11-04" }})
	require.NoError(t, err)
	assert.Contains(t, res.Notice(), "withheld", "a seal the user sees still reports the row")
}
