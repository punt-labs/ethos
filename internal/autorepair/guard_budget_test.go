//go:build linux || darwin

package autorepair

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// gitShim puts a `git` first on PATH that records every call in the returned
// log and sleeps 30 seconds when the arguments contain slowOn (never when
// slowOn is empty). Test tooling only; it ships nothing.
func gitShim(t *testing.T, slowOn string) (logPath string) {
	t.Helper()
	real, err := exec.LookPath("git")
	require.NoError(t, err)
	dir := t.TempDir()
	logPath = filepath.Join(dir, "calls.log")
	script := fmt.Sprintf(`#!/bin/sh
echo "$*" >> %q
case "$*" in
*%s*) if [ -n %q ]; then exec sleep 30; fi;;
esac
exec %q "$@"
`, logPath, slowOn, slowOn, real)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o755))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return logPath
}

func trackLocalFiles(t *testing.T, store string, n int) []string {
	t.Helper()
	gitIn(t, store, "init", "-q", "-b", "main")
	var rels []string
	for i := 0; i < n; i++ {
		rel := fmt.Sprintf(".punt-labs/local/ethos/f%02d.txt", i)
		path := filepath.Join(store, rel)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte("v1\n"), 0o600))
		gitIn(t, store, "add", "-f", "--", rel)
		rels = append(rels, rel)
	}
	gitIn(t, store, "-c", "commit.gpgsign=false", "commit", "-q", "-m", "fixture")
	for _, rel := range rels { // index and working file now differ from HEAD
		require.NoError(t, os.WriteFile(filepath.Join(store, rel), []byte("v2\n"), 0o600))
		gitIn(t, store, "add", "--", rel)
	}
	return rels
}

// A slow git must not hold a command past the guard's budget: the guard hands
// the deadline to every git it runs and reports Deferred.
func TestGuardTrackedReturnsWithinBudgetWhenGitIsSlow(t *testing.T) {
	for _, slow := range []string{"ls-files"} {
		t.Run(slow, func(t *testing.T) {
			r := newRig(t, true)
			trackLocalFiles(t, r.store, 3)
			gitShim(t, slow)
			r.opts.personal = true
			r.opts.stepBudget = 500 * time.Millisecond

			start := time.Now()
			out := r.opts.guardTracked(t.Context(), r.roots, r.global)
			elapsed := time.Since(start)

			assert.Less(t, elapsed, 10*time.Second, "the guard returned long before the 30s sleep ended")
			assert.True(t, out.Deferred, "a spent budget defers the guard")
			assert.Empty(t, out.Residuals)
		})
	}
}

// The comparison of the candidates with HEAD and the working files costs a
// fixed number of git calls, not one set per file.
func TestGuardTrackedBatchesTheCandidateComparison(t *testing.T) {
	r := newRig(t, true)
	rels := trackLocalFiles(t, r.store, 20)
	calls := gitShim(t, "")
	env, herr := hookEnv(r.roots, r.global, r.opts)
	require.NoError(t, herr)

	out, err := untrackLocal(t.Context(), env)
	require.NoError(t, err)
	assert.Equal(t, 20, out.Items)
	assert.Empty(t, gitIn(t, r.store, "ls-files", "--", ".punt-labs/local"), "all %d left the index", len(rels))

	data, err := os.ReadFile(calls)
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	hashes := 0
	for _, l := range lines {
		if strings.Contains(l, "hash-object") {
			hashes++
		}
	}
	assert.Equal(t, 1, hashes, "one hash-object --stdin-paths for every file")
	assert.LessOrEqual(t, len(lines), 12, "a fixed number of git calls for 20 files: %v", lines)
}
