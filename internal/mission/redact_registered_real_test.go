package mission

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The real source: after buildAuditEntryNote redacts the tool input,
// handleAuditLog overwrites the preview with the raw hook input before its
// downstream writers append the entry.
func TestRealSourceMutants_DownstreamRawField(t *testing.T) {
	sources := loadSources(t, "../..")
	orig := sources["internal/hook/audit_log.go"]
	from := "entry, rewritten := buildAuditEntryNote(input, sessionID, repoRoot, now)"
	require.Contains(t, orig, from)
	require.Empty(t, checkWriters(scanSources(t, sources), writerRegistry, outOfScopePackages, chokePoints))
	sources["internal/hook/audit_log.go"] = strings.Replace(orig, from, from+"\n\tentry.ToolInputPreview = fmt.Sprint(input)", 1)
	bad := strings.Join(checkWriters(scanSources(t, sources), writerRegistry, outOfScopePackages, chokePoints), "\n")
	assert.Contains(t, bad, "internal/hook.handleAuditLog")
}
