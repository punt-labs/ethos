package mcp

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestPipelineTool_InstantiateRejectsWrongTypedArguments: a present argument
// of the wrong type is an error naming it. It is never dropped, defaulted,
// or coerced into a real mission.
func TestPipelineTool_InstantiateRejectsWrongTypedArguments(t *testing.T) {
	tests := []struct {
		name string
		arg  string
		val  any
		want string
	}{
		{"dry_run number", "dry_run", 1, "dry_run must be a boolean"},
		{"dry_run yes", "dry_run", "yes", "dry_run must be a boolean"},
		{"dry_run true string", "dry_run", "true", "dry_run must be a boolean"},
		{"id number", "id", 42, "id must be a string"},
		{"worker list", "worker", []any{"bwk"}, "worker must be a string"},
		{"evaluator number", "evaluator", 3, "evaluator must be a string"},
		{"leader number", "leader", 5, "leader must be a string"},
		{"name number", "name", 5, "name must be a string"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, c := pipelineFixture(t)
			text, isErr := callVia(t, c, "pipeline", instantiateArgs(map[string]any{tt.arg: tt.val}))
			assert.True(t, isErr, text)
			assert.Contains(t, text, tt.want)
			ids, err := h.missionStore.List()
			require.NoError(t, err)
			assert.Empty(t, ids, "a refused argument must create nothing")
		})
	}
}

func TestPipelineTool_ShowRejectsNonStringName(t *testing.T) {
	_, c := pipelineFixture(t)
	text, isErr := callVia(t, c, "pipeline", map[string]any{"method": "show", "name": 5})
	assert.True(t, isErr, text)
	assert.Contains(t, text, "name must be a string")
}

// TestPipelineTool_NoHomeDirectory: with no home directory the global layer
// cannot be located. Every method says so; none falls through to "pipeline
// not found" or drops the layer from the list.
func TestPipelineTool_NoHomeDirectory(t *testing.T) {
	_, c := pipelineFixture(t)
	t.Setenv("HOME", "")
	for name, args := range map[string]map[string]any{
		"list":        {"method": "list"},
		"show":        {"method": "show", "name": "standard"},
		"instantiate": instantiateArgs(map[string]any{"name": "standard"}),
	} {
		text, isErr := callVia(t, c, "pipeline", args)
		assert.True(t, isErr, "%s: %s", name, text)
		assert.Contains(t, text, "home directory", name)
		assert.NotContains(t, text, "not found", name)
	}
}

// TestPipelineTool_DescriptionStatesPartialCreate: the overlap check runs
// per stage inside Store.Create, so a later stage can fail after earlier
// ones are stored. The description must say so and must not promise
// all-or-nothing.
func TestPipelineTool_DescriptionStatesPartialCreate(t *testing.T) {
	desc := (&Handler{}).pipelineTool().Description
	assert.NotContains(t, desc, "no mission is created")
	assert.Contains(t, desc, "a later stage can fail after earlier stages were stored")
}
