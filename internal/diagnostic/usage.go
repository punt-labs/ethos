//go:build !windows

package diagnostic

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/punt-labs/punt-observe-go/telemetry"
)

// Command is a canonical command path from the compiled command tree.
type Command string

// Tool and Action name members of the compiled MCP tool schemas.
type Tool string
type Action string

// Invocation describes a completed CLI, hook or UI operation without its inputs.
type Invocation struct {
	Command  Command
	ExitCode int
	Duration time.Duration
}

// ToolCall describes a completed MCP call without its arguments or result.
type ToolCall struct {
	Tool     Tool
	Action   Action
	Failed   bool
	Duration time.Duration
}

// Usage owns local-only capture. It never configures a network exporter.
type Usage struct{ client *telemetry.Client }

// Close bounds the best-effort flush without changing the command result.
func (u *Usage) Close() {
	if u == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	u.client.Shutdown(ctx)
}

const (
	completed telemetry.EnumMember = "completed"
	failed    telemetry.EnumMember = "failed"
)

func commandMember(command Command) telemetry.EnumMember {
	return telemetry.EnumMember(strings.ReplaceAll(string(command), " ", "-"))
}

// MCPTool names one registered MCP tool and the actions its schema allows.
type MCPTool struct {
	Name    string
	Actions []string
}

func enumOf(values []string) []telemetry.EnumMember {
	seen := map[string]bool{}
	var members []telemetry.EnumMember
	for _, v := range values {
		if v != "" && !seen[v] {
			seen[v] = true
			members = append(members, telemetry.EnumMember(v))
		}
	}
	return members
}

// NewUsage compiles closed enums from what the binary actually ships: the
// command tree, the MCP tools the server registered (nil outside the server),
// and the ethos skills and slash commands (FeatureNames). A value outside an
// enum is dropped by the capture, so every enum comes from the live source,
// never a hand-kept copy that would silently miss what was added later.
//
// A test run whose HOME is not a temporary directory gets no capture (a nil
// Usage, whose methods do nothing), so tests never add rows to the
// developer's real usage records.
func NewUsage(logger *slog.Logger, commands []Command, tools []MCPTool) *Usage {
	if !homeWritable() {
		return nil
	}
	members := make([]telemetry.EnumMember, 0, len(commands))
	for _, command := range commands {
		members = append(members, commandMember(command))
	}
	common := func() map[string]telemetry.Field {
		return map[string]telemetry.Field{
			"outcome":     {Kind: telemetry.Enum, Members: []telemetry.EnumMember{completed, failed}, Required: true},
			"duration_ms": {Kind: telemetry.Duration, Required: true},
		}
	}
	var schemas []telemetry.Schema
	for _, surface := range []string{"cli", "hook", "ui"} {
		fields := common()
		key := "command"
		if surface == "hook" {
			key = "event"
		}
		fields[key] = telemetry.Field{Kind: telemetry.Enum, Members: members, Required: true}
		fields["exit_code"] = telemetry.Field{Kind: telemetry.Integer, Required: true}
		schemas = append(schemas, telemetry.Schema{Name: "ethos." + surface + ".invoke", Version: 1, Signal: telemetry.Event, Fields: fields})
	}
	toolNames := []string{"unknown"}
	var actions []string
	for _, tool := range tools {
		toolNames = append(toolNames, tool.Name)
		actions = append(actions, tool.Actions...)
	}
	fields := common()
	fields["tool"] = telemetry.Field{Kind: telemetry.Enum, Required: true, Members: enumOf(toolNames)}
	if members := enumOf(actions); len(members) > 0 {
		fields["action"] = telemetry.Field{Kind: telemetry.Enum, Members: members}
	}
	schemas = append(schemas, telemetry.Schema{Name: "ethos.mcp.call", Version: 1, Signal: telemetry.Event, Fields: fields})
	// Enum members cannot hold ':', so "skill:<slug>" is stored as kind and name.
	var names []string
	for _, feature := range FeatureNames() {
		_, name, _ := strings.Cut(feature, ":")
		names = append(names, name)
	}
	schemas = append(schemas, telemetry.Schema{Name: "ethos.feature.use", Version: 1, Signal: telemetry.Event, Fields: map[string]telemetry.Field{
		"kind": {Kind: telemetry.Enum, Members: []telemetry.EnumMember{"skill", "command"}, Required: true},
		"name": {Kind: telemetry.Enum, Members: enumOf(names), Required: true},
	}})
	return &Usage{client: telemetry.New("ethos", telemetry.Config{Diagnostics: logger}, schemas...)}
}

func usageOutcome(isFailed bool) telemetry.EnumMember {
	if isFailed {
		return failed
	}
	return completed
}

// Invocation records only a validated command enum and its outcome metadata.
func (u *Usage) Invocation(surface string, call Invocation) {
	if u == nil {
		return
	}
	key := "command"
	if surface == "hook" {
		key = "event"
	}
	u.client.Record(telemetry.Observation{Name: "ethos." + surface + ".invoke", Version: 1, Attributes: []telemetry.Value{
		telemetry.EnumValue(key, commandMember(call.Command)),
		telemetry.EnumValue("outcome", usageOutcome(call.ExitCode != 0)),
		telemetry.Int("exit_code", int64(call.ExitCode)),
		telemetry.Elapsed("duration_ms", call.Duration),
	}})
}

// FeatureUse records that an ethos skill or slash command was used, by its
// name from FeatureNames; any other value is dropped.
func (u *Usage) FeatureUse(feature string) {
	if u == nil || !slices.Contains(FeatureNames(), feature) {
		return
	}
	kind, name, _ := strings.Cut(feature, ":")
	u.client.Record(telemetry.Observation{Name: "ethos.feature.use", Version: 1, Attributes: []telemetry.Value{
		telemetry.EnumValue("kind", telemetry.EnumMember(kind)),
		telemetry.EnumValue("name", telemetry.EnumMember(name)),
	}})
}

// ToolCall records only schema-validated tool and action enums.
func (u *Usage) ToolCall(call ToolCall) {
	if u == nil {
		return
	}
	attrs := []telemetry.Value{
		telemetry.EnumValue("tool", telemetry.EnumMember(call.Tool)),
		telemetry.EnumValue("outcome", usageOutcome(call.Failed)),
		telemetry.Elapsed("duration_ms", call.Duration),
	}
	if call.Action != "" {
		attrs = append(attrs, telemetry.EnumValue("action", telemetry.EnumMember(call.Action)))
	}
	u.client.Record(telemetry.Observation{Name: "ethos.mcp.call", Version: 1, Attributes: attrs})
}
