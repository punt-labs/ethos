package auditimport

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const tokenLine = `{"ts":"2026-11-09T23:02:12Z","session":"s1","tool":"Bash","tool_input_preview":"echo ghp_FAKEFAKEFAKEFAKEFAKEFAKEFAKEFAKEFAKE"}` + "\n"

// An interrupted migration leaves <id>.audit.jsonl.ethos-tmp, which the
// enumeration folds into the canonical name. Every physical file it folds is
// redacted, the temporary copy included, even when it is the only copy.
func TestRedactGlobalAuditRedactsAStagedCopyThatIsTheOnlyCopy(t *testing.T) {
	dir := t.TempDir()
	staged := filepath.Join(dir, "s1.audit.jsonl"+StagedSuffix)
	require.NoError(t, os.WriteFile(staged, []byte(tokenLine), 0o600))

	done, failed, err := RedactGlobalAudit(context.Background(), dir)
	require.NoError(t, err)
	assert.Empty(t, failed)
	assert.Equal(t, []string{"s1"}, done)
	got, rerr := os.ReadFile(staged)
	require.NoError(t, rerr)
	assert.False(t, strings.Contains(string(got), "ghp_FAKE"), "the staged copy still holds the token")
}
