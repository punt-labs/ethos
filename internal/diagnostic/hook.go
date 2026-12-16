package diagnostic

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/punt-labs/ethos/v4/internal/plugincommand"
	"github.com/punt-labs/ethos/v4/internal/pluginskill"
	"github.com/punt-labs/ethos/v4/internal/redact"
)

type hookKey struct{}

// HookInvocation carries metadata from hook dispatch to the invocation log.
type HookInvocation struct {
	mu                        sync.Mutex
	project, checkout, tool   string
	sessionID, agentID, agent string
	feature                   string
}

func WithHookInvocation(ctx context.Context) (context.Context, *HookInvocation) {
	h := &HookInvocation{project: "unknown"}
	ctx = context.WithValue(ctx, hookKey{}, h)
	SetHookIdentity(ctx, os.Getenv("ETHOS_SESSION"), os.Getenv("ETHOS_AGENT_ID"), os.Getenv("CLAUDE_AGENT_TYPE"))
	return ctx, h
}

// SetHookProject records names only, not the absolute paths of local checkouts.
func SetHookProject(ctx context.Context, project, checkout string) {
	if h, ok := ctx.Value(hookKey{}).(*HookInvocation); ok {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.project, h.checkout = "none", ""
		if project != "" {
			h.project = redact.Prose(filepath.Base(project))
		} else if checkout != "" {
			h.project = "unknown"
		}
		if checkout != "" && checkout != project {
			h.checkout = redact.Prose(filepath.Base(checkout))
		}
	}
}

var hookToolName = regexp.MustCompile(`^[a-zA-Z0-9_.:-]{1,128}$`)
var hookAgent = regexp.MustCompile(`^([a-zA-Z0-9_-]{2,127}:)?[a-zA-Z0-9_-]{1,128}$`)

func safeHookAgent(agent string) bool {
	return len(agent) <= 128 && hookAgent.MatchString(agent) && redact.SecretsString(agent) == agent
}

// SetHookInput records allowlisted identifiers, never tool inputs or output.
func SetHookInput(ctx context.Context, input map[string]any) {
	sessionID, _ := input["session_id"].(string)
	agentID, _ := input["agent_id"].(string)
	agentType, _ := input["agent_type"].(string)
	if handle, _ := input["agent_handle"].(string); safeHookAgent(handle) {
		agentType = handle
	}
	SetHookIdentity(ctx, sessionID, agentID, agentType)
	if h, ok := ctx.Value(hookKey{}).(*HookInvocation); ok {
		if tool, _ := input["tool_name"].(string); hookToolName.MatchString(tool) && redact.SecretsString(tool) == tool {
			h.mu.Lock()
			h.tool = tool
			h.mu.Unlock()
		}
		if feature := featureUsed(input); feature != "" {
			h.mu.Lock()
			h.feature = feature
			h.mu.Unlock()
		}
	}
}

// SetHookIdentity enriches the log with session or agent identity already known to the hook.
func SetHookIdentity(ctx context.Context, sessionID, agentID, agent string) {
	if h, ok := ctx.Value(hookKey{}).(*HookInvocation); ok {
		h.mu.Lock()
		defer h.mu.Unlock()
		if redact.IsSessionID(sessionID) {
			if h.sessionID != "" && h.sessionID != sessionID {
				h.agentID, h.agent = "", ""
			}
			h.sessionID = sessionID
		}
		if redact.IsSessionID(agentID) {
			if agentID != h.agentID {
				h.agent = ""
			}
			h.agentID = agentID
		}
		if safeHookAgent(agent) {
			h.agent = agent
		}
	}
}

// Feature names the ethos skill or slash command this hook saw used, as
// "skill:<slug>" or "command:<name>", or "" when it saw none.
func (h *HookInvocation) Feature() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.feature
}

// ethosFeature matches a skill or command name in either ethos plugin
// namespace; group 1 is the namespace, group 2 the name.
var ethosFeature = regexp.MustCompile(`^(ethos(?:-dev)?):([a-z0-9-]{1,64})$`)

// featureUsed names the ethos skill or slash command a hook payload shows
// being used, or "". It reads only the name, never arguments or prompt text,
// and only names ethos ships, so the result is one of a closed set:
//
//   - PreToolUse of the Skill tool: the model invoked a skill or a plugin
//     command. PostToolUse sees the same call again and is not counted.
//   - UserPromptExpansion of a slash command: a person typed /ethos:<name>,
//     which is a skill or a command. Typing it does not reach PreToolUse.
//
// The development plugin ships each command as <name>-dev.md, so in the
// ethos-dev namespace a "-dev" suffix is dropped and the use counts under the
// command's canonical name.
func featureUsed(input map[string]any) string {
	event, _ := input["hook_event_name"].(string)
	var name string
	switch event {
	case "PreToolUse":
		if tool, _ := input["tool_name"].(string); tool != "Skill" {
			return ""
		}
		toolInput, _ := input["tool_input"].(map[string]any)
		name, _ = toolInput["skill"].(string)
	case "UserPromptExpansion":
		if kind, _ := input["expansion_type"].(string); kind != "slash_command" {
			return ""
		}
		name, _ = input["command_name"].(string)
	default:
		return ""
	}
	m := ethosFeature.FindStringSubmatch(name)
	if m == nil {
		return ""
	}
	namespace, slug := m[1], m[2]
	if pluginskill.Is(slug) {
		return "skill:" + slug
	}
	if namespace == "ethos-dev" {
		slug = strings.TrimSuffix(slug, "-dev")
	}
	if plugincommand.Is(slug) {
		return "command:" + slug
	}
	return ""
}

// FeatureNames is every value Feature can return, for a closed usage schema.
func FeatureNames() []string {
	var out []string
	for _, slug := range pluginskill.Slugs() {
		out = append(out, "skill:"+slug)
	}
	for _, name := range plugincommand.Names() {
		out = append(out, "command:"+name)
	}
	return out
}

func (h *HookInvocation) Attrs() []any {
	h.mu.Lock()
	defer h.mu.Unlock()
	attrs := []any{"project", h.project, "pid", os.Getpid()}
	if h.checkout != "" {
		attrs = append(attrs, "checkout", h.checkout)
	}
	if h.tool != "" {
		attrs = append(attrs, "tool", h.tool)
	}
	if h.feature != "" {
		attrs = append(attrs, "feature", h.feature)
	}
	if h.sessionID != "" {
		attrs = append(attrs, "session_id", h.sessionID)
	}
	if h.agentID != "" {
		attrs = append(attrs, "agent_id", h.agentID)
	}
	if h.agent != "" {
		attrs = append(attrs, "agent", h.agent)
	}
	return attrs
}

type HookCheckDetails struct {
	Isolation            string
	IsolationResidual    string
	DeveloperFingerprint string
	KeyDeferralReason    string
	KeyVerificationTime  time.Duration
}

// LogHookCheck records a check's runtime without logging its arguments or output.
func LogHookCheck(ctx context.Context, checkout, cwd, stage, name, outcome string, duration time.Duration, details ...HookCheckDetails) {
	if h, ok := ctx.Value(hookKey{}).(*HookInvocation); ok {
		attrs := append(h.Attrs(), "check_checkout", redact.Prose(filepath.Base(checkout)), "stage", stage, "check", redact.Prose(name), "outcome", outcome, "duration_ms", duration.Milliseconds())
		if len(details) != 0 {
			detail := details[0]
			attrs = append(attrs, "isolation", detail.Isolation)
			if detail.IsolationResidual != "" {
				attrs = append(attrs, "isolation_residual", detail.IsolationResidual)
			}
			if detail.DeveloperFingerprint != "" {
				attrs = append(attrs, "developer_fingerprint", detail.DeveloperFingerprint)
			}
			if detail.KeyDeferralReason != "" {
				attrs = append(attrs, "deferral_reason", detail.KeyDeferralReason, "key_verification_ms", detail.KeyVerificationTime.Milliseconds())
			}
		}
		if cwd == "" {
			cwd = checkout
		}
		if dir, err := filepath.Rel(checkout, cwd); err == nil && filepath.IsLocal(dir) {
			attrs = append(attrs, "dir", redact.Prose(filepath.ToSlash(dir)))
		}
		FromContext(ctx).Info("Check finished", attrs...)
	}
}
