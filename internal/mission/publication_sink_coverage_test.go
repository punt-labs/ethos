package mission

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// Exercise the real registry and checker, not a parallel list of sinks. These
// helpers install payloads through function-valued primitives or Git stdin, so
// a new caller must be discovered even without a direct os write primitive. Each
// row is a function added to the real package that owns the helper (an
// unexported helper is callable only there) and type-checked with it.
func TestPublicationHelperCallersRequireGuardedPayload(t *testing.T) {
	root := "../.."
	for _, tc := range []struct {
		dir, key, imports, call string
	}{
		{"internal/mission", "internal/mission.stray", "", `writeContractBytes("p", PAYLOAD)`},
		{"internal/mission", "internal/mission.stray", "", `writeContractBytesWithOutcome("p", PAYLOAD, nil)`},
		{"internal/mission", "internal/mission.stray", "", `restoreAtomicFile("d", "x", "p", PAYLOAD)`},
		{"internal/mission", "internal/mission.stray", "", `installAtomicFile("d", "x", "p", PAYLOAD)`},
		{"internal/hook", "internal/hook.stray", `"github.com/punt-labs/ethos/v4/internal/audit"; "github.com/punt-labs/ethos/v4/internal/layout"`, `var pol layout.Policy; audit.WriteLocalAtomic(pol, "p", PAYLOAD)`},
		{"internal/provenance", "internal/provenance.stray", "", `Publisher{}.installFile("p", PAYLOAD)`},
		{"internal/provenance", "internal/provenance.stray", `"context"`, `Repository{}.stageBytes(context.Background(), "p", PAYLOAD)`},
	} {
		for _, mode := range []string{"raw", "guarded", "decoy"} {
			t.Run(tc.dir+"/"+tc.call+"/"+mode, func(t *testing.T) {
				t.Parallel()
				redactor, imports := "RedactedYAML", tc.imports
				if tc.dir != "internal/mission" && mode != "raw" {
					redactor = "mission.RedactedYAML"
					if imports != "" {
						imports += "; "
					}
					imports += `"github.com/punt-labs/ethos/v4/internal/mission"`
				}
				payload, prefix := "raw", ""
				switch mode {
				case "guarded":
					payload, prefix = "guarded", "guarded, _ := "+redactor+"(\"\", raw); "
				case "decoy":
					prefix = "_, _ = " + redactor + "(\"\", raw); "
				}
				pkg := tc.dir[strings.LastIndex(tc.dir, "/")+1:]
				src := "package " + pkg + "\nimport (" + imports + ")\nfunc stray(raw []byte) { " + prefix + strings.ReplaceAll(tc.call, "PAYLOAD", payload) + " }\n"
				sources := loadSources(t, root)
				sources[tc.dir+"/coverage_mutant.go"] = src
				bad := checkWriters(scanSources(t, sources), writerRegistry, outOfScopePackages, chokePoints)
				var mutantFindings []string
				for _, finding := range bad {
					if strings.Contains(finding, tc.key) {
						mutantFindings = append(mutantFindings, finding)
					}
				}
				if mode == "guarded" {
					require.Empty(t, bad, "guarded data must remain admissible")
				} else {
					require.NotEmpty(t, mutantFindings, "a raw helper wrapper must fail the actual registry checker")
				}
			})
		}
	}
}
