package mission

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/redact"
)

// The writer scan proves every tracked write is fed by a choke point. These
// tests prove the choke points themselves: each is called on a fixture that
// holds a planted credential, address and home path, and none may survive. A
// redactor hollowed out to return its input passes the scan and fails here.

type plantedDoc struct {
	Context string   `yaml:"context" json:"context"`
	Notes   []string `yaml:"notes" json:"notes"`
}

// planted returns the three values every redactor must remove and a string that
// holds them.
func planted(t *testing.T) (values []string, text string) {
	t.Helper()
	r, err := NewPathRedactor(t.TempDir())
	require.NoError(t, err)
	tok := "ghp_" + strings.Repeat("a1B2", 9)
	addr := "person@example.com"
	home := r.Home + "/proj/notes.txt"
	return []string{tok, addr, r.Home}, "token=" + tok + " mail " + addr + " file " + home
}

func requireNone(t *testing.T, out string, values []string) {
	t.Helper()
	// Output emptied by a failure would pass the loop below for the wrong reason.
	assert.Contains(t, out, "mail", "the redactor dropped the surrounding text")
	for _, v := range values {
		assert.NotContains(t, out, v, "a planted value survived the choke point")
	}
}

func TestChokePoints_RemovePlantedValues(t *testing.T) {
	values, text := planted(t)
	doc := plantedDoc{Context: text, Notes: []string{text}}
	root := t.TempDir()
	r, err := NewPathRedactor(root)
	require.NoError(t, err)

	t.Run("RedactRecord", func(t *testing.T) {
		out, err := RedactRecord(root, doc)
		require.NoError(t, err)
		requireNone(t, out.Context+strings.Join(out.Notes, ""), values)
	})
	t.Run("RedactRecordNotify", func(t *testing.T) {
		out, _, err := RedactRecordNotify(root, doc)
		require.NoError(t, err)
		requireNone(t, out.Context+strings.Join(out.Notes, ""), values)
	})
	t.Run("RedactedYAML", func(t *testing.T) {
		out, err := RedactedYAML(root, doc)
		require.NoError(t, err)
		requireNone(t, string(out), values)
	})
	t.Run("RedactedYAMLNotify", func(t *testing.T) {
		out, _, err := RedactedYAMLNotify(root, doc)
		require.NoError(t, err)
		requireNone(t, string(out), values)
	})
	t.Run("PathRedactor.Content", func(t *testing.T) {
		requireNone(t, r.Content(text), values)
	})
	t.Run("PathRedactor.Body", func(t *testing.T) {
		requireNone(t, string(r.Body([]byte(text))), values)
	})
	t.Run("redactYAMLDoc", func(t *testing.T) {
		out, changed, err := redactYAMLDoc(r.Content, r.Path, reflect.TypeOf(plantedDoc{}), []byte("context: \""+text+"\"\nnotes:\n  - \""+text+"\"\n"))
		require.NoError(t, err)
		assert.True(t, changed)
		requireNone(t, string(out), values)
	})
	t.Run("redactJSONLines", func(t *testing.T) {
		out, changed, err := redactJSONLines(r.Content, r.Path, reflect.TypeOf(plantedDoc{}), []byte(`{"context":"`+text+`","notes":["`+text+`"]}`))
		require.NoError(t, err)
		assert.True(t, changed)
		requireNone(t, string(out), values)
	})
	t.Run("redact.Prose", func(t *testing.T) {
		requireNone(t, redact.Prose(text), values)
	})
}

// chokeProof names, for every choke point, the test that plants a value and
// asserts it is gone. A choke point added to chokePoints without a proof, or a
// proof that no longer exists, fails TestChokePointsHaveBehaviorProofs.
var chokeProof = map[string]string{
	"internal/mission.RedactedYAML":              "internal/mission.TestChokePoints_RemovePlantedValues",
	"internal/mission.RedactRecord":              "internal/mission.TestChokePoints_RemovePlantedValues",
	"internal/mission.RedactRecordNotify":        "internal/mission.TestChokePoints_RemovePlantedValues",
	"internal/mission.RedactedYAMLNotify":        "internal/mission.TestChokePoints_RemovePlantedValues",
	"internal/mission.redactYAMLDoc":             "internal/mission.TestChokePoints_RemovePlantedValues",
	"internal/mission.redactJSONLines":           "internal/mission.TestChokePoints_RemovePlantedValues",
	"internal/mission.PathRedactor.Body":         "internal/mission.TestChokePoints_RemovePlantedValues",
	"internal/mission.PathRedactor.Content":      "internal/mission.TestChokePoints_RemovePlantedValues",
	"internal/redact.Prose":                      "internal/mission.TestChokePoints_RemovePlantedValues",
	"internal/mission.Store.prepareTraceSummary": "internal/mission.TestHandleFields_CredentialShapedHandleIsRedacted",
	// The three snapshot functions build the --full export; the export test
	// plants a path, an address and a credential in the prompt, reflection and
	// events, runs the real command and reads the files it writes.
	"internal/mission.Store.SnapshotFullTrace":     "cmd/ethos.TestMissionExportFull_RedactsPlantedValues",
	"internal/mission.Store.snapshotExportPrompts": "cmd/ethos.TestMissionExportFull_RedactsPlantedValues",
	"internal/mission.Store.snapshotExportEvents":  "internal/mission.TestFullExportEventsRedactionAndRefusal",
	"internal/hook.redactToolInput":                "internal/lineguard.TestChokePoints_RemovePlantedValues",
	"internal/hook.redactToolInputQuiet":           "internal/lineguard.TestChokePoints_RemovePlantedValues",
	"internal/hook.redactReason":                   "internal/hook.TestChokePoints_RemovePlantedValues",
	"internal/hook.redactLegacyLines":              "internal/auditimport.TestChokePoints_RemovePlantedValues",
	"internal/auditimport.RedactLegacyLines":       "internal/auditimport.TestChokePoints_RemovePlantedValues",
	"internal/hook.buildAuditEntryNote":            "internal/hook.TestChokePoints_AuditEntryNoteRemovesPlantedValues",
}

func TestChokePointsHaveBehaviorProofs(t *testing.T) {
	for k := range chokePoints {
		assert.Contains(t, chokeProof, k, "choke point %s has no test that plants a value and asserts it is removed", k)
	}
	for k, proof := range chokeProof {
		assert.Contains(t, chokePoints, k, "chokeProof names %s, which is not a choke point", k)
		dot := strings.LastIndex(proof, ".")
		dir, fn := proof[:dot], proof[dot+1:]
		assert.True(t, declaresTest(t, filepath.Join("..", "..", filepath.FromSlash(dir)), fn), "proof %s does not exist", proof)
	}
}

// declaresTest reports whether a _test.go file of dir declares func name.
func declaresTest(t *testing.T, dir, name string) bool {
	t.Helper()
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, e.Name()), nil, 0)
		require.NoError(t, err)
		for _, d := range f.Decls {
			if fd, ok := d.(*ast.FuncDecl); ok && fd.Recv == nil && fd.Name.Name == name {
				return true
			}
		}
	}
	return false
}
