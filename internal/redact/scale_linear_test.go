package redact

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestScaleNamesAreScannedInLinearWork: deciding whether an exempt asset name is
// the local part of a quoted address looks back to the start of the line and
// forward to the next quote. Done per name, that is quadratic on one long line
// holding many names, as is a search that restarts behind each name. The test
// counts the bytes every scan examines (the address search, the exemption test,
// the continuation test and the quote look-around), which does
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
			spans, few := addressSpansCounted(small, true)
			assert.Empty(t, spans, "ordinary asset names are kept")
			spans, many := addressSpansCounted(large, true)
			assert.Empty(t, spans, "ordinary asset names are kept")
			assert.LessOrEqual(t, many, 5*few+len(large), "work for 4x the names: %d against %d", many, few)
			assert.LessOrEqual(t, many, 4*len(large), "at most a few passes over the line: %d bytes of work for %d", many, len(large))
		})
	}
}

// TestScaleCountCoversEveryScan: the work counter is only as good as what it
// counts. The address search reads every byte of the line, so the count of any
// line is at least its length; a counter that sees only the quote look-around
// reports 0 for a line with no quote and cannot tell a linear pass from a
// quadratic one.
func TestScaleCountCoversEveryScan(t *testing.T) {
	cases := map[string]string{
		"names only":              strings.Repeat("icon@2x.png ", 500),
		"names with continuation": strings.Repeat("icon@2x.png@2x.png ", 500),
		"addresses":               strings.Repeat("bob@example.com ", 500),
		"prose":                   strings.Repeat("no address here ", 500),
	}
	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			_, steps := addressSpansCounted(in, true)
			assert.GreaterOrEqual(t, steps, len(in), "every byte of the line is examined at least once")
			assert.LessOrEqual(t, steps, 4*len(in), "and a few passes at most")
		})
	}
}
