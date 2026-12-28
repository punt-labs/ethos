package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/punt-labs/ethos/v4/internal/hook"

	mcplib "github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestPipelineTool_StartRejectsWrongTypedArguments: a present argument
// of the wrong type is an error naming it. It is never dropped, defaulted,
// or coerced into a real mission.
func TestPipelineTool_StartRejectsWrongTypedArguments(t *testing.T) {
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
			text, isErr := callVia(t, c, "pipeline", startArgs(map[string]any{tt.arg: tt.val}))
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
		"list":  {"method": "list"},
		"show":  {"method": "show", "name": "build"},
		"start": startArgs(map[string]any{"name": "build"}),
	} {
		text, isErr := callVia(t, c, "pipeline", args)
		assert.True(t, isErr, "%s: %s", name, text)
		assert.Contains(t, text, "home directory", name)
		assert.NotContains(t, text, "not found", name)
	}
}

// TestPipelineTool_DescriptionStatesChecks: every stage is checked before
// any is created, dry_run included, but a concurrent create or an I/O
// failure can still leave earlier stages stored. The description says both
// and does not promise all-or-nothing.
func TestPipelineTool_DescriptionStatesChecks(t *testing.T) {
	desc := (&Handler{}).pipelineTool().Description
	assert.NotContains(t, desc, "no mission is created")
	assert.NotContains(t, desc, "checks only")
	for _, arg := range []string{"stage_workers", "stage_evaluators", "context", "ticket", "budget_minutes"} {
		assert.Contains(t, desc, arg)
	}
	assert.Contains(t, desc, "every stage is checked")
	assert.Contains(t, desc, "dry_run runs the same checks")
	assert.Contains(t, desc, "only a mission another process stores in the meantime, or an I/O failure, can leave earlier stages stored")
	assert.Contains(t, desc, "names every stage that fails")
}

// wireDispatch is the wire shape of mission dispatch: the contract plus the
// warnings the call returned.
type wireDispatch struct {
	MissionID   string   `json:"mission_id"`
	WriteSet    []string `json:"write_set"`
	ExtractInto []string `json:"extract_into"`
	Warnings    []string `json:"warnings"`
}

// TestMissionTool_DispatchSplitsWriteSet: the CLI splits each --write-set
// value on commas and whitespace and says so. MCP takes the same elements
// the same way, so "a.go b.go" is two entries on both surfaces.
func TestMissionTool_DispatchSplitsWriteSet(t *testing.T) {
	h, c := pipelineFixture(t)
	text, isErr := callVia(t, c, "mission", dispatchArgs(map[string]any{
		"write_set": []any{"a.go b.go", "c/"},
	}))
	require.False(t, isErr, text)
	var got wireDispatch
	require.NoError(t, json.Unmarshal([]byte(text), &got))
	assert.Equal(t, []string{"a.go", "b.go", "c/"}, got.WriteSet)
	assert.Contains(t, strings.Join(got.Warnings, "\n"), `write_set split into 2 entries: "a.go", "b.go"`)

	stored, err := h.missionStore.Load(got.MissionID)
	require.NoError(t, err)
	assert.Equal(t, []string{"a.go", "b.go", "c/"}, stored.WriteSet)
}

func TestMissionTool_DispatchTakesExtractInto(t *testing.T) {
	h, c := pipelineFixture(t)
	text, isErr := callVia(t, c, "mission", dispatchArgs(map[string]any{
		"extract_into": []any{"docs/new one/more"},
	}))
	require.False(t, isErr, text)
	var got wireDispatch
	require.NoError(t, json.Unmarshal([]byte(text), &got))
	assert.Equal(t, []string{"docs/new", "one/more"}, got.ExtractInto)
	assert.Contains(t, strings.Join(got.Warnings, "\n"), "extract_into split into 2 entries")

	stored, err := h.missionStore.Load(got.MissionID)
	require.NoError(t, err)
	assert.Equal(t, []string{"docs/new", "one/more"}, stored.ExtractInto)
}

func TestMissionTool_DispatchRejectsWrongTypedExtractInto(t *testing.T) {
	h, c := pipelineFixture(t)
	text, isErr := callVia(t, c, "mission", dispatchArgs(map[string]any{"extract_into": "docs/new"}))
	assert.True(t, isErr, text)
	assert.Contains(t, text, "extract_into")
	ids, err := h.missionStore.List()
	require.NoError(t, err)
	assert.Empty(t, ids)
}

// TestFormatters_CoverEveryRegisteredMethod: the PostToolUse formatter falls
// back to a 200-character cut for a method it has no case for. Add a method
// to the mission or pipeline tool without a formatter, or leave a formatter
// for a method the tool does not declare, and this fails.
func TestFormatters_CoverEveryRegisteredMethod(t *testing.T) {
	_, c := pipelineFixture(t)
	tools, err := c.ListTools(context.Background(), mcplib.ListToolsRequest{})
	require.NoError(t, err)
	seen := map[string]int{}
	for _, tool := range tools.Tools {
		if tool.Name != "mission" && tool.Name != "pipeline" {
			continue
		}
		prop, ok := tool.InputSchema.Properties["method"].(map[string]any)
		require.True(t, ok, "%s has no method property", tool.Name)
		enum, ok := prop["enum"].([]any)
		require.True(t, ok, "%s method has no enum", tool.Name)
		var declared []string
		for _, m := range enum {
			method, _ := m.(string)
			declared = append(declared, method)
			seen[tool.Name]++
			assert.True(t, hook.MethodFormatted(tool.Name, method),
				"%s method %q has no formatter in internal/hook/format_output.go", tool.Name, method)
		}
		assert.Subset(t, declared, hook.FormattedMethods(tool.Name),
			"%s has a formatter in internal/hook/format_output.go for a method it does not declare", tool.Name)
	}
	assert.Positive(t, seen["mission"], "mission tool not found")
	assert.Positive(t, seen["pipeline"], "pipeline tool not found")
}
