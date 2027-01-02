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

// A record published before an item was given, or before its child started, is
// an earlier copy of the one next has written since.
func TestEarlierRun_ItemsNextHasWritten(t *testing.T) {
	head := `run: r-1
pipeline: p
template_hash: h
created_at: "2026-01-01T00:00:00Z"
leader: claude
`
	open := "stages:\n  - name: a\n    missions: [m-2026-01-01-001]\n  - name: b\n    after: a\n    pipeline: c\n"
	item := func(run, ticket, started string) string {
		return "      - ticket: " + ticket + "\n        run: " + run + "\n" + started
	}
	items := "    items:\n" + item("c-1", "PL-1", "")
	later := func(stage string) string { return head + "revision: 2\n" + open + stage }

	for name, tc := range map[string]struct {
		held, stored string
		want         bool
	}{
		"items given":                 {"", items, true},
		"nothing chosen":              {"", "    no_items: true\n", true},
		"a choice withdrawn":          {"    no_items: true\n", items, false},
		"a child started":             {items, "    items:\n" + item("c-1", "PL-1", "        started: true\n"), true},
		"another item added":          {items, items + item("c-2", "PL-2", ""), true},
		"an item changed":             {items, "    items:\n" + item("c-1", "PL-9", ""), false},
		"an unstarted item corrected": {items, "    items:\n" + item("c-1", "PL-1", "        context: again\n"), true},
		"a started item corrected": {"    items:\n" + item("c-1", "PL-1", "        started: true\n"),
			"    items:\n" + item("c-1", "PL-1", "        started: true\n        context: again\n"), false},
		"an item gone":      {items + item("c-2", "PL-2", ""), items, false},
		"a child unstarted": {"    items:\n" + item("c-1", "PL-1", "        started: true\n"), items, false},
	} {
		assert.Equal(t, tc.want, earlierRun("r-1", []byte(head+open+tc.held), []byte(later(tc.stored))), name)
	}
}
