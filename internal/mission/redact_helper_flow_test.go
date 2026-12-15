package mission

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCheckWriters_HelperResultsAreFollowed: a helper of this module is not
// transparent. A zero-argument helper that reads raw data hands that data to the
// writer, so its result is raw, whatever its arguments (it has none). A helper
// that only passes its arguments through is as redacted as they are.
func TestCheckWriters_HelperResultsAreFollowed(t *testing.T) {
	const base = `package p
import "os"
func RedactRecord(s string) string { return s }
func Inner(b []byte) error { return os.WriteFile("x", b, 0o600) }
func raw() []byte { b, _ := os.ReadFile("/etc/hostname"); return b }
func literal() []byte { return []byte("fixed") }
func same(b []byte) []byte { return b }
func viaRaw() []byte { return raw() }
type T struct{ b []byte }
func (t *T) Bytes() []byte { return t.b }
func tag() string { return "t" }
`
	choke := map[string]bool{"internal/p.RedactRecord": true}
	reg := func() map[string]writerEntry {
		return map[string]writerEntry{
			"internal/p.Inner":        sink(0, "test sink"),
			"internal/p.RedactRecord": checkpoint(),
		}
	}
	stray := func(body string) []string {
		return synth(t, base+"\nfunc Stray(name string, t *T) error {\n"+body+"\n}\n", reg(), choke)
	}
	const fed = "internal/p.Stray: the Inner call's data argument is not fed"

	for name, body := range map[string]string{
		"a zero-argument helper that reads a file":     `return Inner(append([]byte(RedactRecord(name)), raw()...))`,
		"a helper that returns another raw helper":     `return Inner(append([]byte(RedactRecord(name)), viaRaw()...))`,
		"a getter that returns a field":                `return Inner(append([]byte(RedactRecord(name)), t.Bytes()...))`,
		"a pass-through helper given raw bytes":        `return Inner(append([]byte(RedactRecord(name)), same([]byte(name))...))`,
		"a helper result held in a variable":           "h := raw()\n\treturn Inner(append([]byte(RedactRecord(name)), h...))",
		"a raw helper beside a literal and a redacted": `return Inner(append(append([]byte(RedactRecord(name)), literal()...), raw()...))`,
	} {
		got := stray(body)
		require.Len(t, got, 1, name)
		assert.Contains(t, got[0], fed, name)
	}
	for name, body := range map[string]string{
		"a literal helper":                     `return Inner(append([]byte(RedactRecord(name)), literal()...))`,
		"a pass-through helper given redacted": `return Inner(same([]byte(RedactRecord(name))))`,
		"a helper that returns a constant":     `return Inner([]byte(RedactRecord(name) + tag()))`,
	} {
		assert.Empty(t, stray(body), name)
	}
}
