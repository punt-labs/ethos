//go:build linux || darwin

package main

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/claudemd"
)

// Two real ethos processes and a second tool (a stand-in for vox taking the
// same mandated sibling lock through claudemd) edit one checkout's CLAUDE.md at
// once. Every import line must survive, and nothing is left torn.
func TestCLI_EnableContendsSafelyWithOtherWriters(t *testing.T) {
	if ethosBinary == "" {
		t.Skip("ethos binary not built")
	}
	const other = "@.punt-labs/vox/CLAUDE.md"
	for round := 0; round < 3; round++ {
		se := enableSubprocessRepo(t)
		host := filepath.Join(se.repo, "CLAUDE.md")

		var wg sync.WaitGroup
		codes := make([]int, 2)
		stderrs := make([]string, 2)
		for i := range codes {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, stderrs[i], codes[i] = runCLI(t, se, "enable", "--scope", "project")
			}()
		}
		var otherErr error
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, otherErr = claudemd.Register(host, other)
		}()
		wg.Wait()

		require.NoError(t, otherErr)
		for i, code := range codes {
			assert.Zero(t, code, "ethos process %d: %s", i, stderrs[i])
		}
		got, err := os.ReadFile(host)
		require.NoError(t, err)
		assert.Equal(t, 1, strings.Count(string(got), "@.punt-labs/ethos/CLAUDE.md"), "round %d: %q", round, got)
		assert.Equal(t, 1, strings.Count(string(got), other), "round %d: the other tool's import was lost: %q", round, got)
		settings, err := os.ReadFile(filepath.Join(se.repo, ".claude", "settings.json"))
		require.NoError(t, err)
		assert.True(t, strings.HasSuffix(string(settings), "}\n"), "settings.json is torn: %q", settings)
	}
}
