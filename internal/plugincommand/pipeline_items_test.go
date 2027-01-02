package plugincommand

import (
	"os"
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
			"only when that result states that the stage's list is empty",
		} {
			assert.Contains(t, string(data), w, name)
		}
	}
}
