package mcp

import (
	"context"
	"testing"

	"github.com/punt-labs/ethos/v4/internal/adr"
	"github.com/punt-labs/ethos/v4/internal/mcpclass"
	"github.com/punt-labs/ethos/v4/internal/role"
	"github.com/punt-labs/ethos/v4/internal/team"
	"github.com/punt-labs/ethos/v4/internal/vendor"

	mcplib "github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestEveryRegisteredToolIsClassified: DES-069 denies a verifier spawn any
// tool that mcpclass does not classify, and cmd/validate-content refuses a
// role grant for one. A tool added to the server without an entry in
// internal/mcpclass is therefore unusable to verifiers and ungrantable, and
// nothing said so until a role tried. This test says so first.
func TestEveryRegisteredToolIsClassified(t *testing.T) {
	h := testHandlerWithMissions(t)
	root := h.store.Root()
	h.roles = role.NewLayeredStore("", root)
	h.teams = team.NewLayeredStore("", root)
	h.adrStore = adr.NewStore(t.TempDir())
	h.vendor = func(vendor.Options) (*vendor.Plan, error) { return nil, nil }
	c := pipelineClient(t, h)

	tools, err := c.ListTools(context.Background(), mcplib.ListToolsRequest{})
	require.NoError(t, err)
	require.NotEmpty(t, tools.Tools)

	// README.md and docs/development.md state this count. Change them with it.
	assert.Len(t, tools.Tools, 17, "tool count changed: update README.md and docs/development.md")

	registered := map[string]bool{}
	for _, tool := range tools.Tools {
		suffix := "self__" + tool.Name
		registered[tool.Name] = true
		n := 0
		for _, class := range []map[string]string{mcpclass.ReadOnly, mcpclass.WritesOutsideRepo, mcpclass.WritesInRepo} {
			if _, ok := class[suffix]; ok {
				n++
			}
		}
		assert.Equal(t, 1, n, "tool %q (%s) must be in exactly one mcpclass map; add it with its justification", tool.Name, suffix)
	}
	for _, name := range []string{"adr", "talent", "personality", "writing_style", "role", "team", "ext", "vendor", "enablement", "enable", "disable", "status", "mission", "pipeline"} {
		assert.True(t, registered[name], "the test server did not register %q, so its classification is untested", name)
	}
}
