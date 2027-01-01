//go:build !windows

package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPipelineNext_SplitsTheWriteSet(t *testing.T) {
	runStart(t)
	passFirst(t)
	_, stderr, err := execRunCapturingStderr(t, "pipeline", "next", "q-1", "--write-set", "a.md b.md")
	require.NoError(t, err, stderr)
	assert.Equal(t, []string{"a.md", "b.md"}, loadStage(t, "q-1", "review").WriteSet)
	assert.Contains(t, stderr, "ethos: pipeline next: --write-set split into 2 entries")
}
