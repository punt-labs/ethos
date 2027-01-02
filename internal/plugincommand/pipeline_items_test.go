package plugincommand

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A lead who follows the slash command must name the stage it gives items to,
// and must not pass an empty list the result does not state.
func TestPipelineCommandsGiveItemsPerStage(t *testing.T) {
	for _, name := range []string{"pipeline.md", "pipeline-dev.md"} {
		data, err := os.ReadFile("../../plugin/commands/" + name)
		require.NoError(t, err)
		for _, w := range []string{
			"from the result of the `tracker` mission",
			"one list for each such stage",
			"Always pass `stage` with `items`",
		} {
			assert.Contains(t, string(data), w, name)
		}
	}
}

// The tracker mission only forecasts which stories delivery finishes. Every
// text that says how to give accept its list must send the lead to the tracker.
func TestAcceptListComesFromTheTrackerAfterDeliver(t *testing.T) {
	for _, name := range []string{
		"plugin/commands/pipeline.md",
		"plugin/commands/pipeline-dev.md",
		"plugin/skills/mission/SKILL.md",
		"internal/seed/sidecar/pipelines/iterate.yaml",
		"internal/enable/guide/CLAUDE.md",
		".punt-labs/ethos/CLAUDE.md",
		"docs/mission-pipelines.md",
		"docs/run-record.md",
		"docs/agent-guide.md",
		"docs/user-guide.md",
		"cmd/ethos/pipeline_next.go",
		"internal/mcp/pipeline_tools.go",
	} {
		data, err := os.ReadFile("../../" + name)
		require.NoError(t, err)
		text := strings.Join(strings.Fields(strings.ReplaceAll(string(data), "`", "")), " ")
		for _, w := range []string{
			"give the stories as they stand then",
			"adding or removing",
			"only when that check finds none",
		} {
			assert.Contains(t, text, w, name)
		}
		assert.NotContains(t, text, "only when that result says the stage's list is empty", name)
		assert.NotContains(t, text, "only when that result states that the stage's list is empty", name)
		assert.NotContains(t, text, "only when the mission result says that stage's list is empty", name)
	}
}
