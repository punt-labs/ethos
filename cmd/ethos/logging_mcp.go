package main

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
	"github.com/punt-labs/ethos/v4/internal/diagnostic"
)

// actionKeys are the argument names an MCP tool uses to select what it does.
var actionKeys = []string{"action", "method"}

// actionEnum is the closed list of values tool's schema allows for key.
func actionEnum(tool mcp.Tool, key string) []string {
	property, _ := tool.InputSchema.Properties[key].(map[string]any)
	values, _ := property["enum"].([]string)
	return values
}

// startUsageForServer starts the MCP server's usage capture from the tools it
// actually registered, so a tool or action added later is counted without
// anyone updating a list.
func startUsageForServer(s *server.MCPServer) {
	var tools []diagnostic.MCPTool
	for name, registered := range s.ListTools() {
		var actions []string
		for _, key := range actionKeys {
			actions = append(actions, actionEnum(registered.Tool, key)...)
		}
		tools = append(tools, diagnostic.MCPTool{Name: name, Actions: actions})
	}
	processUsage = diagnostic.NewUsage(processLogger.With("component", "ethos.telemetry"), usageCommands, tools)
}

func toolLoggingHooks(logger *slog.Logger, lookup func(string) *server.ServerTool) *server.Hooks {
	hooks := &server.Hooks{}
	var starts sync.Map
	hooks.AddBeforeCallTool(func(_ context.Context, _ any, req *mcp.CallToolRequest) {
		starts.Store(req, time.Now())
	})
	finish := func(req *mcp.CallToolRequest, result any, err error) {
		started := time.Now()
		if stamp, ok := starts.LoadAndDelete(req); ok {
			started = stamp.(time.Time)
		}
		outcome := "completed"
		if r, ok := result.(*mcp.CallToolResult); err != nil || (ok && r != nil && r.IsError) {
			outcome = "failed"
		}
		name := "unknown"
		action := ""
		attrs := []any{}
		if tool := lookup(req.Params.Name); tool != nil {
			name = tool.Tool.Name
			for _, key := range actionKeys {
				value, _ := req.GetArguments()[key].(string)
				for _, allowed := range actionEnum(tool.Tool, key) {
					if value == allowed {
						action = allowed
						attrs = append(attrs, "action", allowed)
					}
				}
			}
		}
		attrs = append(attrs, "tool", name, "outcome", outcome, "duration_ms", time.Since(started).Milliseconds())
		if err != nil {
			attrs = append(attrs, "error_type", diagnostic.ErrorType(err))
		}
		logger.Info("Tool call finished", attrs...)
		processUsage.ToolCall(diagnostic.ToolCall{Tool: diagnostic.Tool(name), Action: diagnostic.Action(action), Failed: outcome == "failed", Duration: time.Since(started)})
	}
	hooks.AddAfterCallTool(func(_ context.Context, _ any, req *mcp.CallToolRequest, result any) {
		finish(req, result, nil)
	})
	hooks.AddOnError(func(_ context.Context, _ any, method mcp.MCPMethod, message any, err error) {
		if req, ok := message.(*mcp.CallToolRequest); ok && method == mcp.MethodToolsCall {
			finish(req, nil, err)
		}
	})
	return hooks
}
