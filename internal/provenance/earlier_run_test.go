package provenance

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// A record published while a stage waited is an earlier copy of the one next
// has written since.
func TestEarlierRun_StagesNextHasWritten(t *testing.T) {
	head := `run: r-1
pipeline: p
template_hash: h
created_at: "2026-01-01T00:00:00Z"
leader: claude
`
	open := "stages:\n  - name: a\n    missions: [m-2026-01-01-001]\n"
	planned := "  - name: b\n    after: a\n    plan:\n      type: implement\n      worker: w\n      evaluator: e\n" +
		"      write_set: [x]\n      success_criteria: [ok]\n      budget: {rounds: 1}\n"
	held := head + open + planned
	later := func(stage string) string { return head + "revision: 1\n" + open + stage }

	for name, tc := range map[string]struct {
		stored string
		want   bool
	}{
		"an ID is reserved":    {later(planned + "    creating: m-2026-01-01-002\n"), true},
		"the mission is made":  {later("  - name: b\n    after: a\n    missions: [m-2026-01-01-002]\n"), true},
		"the plan is another":  {later(strings.Replace(planned, "worker: w", "worker: z", 1)), false},
		"no write was counted": {held, false},
	} {
		assert.Equal(t, tc.want, earlierRun("r-1", []byte(held), []byte(tc.stored)), name)
	}
}
