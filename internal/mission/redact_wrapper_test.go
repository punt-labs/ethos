package mission

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// A file is written through more than its own methods: an io.Writer helper, an
// encoder or a compressor over it, a helper that takes it. One redacted write in
// the function must not excuse any of them. Each row writes raw bytes and must
// be reported; each control writes redacted bytes and must pass.

const wrapperBase = `package p
import (
	"compress/gzip"
	"encoding/json"
	"io"
	"log"
	"os"
)
var _ = gzip.NewWriter
var _ = json.NewEncoder
var _ io.Writer
var _ = log.New
func RedactRecord(s string) string { return s }
`

func wrapperSynth(t *testing.T, body string) []string {
	t.Helper()
	choke := map[string]bool{"internal/p.RedactRecord": true}
	reg := map[string]writerEntry{"internal/p.RedactRecord": checkpoint()}
	return synth(t, wrapperBase+body+"\n", reg, choke)
}

func TestCheckWriters_WrappedFileWrites(t *testing.T) {
	const open = "\tf, err := os.Create(\"x\")\n\tif err != nil { return err }\n\tdefer f.Close()\n\t_, _ = f.WriteString(RedactRecord(\"hdr\"))\n"
	rows := []struct{ name, src string }{
		{"io.Writer helper parameter", "func emit(w io.Writer, s string) { _, _ = w.Write([]byte(s)) }\nfunc W(raw string) error {\n" + open + "\temit(f, raw)\n\treturn nil\n}"},
		{"json encoder over the file", "func W(raw string) error {\n" + open + "\treturn json.NewEncoder(f).Encode(raw)\n}"},
		{"json encoder held in a variable", "func W(raw string) error {\n" + open + "\tenc := json.NewEncoder(f)\n\treturn enc.Encode(raw)\n}"},
		{"gzip writer over the file", "func W(raw string) error {\n" + open + "\tgw := gzip.NewWriter(f)\n\t_, _ = gw.Write([]byte(raw))\n\treturn gw.Close()\n}"},
		{"helper that takes the file", "func emit(f *os.File, s string) error { return json.NewEncoder(f).Encode(s) }\nfunc W(raw string) error {\n" + open + "\treturn emit(f, raw)\n}"},
		{"logger over the file", "func W(raw string) error {\n" + open + "\tl := log.New(f, \"\", 0)\n\tl.Println(raw)\n\treturn nil\n}"},
		{"json encoder over a file alone", "func W(raw string) error {\n\tf, err := os.Create(\"x\")\n\tif err != nil { return err }\n\tdefer f.Close()\n\t_ = RedactRecord(\"\")\n\treturn json.NewEncoder(f).Encode(raw)\n}"},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			assert.NotEmpty(t, wrapperSynth(t, r.src), "the checker accepted a write of raw bytes through a wrapper")
		})
	}
	controls := []struct{ name, src string }{
		{"io.Writer helper of redacted bytes", "func emit(w io.Writer, s string) { _, _ = w.Write([]byte(s)) }\nfunc W(raw string) error {\n" + open + "\temit(f, RedactRecord(raw))\n\treturn nil\n}"},
		{"json encoder of redacted bytes", "func W(raw string) error {\n" + open + "\treturn json.NewEncoder(f).Encode(RedactRecord(raw))\n}"},
		{"gzip writer of redacted bytes", "func W(raw string) error {\n" + open + "\tgw := gzip.NewWriter(f)\n\t_, _ = gw.Write([]byte(RedactRecord(raw)))\n\treturn gw.Close()\n}"},
	}
	for _, c := range controls {
		t.Run("control: "+c.name, func(t *testing.T) {
			assert.Empty(t, wrapperSynth(t, c.src))
		})
	}
}
