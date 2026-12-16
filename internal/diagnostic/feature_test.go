package diagnostic

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

// featureOf runs one hook payload through SetHookInput and returns the ethos
// feature it names, or "".
func featureOf(t *testing.T, input map[string]any) string {
	t.Helper()
	ctx, h := WithHookInvocation(context.Background())
	SetHookInput(ctx, input)
	return h.Feature()
}

func TestHookInputNamesTheEthosSkillTheModelInvokes(t *testing.T) {
	skill := func(event, name string) map[string]any {
		return map[string]any{
			"hook_event_name": event,
			"tool_name":       "Skill",
			"tool_input":      map[string]any{"skill": name, "args": "private-arguments"},
		}
	}
	require.Equal(t, "skill:optimize-team", featureOf(t, skill("PreToolUse", "ethos:optimize-team")))
	require.Equal(t, "skill:mission", featureOf(t, skill("PreToolUse", "ethos-dev:mission")))
	// The model can also invoke a plugin command through the Skill tool.
	require.Equal(t, "command:team", featureOf(t, skill("PreToolUse", "ethos:team")))
	require.Equal(t, "command:team", featureOf(t, skill("PreToolUse", "ethos-dev:team-dev")))
	// Counted once, at PreToolUse: PostToolUse sees the same call again.
	require.Empty(t, featureOf(t, skill("PostToolUse", "ethos:optimize-team")))
	// Only skills ethos ships are counted; other plugins' and unknown names are not.
	require.Empty(t, featureOf(t, skill("PreToolUse", "loop")))
	require.Empty(t, featureOf(t, skill("PreToolUse", "lux:scene.show")))
	require.Empty(t, featureOf(t, skill("PreToolUse", "ethos:not-a-skill")))
	require.Empty(t, featureOf(t, skill("PreToolUse", "ethos:optimize-team private")))
	// Another tool is not a skill use.
	require.Empty(t, featureOf(t, map[string]any{
		"hook_event_name": "PreToolUse", "tool_name": "Bash",
		"tool_input": map[string]any{"skill": "ethos:optimize-team"},
	}))
}

func TestHookInputNamesTheEthosCommandAPersonTypes(t *testing.T) {
	typed := func(name string) map[string]any {
		return map[string]any{
			"hook_event_name": "UserPromptExpansion",
			"expansion_type":  "slash_command",
			"command_name":    name,
			"command_args":    "private-arguments",
			"prompt":          "/" + name + " private-arguments",
		}
	}
	require.Equal(t, "command:identity", featureOf(t, typed("ethos:identity")))
	require.Equal(t, "command:writing-style", featureOf(t, typed("ethos-dev:writing-style")))
	// The development plugin ships each command as <name>-dev.md; it counts
	// under its canonical name, and only in the ethos-dev namespace.
	require.Equal(t, "command:identity", featureOf(t, typed("ethos-dev:identity-dev")))
	require.Empty(t, featureOf(t, typed("ethos:identity-dev")))
	// A typed skill is a skill use, not a command.
	require.Equal(t, "skill:optimize-team", featureOf(t, typed("ethos:optimize-team")))
	require.Empty(t, featureOf(t, typed("vox:unmute")))
	require.Empty(t, featureOf(t, typed("ethos:not-a-command")))
	// An MCP prompt expansion is not a slash command.
	mcpPrompt := typed("ethos:identity")
	mcpPrompt["expansion_type"] = "mcp_prompt"
	require.Empty(t, featureOf(t, mcpPrompt))
}

func TestHookInvocationLogsTheFeature(t *testing.T) {
	ctx, h := WithHookInvocation(context.Background())
	SetHookInput(ctx, map[string]any{
		"hook_event_name": "UserPromptExpansion", "expansion_type": "slash_command",
		"command_name": "ethos:team",
	})
	require.Contains(t, h.Attrs(), "command:team")
}
