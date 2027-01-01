//go:build !windows

package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPipelineNext_RefusesAnEmptyStage(t *testing.T) {
	runStart(t)
	passFirst(t)
	_, _, err := execRun(t, "pipeline", "next", "q-1", "--stage", "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--stage is empty")
	assert.NotContains(t, stageMissions(t, "q-1"), "review")
}
