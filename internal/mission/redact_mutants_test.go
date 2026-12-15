package mission

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The mutant tests of the type-checked writer scan. A row is a source that
// writes raw bytes and must be reported; a control is a source that writes
// redacted bytes and must pass.

// synth type-checks one synthetic package and runs checkWriters over it.
func synth(t *testing.T, src string, reg map[string]writerEntry, choke map[string]bool, extra ...[2]string) []string {
	t.Helper()
	sources := map[string]string{"internal/p/p.go": src}
	for _, e := range extra {
		sources[e[0]] = e[1]
	}
	return checkWriters(scanFuncs(t, sources), reg, nil, choke)
}

func TestCheckWriters_Mutants(t *testing.T) {
	const base = `package p
import "os"
func RedactRecord(s string) string { return s }
func Inner(b []byte) error { return os.WriteFile("x", b, 0o600) }
func WriteRecord(s string) error { return Inner([]byte(RedactRecord(s))) }
func Lock() error { _, err := os.OpenFile("l", 0, 0); return err }
`
	choke := map[string]bool{"internal/p.RedactRecord": true}
	registry := func() map[string]writerEntry {
		return map[string]writerEntry{
			"internal/p.Inner":        sink(0, "test sink"),
			"internal/p.Lock":         exempt("lock"),
			"internal/p.RedactRecord": checkpoint(),
		}
	}
	run := func(src string, reg map[string]writerEntry) []string { return synth(t, src, reg, choke) }

	t.Run("baseline passes", func(t *testing.T) {
		assert.Empty(t, run(base, registry()))
	})
	t.Run("a stray WriteFile fails", func(t *testing.T) {
		got := run(base+"\nfunc Stray(b []byte) error { return os.WriteFile(\"y\", b, 0o600) }\n", registry())
		require.Len(t, got, 1)
		assert.Contains(t, got[0], "writer internal/p.Stray calls no redaction choke point")
	})
	t.Run("a stray os.Create fails", func(t *testing.T) {
		got := run(base+"\nfunc Stray() { os.Create(\"y\") }\n", registry())
		require.Len(t, got, 1)
		assert.Contains(t, got[0], "internal/p.Stray")
	})
	t.Run("a stray caller of a sink fails", func(t *testing.T) {
		got := run(base+"\nfunc Stray(b []byte) error { return Inner(b) }\n", registry())
		require.Len(t, got, 1)
		assert.Contains(t, got[0], "internal/p.Stray")
	})
	t.Run("removing the redactor call from a writer fails", func(t *testing.T) {
		got := run(strings.Replace(base, "Inner([]byte(RedactRecord(s)))", "Inner([]byte(s))", 1), registry())
		require.Len(t, got, 1)
		assert.Contains(t, got[0], "internal/p.WriteRecord calls no redaction choke point")
	})
	t.Run("hollowing out a choke point fails", func(t *testing.T) {
		reg := registry()
		reg["internal/p.RedactRecord"] = checkpoint("internal/p.NewPathRedactor")
		got := run(base, reg)
		require.Len(t, got, 1)
		assert.Contains(t, got[0], "RedactRecord is registered as redacting but does not call internal/p.NewPathRedactor")
	})
	t.Run("a stale entry fails", func(t *testing.T) {
		reg := registry()
		reg["internal/p.Gone"] = exempt("was a lock")
		got := run(base, reg)
		require.Len(t, got, 1)
		assert.Contains(t, got[0], "stale registry entry internal/p.Gone")
	})
	t.Run("an exempt entry that no longer writes fails", func(t *testing.T) {
		got := run(strings.Replace(base, `_, err := os.OpenFile("l", 0, 0); return err`, `return nil`, 1), registry())
		require.Len(t, got, 1)
		assert.Contains(t, got[0], "no longer writes")
	})
	t.Run("a reasonless exemption fails", func(t *testing.T) {
		reg := registry()
		reg["internal/p.Lock"] = exempt("")
		got := run(base, reg)
		require.Len(t, got, 1)
		assert.Contains(t, got[0], "has no reason")
	})
	t.Run("downstream needs its single registered caller", func(t *testing.T) {
		reg := registry()
		reg["internal/p.Inner"] = downstream("WriteRecord", "only WriteRecord calls it")
		reg["internal/p.WriteRecord"] = checkpoint("internal/p.RedactRecord")
		assert.Empty(t, run(base, reg))
		got := strings.Join(run(base+"\nfunc Other(b []byte) { _ = Inner(b) }\n", reg), "\n")
		assert.Contains(t, got, "must have internal/p.WriteRecord as its only caller")
	})
	t.Run("a body-only writer passes only through Body or Content", func(t *testing.T) {
		src := base + "\nfunc Prompt(b []byte) error { return Inner(Body(b)) }\nfunc Body(b []byte) []byte { return b }\n"
		got := synth(t, src, registry(), map[string]bool{"internal/p.RedactRecord": true, "internal/p.Body": true})
		assert.Empty(t, got)
		got = synth(t, src, registry(), choke)
		require.Len(t, got, 1)
		assert.Contains(t, got[0], "internal/p.Prompt")
	})
	t.Run("one redacted write does not excuse an unredacted one", func(t *testing.T) {
		const skeleton = `
func Body(b []byte) []byte { return b }
func Skeleton(body []byte, y string) error {
	if err := os.WriteFile("prompt.md", PROMPT, 0o600); err != nil {
		return err
	}
	data := RedactRecord(y)
	return Inner([]byte(data))
}
`
		chokeBody := map[string]bool{"internal/p.RedactRecord": true, "internal/p.Body": true}
		runBody := func(src string) []string { return synth(t, src, registry(), chokeBody) }
		got := runBody(base + strings.Replace(skeleton, "PROMPT", "body", 1))
		require.Len(t, got, 1)
		assert.Contains(t, got[0], "internal/p.Skeleton: the WriteFile call's data argument is not fed by a redaction choke point")
		assert.Empty(t, runBody(base+strings.Replace(skeleton, "PROMPT", "Body(body)", 1)))
		viaVar := strings.Replace(skeleton, "if err := os.WriteFile", "pb := Body(body)\n\tif err := os.WriteFile", 1)
		assert.Empty(t, runBody(base+strings.Replace(viaVar, "PROMPT", "pb", 1)))
	})
	t.Run("a redacted path does not excuse raw bytes", func(t *testing.T) {
		stray := func(body string) []string {
			return run(base+"\nfunc Stray(name string, dir string, b []byte) error {\n"+body+"\n}\n", registry())
		}
		got := stray(`return os.WriteFile(RedactRecord(name), b, 0o600)`)
		require.Len(t, got, 1)
		assert.Contains(t, got[0], "internal/p.Stray: the WriteFile call's data argument is not fed")
		got = stray(`return Inner(append([]byte(RedactRecord(dir)), b...))`)
		require.Len(t, got, 1)
		assert.Contains(t, got[0], "internal/p.Stray: the Inner call's data argument is not fed")
		assert.Empty(t, stray(`return os.WriteFile(name, []byte(RedactRecord(dir)), 0o600)`))
		assert.Empty(t, stray(`return Inner(append([]byte(RedactRecord(dir)), RedactRecord(name)...))`))
	})
	t.Run("an accumulator is as redacted as what is appended to it", func(t *testing.T) {
		acc := func(elem string) []string {
			return run(base+"\nfunc Stray(name string, b []byte) error {\n\tvar out []byte\n\tout = append(out, "+elem+"...)\n\treturn Inner(out)\n}\n", registry())
		}
		assert.Empty(t, acc(`[]byte(RedactRecord(name))`))
		got := acc(`b`)
		require.Len(t, got, 1)
		assert.Contains(t, got[0], "internal/p.Stray calls no redaction choke point")
	})
	t.Run("append does not skip a name that is not its own accumulator", func(t *testing.T) {
		const defs = "\nfunc Body(b []byte) []byte { return b }\nfunc fmtLine(a, b []byte) []byte { return a }\n"
		chokeBody := map[string]bool{"internal/p.RedactRecord": true, "internal/p.Body": true}
		stray := func(body string) []string {
			return synth(t, base+defs+"\nfunc Stray(body []byte) error {\n"+body+"\n}\n", registry(), chokeBody)
		}
		for name, body := range map[string]string{
			"var name reassigned to raw": `_ = Body(body)
	var raw []byte
	raw = body
	return os.WriteFile("p", append([]byte(RedactRecord("x")), raw...), 0o600)`,
			"name visited earlier in the expression": `return os.WriteFile("p", append(fmtLine(body, Body(body)), body...), 0o600)`,
			"name visited earlier through a variable": `h := fmtLine(body, Body(body))
	return os.WriteFile("p", append(h, body...), 0o600)`,
		} {
			got := stray(body)
			require.Len(t, got, 1, name)
			assert.Contains(t, got[0], "the WriteFile call's data argument is not fed", name)
		}
		assert.Empty(t, stray(`var out []byte
	out = append(out, Body(body)...)
	return os.WriteFile("p", out, 0o600)`))
		assert.Empty(t, stray(`var out []byte
	out = Body(body)
	return os.WriteFile("p", out, 0o600)`))
	})
	t.Run("a sink without a data-argument index fails", func(t *testing.T) {
		reg := registry()
		reg["internal/p.Inner"] = writerEntry{class: classSink, reason: "test sink"}
		got := run(base, reg)
		require.Len(t, got, 1)
		assert.Contains(t, got[0], "sink internal/p.Inner has no data-argument index")
	})
	t.Run("an out-of-scope package is skipped", func(t *testing.T) {
		got := checkWriters(
			scanFuncs(t, map[string]string{"internal/q/q.go": "package q\nimport \"os\"\nfunc F() { os.WriteFile(\"x\", nil, 0) }\n"}),
			nil, map[string]string{"internal/q": "identity graph"}, choke)
		assert.Empty(t, got)
	})
	t.Run("an exempt function that takes a payload must name its source", func(t *testing.T) {
		src := base + "\nfunc Stash(b []byte) error { return os.WriteFile(\"s\", b, 0o600) }\n"
		reg := registry()
		reg["internal/p.Stash"] = exempt("writes a private stash")
		got := run(src, reg)
		require.Len(t, got, 1)
		assert.Contains(t, got[0], "must say where the payload comes from")
		reg["internal/p.Stash"] = exempt("writes a private stash; payload from the bytes of a file the caller read")
		assert.Empty(t, run(src, reg))
	})
	t.Run("a variadic sink checks every argument from its index", func(t *testing.T) {
		src := "package p\nimport \"os\"\nfunc RedactRecord(s string) string { return s }\n" +
			"func Many(parts ...[]byte) error { for _, p := range parts { os.WriteFile(\"x\", p, 0o600) }; return nil }\n" +
			"func Good(s string) error { return Many([]byte(RedactRecord(s)), []byte(RedactRecord(s))) }\n" +
			"func Bad(s string, b []byte) error { return Many([]byte(RedactRecord(s)), b) }\n"
		reg := map[string]writerEntry{"internal/p.Many": sink(0, "test sink"), "internal/p.RedactRecord": checkpoint()}
		got := strings.Join(synth(t, src, reg, choke), "\n")
		assert.Contains(t, got, "internal/p.Bad")
		assert.NotContains(t, got, "internal/p.Good")
	})
}

// TestCheckWriters_BypassMutants is one row per way a new tracked writer has
// slipped past a checker, from the PL-7 reviews. Each source writes raw bytes,
// so each must be reported.
func TestCheckWriters_BypassMutants(t *testing.T) {
	const base = `package p
import ("bytes"; "io"; "os"; "strings")
var _ = io.Copy
var _ = bytes.NewReader
var _ = strings.ToUpper
func RedactRecord(s string) string { return s }
func Inner(b []byte) error { return os.WriteFile("x", b, 0o600) }
func WriteRecord(s string) error { return Inner([]byte(RedactRecord(s))) }
type Doc struct{ s string }
func (d Doc) Content() string { return d.s }
type holder struct{ f *os.File }
func openIt() (*os.File, error) { return os.OpenFile("l", 0, 0) }
`
	choke := map[string]bool{"internal/p.RedactRecord": true, "internal/mission.PathRedactor.Content": true, "internal/redact.Prose": true}
	registry := func() map[string]writerEntry {
		return map[string]writerEntry{
			"internal/p.Inner":        sink(0, "test sink"),
			"internal/p.RedactRecord": checkpoint(),
			"internal/p.Doc.Content":  checkpoint(),
			"internal/p.openIt":       exempt("opens without writing a payload"),
		}
	}
	redactStub := [2]string{"internal/redact/redact.go", "package redact\nfunc Prose(s string) string { return s }\n"}
	rows := []struct{ name, src string }{
		// The original review's rows.
		{"A package-level func literal", `var Stray = func(b []byte) error { return os.WriteFile("y", b, 0o600) }`},
		{"B Write on a passed-in file", `func Stray(f *os.File, b []byte) { f.Write(b) }`},
		{"B WriteString on a passed-in file", `func Stray(f *os.File, s string) { f.WriteString(s) }`},
		{"B ReadFrom on a passed-in file", `func Stray(f *os.File, r io.Reader) { f.ReadFrom(r) }`},
		{"C io.Copy into a passed-in file", `func Stray(f *os.File, r io.Reader) { io.Copy(f, r) }`},
		{"C io.WriteString into a passed-in file", `func Stray(f *os.File, s string) { io.WriteString(f, s) }`},
		{"D function-valued os.WriteFile", "var wf = os.WriteFile\nfunc Stray(b []byte) error { return wf(\"y\", b, 0o600) }"},
		{"D function-valued os.Rename", "var renameFile = os.Rename\n"},
		{"D function-valued os.Link", "var installLocalFile = os.Link\n"},
		{"E pass-through helper registered without a data index", "func Helper(b []byte) error { return Inner(b) }\nfunc Stray(b []byte) error { return Helper(b) }"},
		{"F redacted plus raw concatenated", `func Stray(s string, b []byte) error { return os.WriteFile("y", []byte(RedactRecord(s)+string(b)), 0o600) }`},
		{"G unrelated Content method", `func Stray(d Doc) error { return os.WriteFile("y", []byte(d.Content()), 0o600) }`},
		{"H a redaction call elsewhere excuses an OpenFile write", `func Stray(s string, b []byte) { _ = RedactRecord(s); f, _ := os.OpenFile("y", 0, 0); f.Write(b) }`},
		{"I second name of a grouped var next to an exempt one", `var Ok, Stray = func() error { return os.WriteFile("z", nil, 0o600) }, func(b []byte) error { return os.WriteFile("y", b, 0o600) }`},
		{"J constructor of the same name in another package", "func NewPathRedactor() Doc { return Doc{} }\nfunc Stray(s string) error { r := NewPathRedactor(); return os.WriteFile(\"y\", []byte(r.Content()), 0o600) }"},

		// The invariant re-review's 26 variants of the eight shapes.
		{"A1 typed package var func literal", `var Stray func([]byte) error = func(b []byte) error { return os.WriteFile("y", b, 0o600) }`},
		{"A2 func literal in package-level struct literal", "type h struct{ w func([]byte) error }\nvar H = h{w: func(b []byte) error { return Inner(b) }}"},
		{"A3 second name of multi-var spec", `var n, Stray = 1, func(b []byte) error { return os.WriteFile("y", b, 0o600) }`},
		{"A4 assigned in init", "var Stray func([]byte) error\nfunc init() { Stray = func(b []byte) error { return os.WriteFile(\"y\", b, 0o600) } }"},
		{"B1 file held in a struct field", `func (x holder) Stray(b []byte) { x.f.Write(b) }`},
		{"B2 file from os.NewFile", `func Stray(b []byte) { f := os.NewFile(3, "y"); f.Write(b) }`},
		{"B3 file from a registered exempt opener", `func Stray(s string, b []byte) { _ = RedactRecord(s); f, _ := openIt(); f.Write(b) }`},
		{"B4 parenthesised receiver", `func Stray(f *os.File, b []byte) { (f).Write(b) }`},
		{"B5 file in a slice", `func Stray(fs []*os.File, b []byte) { fs[0].Write(b) }`},
		{"C1 Reader.WriteTo into passed-in file", `func Stray(f *os.File, b []byte) { bytes.NewReader(b).WriteTo(f) }`},
		{"C2 io.Copy into a struct-field file", `func (x holder) Stray(r io.Reader) { io.Copy(x.f, r) }`},
		{"C3 io.CopyN into passed-in file", `func Stray(f *os.File, r io.Reader) { io.CopyN(f, r, 10) }`},
		{"C4 bufio writer over a passed-in file", `func Stray(f *os.File, b []byte) { w := bufio.NewWriter(f); w.Write(b); w.Flush() }`},
		{"D1 os.WriteFile held locally, choke elsewhere", `func Stray(s string, b []byte) error { _ = RedactRecord(s); wf := os.WriteFile; return wf("y", b, 0o600) }`},
		{"D2 os.CopyFS", `func Stray(dst string) error { return os.CopyFS(dst, os.DirFS("/src")) }`},
		{"D3 os.Root WriteFile", `func Stray(b []byte) error { r, _ := os.OpenRoot("d"); return r.WriteFile("y", b, 0o600) }`},
		{"D4 method expression (*os.File).Write", `func Stray(f *os.File, b []byte) { w := (*os.File).Write; w(f, b) }`},
		{"D5 os.Root OpenFile and copy", `func Stray(r io.Reader) error { d, _ := os.OpenRoot("d"); f, _ := d.OpenFile("y", os.O_WRONLY, 0); _, err := io.Copy(f, r); return err }`},
		{"E1 pass-through registered exempt", "func Helper(b []byte) error { return Inner(b) }\nfunc Stray(b []byte) error { return Helper(b) }"},
		{"E2 pass-through registered guardOnly", "func Helper(b []byte) error { return Inner(b) }\nfunc Stray(b []byte) error { return Helper(b) }"},
		{"F1 redacted plus raw-receiver method result", `func Stray(s string, b []byte) error { return os.WriteFile("y", []byte(RedactRecord(s)+bytes.NewBuffer(b).String()), 0o600) }`},
		{"F2 redacted plus immediately-invoked func literal", `func Stray(s string, b []byte) error { return os.WriteFile("y", []byte(RedactRecord(s)+func() string { return string(b) }()), 0o600) }`},
		{"F3 append of buffer bytes", `func Stray(s string, buf *bytes.Buffer) error { return Inner(append([]byte(RedactRecord(s)), buf.Bytes()...)) }`},
		{"F4 Join mix", `func Stray(s string, b []byte) error { return Inner([]byte(strings.Join([]string{RedactRecord(s), string(b)}, ""))) }`},
		{"F5 func literal held in a variable", `func Stray(s string, b []byte) error { g := func() string { return string(b) }; return os.WriteFile("y", []byte(RedactRecord(s)+g()), 0o600) }`},
		{"G1 local var shadowing package name redact", "func Stray(redact struct{ Prose func(string) string }, b []byte) error { return os.WriteFile(\"y\", []byte(redact.Prose(string(b))), 0o600) }"},
		{"G2 another package's PathRedactor type", "type PathRedactor struct{}\nfunc (PathRedactor) Content(s string) string { return s }\nfunc Stray(r PathRedactor, b []byte) error { return os.WriteFile(\"y\", []byte(r.Content(string(b))), 0o600) }"},
		{"H1 reassigned var after redaction", `func Stray(s string, b []byte) error { data := RedactRecord(s); data = string(b); return os.WriteFile("y", []byte(data), 0o600) }`},
		{"H2 file created, choke elsewhere, nothing recognized written", "func Stray(s string, b []byte) { _ = RedactRecord(s); f, _ := os.Create(\"y\"); f.Sync(); _ = b }"},
		{"H3 reassigned in an if after redaction", `func Stray(s string, b []byte, c bool) error { data := RedactRecord(s); if c { data = string(b) }; return os.WriteFile("y", []byte(data), 0o600) }`},
		{"H4 reassigned later in a loop", `func Stray(s string, b []byte) error { data := RedactRecord(s); for i := 0; i < 2; i++ { os.WriteFile("y", []byte(data), 0o600); data = string(b) }; return nil }`},
		{"H5 payload struct built from raw bytes", "func Stray(b []byte) mission.TrackedFile { return mission.TrackedFile{Data: b} }"},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			reg := registry()
			switch {
			case strings.HasPrefix(row.name, "I "):
				reg["internal/p.Ok"] = exempt("test: the first name of the group")
			case strings.HasPrefix(row.name, "E "):
				reg["internal/p.Helper"] = checkpoint("internal/p.Inner") // a checkpoint that passes its payload on, with no index
			case strings.HasPrefix(row.name, "E1"):
				reg["internal/p.Helper"] = exempt("claimed to write nothing tracked")
			case strings.HasPrefix(row.name, "E2"):
				reg["internal/p.Helper"] = guardOnly("claimed guarded", "internal/p.Inner")
			}
			imports := `import ("bufio"; "bytes"; "io"; "os"; "strings")`
			src := strings.Replace(base, `import ("bytes"; "io"; "os"; "strings")`, imports+"\nvar _ = bufio.NewWriter", 1) + row.src + "\n"
			var extra [][2]string
			if strings.HasPrefix(row.name, "G1") {
				src = strings.Replace(src, imports, `import ("bufio"; "bytes"; "io"; "os"; "strings"; "github.com/punt-labs/ethos/v4/internal/redact")`+"\nvar _ = redact.Prose", 1)
				extra = append(extra, redactStub)
			}
			if strings.HasPrefix(row.name, "H5") {
				src = strings.Replace(src, imports, `import ("bufio"; "bytes"; "io"; "os"; "strings"; "github.com/punt-labs/ethos/v4/internal/mission")`+"\nvar _ = mission.TrackedFile{}", 1)
				extra = append(extra, [2]string{"internal/mission/tf.go", "package mission\ntype TrackedFile struct {\n\tPath string\n\tData []byte\n\tPerm uint32\n}\n"})
			}
			got := synth(t, src, reg, choke, extra...)
			assert.NotEmpty(t, got, "the checker accepted a writer of raw bytes")
		})
	}

	// Controls: the same shapes written with redacted bytes pass.
	controls := []struct{ name, src string }{
		{"file Write of redacted bytes", `func Good(s string, f *os.File) { f.Write([]byte(RedactRecord(s))) }`},
		{"WriteFile of redacted var", `func Good(s string) error { data := RedactRecord(s); return os.WriteFile("y", []byte(data), 0o600) }`},
		{"func literal returning redacted", `func Good(s string) error { return os.WriteFile("y", []byte(func() string { return RedactRecord(s) }()), 0o600) }`},
		{"method expression with redacted data", `func Good(s string, f *os.File) { w := (*os.File).Write; w(f, []byte(RedactRecord(s))) }`},
		{"reassigned to redacted", `func Good(s string, b []byte) error { data := string(b); data = RedactRecord(s); return os.WriteFile("y", []byte(data), 0o600) }`},
		{"terminal write is not a file", `func Good(b []byte) { os.Stderr.Write(b); os.Stdout.WriteString(string(b)) }`},
		{"buffer is not a file", `func Good(b []byte) { var buf bytes.Buffer; buf.Write(b); io.Copy(&buf, bytes.NewReader(b)) }`},
	}
	for _, c := range controls {
		t.Run("control: "+c.name, func(t *testing.T) {
			imports := `import ("bufio"; "bytes"; "io"; "os"; "strings")`
			src := strings.Replace(base, `import ("bytes"; "io"; "os"; "strings")`, imports+"\nvar _ = bufio.NewWriter", 1) + c.src + "\n"
			assert.Empty(t, synth(t, src, registry(), choke))
		})
	}
	t.Run("control: the stray WriteFile is reported", func(t *testing.T) {
		src := base + "func Stray(b []byte) error { return os.WriteFile(\"y\", b, 0o600) }\n"
		assert.NotEmpty(t, synth(t, src, registry(), choke))
	})
	t.Run("control: the base is accepted", func(t *testing.T) {
		assert.Empty(t, synth(t, base, registry(), choke))
	})
}

// TestRealSourceMutants removes each redactor from the checked-in export
// writers and expects the real registry to report it. A mutant is the real
// file with one expression replaced, type-checked with the real packages.
func TestRealSourceMutants(t *testing.T) {
	for _, tc := range []struct {
		name, file, from, to, want string
	}{
		{
			"the export's contract is marshalled without the redactor",
			"cmd/ethos/mission.go",
			"contractData, sayContract, err := mission.RedactedYAMLNotify(repoRoot, *c)",
			"contractData, sayContract, err := func() ([]byte, mission.Announcement, error) { return []byte(fmt.Sprint(*c)), nil, nil }()",
			"cmd/ethos.runMissionExport",
		},
		{
			"the export's result is marshalled without the redactor",
			"cmd/ethos/mission.go",
			"resultData, sayResult, err := mission.RedactedYAMLNotify(repoRoot, results[len(results)-1])",
			"resultData, sayResult, err := func() ([]byte, mission.Announcement, error) { return []byte(fmt.Sprint(results)), nil, nil }()",
			"cmd/ethos.runMissionExport",
		},
		{
			"the full export's reflections are marshalled without the redactor",
			"internal/mission/export_trace.go",
			"data, err := RedactedYAML(s.repoRoot, reflectionsFile{Reflections: reflections})",
			"data, err := func() ([]byte, error) { return []byte(fmt.Sprint(reflections)), nil }()",
			"internal/mission.Store.SnapshotFullTrace",
		},
		{
			"the full export's prompt skips the path redactor",
			"internal/mission/export_trace.go",
			"return []byte(r.Content(string(prompt))), nil",
			"return []byte(string(prompt) + r.Content(\"\")), nil",
			"internal/mission.Store.snapshotExportPrompts",
		},
		{
			"the full export's event chunk skips the leak guard and the redactor",
			"internal/mission/export_trace.go",
			"body, err = guardWrite(path, body)",
			"body, err = guardWrite(path, []byte(fmt.Sprint(lines)))",
			"internal/mission.Store.snapshotExportEvents",
		},
		{
			"the export's writer is handed bytes after the redactor",
			"cmd/ethos/mission.go",
			"err = writeExport(os.Stdout, id, files, ms.WriteExportFiles)",
			"err = writeExport(os.Stdout, id, append(files, mission.TrackedFile{Path: contractPath, Data: []byte(fmt.Sprint(*c))}), ms.WriteExportFiles)",
			"cmd/ethos.runMissionExport",
		},
		{
			"the global audit rewrite writes the lines it read, not the redacted ones",
			"internal/auditimport/import.go",
			"\t\tbuf.Write(l.Raw)\n\t\tbuf.WriteByte('\\n')",
			"\t\tbuf.Write(lines[i].Raw)\n\t\tbuf.WriteByte('\\n')",
			"internal/auditimport.redactFileInPlace",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sources := loadSources(t, "../..")
			orig, ok := sources[tc.file]
			require.True(t, ok, tc.file)
			require.Contains(t, orig, tc.from, "the mutation must replace real production text")
			assert.Empty(t, checkWriters(scanSources(t, sources), writerRegistry, outOfScopePackages, chokePoints))
			sources[tc.file] = strings.Replace(orig, tc.from, tc.to, 1)
			bad := strings.Join(checkWriters(scanSources(t, sources), writerRegistry, outOfScopePackages, chokePoints), "\n")
			assert.Contains(t, bad, tc.want, "the checker accepted the mutant")
		})
	}
}
