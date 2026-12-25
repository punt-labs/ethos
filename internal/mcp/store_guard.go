package mcp

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/punt-labs/ethos/v4/internal/autorepair"
	"github.com/punt-labs/ethos/v4/internal/resolve"

	mcplib "github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"
)

// WithStoreError tells the handler the repository store could not be located
// (a .git git refuses, a refused ETHOS_REPO_ROOT). Only the tool methods
// declared reads then run, each with a note that its answer is from the global
// store only; every other method refuses.
func WithStoreError(err error) Option {
	return func(h *Handler) { h.storeErr = err }
}

// strictTools refuse every method, reads included, when the store cannot be
// used: their answers are only right from the repository store.
var strictTools = map[string]bool{"identity": true, "adr": true}

// unguardedTools never touch the repository store: session keeps a global-only
// store, and doctor reports on the store's state. The matching CLI
// commands are exempt from the store refusal too.
var unguardedTools = map[string]bool{"session": true, "doctor": true, "enablement": true, "enable": true, "disable": true, "status": true}

func runsWhileOff(tool string) bool {
	switch tool {
	case "enablement", "enable", "disable", "status", "doctor":
		return true
	default:
		return false
	}
}

// storeReads lists, per guarded tool, the methods that only read. They are the
// only methods that run when the store cannot be located: anything not listed
// here, including a method added later, refuses.
var storeReads = map[string][]string{
	"identity":      {"whoami", "list", "get"},
	"ext":           {"get", "list"},
	"talent":        {"list", "show"},
	"personality":   {"list", "show"},
	"writing_style": {"list", "show"},
	"role":          {"list", "show"},
	"team":          {"list", "show", "for_repo"},
	"mission":       {"show", "list", "reflections", "results", "log"},
	"pipeline":      {"list", "show"},
	"adr":           {"list", "show"},
}

// storeWrites lists, per guarded tool, the methods that write the store. The
// guard does not consult it — it denies everything that is not a read — but a
// test requires every method to be classified exactly once. An empty method
// stands for a tool with no methods, all of whose calls write.
var storeWrites = map[string][]string{
	"identity":      {"create"},
	"ext":           {"set", "del"},
	"talent":        {"create", "delete", "add", "remove"},
	"personality":   {"create", "delete", "set"},
	"writing_style": {"create", "delete", "set"},
	"role":          {"create", "delete"},
	"team":          {"create", "delete", "add_member", "remove_member", "add_collab"},
	"mission":       {"create", "dispatch", "close", "abandon", "reflect", "advance", "result", "correct"},
	"pipeline":      {"instantiate"},
	"adr":           {"create"},
	"vendor":        {""},
}

// toolMethod is a tool handler as a method expression, so each call can run
// on the handler whose stores match the store's current location.
type toolMethod func(*Handler, context.Context, mcplib.CallToolRequest) (*mcplib.CallToolResult, error)

// StoreLocation is one answer to "where is the repository store": the store
// root ("" outside any repository), the repository's .punt-labs/ethos when it
// exists ("" until enable or setup creates it), and why the store could not
// be located (nil when it was, or outside any repository).
type StoreLocation struct {
	Root      string
	EthosRoot string
	Checkout  string
	Err       error
	// Config is a value snapshot, not a pointer to configuration that another
	// request could mutate. A recording-mode change must rebuild the stores
	// even when all filesystem roots stay the same.
	Config    resolve.RepoConfig
	HasConfig bool
}

// same reports whether a and b are the same answer. Errors compare by text:
// a freshly built error for the same .git is the same answer.
func (a StoreLocation) same(b StoreLocation) bool {
	return a.Root == b.Root && a.EthosRoot == b.EthosRoot && a.Checkout == b.Checkout &&
		a.HasConfig == b.HasConfig && a.Config == b.Config && errText(a.Err) == errText(b.Err)
}

// storeRelocation re-locates the repository store on every tool call and
// rebuilds the handler when the answer changes, so a repaired (or newly
// broken) .git, a repository entered, or a store created takes effect in a
// running server.
type storeRelocation struct {
	locate func() StoreLocation             // the store's location now
	build  func(loc StoreLocation) *Handler // a handler whose stores match that answer
	mu     sync.Mutex
	loc    StoreLocation // the answer cur was built for
	cur    *Handler
}

// RelocateStore makes the registered tools locate the store again on every
// call (cheap: resolve caches answers) and run on a handler built by build
// for the current answer. h, built for loc, serves until the answer differs
// from loc in any part.
func (h *Handler) RelocateStore(loc StoreLocation, locate func() StoreLocation, build func(loc StoreLocation) *Handler) {
	h.relocation = &storeRelocation{locate: locate, build: build, loc: loc, cur: h}
}

// current returns the handler a tool call runs on, and the location it was
// built for: h itself, or, with RelocateStore, the handler for the store's
// location now. The location is located once per call and shared with the
// repair gate.
func (h *Handler) current() (*Handler, StoreLocation) {
	r := h.relocation
	if r == nil {
		// No recorded location: the repair gate runs its global pass only.
		return h, StoreLocation{Err: h.storeErr}
	}
	loc := r.locate()
	r.mu.Lock()
	defer r.mu.Unlock()
	if !loc.same(r.loc) {
		r.cur = r.build(loc)
		r.loc = loc
	}
	return r.cur, loc
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// addTool registers every tool. A tool not declared unguarded is guarded.
func (h *Handler) addTool(s *mcpserver.MCPServer, tool mcplib.Tool, fn toolMethod) {
	h.addLocatedTool(s, tool, func(cur *Handler, ctx context.Context, req mcplib.CallToolRequest, _ StoreLocation) (*mcplib.CallToolResult, error) {
		return fn(cur, ctx, req)
	})
}

func (h *Handler) addLocatedTool(s *mcpserver.MCPServer, tool mcplib.Tool, fn func(*Handler, context.Context, mcplib.CallToolRequest, StoreLocation) (*mcplib.CallToolResult, error)) {
	s.AddTool(tool, func(ctx context.Context, req mcplib.CallToolRequest) (*mcplib.CallToolResult, error) {
		// One locate per call: the handler for the store's location now, and
		// the repair gate for that same location, which runs before the tool
		// reads storage so it answers from the converted layout (DES-084
		// Wiring). A repair that moves the store is seen by the next call.
		// DES-084 says Ensure runs before h.current(); here it runs after
		// current() has only located and built the handler, and before any
		// tool reads storage. That is equivalent because current() reads no
		// store data, and a rebuilt handler would be rebuilt from the same
		// location.
		cur, loc := h.current()
		var line string
		if !runsWhileOff(tool.Name) {
			if loc.Checkout != "" {
				// The CLI's question: ethos is on where its repair would run,
				// which includes a checkout with no marker that still holds the
				// legacy block.
				mode, err := autorepair.RepairModeFor(loc.Checkout)
				if err != nil {
					return mcplib.NewToolResultError(err.Error()), nil
				}
				if mode == autorepair.RepairOff {
					state, serr := resolve.EffectiveEnablement(loc.Checkout)
					if serr != nil {
						return mcplib.NewToolResultError(serr.Error()), nil
					}
					return mcplib.NewToolResultError(state.String()), nil
				}
			}
			line = h.ensureLine(ctx, loc)
			if loc.Checkout != "" {
				// The repair has run (it converts a legacy block). The call
				// itself needs ethos on, by the check `ethos status` makes.
				state, serr := resolve.EffectiveEnablement(loc.Checkout)
				if serr != nil {
					return mcplib.NewToolResultError(serr.Error()), nil
				}
				if !state.Enabled {
					return mcplib.NewToolResultError(state.String()), nil
				}
			}
		}
		call := func(ctx context.Context, req mcplib.CallToolRequest) (*mcplib.CallToolResult, error) {
			return fn(cur, ctx, req, loc)
		}
		var result *mcplib.CallToolResult
		var err error
		if unguardedTools[tool.Name] {
			result, err = call(ctx, req)
		} else {
			result, err = cur.guardStore(tool.Name, call)(ctx, req)
		}
		if err != nil || result == nil || line == "" {
			return result, err
		}
		result.Content = append(result.Content, mcplib.NewTextContent(line))
		return result, nil
	})
}

// WithEnsure installs the repair gate every tool call passes before it reads
// storage. ensure receives the store location the call found and returns the
// one-line report of a repair, "" when nothing was repaired. It is a
// function, not an import of internal/autorepair, so the engine can call back
// into packages this one imports.
func WithEnsure(ensure func(context.Context, StoreLocation) string) Option {
	return func(h *Handler) { h.ensure = ensure }
}

// ensureLine runs the repair gate for loc, if one is installed.
func (h *Handler) ensureLine(ctx context.Context, loc StoreLocation) string {
	if h.ensure == nil {
		return ""
	}
	return h.ensure(ctx, loc)
}

// guardStore wraps fn: when the store could not be located, a declared read
// runs and its result gains a second text block saying so (the first block,
// the tool's own output, is left untouched for formatters and JSON parsers);
// any other method refuses with the reason.
func (h *Handler) guardStore(tool string, fn mcpserver.ToolHandlerFunc) mcpserver.ToolHandlerFunc {
	if h.storeErr == nil {
		return fn
	}
	return func(ctx context.Context, req mcplib.CallToolRequest) (*mcplib.CallToolResult, error) {
		method := stringArg(req, "method", "")
		// An identity answered from a store that cannot be used is the wrong
		// answer, not a partial one: every identity method refuses, as the CLI's
		// identity commands do.
		what, _, answer := resolve.Describe(h.storeErr)
		var ce *resolve.ConfigError
		if errors.As(h.storeErr, &ce) && ce.Policy {
			// A bundle or policy that cannot be honoured: as the CLI refuses every
			// store command, every guarded method refuses, reads included. The
			// layers left are not the ones the repository chose, and the global
			// one is never answered. Doctor is unguarded and reports it.
			return mcplib.NewToolResultError(fmt.Sprintf(
				"%s %s: %s (%v); refusing: nothing is answered while it cannot be honoured",
				tool, method, what, h.storeErr)), nil
		}
		if strictTools[tool] {
			return mcplib.NewToolResultError(fmt.Sprintf(
				"%s %s: %s (%v); refusing %s: it is only answered from a repository store that can be used",
				tool, method, what, h.storeErr, tool)), nil
		}
		if !slices.Contains(storeReads[tool], method) {
			return mcplib.NewToolResultError(fmt.Sprintf(
				"%s %s: %s (%v); refusing: only reads run while it cannot be used, and never against the global store instead",
				tool, method, what, h.storeErr)), nil
		}
		result, err := fn(ctx, req)
		if err != nil || result == nil {
			return result, err
		}
		result.Content = append(result.Content, mcplib.NewTextContent(fmt.Sprintf(
			"note: %s (%v); %s", what, h.storeErr, answer)))
		return result, nil
	}
}
