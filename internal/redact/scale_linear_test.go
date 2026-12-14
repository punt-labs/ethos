package redact

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestScaleNamesAreScannedInLinearWork: deciding whether an exempt asset name is
// the local part of a quoted address looks back to the start of the line and
// forward to the next quote. Done per name, that is quadratic on one long line
// holding many names. The test counts the bytes those scans examine, which does
// not depend on machine speed or load: four times the names must cost about four
// times the work (linear gives ~4, the per-name scans gave ~16).
func TestScaleNamesAreScannedInLinearWork(t *testing.T) {
	cases := map[string]func(n int) string{
		"no quote at all":   func(n int) string { return strings.Repeat("icon@2x.png ", n) },
		"a quote far ahead": func(n int) string { return strings.Repeat("icon@2x.png ", n) + `"` },
		"a quote before":    func(n int) string { return `"` + strings.Repeat("icon@2x.png ", n) },
	}
	for name, build := range cases {
		t.Run(name, func(t *testing.T) {
			small, large := build(2000), build(8000)
			spans, few := addressSpansCounted(small)
			assert.Empty(t, spans, "ordinary asset names are kept")
			spans, many := addressSpansCounted(large)
			assert.Empty(t, spans, "ordinary asset names are kept")
			assert.LessOrEqual(t, many, 5*few+len(large), "work for 4x the names: %d against %d", many, few)
			assert.LessOrEqual(t, many, 4*len(large), "at most a few passes over the line: %d bytes of work for %d", many, len(large))
		})
	}
}
