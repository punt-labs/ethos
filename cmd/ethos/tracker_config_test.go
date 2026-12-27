//go:build linux || darwin

package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCLI_TrackerConfigLine proves, through the built binary, that a repo may
// record its tracker as one line of free text and nothing else.
func TestCLI_TrackerConfigLine(t *testing.T) {
	require.NotEmpty(t, ethosBinary)
	for _, tt := range []struct {
		name, line string
		ok         bool
	}{
		{"one line", "tracker: Linear team PL, label repo:ethos\n", true},
		{"any tracker", "tracker: a whiteboard by the door\n", true},
		{"multi-line", "tracker: |\n  Linear\n  team PL\n", false},
		{"number", "tracker: 7\n", false},
		{"list", "tracker: [Linear]\n", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			se := setupCLISubprocessEnv(t)
			require.NoError(t, os.WriteFile(filepath.Join(se.repo, ".punt-labs", "ethos.yaml"),
				[]byte("agent: test-agent\n"+tt.line), 0o644))

			stdout, stderr, code := runCLI(t, se, "team", "list")
			if tt.ok {
				assert.Zero(t, code, "stdout: %s\nstderr: %s", stdout, stderr)
				assert.NotContains(t, stderr, "tracker")
				return
			}
			assert.NotZero(t, code, "stdout: %s\nstderr: %s", stdout, stderr)
			assert.Contains(t, stderr, "tracker: must be a single line of text")
		})
	}
}
