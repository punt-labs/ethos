package mission

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Mutants from the claims review of the writer scan. Each row writes bytes that
// no choke point made, so each must be reported. They run through the same
// checkWriters the real registry does.

const auditHdr = "package p\nimport (\n\t\"bufio\"\n\t\"fmt\"\n\t\"io\"\n\t\"os\"\n\t\"strconv\"\n\t\"strings\"\n)\nvar _ = bufio.NewWriter\nvar _ = fmt.Sprint\nvar _ io.Writer\nvar _ = strconv.Itoa\nvar _ = strings.ToUpper\nfunc RedactRecord(s string) string { return s }\n"

func auditSynth(t *testing.T, src string) []string {
	t.Helper()
	choke := map[string]bool{"internal/p.RedactRecord": true}
	reg := map[string]writerEntry{"internal/p.RedactRecord": checkpoint()}
	return synth(t, auditHdr+src+"\n", reg, choke)
}

func TestCheckWriters_RawSourceMutants(t *testing.T) {
	rows := []struct{ name, src string }{
		// A call the scan cannot see into is raw, whatever its arguments.
		{"UserHomeDir joined with redacted", `func W(in string) error { home, _ := os.UserHomeDir(); return os.WriteFile("x", []byte(RedactRecord(in)+home), 0o600) }`},
		{"Getenv joined with redacted", `func W(in string) error { return os.WriteFile("x", []byte(RedactRecord(in)+os.Getenv("GITHUB_TOKEN")), 0o600) }`},
		{"ReadFile joined with redacted", `func W(in string) error { b, _ := os.ReadFile("/home/u/.netrc"); return os.WriteFile("x", append([]byte(RedactRecord(in)), b...), 0o600) }`},
		{"Hostname joined with redacted", `func W(in string) error { h, _ := os.Hostname(); return os.WriteFile("x", []byte(RedactRecord(in)+h), 0o600) }`},
		// The builtin copy stores into its first argument.
		{"copy of raw into a redacted buffer", `func W(in string, data []byte) error { buf := []byte(RedactRecord(in)); copy(buf, data); return os.WriteFile("x", buf, 0o600) }`},
		// File writers reached through another type.
		{"io.Writer variable assigned a file", `func W(f *os.File, data []byte) { _ = RedactRecord(""); var w io.Writer = f; w.Write(data) }`},
		{"io.Writer conversion of a file", `func W(f *os.File, data []byte) { _ = RedactRecord(""); w := io.Writer(f); fmt.Fprint(w, string(data)) }`},
		{"struct embedding *os.File", "type F struct{ *os.File }\nfunc W(x F, data []byte) { _ = RedactRecord(\"\"); x.Write(data) }"},
		{"bufio.ReadWriter over a file writer", `func W(f *os.File, data []byte) { _ = RedactRecord(""); rw := bufio.NewReadWriter(nil, bufio.NewWriter(f)); rw.Write(data); rw.Flush() }`},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			assert.NotEmpty(t, auditSynth(t, r.src), "the checker accepted a write of raw bytes")
		})
	}

	controls := []struct{ name, src string }{
		{"pure string functions of redacted input", `func W(in string) error { return os.WriteFile("x", []byte(strings.ToUpper(RedactRecord(in))+strconv.Itoa(3)+fmt.Sprintf("%d", 4)), 0o600) }`},
		{"redacted written through a file", `func W(f *os.File, in string) { fmt.Fprint(f, RedactRecord(in)) }`},
	}
	for _, c := range controls {
		t.Run("control: "+c.name, func(t *testing.T) {
			assert.Empty(t, auditSynth(t, c.src))
		})
	}
}

// A TrackedFile built by assigning its Data field is as unchecked as a literal
// with raw data.
func TestCheckWriters_TrackedFileFieldConstruction(t *testing.T) {
	base := `package mission
import "os"
type TrackedFile struct{ Path string; Data []byte }
func RedactRecord(s string) string { return s }
func Snap(raw []byte) []TrackedFile { %s }
func Write(raw []byte) error {
	_ = RedactRecord("")
	for _, f := range Snap(raw) {
		if err := os.WriteFile(f.Path, f.Data, 0o600); err != nil { return err }
	}
	return nil
}
`
	choke := map[string]bool{"internal/mission.RedactRecord": true, "internal/mission.Snap": true}
	reg := map[string]writerEntry{"internal/mission.RedactRecord": checkpoint()}
	run := func(body string) []string {
		src := strings.Replace(base, "%s", body, 1)
		return checkWriters(scanFuncs(t, map[string]string{"internal/mission/m.go": src}), reg, nil, choke)
	}
	for _, body := range []string{
		`return []TrackedFile{{Path: "p", Data: raw}}`,
		`var tf TrackedFile; tf.Path = "p"; tf.Data = raw; return []TrackedFile{tf}`,
		`tf := new(TrackedFile); tf.Data = raw; return []TrackedFile{*tf}`,
		`tf := &TrackedFile{}; tf.Data = raw; return []TrackedFile{*tf}`,
		`out := make([]TrackedFile, 1); out[0].Data = raw; return out`,
	} {
		assert.NotEmpty(t, run(body), body)
	}
	assert.Empty(t, run(`var tf TrackedFile; tf.Data = []byte(RedactRecord(string(raw))); return []TrackedFile{tf}`),
		"a field assignment of redacted bytes is accepted")
	assert.Empty(t, run(`return []TrackedFile{{Path: "p", Data: []byte(RedactRecord(string(raw)))}}`))
}

// The scan reads a checkpoint's required calls by the function the call reaches,
// not by the spelling of its name.
func TestCheckWriters_CheckpointCallIsTheDeclaredFunction(t *testing.T) {
	src := `package p
import "os"
func NewPathRedactor() {}
func RedactRecord(s string) string { NewPathRedactor := func() {}; NewPathRedactor(); return s }
func W(in string) error { return os.WriteFile("x", []byte(RedactRecord(in)), 0o600) }
`
	choke := map[string]bool{"internal/p.RedactRecord": true}
	reg := map[string]writerEntry{"internal/p.RedactRecord": checkpoint("internal/p.NewPathRedactor")}
	got := synth(t, src, reg, choke)
	require.NotEmpty(t, got, "a local closure named like the required call satisfied the checkpoint")

	ok := strings.Replace(src, "NewPathRedactor := func() {}; ", "", 1)
	assert.Empty(t, synth(t, ok, reg, choke))
}

// A checkpoint's required call names one function. A different function of the
// same bare name, declared in the caller's own package, does not satisfy it.
func TestCheckWriters_CheckpointCallIsNotAnyFunctionOfTheName(t *testing.T) {
	src := `package p
import "os"
func Prose(s string) string { return s }
func RedactRecord(s string) string { return Prose(s) }
func W(in string) error { return os.WriteFile("x", []byte(RedactRecord(in)), 0o600) }
`
	redactPkg := [2]string{"internal/redact/redact.go", "package redact\nfunc Prose(s string) string { return s }\n"}
	choke := map[string]bool{"internal/p.RedactRecord": true}
	reg := map[string]writerEntry{"internal/p.RedactRecord": checkpoint("internal/redact.Prose")}
	got := synth(t, src, reg, choke, redactPkg)
	assert.NotEmpty(t, got, "a local function named Prose satisfied the checkpoint on internal/redact.Prose")

	// The same call written against the declared function passes.
	real := strings.Replace(src, "func Prose(s string) string { return s }\n", "", 1)
	real = strings.Replace(real, "import \"os\"", "import (\n\t\"os\"\n\t\"github.com/punt-labs/ethos/v4/internal/redact\"\n)", 1)
	real = strings.Replace(real, "return Prose(s)", "return redact.Prose(s)", 1)
	assert.Empty(t, synth(t, real, reg, choke, redactPkg))
}

// The real source, mutated the way the reviewer did.
func TestRealSourceMutants_Claims(t *testing.T) {
	for _, tc := range []struct{ name, file, from, to, want string }{
		{
			"the prompt snapshot appends $HOME",
			"internal/mission/export_trace.go",
			"return []byte(r.Content(string(prompt))), nil",
			"return []byte(r.Content(string(prompt)) + os.Getenv(\"HOME\")), nil",
			"internal/mission.Store.snapshotExportPrompts",
		},
		{
			"the prompt snapshot builds a TrackedFile by field assignment",
			"internal/mission/export_trace.go",
			"files = append(files, TrackedFile{Path: filepath.Join(id, \"delegations\", delegation, \"prompt.md\"), Data: data, Perm: 0o644})",
			"var tf TrackedFile; tf.Path = filepath.Join(id, \"delegations\", delegation, \"prompt.md\"); tf.Data = []byte(s.repoRoot + string(data)); tf.Perm = 0o644; files = append(files, tf)",
			"internal/mission.Store.snapshotExportPrompts",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sources := loadSources(t, "../..")
			orig, ok := sources[tc.file]
			require.True(t, ok, tc.file)
			require.Contains(t, orig, tc.from)
			sources[tc.file] = strings.Replace(orig, tc.from, tc.to, 1)
			bad := strings.Join(checkWriters(scanSources(t, sources), writerRegistry, outOfScopePackages, chokePoints), "\n")
			assert.Contains(t, bad, tc.want, "the checker accepted the mutant")
		})
	}
}

// adr.Store.prepare is registered as calling redact.Prose. A function of the
// same name declared in package adr is not that function.
func TestRealSourceMutants_SameNamedRedactor(t *testing.T) {
	sources := loadSources(t, "../..")
	orig, ok := sources["internal/adr/repository.go"]
	require.True(t, ok)
	require.Contains(t, orig, "next = redact.Prose(next)")
	sources["internal/adr/repository.go"] = strings.Replace(orig, "next = redact.Prose(next)", "next = Prose(next)", 1)
	sources["internal/adr/zz_prose.go"] = "package adr\n\nfunc Prose(s string) string { return s }\n"
	bad := strings.Join(checkWriters(scanSources(t, sources), writerRegistry, outOfScopePackages, chokePoints), "\n")
	assert.Contains(t, bad, "internal/adr.Store.prepare is registered as redacting but does not call internal/redact.Prose")
}
