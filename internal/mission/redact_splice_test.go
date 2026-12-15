package mission

import (
	"maps"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestScanSourcesSpliceMatchesTheBaseline is the control for the mutant tests.
// A mutant's packages are type-checked again on their own and joined to the
// baseline load of every other package. If that join lost a call between the
// two loads, every "does not call X" mutant would pass without a mutation. A
// change that alters no code, in a package of each kind the registry covers,
// must therefore leave the scan clean and name the same functions with the
// same callees as the baseline.
func TestScanSourcesSpliceMatchesTheBaseline(t *testing.T) {
	base := scanSources(t, loadSources(t, "../.."))
	require.Empty(t, checkAll(base))
	for _, file := range []string{
		"internal/mission/trace.go",
		"internal/mission/store.go",
		"internal/hook/audit_publication.go",
		"internal/auditimport/import.go",
		"internal/provenance/publish.go",
		"internal/adr/repository.go",
		"internal/lineguard/audit_content.go",
		"cmd/ethos/mission.go",
	} {
		t.Run(file, func(t *testing.T) {
			t.Parallel()
			sources := loadSources(t, "../..")
			src, ok := sources[file]
			require.True(t, ok, file)
			sources[file] = src + "\n// control: no code changes\n"
			got := scanSources(t, sources)
			assert.Empty(t, checkAll(got), "a comment-only change must not produce a finding")
			assert.Equal(t, slices.Sorted(maps.Keys(base)), slices.Sorted(maps.Keys(got)), "the spliced scan names the same functions")
			for k, fi := range base {
				g, ok := got[k]
				if !assert.True(t, ok, k) {
					continue
				}
				assert.Equal(t, summarize(fi), summarize(g), "what the scan records for %s", k)
			}
		})
	}
}

// funcSummary is what the writer check reads from a funcInfo, without the
// go/types objects, which differ between two loads.
type funcSummary struct {
	Prims, Opens, TakesData bool
	RefKeys, Callees        []string
	CalleeKeys              []string
	Calls, Payloads         int
}

func summarize(fi *funcInfo) funcSummary {
	return funcSummary{
		Prims: fi.prims, Opens: fi.opens, TakesData: fi.takesData,
		RefKeys:    slices.Sorted(maps.Keys(fi.refKeys)),
		Callees:    slices.Sorted(maps.Keys(fi.callees)),
		CalleeKeys: slices.Sorted(maps.Keys(fi.calleeKeys)),
		Calls:      len(fi.calls), Payloads: len(fi.payloads),
	}
}
