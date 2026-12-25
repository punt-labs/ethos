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
	// Deprecated aliases: an older plugin's slash commands still call these
	// names, and the installer can leave that plugin beside a newer binary.
	h.addLocatedTool(s, mcplib.NewTool("enable", mcplib.WithDescription("Deprecated: use enablement with action enable."),
		scope, mcplib.WithBoolean("clear_opt_out", mcplib.Description("Clear the committed opt-out (project only)."))), enablementAlias("enable"))
	h.addLocatedTool(s, mcplib.NewTool("disable", mcplib.WithDescription("Deprecated: use enablement with action disable."),
		scope, mcplib.WithBoolean("opt_out", mcplib.Description("Record a committed opt-out (project only)."))), enablementAlias("disable"))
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
	if enabling && optOut {
		return mcplib.NewToolResultError("opt_out belongs to action disable, not enable"), nil
	}
	if !enabling && clear {
		return mcplib.NewToolResultError("clear_opt_out belongs to action enable, not disable"), nil
	}
	if scope != "project" && (optOut || clear) {
		return mcplib.NewToolResultError("opt_out and clear_opt_out require project scope"), nil
	}
	before, beforeErr := resolve.EffectiveEnablement(loc.Checkout)
	res, serr := applyEnablement(req, loc, scope, enabling, optOut, clear)
	return withStateNotice(res, before, beforeErr, loc.Checkout), serr
}

// applyEnablement makes the change and returns its status result, with the
// notes the change earns. An error result is a result too: the caller adds the
// state-change notice to it.
func applyEnablement(req mcplib.CallToolRequest, loc StoreLocation, scope string, enabling, optOut, clear bool) (*mcplib.CallToolResult, error) {
	var err error
	var localRep *enable.Report
	switch {
	case scope != "project" && enabling:
		localRep, err = enable.EnableLocal(loc.Checkout, false)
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
	res, serr := enablementStatus(nil, nil, req, loc)
	if localRep != nil && serr == nil && !res.IsError {
		for _, s := range localRep.Steps {
			if s.Step == "disabled" {
				res.Content = append(res.Content, mcplib.NewTextContent(s.Detail))
			}
		}
	}
	if scope == "project" && enabling && serr == nil && !res.IsError {
		if note := enable.StaysOffNote(loc.Checkout); note != "" {
			res.Content = append(res.Content, mcplib.NewTextContent(note))
		}
	}
	return res, serr
}

func enablementStatus(_ *Handler, _ context.Context, _ mcplib.CallToolRequest, loc StoreLocation) (*mcplib.CallToolResult, error) {
	state, err := resolve.EffectiveEnablement(loc.Checkout)
	if err != nil {
		return mcplib.NewToolResultError(err.Error()), nil
	}
	return mcplib.NewToolResultText(state.String()), nil
}

// enablementAlias is changeEnablement under a previous tool name: the same
// handler, with the action the name stood for.
func enablementAlias(action string) func(*Handler, context.Context, mcplib.CallToolRequest, StoreLocation) (*mcplib.CallToolResult, error) {
	return func(h *Handler, ctx context.Context, req mcplib.CallToolRequest, loc StoreLocation) (*mcplib.CallToolResult, error) {
		args := map[string]any{}
		for k, v := range req.GetArguments() {
			args[k] = v
		}
		args["action"] = action
		req.Params.Arguments = args
		return changeEnablement(h, ctx, req, loc)
	}
}

// withStateNotice appends the state-change notice, if any, to res, an error
// result included: a call that changed files and then failed still moved the
// checkout.
func withStateNotice(res *mcplib.CallToolResult, before resolve.EnablementState, beforeErr error, checkout string) *mcplib.CallToolResult {
	if res == nil {
		return res
	}
	if note := stateChangeNotice(before, beforeErr, checkout); note != "" {
		res.Content = append(res.Content, mcplib.NewTextContent(note))
	}
	return res
}

// stateChangeNotice says what a call that changed the checkout's effective
// state means for the agent: the instructions sent at startup are fixed and no
// longer describe it. The startup text depends on the deciding file as well as
// on or off, so the whole state is compared; two on states share one text and
// need no notice. When either reading fails the notice says so.
func stateChangeNotice(before resolve.EnablementState, beforeErr error, checkout string) string {
	after, err := resolve.EffectiveEnablement(checkout)
	if beforeErr != nil || err != nil {
		return "could not confirm this checkout's state; call status"
	}
	const stale = " The server instructions sent at startup no longer describe this checkout; call status for the current state."
	switch {
	case after == before, after.Enabled && before.Enabled:
		return ""
	case after.Enabled != before.Enabled && after.Enabled:
		return "The repository tools are now live." + stale
	case after.Enabled != before.Enabled:
		return "The repository tools now skip their work." + stale
	}
	return "The state changed but the tools stay off." + stale
}
