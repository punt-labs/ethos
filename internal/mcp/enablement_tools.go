package mcp

import (
	"context"

	mcplib "github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"

	"github.com/punt-labs/ethos/v4/internal/enable"
	"github.com/punt-labs/ethos/v4/internal/resolve"
)

func (h *Handler) registerEnablementTools(s *mcpserver.MCPServer) {
	scope := mcplib.WithString("scope", mcplib.Enum("project", "local"), mcplib.Description("Integration scope; defaults to local."))
	h.addLocatedTool(s, mcplib.NewTool("enablement", mcplib.WithDescription("Enable or disable Ethos in the current checkout."),
		mcplib.WithString("action", mcplib.Required(), mcplib.Enum("enable", "disable"), mcplib.Description("enable or disable.")),
		scope,
		mcplib.WithBoolean("clear_opt_out", mcplib.Description("With enable: clear the committed opt-out (project only).")),
		mcplib.WithBoolean("opt_out", mcplib.Description("With disable: record a committed opt-out (project only)."))), changeEnablement)
	h.addLocatedTool(s, mcplib.NewTool("status", mcplib.WithDescription("Show the current checkout's effective Ethos state.")), enablementStatus)
}

func changeEnablement(_ *Handler, _ context.Context, req mcplib.CallToolRequest, loc StoreLocation) (*mcplib.CallToolResult, error) {
	scope, err := stringArgStrict(req, "scope")
	if err != nil {
		return mcplib.NewToolResultError(err.Error()), nil
	}
	if scope != "" && scope != "local" && scope != "project" {
		return mcplib.NewToolResultError("scope must be project or local"), nil
	}
	action, aerr := stringArgStrict(req, "action")
	if aerr != nil {
		return mcplib.NewToolResultError(aerr.Error()), nil
	}
	if action != "enable" && action != "disable" {
		return mcplib.NewToolResultError("action must be enable or disable"), nil
	}
	enabling := action == "enable"
	if loc.Checkout == "" {
		return mcplib.NewToolResultError("not in a git checkout"), nil
	}
	optOut := boolArg(req, "opt_out", false)
	clear := boolArg(req, "clear_opt_out", false)
	if scope != "project" && (optOut || clear) {
		return mcplib.NewToolResultError("opt_out and clear_opt_out require project scope"), nil
	}
	switch {
	case scope != "project" && enabling:
		_, err = enable.EnableLocal(loc.Checkout, false)
	case scope != "project":
		_, err = enable.DisableLocal(loc.Checkout)
	case enabling:
		root := loc.Root
		if root == "" {
			root, err = enable.StoreRoot(loc.Checkout, root, loc.Err)
		}
		if err == nil {
			_, err = enable.EnableTo(loc.Checkout, root, enable.Options{ClearOptOut: clear})
		}
	default:
		_, err = enable.DisableTo(loc.Checkout, loc.Root, false, optOut)
	}
	if err != nil {
		return mcplib.NewToolResultError(err.Error()), nil
	}
	return enablementStatus(nil, nil, req, loc)
}

func enablementStatus(_ *Handler, _ context.Context, _ mcplib.CallToolRequest, loc StoreLocation) (*mcplib.CallToolResult, error) {
	state, err := resolve.EffectiveEnablement(loc.Checkout)
	if err != nil {
		return mcplib.NewToolResultError(err.Error()), nil
	}
	return mcplib.NewToolResultText(state.String()), nil
}
