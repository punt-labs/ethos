package mission

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An out-of-scope package is skipped whole by the writer check. These probes put
// a mission-record write into one and expect the scan to report it.
func TestRealSourceMutants_OutOfScopeRecordWriter(t *testing.T) {
	for _, tc := range []struct{ name, src string }{
		{
			"a write to the path the mission store gives",
			"package enable\n\nimport (\n\t\"os\"\n\n\t\"github.com/punt-labs/ethos/v4/internal/mission\"\n)\n\n" +
				"func zzRecordWrite(s *mission.Store, id string, b []byte) error {\n\tp, err := s.ContractPath(id)\n\tif err != nil {\n\t\treturn err\n\t}\n\treturn os.WriteFile(p, b, 0o600)\n}\n",
		},
		{
			"a write to a hand-built record path",
			"package enable\n\nimport (\n\t\"os\"\n\t\"path/filepath\"\n)\n\n" +
				"func zzRecordWrite(root, id string, b []byte) error {\n\treturn os.WriteFile(filepath.Join(root, \".punt-labs\", \"ethos\", \"missions\", id, \"contract.yaml\"), b, 0o600)\n}\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sources := loadSources(t, "../..")
			require.Empty(t, checkAll(scanSources(t, sources)))
			sources["internal/enable/zz_record_writer.go"] = tc.src
			bad := strings.Join(checkAll(scanSources(t, sources)), "\n")
			assert.Contains(t, bad, "internal/enable.zzRecordWrite")
			assert.Contains(t, bad, "out-of-scope package")
		})
	}
}

func TestCheckOutOfScope(t *testing.T) {
	const src = "package q\nimport \"os\"\nfunc Plain(b []byte) error { return os.WriteFile(\"x\", b, 0o600) }\n" +
		"func Named(root string, b []byte) error { return os.WriteFile(root+\"/missions/m/contract.yaml\", b, 0o600) }\n" +
		"func Quiet() string { return \"missions\" }\n"
	funcs := scanFuncs(t, map[string]string{"internal/q/q.go": src})
	scope := map[string]string{"internal/q": "identity graph"}
	got := strings.Join(checkOutOfScope(funcs, scope, nil), "\n")
	assert.Contains(t, got, "internal/q.Named")
	assert.NotContains(t, got, "internal/q.Plain", "an ordinary out-of-scope writer passes")
	assert.NotContains(t, got, "internal/q.Quiet", "naming a record path without writing is not a write")

	assert.Empty(t, checkOutOfScope(funcs, scope, map[string]string{"internal/q.Named": "writes a fixture the test names missions"}))
	stale := strings.Join(checkOutOfScope(funcs, scope, map[string]string{
		"internal/q.Named": "fixture", "internal/q.Plain": "not a record writer"}), "\n")
	assert.Contains(t, stale, "stale outOfScopeWriters entry internal/q.Plain")
}
