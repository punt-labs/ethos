package mission

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A function the registry classifies (sink, exempt, guardOnly, downstream) is
// excused from building its bytes from a choke point, not from the question of
// what else it writes. These tests add a raw write inside such a function.

const registeredBase = `package p
import ("fmt"; "os")
func RedactRecord(s string) string { return s }
`

func registeredSynth(t *testing.T, body string, reg map[string]writerEntry) []string {
	t.Helper()
	reg["internal/p.RedactRecord"] = checkpoint()
	choke := map[string]bool{"internal/p.RedactRecord": true}
	return synth(t, registeredBase+body+"\nvar _ = fmt.Sprint\n", reg, choke)
}

func TestCheckWriters_RegisteredFunctionsDoNotExcuseOtherWrites(t *testing.T) {
	t.Run("a sink that also writes a raw value", func(t *testing.T) {
		body := `func Stash(b []byte, secret string) error { os.WriteFile("y", []byte(secret), 0o600); return os.WriteFile("x", b, 0o600) }`
		got := registeredSynth(t, body, map[string]writerEntry{"internal/p.Stash": sink(0, "stash")})
		require.Len(t, got, 1, "%v", got)
		assert.Contains(t, got[0], "internal/p.Stash")
		assert.Contains(t, got[0], "WriteFile")
	})
	t.Run("a sink writing only its declared data argument passes", func(t *testing.T) {
		body := `func Stash(b []byte) error { return os.WriteFile("x", b, 0o600) }`
		assert.Empty(t, registeredSynth(t, body, map[string]writerEntry{"internal/p.Stash": sink(0, "stash")}))
	})
	t.Run("an exempt writer of an unrelated raw value", func(t *testing.T) {
		body := `func Note(in map[string]any) error { return os.WriteFile("n", []byte(fmt.Sprint(in)), 0o600) }`
		got := registeredSynth(t, body, map[string]writerEntry{"internal/p.Note": exempt("writes a note")})
		require.Len(t, got, 1, "%v", got)
		assert.Contains(t, got[0], "internal/p.Note")
	})
	t.Run("a guardOnly writer of a raw value", func(t *testing.T) {
		body := `func Note(in string) error { return os.WriteFile("n", []byte(in+os.Getenv("HOME")), 0o600) }`
		got := registeredSynth(t, body, map[string]writerEntry{"internal/p.Note": guardOnly("guarded")})
		require.Len(t, got, 1, "%v", got)
	})
	t.Run("a declared raw write passes, a second one does not", func(t *testing.T) {
		one := `func Note(in map[string]any) error { return os.WriteFile("n", []byte(fmt.Sprint(in)), 0o600) }`
		two := `func Note(in map[string]any) error { os.WriteFile("m", []byte(fmt.Sprint(in)), 0o600); return os.WriteFile("n", []byte(fmt.Sprint(in)), 0o600) }`
		e := exempt("writes a note").rawWrite("WriteFile", 1, "n is a machine-local scratch note")
		assert.Empty(t, registeredSynth(t, one, map[string]writerEntry{"internal/p.Note": e}))
		got := registeredSynth(t, two, map[string]writerEntry{"internal/p.Note": e})
		require.Len(t, got, 1, "%v", got)
		assert.Contains(t, got[0], "makes 2 unredacted write(s) through WriteFile")
		assert.Contains(t, got[0], "its entry declares 1")
	})
	t.Run("a declaration with no raw write is stale", func(t *testing.T) {
		body := `func Note() error { return os.WriteFile("n", []byte("fixed"), 0o600) }`
		e := exempt("writes a note").rawWrite("WriteFile", 1, "n is a scratch note")
		got := registeredSynth(t, body, map[string]writerEntry{"internal/p.Note": e})
		require.Len(t, got, 1, "%v", got)
		assert.Contains(t, got[0], "declares raw writes through WriteFile, but none is unredacted now")
	})
	t.Run("a declaration needs a reason", func(t *testing.T) {
		body := `func Note(in string) error { return os.WriteFile("n", []byte(in+os.Getenv("HOME")), 0o600) }`
		e := exempt("writes a note").rawWrite("WriteFile", 1, " ")
		got := registeredSynth(t, body, map[string]writerEntry{"internal/p.Note": e})
		require.Len(t, got, 1, "%v", got)
		assert.Contains(t, got[0], "with no reason")
	})
	t.Run("a downstream writer's argument is checked at the call site in via", func(t *testing.T) {
		const down = `
func Emit(b []byte) error { return os.WriteFile("e", b, 0o600) }
func Via(in string, raw []byte, mix bool) error {
	data := []byte(RedactRecord(in))
	if mix {
		data = append(data, raw...)
	}
	return Emit(data)
}
`
		reg := map[string]writerEntry{
			"internal/p.Emit": downstream("Via", "emits what Via redacted").data(0),
			"internal/p.Via":  checkpoint("internal/p.RedactRecord"),
		}
		got := registeredSynth(t, down, reg)
		require.NotEmpty(t, got)
		assert.Contains(t, strings.Join(got, "\n"), "internal/p.Via: the Emit call's data argument is not fed")
		clean := strings.Replace(down, "data = append(data, raw...)", "data = append(data, []byte(RedactRecord(string(raw)))...)", 1)
		assert.Empty(t, registeredSynth(t, clean, reg))
	})
}
