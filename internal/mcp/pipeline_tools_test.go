package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/punt-labs/ethos/v4/internal/hook"
	"github.com/punt-labs/ethos/v4/internal/identity"
	"github.com/punt-labs/ethos/v4/internal/mission"
	"github.com/punt-labs/ethos/v4/internal/team"

	"github.com/mark3labs/mcp-go/client"
	mcplib "github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testPipelineYAML is a two-stage pipeline: verify depends on build, and
// the two write_sets are disjoint so the stages never conflict with each
// other.
const testPipelineYAML = `name: ship
description: Build then verify, for the MCP tool tests
stages:
  - name: build
    archetype: implement
    budget:
      rounds: 2
      reflection_after_each: true
    write_set:
      - "{target}/build.go"
    success_criteria:
      - builds
  - name: verify
    archetype: implement
    budget:
      rounds: 2
      reflection_after_each: true
    inputs_from: build
    write_set:
      - "{target}/verify.go"
    success_criteria:
      - verified
`

// pipelineClient registers h's tools on a server and returns a client
// connected to it, so tests go through the wire protocol the agent uses
// and not through handler methods.
func pipelineClient(t *testing.T, h *Handler) *client.Client {
	t.Helper()
	srv := mcpserver.NewMCPServer("test", "0.0.0", mcpserver.WithToolCapabilities(true))
	h.RegisterTools(srv)
	c, err := client.NewInProcessClient(srv)
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() })
	ctx := context.Background()
	require.NoError(t, c.Start(ctx))
	init := mcplib.InitializeRequest{}
	init.Params.ProtocolVersion = mcplib.LATEST_PROTOCOL_VERSION
	init.Params.ClientInfo = mcplib.Implementation{Name: "test", Version: "0.0.0"}
	_, err = c.Initialize(ctx, init)
	require.NoError(t, err)
	return c
}

// callVia calls tool through c and returns the result text and IsError.
func callVia(t *testing.T, c *client.Client, tool string, args map[string]any) (string, bool) {
	t.Helper()
	req := mcplib.CallToolRequest{}
	req.Params.Name = tool
	req.Params.Arguments = args
	res, err := c.CallTool(context.Background(), req)
	if err != nil {
		// An unknown tool surfaces as a protocol error; report it as a failure
		// result so tests can assert on the message.
		return err.Error(), true
	}
	require.NotEmpty(t, res.Content)
	tc, ok := res.Content[0].(mcplib.TextContent)
	require.True(t, ok, "expected TextContent, got %T", res.Content[0])
	return tc.Text, res.IsError
}

// pipelineFixture is a handler whose HOME holds the test pipeline in the
// global layer (the layer `ethos pipeline` reads outside a repo).
func pipelineFixture(t *testing.T) (*Handler, *client.Client) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".punt-labs", "ethos", "pipelines")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "ship.yaml"), []byte(testPipelineYAML), 0o644))
	h := testHandlerWithMissions(t)
	return h, pipelineClient(t, h)
}

func TestPipelineTool_Registered(t *testing.T) {
	_, c := pipelineFixture(t)
	tools, err := c.ListTools(context.Background(), mcplib.ListToolsRequest{})
	require.NoError(t, err)
	var names []string
	for _, tool := range tools.Tools {
		names = append(names, tool.Name)
	}
	assert.Contains(t, names, "pipeline")
}

func TestPipelineTool_List(t *testing.T) {
	_, c := pipelineFixture(t)
	text, isErr := callVia(t, c, "pipeline", map[string]any{"method": "list"})
	require.False(t, isErr, text)
	var got struct {
		Pipelines []struct {
			Name        string `json:"name"`
			Description string `json:"description"`
			Stages      int    `json:"stages"`
		} `json:"pipelines"`
		Warnings []string `json:"warnings"`
	}
	require.NoError(t, json.Unmarshal([]byte(text), &got))
	require.Len(t, got.Pipelines, 13, "the fixture and the built-in ones")
	// The machine's own templates follow the built-in ones.
	last := got.Pipelines[len(got.Pipelines)-1]
	assert.Equal(t, "ship", last.Name)
	assert.Equal(t, 2, last.Stages)
	assert.Contains(t, last.Description, "Build then verify")
	assert.Empty(t, got.Warnings)
}

func TestPipelineTool_ListReportsBrokenPipeline(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".punt-labs", "ethos", "pipelines")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "ship.yaml"), []byte(testPipelineYAML), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "broken.yaml"), []byte("name: [unclosed\n"), 0o644))
	c := pipelineClient(t, testHandlerWithMissions(t))

	text, isErr := callVia(t, c, "pipeline", map[string]any{"method": "list"})
	require.False(t, isErr, text)
	var got struct {
		Pipelines []struct{ Name string } `json:"pipelines"`
		Warnings  []string                `json:"warnings"`
	}
	require.NoError(t, json.Unmarshal([]byte(text), &got))
	require.Len(t, got.Pipelines, 13, "the good and built-in pipelines still list")
	require.Len(t, got.Warnings, 1, "the broken one is named, not dropped silently")
	assert.Contains(t, got.Warnings[0], "broken")
}

func TestPipelineTool_Show(t *testing.T) {
	_, c := pipelineFixture(t)
	text, isErr := callVia(t, c, "pipeline", map[string]any{"method": "show", "name": "ship"})
	require.False(t, isErr, text)
	var p mission.Pipeline
	require.NoError(t, json.Unmarshal([]byte(text), &p))
	assert.Equal(t, "ship", p.Name)
	require.Len(t, p.Stages, 2)
	assert.Equal(t, "verify", p.Stages[1].Name)
	assert.Equal(t, "build", p.Stages[1].InputsFrom)
}

func TestPipelineTool_ShowUnknown(t *testing.T) {
	_, c := pipelineFixture(t)
	text, isErr := callVia(t, c, "pipeline", map[string]any{"method": "show", "name": "nope"})
	assert.True(t, isErr)
	assert.Contains(t, text, "nope")
}

func TestPipelineTool_ShowRequiresName(t *testing.T) {
	_, c := pipelineFixture(t)
	text, isErr := callVia(t, c, "pipeline", map[string]any{"method": "show"})
	assert.True(t, isErr)
	assert.Contains(t, text, "name")
}

func TestPipelineTool_UnknownMethod(t *testing.T) {
	_, c := pipelineFixture(t)
	text, isErr := callVia(t, c, "pipeline", map[string]any{"method": "frobnicate"})
	assert.True(t, isErr)
	assert.Contains(t, text, "frobnicate")
}

// wireStart is the wire shape of pipeline start.
type wireStart struct {
	Pipeline string `json:"pipeline"`
	DryRun   bool   `json:"dry_run"`
	Missions []struct {
		Stage     string   `json:"stage"`
		ID        string   `json:"id"`
		Type      string   `json:"type"`
		DependsOn []string `json:"depends_on"`
	} `json:"missions"`
	Warnings []string `json:"warnings"`
}

func startArgs(extra map[string]any) map[string]any {
	args := map[string]any{
		"method":    "start",
		"name":      "ship",
		"leader":    "claude",
		"worker":    "bwk",
		"evaluator": "djb",
		"vars":      map[string]any{"target": "pkg/widget"},
	}
	for k, v := range extra {
		args[k] = v
	}
	return args
}

func TestPipelineTool_StartCreatesMissions(t *testing.T) {
	h, c := pipelineFixture(t)
	text, isErr := callVia(t, c, "pipeline", startArgs(map[string]any{"id": "ship-test-1"}))
	require.False(t, isErr, text)
	var got wireStart
	require.NoError(t, json.Unmarshal([]byte(text), &got))
	assert.Equal(t, "ship-test-1", got.Pipeline)
	assert.False(t, got.DryRun)
	require.Len(t, got.Missions, 2)
	assert.Equal(t, "build", got.Missions[0].Stage)
	assert.Equal(t, "verify", got.Missions[1].Stage)
	assert.Empty(t, got.Missions[1].ID, "verify has no mission yet")
	assert.Equal(t, []string{got.Missions[0].ID}, got.Missions[1].DependsOn,
		"verify waits on build's server-assigned mission ID")

	for _, m := range got.Missions[:1] {
		c, err := h.missionStore.Load(m.ID)
		require.NoError(t, err, "mission %s must be stored", m.ID)
		assert.Equal(t, "ship-test-1", c.Pipeline)
		assert.Equal(t, "bwk", c.Worker)
		assert.Equal(t, "claude", c.Leader)
		assert.NotEmpty(t, c.Evaluator.Hash, "evaluator must be pinned")
	}
	first, err := h.missionStore.Load(got.Missions[0].ID)
	require.NoError(t, err)
	assert.Equal(t, []string{"pkg/widget/build.go"}, first.WriteSet)
}

func TestPipelineTool_StartDryRunCreatesNothing(t *testing.T) {
	h, c := pipelineFixture(t)
	text, isErr := callVia(t, c, "pipeline", startArgs(map[string]any{"dry_run": true}))
	require.False(t, isErr, text)
	var got wireStart
	require.NoError(t, json.Unmarshal([]byte(text), &got))
	assert.True(t, got.DryRun)
	require.Len(t, got.Missions, 2)
	ids, err := h.missionStore.List()
	require.NoError(t, err)
	assert.Empty(t, ids, "dry_run must not create missions")
}

func TestPipelineTool_StartMissingWorkerCreatesNothing(t *testing.T) {
	h, c := pipelineFixture(t)
	args := startArgs(nil)
	delete(args, "worker")
	text, isErr := callVia(t, c, "pipeline", args)
	assert.True(t, isErr)
	assert.Contains(t, text, "no worker")
	ids, err := h.missionStore.List()
	require.NoError(t, err)
	assert.Empty(t, ids)
}

func TestPipelineTool_StartRequiresLeader(t *testing.T) {
	_, c := pipelineFixture(t)
	args := startArgs(nil)
	delete(args, "leader")
	text, isErr := callVia(t, c, "pipeline", args)
	assert.True(t, isErr)
	assert.Contains(t, text, "leader")
}

func TestPipelineTool_StartRejectsBadID(t *testing.T) {
	_, c := pipelineFixture(t)
	text, isErr := callVia(t, c, "pipeline", startArgs(map[string]any{"id": "Bad ID!"}))
	assert.True(t, isErr)
	assert.Contains(t, text, "id")
}

func TestPipelineTool_StartRefusesWriteSetOverlap(t *testing.T) {
	h, c := pipelineFixture(t)
	// An existing open mission already claims the first stage's file.
	_, isErr := callVia(t, c, "mission", map[string]any{
		"method":    "dispatch",
		"worker":    "bwk",
		"evaluator": "djb",
		"write_set": []any{"pkg/widget/build.go"},
		"criteria":  []any{"holds the claim"},
	})
	require.False(t, isErr)
	before, err := h.missionStore.List()
	require.NoError(t, err)

	text, isErr := callVia(t, c, "pipeline", startArgs(nil))
	assert.True(t, isErr, text)
	assert.Contains(t, text, "build.go")
	after, err := h.missionStore.List()
	require.NoError(t, err)
	assert.Equal(t, before, after, "an overlapping first stage must leave no new mission")
}

// dispatchArgs is a minimal valid mission dispatch.
func dispatchArgs(extra map[string]any) map[string]any {
	args := map[string]any{
		"method":    "dispatch",
		"worker":    "bwk",
		"evaluator": "djb",
		"write_set": []any{"internal/widget/"},
		"criteria":  []any{"make check passes", "the widget works"},
	}
	for k, v := range extra {
		args[k] = v
	}
	return args
}

func TestMissionTool_DispatchCreatesMission(t *testing.T) {
	h, c := pipelineFixture(t)
	text, isErr := callVia(t, c, "mission", dispatchArgs(map[string]any{
		"context": "why this exists",
		"ticket":  "PL-1",
		"budget":  3,
	}))
	require.False(t, isErr, text)
	var got mission.Contract
	require.NoError(t, json.Unmarshal([]byte(text), &got))
	require.NotEmpty(t, got.MissionID)
	assert.Equal(t, "bwk", got.Worker)
	assert.Equal(t, "djb", got.Evaluator.Handle)
	assert.NotEmpty(t, got.Evaluator.Hash, "evaluator must be pinned")
	assert.Equal(t, []string{"internal/widget/"}, got.WriteSet)
	assert.Equal(t, []string{"make check passes", "the widget works"}, got.SuccessCriteria)
	assert.Equal(t, "why this exists", got.Context)
	assert.Equal(t, "PL-1", got.Inputs.Ticket)
	assert.Equal(t, 3, got.Budget.Rounds)
	assert.True(t, got.Budget.ReflectionAfterEach)
	assert.Equal(t, "implement", got.Type, "type defaults to implement as in the CLI")

	stored, err := h.missionStore.Load(got.MissionID)
	require.NoError(t, err)
	assert.Equal(t, got.MissionID, stored.MissionID)
}

func TestMissionTool_DispatchDefaultsBudget(t *testing.T) {
	_, c := pipelineFixture(t)
	text, isErr := callVia(t, c, "mission", dispatchArgs(nil))
	require.False(t, isErr, text)
	var got mission.Contract
	require.NoError(t, json.Unmarshal([]byte(text), &got))
	assert.Equal(t, 2, got.Budget.Rounds, "budget defaults to 2 rounds as in the CLI")
}

func TestMissionTool_DispatchRequiredFields(t *testing.T) {
	for _, missing := range []string{"worker", "evaluator", "write_set", "criteria"} {
		t.Run(missing, func(t *testing.T) {
			_, c := pipelineFixture(t)
			args := dispatchArgs(nil)
			delete(args, missing)
			text, isErr := callVia(t, c, "mission", args)
			assert.True(t, isErr)
			assert.Contains(t, text, missing)
		})
	}
}

// TestMissionTool_DispatchRejectsWrongTypes: a present argument of the
// wrong type is an error naming it, never a silent default.
func TestMissionTool_DispatchRejectsWrongTypes(t *testing.T) {
	tests := []struct {
		name string
		arg  string
		val  any
		want string
	}{
		{"worker", "worker", 7, "worker"},
		{"type", "type", true, "type"},
		{"write_set", "write_set", "internal/widget/", "write_set"},
		{"criteria", "criteria", map[string]any{"a": "b"}, "criteria"},
		{"budget string", "budget", "3", "budget must be a whole number"},
		{"budget fraction", "budget", 2.5, "budget must be a whole number"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, c := pipelineFixture(t)
			text, isErr := callVia(t, c, "mission", dispatchArgs(map[string]any{tt.arg: tt.val}))
			assert.True(t, isErr, text)
			assert.Contains(t, text, tt.want)
			ids, err := h.missionStore.List()
			require.NoError(t, err)
			assert.Empty(t, ids, "a refused dispatch must create nothing")
		})
	}
}

func TestMissionTool_DispatchUnknownEvaluatorCreatesNothing(t *testing.T) {
	h, c := pipelineFixture(t)
	text, isErr := callVia(t, c, "mission", dispatchArgs(map[string]any{"evaluator": "no-such-handle"}))
	assert.True(t, isErr, text)
	assert.Contains(t, text, "no-such-handle")
	ids, err := h.missionStore.List()
	require.NoError(t, err)
	assert.Empty(t, ids)
}

func TestMissionTool_DispatchWithoutRoleStore(t *testing.T) {
	h := testHandlerWithMissions(t)
	h.roles = nil
	c := pipelineClient(t, h)
	text, isErr := callVia(t, c, "mission", dispatchArgs(nil))
	assert.True(t, isErr, text)
	ids, err := h.missionStore.List()
	require.NoError(t, err)
	assert.Empty(t, ids)
}

func TestMissionTool_DispatchLeaderFromRepoConfig(t *testing.T) {
	h, c, _ := repoPipelineFixture(t, "agent: jim\n")
	text, isErr := callVia(t, c, "mission", dispatchArgs(nil))
	require.False(t, isErr, text)
	var got mission.Contract
	require.NoError(t, json.Unmarshal([]byte(text), &got))
	assert.Equal(t, "jim", got.Leader, "the leader is the repo's configured agent, as in the CLI")
	stored, err := h.missionStore.Load(got.MissionID)
	require.NoError(t, err)
	assert.Equal(t, "jim", stored.Leader)
}

func TestMissionTool_DispatchUnreadableRepoConfig(t *testing.T) {
	h, c, _ := repoPipelineFixture(t, "agent: [unclosed\n")
	text, isErr := callVia(t, c, "mission", dispatchArgs(nil))
	assert.True(t, isErr, text)
	assert.Contains(t, text, "resolving the leader from the repo config")
	ids, err := h.missionStore.List()
	require.NoError(t, err)
	assert.Empty(t, ids)
}

func TestMissionTool_DispatchBindsNextSpawn(t *testing.T) {
	const sess = "sess-mcp-dispatch-bind"
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ETHOS_SESSION", sess)
	h := testHandlerWithSessions(t)
	seedSessionRoster(t, h.sessionStore, sess)
	c := pipelineClient(t, h)

	text, isErr := callVia(t, c, "mission", dispatchArgs(nil))
	require.False(t, isErr, text)
	var got mission.Contract
	require.NoError(t, json.Unmarshal([]byte(text), &got))

	pending, _, err := mission.ReadDispatchPending(filepath.Join(home, ".punt-labs", "ethos"), sess)
	require.NoError(t, err)
	require.Len(t, pending, 1, "dispatch must stage a pending entry for the worker's spawn")
	assert.Equal(t, got.MissionID, pending[0].MissionID)
	assert.Equal(t, "bwk", pending[0].Worker)
}

// formatWire runs a real tool result through the PostToolUse formatter, so
// the formatter is tested against the shape the handler actually emits.
func formatWire(t *testing.T, tool, method, result string) (summary, ctx string) {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"tool_name":     "mcp__plugin_ethos_self__" + tool,
		"tool_input":    map[string]any{"method": method},
		"tool_response": []any{map[string]any{"text": result}},
	})
	require.NoError(t, err)
	var buf bytes.Buffer
	require.NoError(t, hook.HandleFormatOutput(bytes.NewReader(payload), &buf))
	var out struct {
		HookSpecificOutput struct {
			UpdatedMCPToolOutput string `json:"updatedMCPToolOutput"`
			AdditionalContext    string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	require.NoError(t, json.Unmarshal(buf.Bytes(), &out))
	return out.HookSpecificOutput.UpdatedMCPToolOutput, out.HookSpecificOutput.AdditionalContext
}

func TestPipelineTool_ResultsFormatPerDES020(t *testing.T) {
	_, c := pipelineFixture(t)

	list, _ := callVia(t, c, "pipeline", map[string]any{"method": "list"})
	summary, ctx := formatWire(t, "pipeline", "list", list)
	assert.Equal(t, "13 pipelines", summary)
	assert.Contains(t, ctx, "ship")

	show, _ := callVia(t, c, "pipeline", map[string]any{"method": "show", "name": "ship"})
	summary, ctx = formatWire(t, "pipeline", "show", show)
	assert.Equal(t, "Pipeline ship (2 stages)", summary)
	assert.Contains(t, ctx, "inputs_from: build")

	plan, _ := callVia(t, c, "pipeline", startArgs(map[string]any{"dry_run": true}))
	summary, ctx = formatWire(t, "pipeline", "start", plan)
	assert.Contains(t, summary, "Dry run pipeline")
	assert.Contains(t, ctx, "verify")

	disp, _ := callVia(t, c, "mission", dispatchArgs(nil))
	summary, ctx = formatWire(t, "mission", "dispatch", disp)
	assert.Contains(t, summary, "Dispatched m-")
	assert.Contains(t, ctx, "bwk")
}

// TestPipelineTool_NotRegisteredWithoutMissionStore: handlePipeline reads
// h.missionStore unguarded because RegisterTools offers the tool only when
// the store exists.
func TestPipelineTool_NotRegisteredWithoutMissionStore(t *testing.T) {
	c := pipelineClient(t, testHandler(t))
	tools, err := c.ListTools(context.Background(), mcplib.ListToolsRequest{})
	require.NoError(t, err)
	for _, tool := range tools.Tools {
		assert.NotEqual(t, "pipeline", tool.Name)
	}
}

func TestPipelineTool_StartRejectsMalformedVars(t *testing.T) {
	tests := []struct {
		name string
		vars any
		want string
	}{
		{"not an object", "target=pkg/widget", "vars must be an object"},
		{"non-string value", map[string]any{"target": 7}, `vars["target"] must be a string`},
		{"empty key", map[string]any{"": "x"}, "empty key"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, c := pipelineFixture(t)
			text, isErr := callVia(t, c, "pipeline", startArgs(map[string]any{"vars": tt.vars}))
			assert.True(t, isErr, text)
			assert.Contains(t, text, tt.want)
			ids, err := h.missionStore.List()
			require.NoError(t, err)
			assert.Empty(t, ids, "a malformed var must create nothing")
		})
	}
}

// repoPipelineFixture is a handler whose mission store is bound to a
// repository whose .punt-labs/ethos.yaml holds config (omitted when empty)
// and whose repo layer carries the test pipeline.
func repoPipelineFixture(t *testing.T, config string) (*Handler, *client.Client, string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	repo := testRepoRoot(t)
	dir := filepath.Join(repo, ".punt-labs", "ethos", "pipelines")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "ship.yaml"), []byte(testPipelineYAML), 0o644))
	if config != "" {
		require.NoError(t, os.WriteFile(filepath.Join(repo, ".punt-labs", "ethos.yaml"), []byte(config), 0o644))
	}
	h := testHandlerWithMissions(t)
	h.missionStore = h.missionStore.WithRepoRoot(repo)
	t.Cleanup(func() { h.missionStore = h.missionStore.WithRepoRoot("") })
	return h, pipelineClient(t, h), repo
}

func TestPipelineTool_ReadsTheRepoLayer(t *testing.T) {
	_, c, _ := repoPipelineFixture(t, "")
	text, isErr := callVia(t, c, "pipeline", map[string]any{"method": "list"})
	require.False(t, isErr, text)
	assert.Contains(t, text, `"ship"`, "a pipeline in the repo's .punt-labs/ethos/pipelines must list")

	text, isErr = callVia(t, c, "pipeline", startArgs(map[string]any{"dry_run": true}))
	require.False(t, isErr, text)
	var got wireStart
	require.NoError(t, json.Unmarshal([]byte(text), &got))
	assert.Len(t, got.Missions, 2)
}

// TestPipelineTool_UnreadableRepoConfig: every method names the repository
// problem rather than falling back to the global layer, which would show a
// different set of pipelines than the CLI does in the same repo.
func TestPipelineTool_UnreadableRepoConfig(t *testing.T) {
	_, c, _ := repoPipelineFixture(t, "agent: [unclosed\n")
	for name, args := range map[string]map[string]any{
		"list":  {"method": "list"},
		"show":  {"method": "show", "name": "ship"},
		"start": startArgs(nil),
	} {
		text, isErr := callVia(t, c, "pipeline", args)
		assert.True(t, isErr, "%s: %s", name, text)
		assert.Contains(t, text, "reading repository config", name)
	}
}

func TestPipelineTool_UnresolvableBundle(t *testing.T) {
	_, c, _ := repoPipelineFixture(t, "active_bundle: no-such-bundle\n")
	text, isErr := callVia(t, c, "pipeline", map[string]any{"method": "list"})
	assert.True(t, isErr, text)
	assert.Contains(t, text, "bundle resolution failed")
}

func TestPipelineTool_EthosDirNotADirectory(t *testing.T) {
	h, c, repo := repoPipelineFixture(t, "")
	require.NoError(t, os.RemoveAll(filepath.Join(repo, ".punt-labs", "ethos")))
	require.NoError(t, os.WriteFile(filepath.Join(repo, ".punt-labs", "ethos"), []byte("x"), 0o644))
	text, isErr := callVia(t, c, "pipeline", map[string]any{"method": "list"})
	assert.True(t, isErr, text)
	assert.Contains(t, text, "locating .punt-labs/ethos")
	ids, err := h.missionStore.List()
	require.NoError(t, err)
	assert.Empty(t, ids)
}

func TestPipelineTool_RefusesTraversalNames(t *testing.T) {
	h, c := pipelineFixture(t)
	// A readable pipeline above the store dir: the global pipelines dir is
	// <home>/.punt-labs/ethos/pipelines, so ../canary resolves beside it.
	home := os.Getenv("HOME")
	canary := filepath.Join(home, ".punt-labs", "ethos", "canary.yaml")
	require.NoError(t, os.WriteFile(canary, []byte(testPipelineYAML), 0o644))

	for _, bad := range []string{"../canary", "../../../../../../../../tmp/x"} {
		text, isErr := callVia(t, c, "pipeline", map[string]any{"method": "show", "name": bad})
		assert.True(t, isErr, "show %q: %s", bad, text)
		text, isErr = callVia(t, c, "pipeline", startArgs(map[string]any{"name": bad}))
		assert.True(t, isErr, "start %q: %s", bad, text)
		text, isErr = callVia(t, c, "mission", dispatchArgs(map[string]any{"type": bad}))
		assert.True(t, isErr, "dispatch type %q: %s", bad, text)
	}
	ids, err := h.missionStore.List()
	require.NoError(t, err)
	assert.Empty(t, ids, "a refused name must create nothing")
}

// guidedFixture adds a pipeline with when and ends_with beside ship, which
// has neither.
func guidedFixture(t *testing.T) *client.Client {
	t.Helper()
	_, c := pipelineFixture(t)
	path := filepath.Join(os.Getenv("HOME"), ".punt-labs", "ethos", "pipelines", "guided.yaml")
	require.NoError(t, os.WriteFile(path, []byte(`name: guided
description: Guided pipeline
when: A bug whose cause is known
ends_with: A merged fix
stages:
  - name: build
    archetype: implement
`), 0o644))
	return c
}

func TestPipelineTool_ListWhenAndEndsWith(t *testing.T) {
	c := guidedFixture(t)
	text, isErr := callVia(t, c, "pipeline", map[string]any{"method": "list"})
	require.False(t, isErr, text)
	var got struct {
		Pipelines []map[string]any `json:"pipelines"`
	}
	require.NoError(t, json.Unmarshal([]byte(text), &got))
	require.Len(t, got.Pipelines, 14)
	// guided and ship are the machine's own, listed after the built-in ones.
	guided, ship := got.Pipelines[12], got.Pipelines[13]
	require.Equal(t, "guided", guided["name"])
	require.Equal(t, "ship", ship["name"])
	assert.Equal(t, "A bug whose cause is known", guided["when"])
	assert.Equal(t, "A merged fix", guided["ends_with"])
	assert.NotContains(t, ship, "when")
	assert.NotContains(t, ship, "ends_with")
}

func TestPipelineTool_ShowWhenAndEndsWith(t *testing.T) {
	c := guidedFixture(t)
	text, isErr := callVia(t, c, "pipeline", map[string]any{"method": "show", "name": "guided"})
	require.False(t, isErr, text)
	var got map[string]any
	require.NoError(t, json.Unmarshal([]byte(text), &got))
	assert.Equal(t, "A bug whose cause is known", got["when"])
	assert.Equal(t, "A merged fix", got["ends_with"])

	text, isErr = callVia(t, c, "pipeline", map[string]any{"method": "show", "name": "ship"})
	require.False(t, isErr, text)
	assert.NotContains(t, text, `"when"`)
	assert.NotContains(t, text, `"ends_with"`)
}

// A repo-only repository that holds only a bundle reads neither a template
// nor a mission type from the machine store.
func TestPipelineTool_RepoOnlyDoesNotReadTheMachineStore(t *testing.T) {
	h, c := pipelineFixture(t)
	repo := t.TempDir()
	h.missionStore = h.missionStore.WithRepoRoot(repo)
	write := func(path, body string) {
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	}
	write(filepath.Join(repo, ".punt-labs", "ethos.yaml"), "resolution: repo-only\nactive_bundle: ops\n")
	write(filepath.Join(repo, ".punt-labs", "ethos-bundles", "ops", "bundle.yaml"), "name: ops\nversion: 1\n")

	text, isErr := callVia(t, c, "pipeline", map[string]any{"method": "list"})
	require.False(t, isErr, text)
	assert.NotContains(t, text, `"ship"`, "a machine template is listed")

	text, isErr = callVia(t, c, "pipeline", map[string]any{"method": "show", "name": "ship"})
	assert.True(t, isErr, "a machine template is shown: %s", text)
}

func TestPipelineTool_StartDryRunCarriesContracts(t *testing.T) {
	_, c := pipelineFixture(t)

	text, isErr := callVia(t, c, "pipeline", startArgs(map[string]any{
		"dry_run": true, "ticket": "PL-7", "budget_minutes": 30, "context": "Shared rules.",
	}))
	require.False(t, isErr, text)

	var got struct {
		Missions []map[string]any `json:"missions"`
	}
	require.NoError(t, json.Unmarshal([]byte(text), &got))
	require.Len(t, got.Missions, 2)
	m := got.Missions[0]
	assert.Equal(t, "bwk", m["worker"])
	assert.Equal(t, "djb", m["evaluator"])
	assert.Equal(t, []any{"pkg/widget/build.go"}, m["write_set"])
	assert.Equal(t, []any{"builds"}, m["success_criteria"])
	assert.Equal(t, "Shared rules.", m["context"])
	assert.Equal(t, "PL-7", m["ticket"])
	assert.EqualValues(t, 30, m["budget_minutes"])

	_, ctx := formatWire(t, "pipeline", "start", text)
	assert.Regexp(t, `build\s+m-placeholder-001\s+implement\s+bwk\s+djb`, ctx)
	assert.Contains(t, ctx, "- pkg/widget/build.go")
}

func TestPipelineTool_StartRealJSONMatchesStoredContracts(t *testing.T) {
	h, c := pipelineFixture(t)
	home, err := os.UserHomeDir()
	require.NoError(t, err)

	text, isErr := callVia(t, c, "pipeline", startArgs(map[string]any{
		"ticket": "PL-7", "budget_minutes": 30, "context": "See " + home + "/notes.md",
	}))
	require.False(t, isErr, text)

	var got struct {
		Missions []map[string]any `json:"missions"`
	}
	require.NoError(t, json.Unmarshal([]byte(text), &got))
	require.Len(t, got.Missions, 2)
	assert.Empty(t, got.Missions[1]["id"], "verify has no mission yet")
	for i, stage := range []string{"build"} {
		id, _ := got.Missions[i]["id"].(string)
		m, err := h.missionStore.Load(id)
		require.NoError(t, err)
		assert.Equal(t, "See ~/notes.md", m.Context)
		want, err := json.Marshal(map[string]any{
			"stage": stage, "id": m.MissionID, "type": m.Type,
			"depends_on": append([]string{}, m.DependsOn...), "worker": m.Worker, "evaluator": m.Evaluator.Handle,
			"write_set": m.WriteSet, "success_criteria": m.SuccessCriteria, "context": m.Context,
			"ticket": m.Inputs.Ticket, "budget_minutes": m.Budget.Minutes,
		})
		require.NoError(t, err)
		have, err := json.Marshal(got.Missions[i])
		require.NoError(t, err)
		assert.JSONEq(t, string(want), string(have))
	}
}

// Claude Code cuts a hook's text at 10,000 characters.
func TestPipelineTool_BuildDryRunTextFits(t *testing.T) {
	h, c := pipelineFixture(t)
	root := h.missionStore.Root()
	h.missionStore.WithArchetypeStore(hook.ArchetypeStore("", root))
	shared := strings.TrimSpace(strings.Repeat("shared rule. ", 77)) // 1,000 characters

	text, isErr := callVia(t, c, "pipeline", startArgs(map[string]any{
		"name": "build", "dry_run": true, "ticket": "PL-7", "context": shared,
		"vars": map[string]any{"feature": "login", "target": "internal/login"},
	}))
	require.False(t, isErr, text)

	_, ctx := formatWire(t, "pipeline", "start", text)
	assert.Less(t, len(ctx), 10000)
	assert.Equal(t, 1, strings.Count(ctx, "context of every stage:"))
}

// A home path in the ticket or a criterion is shown as it is stored.
func TestPipelineTool_StartShowsStoredTicketAndCriteria(t *testing.T) {
	for name, dry := range map[string]bool{"dry run": true, "real start": false} {
		t.Run(name, func(t *testing.T) {
			_, c := pipelineFixture(t)
			home, err := os.UserHomeDir()
			require.NoError(t, err)
			noted := strings.Replace(strings.Replace(testPipelineYAML, "name: ship", "name: noted", 1),
				"- builds", `- "{note}"`, 1)
			require.NoError(t, os.WriteFile(filepath.Join(home, ".punt-labs", "ethos", "pipelines", "noted.yaml"),
				[]byte(noted), 0o644))

			text, isErr := callVia(t, c, "pipeline", startArgs(map[string]any{
				"name": "noted", "dry_run": dry, "ticket": home + "/ticket.md",
				"vars": map[string]any{"target": "pkg/widget", "note": home + "/criteria.md"},
			}))
			require.False(t, isErr, text)

			var got mission.PipelinePlan
			require.NoError(t, json.Unmarshal([]byte(text), &got))
			require.Len(t, got.Missions, 2)
			assert.Equal(t, "~/ticket.md", got.Missions[0].Ticket)
			assert.Equal(t, []string{"~/criteria.md"}, got.Missions[0].SuccessCriteria)
		})
	}
}

// show names who fills each role, start uses that member, and worker wins
// over it. The team is the one the repository's config names.
func TestPipelineTool_Roles(t *testing.T) {
	h, c := pipelineFixtureWith(t, map[string]string{"roled.yaml": "name: roled\nstages:\n  - name: only\n" +
		"    archetype: implement\n    worker_role: builder\n    write_set: [a.go]\n    success_criteria: [ok]\n"})
	root := t.TempDir()
	h.missionStore = mission.NewStore(h.store.Root()).WithRepoRoot(root)
	file := filepath.Join(root, ".punt-labs", "ethos", "teams", "crew.yaml")
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o755))
	require.NoError(t, os.WriteFile(file, []byte("name: crew\nmembers:\n  - identity: bwk\n    role: builder\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(root, ".punt-labs", "ethos.yaml"), []byte("team: crew\n"), 0o644))
	h.teams = team.NewLayeredStore(filepath.Join(root, ".punt-labs", "ethos"), h.store.Root())
	require.NoError(t, h.store.Save(&identity.Identity{Name: "B W K", Handle: "bwk", Kind: "agent"}))

	text, isErr := callVia(t, c, "pipeline", map[string]any{"method": "show", "name": "roled"})
	require.False(t, isErr, text)
	assert.Contains(t, text, `"role_members"`)
	assert.Contains(t, text, `"bwk"`)

	args := startArgs(map[string]any{"name": "roled", "dry_run": true, "worker": "mdm"})
	delete(args, "vars")
	text, isErr = callVia(t, c, "pipeline", args)
	require.False(t, isErr, text)
	assert.Contains(t, text, `"worker": "mdm"`)

	delete(args, "worker")
	text, isErr = callVia(t, c, "pipeline", args)
	require.False(t, isErr, text)
	assert.Contains(t, text, `"worker": "bwk"`)
}

// With no repository to read a team from, show and a refused start say why.
func TestPipelineTool_RolesSayWhyThereIsNoTeam(t *testing.T) {
	h, c := pipelineFixtureWith(t, map[string]string{"roled.yaml": "name: roled\nstages:\n  - name: only\n" +
		"    archetype: implement\n    worker_role: builder\n    write_set: [a.go]\n    success_criteria: [ok]\n"})
	args := startArgs(map[string]any{"name": "roled", "dry_run": true})
	delete(args, "vars")
	delete(args, "worker")

	text, isErr := callVia(t, c, "pipeline", map[string]any{"method": "show", "name": "roled"})
	require.False(t, isErr, text)
	assert.Contains(t, text, `"team_missing": "this is not in a repository`)
	text, isErr = callVia(t, c, "pipeline", args)
	require.True(t, isErr, text)
	assert.Contains(t, text, `for role "builder": this is not in a repository`)

	// A damaged repository config leaves the handler with no repository.
	h.storeErr = errors.New("parsing repo config: line 1")
	text, isErr = callVia(t, c, "pipeline", map[string]any{"method": "show", "name": "roled"})
	require.False(t, isErr, text)
	assert.Contains(t, text, "parsing repo config: line 1")
}

func TestPipelineTool_RefusesABlankHandle(t *testing.T) {
	_, c := pipelineFixture(t)
	for _, key := range []string{"worker", "evaluator"} {
		text, isErr := callVia(t, c, "pipeline", startArgs(map[string]any{key: " ", "dry_run": true}))
		require.True(t, isErr, text)
		assert.Contains(t, text, key+" is empty; name an identity or leave it out")
	}
}
