package mission

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDispatchSpec_Validate(t *testing.T) {
	ok := DispatchSpec{Worker: "bwk", Evaluator: "djb", WriteSet: []string{"a/"}, Criteria: []string{"c"}}
	require.NoError(t, ok.Validate())

	for name, mut := range map[string]func(*DispatchSpec){
		"worker":    func(d *DispatchSpec) { d.Worker = " " },
		"evaluator": func(d *DispatchSpec) { d.Evaluator = "" },
		"write_set": func(d *DispatchSpec) { d.WriteSet = nil },
		"criteria":  func(d *DispatchSpec) { d.Criteria = nil },
	} {
		t.Run(name, func(t *testing.T) {
			d := ok
			mut(&d)
			err := d.Validate()
			require.Error(t, err)
			assert.Contains(t, err.Error(), name)
		})
	}
}

func TestDispatchSpec_Contract(t *testing.T) {
	crit := []string{"one", "two"}
	d := DispatchSpec{
		Leader: "claude", Worker: "bwk", Evaluator: "djb",
		WriteSet: []string{"a/"}, ExtractInto: []string{"b/"}, Criteria: crit,
		Context: "ctx", Type: "design", Ticket: "PL-9", Budget: 4,
	}
	c := d.Contract()
	assert.Equal(t, "claude", c.Leader)
	assert.Equal(t, "bwk", c.Worker)
	assert.Equal(t, "djb", c.Evaluator.Handle)
	assert.Equal(t, []string{"a/"}, c.WriteSet)
	assert.Equal(t, []string{"b/"}, c.ExtractInto)
	assert.Equal(t, crit, c.SuccessCriteria)
	assert.Equal(t, "ctx", c.Context)
	assert.Equal(t, "design", c.Type)
	assert.Equal(t, "PL-9", c.Inputs.Ticket)
	assert.Equal(t, 4, c.Budget.Rounds)
	assert.True(t, c.Budget.ReflectionAfterEach)

	c.SuccessCriteria[0] = "changed"
	assert.Equal(t, "one", crit[0], "the contract must not alias the caller's criteria")
}

func TestQuoteEntries(t *testing.T) {
	assert.Equal(t, `"zz", "space/dir.md"`, QuoteEntries([]string{"zz", "space/dir.md"}))
	assert.Equal(t, "", QuoteEntries(nil))
}
