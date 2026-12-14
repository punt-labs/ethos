package redact

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// TestScaleNamesAreScannedInLinearTime: deciding whether an exempt asset name is
// the local part of a quoted address looks back to the start of the line and
// forward to the next quote. Done per name, that is quadratic on one long line
// holding many names. A 700 KB line must be swept well inside a second.
func TestScaleNamesAreScannedInLinearTime(t *testing.T) {
	cases := map[string]string{
		"no quote at all":   strings.Repeat("icon@2x.png ", 60000),
		"a quote far ahead": strings.Repeat("icon@2x.png ", 60000) + `"`,
		"a quote before":    `"` + strings.Repeat("icon@2x.png ", 60000),
	}
	for name, line := range cases {
		t.Run(name, func(t *testing.T) {
			start := time.Now()
			out := EmailPattern.ReplaceAllString(line, EmailToken)
			elapsed := time.Since(start)
			assert.Equal(t, line, out, "ordinary asset names are kept")
			assert.Less(t, elapsed, time.Second, "the sweep of %d bytes took %v", len(line), elapsed)
		})
	}
}
