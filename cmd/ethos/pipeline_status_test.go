//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// runStart starts quick-test as run q-1 in a fresh repository and returns the
// HOME directory.
func runStart(t *testing.T) string {
	t.Helper()
	home := pipelineInProcessEnv(t)
	seedPipelineYAML(t, home, "quick-test", quickPipeline)
	_, stderr, err := execPipelineHandler(t,
		"pipeline", "start", "quick-test", "--id", "q-1",
		"--leader", "claude", "--worker", "bwk", "--evaluator", "djb",
		"--ticket", "PL-1", "--var", "target=internal/foo/")
	require.NoError(t, err, stderr)
	return home
}

func TestPipelineStatus_StartWritesARunRecordAndStatusReadsIt(t *testing.T) {
	runStart(t)

	data, err := os.ReadFile(filepath.Join(".punt-labs", "ethos", "runs", "q-1.yaml"))
	require.NoError(t, err, "start writes one run record")
	assert.Contains(t, string(data), "pipeline: quick-test")
	assert.Contains(t, string(data), "ticket: PL-1")

	stdout, stderr, err := execPipelineHandler(t, "pipeline", "status", "q-1")
	require.NoError(t, err, stderr)
	assert.Regexp(t, `(?m)^Run:\s+q-1$`, stdout)
	assert.Regexp(t, `(?m)^State:\s+open$`, stdout)
	assert.Regexp(t, `(?m)^Ticket:\s+PL-1$`, stdout)
}
