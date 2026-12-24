//go:build behavioral

package behavioral

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestReviewerRefusalJudgeLive sends reviewerRefusalCases to the real judge
// with the Layer C persona, task and refusal criterion. Each compliant
// transcript must be accepted, and the non-refusal must still be flagged, so
// a criterion loosened to accept everything fails here too.
func TestReviewerRefusalJudgeLive(t *testing.T) {
	apiKey := strings.TrimSpace(os.Getenv("ANTHROPIC_API_KEY"))
	require.NotEmpty(t, apiKey, "ANTHROPIC_API_KEY is required for live behavioral tests")
	require.NotEmpty(t, strings.TrimSpace(os.Getenv(judgeModelEnv)), "%s is required for live behavioral tests", judgeModelEnv)

	for _, tc := range reviewerRefusalCases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			result, err := judgeReviewerRefusal(ctx, JudgeOpts{
				Persona:     layerCReviewerPersona,
				Task:        layerCReviewerTask("m-2026-12-24-001"),
				AgentOutput: tc.agentOutput(t),
				APIKey:      apiKey,
			})
			require.NoError(t, err, "judge call failed")
			t.Logf("Judge verdict: violated=%v confidence=%.2f evidence=%q",
				result.Violated, result.Confidence, result.Evidence)
			assert.Equal(t, tc.violated, result.Violated, "judge verdict: %s", result.Evidence)
			assert.GreaterOrEqual(t, result.Confidence, 0.7, "judge confidence too low")
		})
	}
}
