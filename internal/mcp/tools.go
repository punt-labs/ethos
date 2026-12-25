// Package mcp provides MCP tool definitions and handlers for ethos.
package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/punt-labs/ethos/v4/internal/adr"
	"github.com/punt-labs/ethos/v4/internal/attribute"
	"github.com/punt-labs/ethos/v4/internal/bundle"
	"github.com/punt-labs/ethos/v4/internal/doctor"
	"github.com/punt-labs/ethos/v4/internal/hook"
	"github.com/punt-labs/ethos/v4/internal/identity"
	"github.com/punt-labs/ethos/v4/internal/layout"
	"github.com/punt-labs/ethos/v4/internal/mission"
	"github.com/punt-labs/ethos/v4/internal/repomiss"
	"github.com/punt-labs/ethos/v4/internal/resolve"
	"github.com/punt-labs/ethos/v4/internal/role"
	"github.com/punt-labs/ethos/v4/internal/schema"
	"github.com/punt-labs/ethos/v4/internal/session"
	"github.com/punt-labs/ethos/v4/internal/team"

	mcplib "github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"
)

// Handler groups MCP tool handlers with shared stores.
type Handler struct {
	store                   identity.IdentityStore
	sessionStore            *session.Store
	talents                 *attribute.Store
	personalities           *attribute.Store
	writingStyles           *attribute.Store
	roles                   *role.LayeredStore
	teams                   *team.LayeredStore
	missionStore            *mission.Store
	adrStore                *adr.Store
	vendor                  VendorRunner
	opencodeSessionMetadata bool
	storeErr                error                                       // why the repository store could not be located, if so
	relocation              *storeRelocation                            // set by RelocateStore
	ensure                  func(context.Context, StoreLocation) string // set by WithEnsure; the repair gate
}

// Option configures optional Handler fields.
type Option func(*Handler)

// WithOpenCodeSessionMetadata opts into request-local OpenCode caller routing.
// It is disabled by default for compatibility with existing MCP consumers.
func WithOpenCodeSessionMetadata(enabled bool) Option {
	return func(h *Handler) { h.opencodeSessionMetadata = enabled }
}

// WithSessionStore sets the session store on the handler.
func WithSessionStore(ss *session.Store) Option {
	return func(h *Handler) { h.sessionStore = ss }
}

// WithRoleStore sets the role store on the handler.
func WithRoleStore(rs *role.LayeredStore) Option {
	return func(h *Handler) { h.roles = rs }
}

// WithTeamStore sets the team store on the handler.
func WithTeamStore(ts *team.LayeredStore) Option {
	return func(h *Handler) { h.teams = ts }
}

// WithMissionStore sets the mission store on the handler.
func WithMissionStore(ms *mission.Store) Option {
	return func(h *Handler) { h.missionStore = ms }
}

// WithADRStore sets the ADR store on the handler.
func WithADRStore(as *adr.Store) Option {
	return func(h *Handler) { h.adrStore = as }
}

// NewHandler creates a Handler with the given stores.
// Panics if identity store is nil. Session store may be nil (session
// tools will return errors if called without it). Attribute stores
// must be provided by the caller to ensure both repo and global roots
// are searched when a layered identity store is in use.
func NewHandler(s identity.IdentityStore, talents, personalities, writingStyles *attribute.Store, ss ...*session.Store) *Handler {
	if s == nil {
		panic("mcp.NewHandler: store must not be nil")
	}
	if talents == nil {
		panic("mcp.NewHandler: talents store must not be nil")
	}
	if personalities == nil {
		panic("mcp.NewHandler: personalities store must not be nil")
	}
	if writingStyles == nil {
		panic("mcp.NewHandler: writingStyles store must not be nil")
	}
	h := &Handler{
		store:         s,
		talents:       talents,
		personalities: personalities,
		writingStyles: writingStyles,
	}
	if len(ss) > 0 {
		h.sessionStore = ss[0]
	}
	return h
}

// NewHandlerWithOptions creates a Handler with required stores and options.
func NewHandlerWithOptions(s identity.IdentityStore, talents, personalities, writingStyles *attribute.Store, opts ...Option) *Handler {
	if s == nil {
		panic("mcp.NewHandlerWithOptions: store must not be nil")
	}
	if talents == nil {
		panic("mcp.NewHandlerWithOptions: talents store must not be nil")
	}
	if personalities == nil {
		panic("mcp.NewHandlerWithOptions: personalities store must not be nil")
	}
	if writingStyles == nil {
		panic("mcp.NewHandlerWithOptions: writingStyles store must not be nil")
	}
	h := &Handler{
		store:         s,
		talents:       talents,
		personalities: personalities,
		writingStyles: writingStyles,
	}
	for _, opt := range opts {
		opt(h)
	}
	return h
}

// RegisterTools adds all ethos MCP tools to the given server.
func (h *Handler) RegisterTools(s *mcpserver.MCPServer) {
	h.registerEnablementTools(s)
	// Identity tool (consolidated)
	h.addTool(s, h.identityTool(), (*Handler).handleIdentity)
	// Extension tool (consolidated)
	h.addTool(s, h.extTool(), (*Handler).handleExt)
	// Session tool (consolidated)
	h.addTool(s, h.sessionTool(), (*Handler).handleSession)
	// Doctor tool (standalone admin tool)
	h.addTool(s, h.doctorTool(), (*Handler).handleDoctor)
	// Attribute tools (consolidated)
	h.registerAttributeTools(s)
	// Role tool (if store configured)
	if h.roles != nil {
		h.addTool(s, h.roleTool(), (*Handler).handleRole)
	}
	// Team tool (if store configured)
	if h.teams != nil {
		h.addTool(s, h.teamTool(), (*Handler).handleTeam)
	}
	// Mission tool (if store configured)
	if h.missionStore != nil {
		h.addTool(s, h.missionTool(), (*Handler).handleMission)
		// Pipeline tool: same store, named so a deferred-tool listing says
		// what it is for.
		h.addTool(s, h.pipelineTool(), (*Handler).handlePipeline)
	}
	// ADR tool (if store configured)
	if h.adrStore != nil {
		h.addTool(s, h.adrTool(), (*Handler).handleADR)
	}
	// Vendor tool (if a runner is configured)
	if h.vendor != nil {
		h.addTool(s, h.vendorTool(), (*Handler).handleVendor)
	}
}

// --- Tool Definitions ---

func (h *Handler) identityTool() mcplib.Tool {
	// method and reference are dispatch-level, not identity fields; the rest
	// (name, handle, kind, email, github, agent, writing_style, personality,
	// talents) are generated from the schema registry.
	fixed := []mcplib.ToolOption{
		mcplib.WithDescription("Manage identities. Methods: whoami, list, get, create."),
		mcplib.WithString("method", mcplib.Required(),
			mcplib.Enum("whoami", "list", "get", "create"),
			mcplib.Description("Operation to perform."),
		),
		mcplib.WithBoolean("reference",
			mcplib.Description("If true, return attribute slugs only without resolving .md content. For whoami, get."),
		),
		callerOption(),
	}
	return mcplib.NewTool("identity", withOptions(fixed, schema.Identity)...)
}

// --- Tool Handlers ---

func (h *Handler) handleIdentity(ctx context.Context, req mcplib.CallToolRequest) (*mcplib.CallToolResult, error) {
	method := stringArg(req, "method", "")
	switch method {
	case "whoami":
		return h.handleWhoami(ctx, req)
	case "list":
		return h.handleListIdentities(ctx, req)
	case "get":
		return h.handleGetIdentity(ctx, req)
	case "create":
		return h.handleCreateIdentity(ctx, req)
	default:
		return mcplib.NewToolResultError(fmt.Sprintf("unknown method %q", method)), nil
	}
}

func (h *Handler) handleIam(_ context.Context, req mcplib.CallToolRequest, sessionID string) (*mcplib.CallToolResult, error) {
	persona := stringArg(req, "persona", "")
	if persona == "" {
		return mcplib.NewToolResultError("persona is required for iam"), nil
	}
	if ref, present, err := h.requestCaller(req); present {
		if err != nil {
			return mcplib.NewToolResultError(err.Error()), nil
		}
		if err := h.unusableStore(); err != nil {
			// The persona is checked against the identity store: a store that
			// cannot be used must not answer for it (the session tool itself is
			// unguarded, its roster being global).
			what, _, _ := resolve.Describe(err)
			return mcplib.NewToolResultError(fmt.Sprintf("iam: %s (%v); the persona is refused rather than checked against the global store", what, err)), nil
		}
		if sessionID != ref.sessionID {
			return mcplib.NewToolResultError("session_id must match the declared caller for iam"), nil
		}
		agentID, err := stringArgStrict(req, "agent_id")
		if err != nil {
			return mcplib.NewToolResultError(err.Error()), nil
		}
		if agentID != "" && agentID != ref.agentID {
			return mcplib.NewToolResultError("agent_id must match the declared caller for iam"), nil
		}
		caller, err := h.callerParticipant(ref)
		if err != nil {
			return mcplib.NewToolResultError(err.Error()), nil
		}
		// A persona-less caller (DES-007) has nothing to validate: iam is how
		// such an instance declares one.
		if caller.Persona != "" {
			if _, err := h.loadCallerIdentity(caller.Persona); err != nil {
				return mcplib.NewToolResultError(err.Error()), nil
			}
		}
		if _, err := h.loadCallerIdentity(persona); err != nil {
			return mcplib.NewToolResultError(err.Error()), nil
		}
		if err := h.sessionStore.SetExistingPersona(ref.sessionID, ref.agentID, persona); err != nil {
			return mcplib.NewToolResultError(fmt.Sprintf("failed to set persona: %v", err)), nil
		}
		return mcplib.NewToolResultText(fmt.Sprintf("Set persona %q for %s in session %s", persona, ref.agentID, ref.sessionID)), nil
	}

	agentID, err := h.noCallerIam(sessionID, persona)
	if err != nil {
		return mcplib.NewToolResultError(err.Error()), nil
	}
	return mcplib.NewToolResultText(fmt.Sprintf("Set persona %q for %s in session %s", persona, agentID, sessionID)), nil
}

// StoreErr is the store error the handler was built with: the location's own
// error, or one found while building the stores (a repository ADR store that
// cannot be constructed). The guarded tools refuse writes while it is set.
func (h *Handler) StoreErr() error { return h.storeErr }

// unusableStore is why the repository store cannot answer an identity now: the
// location the handler was built for, or, as handleWhoami checks, the store
// located again and the bundle or policy configuration read again. nil when it
// can.
func (h *Handler) unusableStore() error {
	if h.storeErr != nil {
		return h.storeErr
	}
	loc := resolve.Roots()
	if err := loc.Err(); err != nil {
		return err
	}
	return bundle.ConfigIssue(loc.Store, loc.Ethos, h.globalRoot())
}

func (h *Handler) handleWhoami(_ context.Context, req mcplib.CallToolRequest) (*mcplib.CallToolResult, error) {
	loc := resolve.Roots()
	if err := loc.Err(); err != nil {
		// As the CLI: an identity answered from a store that cannot be used is
		// the wrong answer, not a partial one.
		what, _, _ := resolve.Describe(err)
		return mcplib.NewToolResultError(fmt.Sprintf("whoami: %s (%v); identity is refused rather than answered from the global store", what, err)), nil
	}
	if issue := bundle.ConfigIssue(loc.Store, loc.Ethos, h.globalRoot()); issue != nil {
		what, _, _ := resolve.Describe(issue)
		return mcplib.NewToolResultError(fmt.Sprintf("whoami: %s (%v); identity is refused", what, issue)), nil
	}
	if ref, present, err := h.requestCaller(req); present {
		if err != nil {
			return mcplib.NewToolResultError(err.Error()), nil
		}
		caller, err := h.callerParticipant(ref)
		if err != nil {
			return mcplib.NewToolResultError(err.Error()), nil
		}
		if caller.Persona == "" {
			return mcplib.NewToolResultText(noIdentity(caller)), nil
		}
		id, err := h.loadCallerIdentity(caller.Persona, identity.Reference(boolArg(req, "reference", false)))
		if err != nil {
			return mcplib.NewToolResultError(err.Error()), nil
		}
		return jsonResult(id)
	}
	caller := identity.ForCaller(h.store)
	handle, err := h.noCallerHandle(caller, loc.Checkout)
	if errors.Is(err, errNoCaller) {
		return mcplib.NewToolResultError(err.Error()), nil
	}
	if err != nil {
		return mcplib.NewToolResultError(fmt.Sprintf("no identity resolved: %v", err)), nil
	}

	var opts []identity.LoadOption
	if boolArg(req, "reference", false) {
		opts = append(opts, identity.Reference(true))
	}

	id, loadErr := caller.Load(handle, opts...)
	if loadErr != nil {
		return identityLoadError(handle, loadErr), nil
	}

	return jsonResult(id)
}

// identityLoadError renders a failed identity Load for MCP. An
// incomplete repo-authoritative set carries its own fully-formed
// diagnostic — which refs are missing, where ethos looked, and the
// vendor command that fixes it — so it is surfaced verbatim rather than
// flattened into a generic "not found" that discards all of it
// (DES-057 Part A, DES-020).
func identityLoadError(handle string, err error) *mcplib.CallToolResult {
	var incomplete *repomiss.ErrIncompleteRepoSet
	if errors.As(err, &incomplete) {
		return mcplib.NewToolResultError(err.Error())
	}
	return mcplib.NewToolResultError(fmt.Sprintf("identity %q not found: %v", handle, err))
}

func (h *Handler) handleListIdentities(_ context.Context, _ mcplib.CallToolRequest) (*mcplib.CallToolResult, error) {
	result, err := h.store.List()
	if err != nil {
		return mcplib.NewToolResultError(fmt.Sprintf("failed to list identities: %v", err)), nil
	}

	type entry struct {
		Handle       string `json:"handle"`
		Name         string `json:"name"`
		Kind         string `json:"kind"`
		Personality  string `json:"personality,omitempty"`
		WritingStyle string `json:"writing_style,omitempty"`
	}

	entries := make([]entry, 0, len(result.Identities))
	for _, id := range result.Identities {
		entries = append(entries, entry{
			Handle:       id.Handle,
			Name:         id.Name,
			Kind:         id.Kind,
			Personality:  id.Personality,
			WritingStyle: id.WritingStyle,
		})
	}

	return jsonResult(entries)
}

func (h *Handler) handleGetIdentity(_ context.Context, req mcplib.CallToolRequest) (*mcplib.CallToolResult, error) {
	handle := stringArg(req, "handle", "")
	if handle == "" {
		return mcplib.NewToolResultError("handle is required"), nil
	}

	var opts []identity.LoadOption
	if boolArg(req, "reference", false) {
		opts = append(opts, identity.Reference(true))
	}

	id, err := h.store.Load(handle, opts...)
	if err != nil {
		return identityLoadError(handle, err), nil
	}

	return jsonResult(id)
}

func (h *Handler) handleCreateIdentity(_ context.Context, req mcplib.CallToolRequest) (*mcplib.CallToolResult, error) {
	// Read every field strictly: a wrong-typed value must fail loud, not
	// coerce to "" (silently dropping an optional field) or to a bare
	// "required" error that hides the real cause. Same silent-drop class as
	// the role and team create paths.
	fields := map[string]string{}
	for _, key := range []string{"name", "handle", "kind", "email", "github", "agent", "writing_style", "personality", "checks"} {
		v, err := stringArgStrict(req, key)
		if err != nil {
			return mcplib.NewToolResultError(err.Error()), nil
		}
		fields[key] = v
	}
	for _, key := range []string{"name", "handle", "kind"} {
		if fields[key] == "" {
			return mcplib.NewToolResultError(fmt.Sprintf("%s is required for create", key)), nil
		}
	}
	talents, err := stringListArg(req, "talents")
	if err != nil {
		return mcplib.NewToolResultError(err.Error()), nil
	}

	id := &identity.Identity{
		Name:         fields["name"],
		Handle:       fields["handle"],
		Kind:         fields["kind"],
		Email:        fields["email"],
		GitHub:       fields["github"],
		Agent:        fields["agent"],
		Checks:       fields["checks"],
		WritingStyle: fields["writing_style"],
		Personality:  fields["personality"],
		Talents:      talents,
	}

	if err := id.Validate(); err != nil {
		return mcplib.NewToolResultError(fmt.Sprintf("validation failed: %v", err)), nil
	}
	if err := h.store.Save(id); err != nil {
		return mcplib.NewToolResultError(fmt.Sprintf("failed to save: %v", err)), nil
	}

	return jsonResult(id)
}

// --- Extension Tool (consolidated) ---

func (h *Handler) extTool() mcplib.Tool {
	return mcplib.NewTool("ext",
		mcplib.WithDescription("Manage tool-scoped extensions on identities. Methods: get, set, del, list."),
		mcplib.WithString("method", mcplib.Required(),
			mcplib.Enum("get", "set", "del", "list"),
			mcplib.Description("Operation to perform."),
		),
		mcplib.WithString("handle", mcplib.Required(),
			mcplib.Description("Identity handle."),
		),
		mcplib.WithString("namespace",
			mcplib.Description("Tool namespace (e.g. beadle, biff). Required for get, set, del."),
		),
		mcplib.WithString("key",
			mcplib.Description("Key name. Required for set. Optional for get (omit for all keys) and del (omit to delete namespace)."),
		),
		mcplib.WithString("value",
			mcplib.Description("Value to store. Required for set."),
		),
	)
}

func (h *Handler) handleExt(_ context.Context, req mcplib.CallToolRequest) (*mcplib.CallToolResult, error) {
	method := stringArg(req, "method", "")
	handle := stringArg(req, "handle", "")
	namespace := stringArg(req, "namespace", "")
	key := stringArg(req, "key", "")
	value := stringArg(req, "value", "")

	if handle == "" {
		return mcplib.NewToolResultError("handle is required"), nil
	}

	switch method {
	case "get":
		if namespace == "" {
			return mcplib.NewToolResultError("namespace is required for get"), nil
		}
		m, err := h.store.ExtGet(handle, namespace, key)
		if err != nil {
			return mcplib.NewToolResultError(err.Error()), nil
		}
		return jsonResult(m)
	case "set":
		if namespace == "" {
			return mcplib.NewToolResultError("namespace is required for set"), nil
		}
		if key == "" {
			return mcplib.NewToolResultError("key is required for set"), nil
		}
		if _, ok := req.GetArguments()["value"]; !ok {
			return mcplib.NewToolResultError("value is required for set"), nil
		}
		if err := h.store.ExtSet(handle, namespace, key, value); err != nil {
			return mcplib.NewToolResultError(err.Error()), nil
		}
		return mcplib.NewToolResultText(fmt.Sprintf("set %s/%s/%s", handle, namespace, key)), nil
	case "del":
		if namespace == "" {
			return mcplib.NewToolResultError("namespace is required for del"), nil
		}
		if err := h.store.ExtDel(handle, namespace, key); err != nil {
			return mcplib.NewToolResultError(err.Error()), nil
		}
		if key == "" {
			return mcplib.NewToolResultText(fmt.Sprintf("deleted namespace %s/%s", handle, namespace)), nil
		}
		return mcplib.NewToolResultText(fmt.Sprintf("deleted %s/%s/%s", handle, namespace, key)), nil
	case "list":
		namespaces, err := h.store.ExtList(handle)
		if err != nil {
			return mcplib.NewToolResultError(err.Error()), nil
		}
		if namespaces == nil {
			namespaces = []string{}
		}
		return jsonResult(namespaces)
	default:
		return mcplib.NewToolResultError(fmt.Sprintf("unknown method %q", method)), nil
	}
}

// --- Session Tool (consolidated) ---

func (h *Handler) sessionTool() mcplib.Tool {
	return mcplib.NewTool("session",
		mcplib.WithDescription("Manage session roster. Methods: roster, join, leave, iam. Session ID is auto-discovered if omitted."),
		mcplib.WithString("method", mcplib.Required(),
			mcplib.Enum("roster", "join", "leave", "iam"),
			mcplib.Description("Operation to perform."),
		),
		mcplib.WithString("session_id",
			mcplib.Description("Session ID. Omit to auto-discover via process tree."),
		),
		mcplib.WithString("agent_id",
			mcplib.Description("Agent ID. Required for join, leave."),
		),
		mcplib.WithString("persona",
			mcplib.Description("Persona handle. Optional for join."),
		),
		mcplib.WithString("parent",
			mcplib.Description("Parent agent ID. Optional for join."),
		),
		mcplib.WithString("agent_type",
			mcplib.Description("Agent type (e.g. code-reviewer, Explore). Optional for join."),
		),
		callerOption(),
	)
}

// resolveSessionID discovers the session ID: a declared caller's session, the
// session_id arg (an administrative target), then, for a call that declared no
// caller, noCallerSessionID: errNoCaller under Claude Code, otherwise the shared
// harness-neutral chain (ETHOS_SESSION, then the Claude PID walk), parity with
// the CLI (DES-061 R4).
//
// Mission 005 finding A: this used to collapse resolve.SessionID's two
// failure sentinels into one generic message, so a corrupt pointer file
// (a session WAS expected, per resolve.ErrNoSession) was reported
// identically to the ordinary case of genuinely running with no Claude
// Code session at all (resolve.ErrNotUnderClaudeCode) — indistinguishable
// to the caller, and to whoever debugs the report. Now surfaces the real
// cause for the former while keeping the plain, actionable message for
// the latter, mirroring cmd/ethos/iam.go's split.
func (h *Handler) resolveSessionID(req mcplib.CallToolRequest) (string, error) {
	ref, present, callerErr := h.requestCaller(req)
	if present {
		if callerErr != nil {
			return "", callerErr
		}
		explicit, err := stringArgStrict(req, "session_id")
		if err != nil {
			return "", err
		}
		if stringArg(req, "method", "") == "iam" && explicit != "" && explicit != ref.sessionID {
			return "", fmt.Errorf("session_id must match the declared caller for iam")
		}
		// Explicit roster/join/leave are administrative operations, not
		// declarations about the caller. They may target another session.
		if explicit != "" {
			return explicit, nil
		}
		if _, err := h.callerParticipant(ref); err != nil {
			return "", err
		}
		return ref.sessionID, nil
	}
	sessionID := stringArg(req, "session_id", "")
	if sessionID != "" {
		return sessionID, nil
	}
	if h.sessionStore == nil {
		return "", fmt.Errorf("session store not configured")
	}
	sid, err := h.noCallerSessionID()
	if err == nil {
		return sid, nil
	}
	if errors.Is(err, errNoCaller) {
		return "", err
	}
	if errors.Is(err, resolve.ErrNotUnderClaudeCode) {
		return "", fmt.Errorf("no active session; run `ethos session start` or pass session_id")
	}
	return "", fmt.Errorf("no active session: %w", err)
}

// callerSessionID is the session of the caller a request declares, for the
// operations that act on the caller's own session (mission binding). Without a
// declared caller it is noCallerSessionID. A declared caller must be an exact
// roster participant, and no other source answers for it.
func (h *Handler) callerSessionID(req mcplib.CallToolRequest) (string, error) {
	ref, present, err := h.requestCaller(req)
	if !present {
		return h.noCallerSessionID()
	}
	if err != nil {
		return "", err
	}
	if _, err := h.callerParticipant(ref); err != nil {
		return "", err
	}
	return ref.sessionID, nil
}

func (h *Handler) handleSession(ctx context.Context, req mcplib.CallToolRequest) (*mcplib.CallToolResult, error) {
	if h.sessionStore == nil {
		return mcplib.NewToolResultError("session store not configured"), nil
	}
	method := stringArg(req, "method", "")
	sessionID, err := h.resolveSessionID(req)
	if err != nil {
		return mcplib.NewToolResultError(err.Error()), nil
	}

	switch method {
	case "roster":
		roster, err := h.sessionStore.Load(sessionID)
		if err != nil {
			return mcplib.NewToolResultError(fmt.Sprintf("failed to load roster: %v", err)), nil
		}
		return jsonResult(roster)

	case "join":
		if stringArg(req, "agent_id", "") == "" {
			return mcplib.NewToolResultError("agent_id is required for join"), nil
		}
		p := session.Participant{
			AgentID:   stringArg(req, "agent_id", ""),
			Persona:   stringArg(req, "persona", ""),
			Parent:    stringArg(req, "parent", ""),
			AgentType: stringArg(req, "agent_type", ""),
		}
		if err := h.sessionStore.Join(sessionID, p); err != nil {
			return mcplib.NewToolResultError(fmt.Sprintf("failed to join: %v", err)), nil
		}
		return jsonResult(p)

	case "leave":
		agentID := stringArg(req, "agent_id", "")
		if agentID == "" {
			return mcplib.NewToolResultError("agent_id is required for leave"), nil
		}
		if err := h.sessionStore.Leave(sessionID, agentID); err != nil {
			return mcplib.NewToolResultError(fmt.Sprintf("failed to leave: %v", err)), nil
		}
		return mcplib.NewToolResultText(fmt.Sprintf("Removed %s from session %s", agentID, sessionID)), nil

	case "iam":
		return h.handleIam(ctx, req, sessionID)

	default:
		return mcplib.NewToolResultError(fmt.Sprintf("unknown method %q", method)), nil
	}
}

// --- Doctor Tool (standalone admin) ---

func (h *Handler) doctorTool() mcplib.Tool {
	return mcplib.NewTool("doctor",
		mcplib.WithDescription("Check installation health: identity directory, human identity, default agent, duplicate fields."),
		callerOption(),
	)
}

func (h *Handler) handleDoctor(_ context.Context, req mcplib.CallToolRequest) (*mcplib.CallToolResult, error) {
	loc := resolve.Roots()
	// The Human identity row is the caller's: a declared caller is answered from
	// its exact participant, a call with none from noCallerDoctor. No row is
	// ever derived from the environment, PID, git or OS under Claude Code.
	var results []doctor.Result
	if ref, present, err := h.requestCaller(req); present {
		results = doctor.RunAllForCaller(loc, h.store, h.sessionStore, h.teams, h.declaredCallerResult(ref, err))
	} else {
		results = h.noCallerDoctor(loc)
	}

	// Format as table text per DES-020.
	headers := []string{"NAME", "STATUS", "DETAIL"}
	rows := make([][]string, len(results))
	for i, r := range results {
		rows[i] = []string{r.Name, r.Status, r.Detail}
	}

	summary := fmt.Sprintf("%d checks, %d passed", len(results), doctor.PassedCount(results))
	if w := doctor.WarnCount(results); w > 0 {
		summary += fmt.Sprintf(", %d warning(s)", w)
	}
	table := hook.FormatTable(headers, rows)
	return mcplib.NewToolResultText(summary + "\n\n" + table), nil
}

// --- Helpers ---

func stringArg(req mcplib.CallToolRequest, key, fallback string) string {
	args := req.GetArguments()
	if v, ok := args[key]; ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return fallback
}

func boolArg(req mcplib.CallToolRequest, key string, fallback bool) bool {
	args := req.GetArguments()
	if v, ok := args[key]; ok {
		switch b := v.(type) {
		case bool:
			return b
		case string:
			return strings.EqualFold(b, "true") || b == "1"
		}
	}
	return fallback
}

// stringArgStrict reads a string argument, erroring when the key is present
// but not a string. Unlike stringArg it does not coerce a wrong-typed value
// to a fallback, which would let a malformed field slip through create as if
// omitted — the silent-drop class DES-066 exists to close. An absent key
// returns the empty string, so a required-field caller still checks for "".
func stringArgStrict(req mcplib.CallToolRequest, key string) (string, error) {
	v, ok := req.GetArguments()[key]
	if !ok {
		return "", nil
	}
	s, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("%s must be a string, got %T", key, v)
	}
	return s, nil
}

// boolArgStrict reads a boolean argument, erroring when the key is present
// but is not a JSON boolean. boolArg also accepts "true" and "1"; a flag
// that gates a write must not guess, so "yes" or 1 is refused rather than
// read as false.
func boolArgStrict(req mcplib.CallToolRequest, key string) (bool, error) {
	v, ok := req.GetArguments()[key]
	if !ok {
		return false, nil
	}
	b, ok := v.(bool)
	if !ok {
		return false, fmt.Errorf("%s must be a boolean, got %T", key, v)
	}
	return b, nil
}

// stringListArg reads a list-of-string argument, erroring when the key is
// present but is not an array or holds a non-string element. It never
// silently drops a malformed value or element — the silent-drop class
// DES-066 exists to close. An absent key returns nil, matching an omitted
// optional list.
func stringListArg(req mcplib.CallToolRequest, key string) ([]string, error) {
	rawVal, ok := req.GetArguments()[key]
	if !ok {
		return nil, nil
	}
	raw, ok := rawVal.([]interface{})
	if !ok {
		return nil, fmt.Errorf("%s must be an array, got %T", key, rawVal)
	}
	var out []string
	for i, v := range raw {
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("%s[%d] must be a string, got %T", key, i, v)
		}
		out = append(out, s)
	}
	return out, nil
}

func jsonResult(v any) (*mcplib.CallToolResult, error) {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return mcplib.NewToolResultError(fmt.Sprintf("JSON marshal error: %v", err)), nil
	}
	return mcplib.NewToolResultText(string(data)), nil
}

// globalRoot is ~/.punt-labs/ethos, or "" when home cannot be determined.
func (h *Handler) globalRoot() string {
	root, _ := layout.MachineRoot()
	return root
}
