//go:build linux || darwin

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/claudemd"
)

type runningCLI struct {
	cmd    *exec.Cmd
	stderr *bytes.Buffer
	done   chan error
}

func startCLI(t *testing.T, se *cliSubprocessEnv, args ...string) *runningCLI {
	t.Helper()
	r := &runningCLI{cmd: exec.Command(ethosBinary, args...), stderr: &bytes.Buffer{}, done: make(chan error, 1)}
	r.cmd.Dir, r.cmd.Env = se.repo, withForcedNotUnderClaudeCode(se.env)
	r.cmd.Stderr = r.stderr
	require.NoError(t, r.cmd.Start())
	go func() { r.done <- r.cmd.Wait() }()
	t.Cleanup(func() { _ = r.cmd.Process.Kill() })
	return r
}

// kill stops the process and waits for it, so its stderr buffer is no longer
// written when the caller reads it.
func (r *runningCLI) kill() {
	_ = r.cmd.Process.Kill()
	select {
	case <-r.done:
	case <-time.After(10 * time.Second):
	}
}

// Two real ethos processes and a second tool (a stand-in for vox) edit one
// checkout's CLAUDE.md at once. The stand-in holds the mandated sibling lock
// while both ethos processes run, and the test proves they were waiting on it:
// neither finishes until the lock is released. Every import must then survive.
func TestCLI_EnableContendsSafelyWithOtherWriters(t *testing.T) {
	if ethosBinary == "" {
		t.Skip("ethos binary not built")
	}
	const other = "@.punt-labs/vox/CLAUDE.md"
	for round := 0; round < 3; round++ {
		se := enableSubprocessRepo(t)
		host := filepath.Join(se.repo, "CLAUDE.md")

		held, release := make(chan struct{}), make(chan struct{})
		holdErr := make(chan error, 1)
		go func() {
			holdErr <- claudemd.WithLock(host, func() error {
				close(held)
				<-release
				// The other tool's edit, made under the lock it shares with ethos.
				f, err := os.OpenFile(host, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0o644)
				if err != nil {
					return err
				}
				_, err = f.WriteString(other + "\n")
				if cerr := f.Close(); err == nil {
					err = cerr
				}
				return err
			})
		}()
		select {
		case <-held:
		case err := <-holdErr:
			t.Fatalf("the stand-in tool could not take the lock: %v", err)
		case <-time.After(10 * time.Second):
			t.Fatal("timed out taking the lock")
		}

		procs := []*runningCLI{
			startCLI(t, se, "enable", "--scope", "project"),
			startCLI(t, se, "enable", "--scope", "project"),
		}
		// Both processes are alive and blocked behind the stand-in's lock.
		select {
		case err := <-procs[0].done:
			t.Fatalf("round %d: ethos finished while the lock was held: %v\n%s", round, err, procs[0].stderr)
		case err := <-procs[1].done:
			t.Fatalf("round %d: ethos finished while the lock was held: %v\n%s", round, err, procs[1].stderr)
		case <-time.After(500 * time.Millisecond):
		}
		close(release)
		require.NoError(t, <-holdErr)
		for i, p := range procs {
			select {
			case err := <-p.done:
				assert.NoError(t, err, "ethos process %d: %s", i, p.stderr)
			case <-time.After(60 * time.Second):
				p.kill()
				t.Fatalf("ethos process %d did not finish: %s", i, p.stderr)
			}
		}

		got, err := os.ReadFile(host)
		require.NoError(t, err)
		assert.Equal(t, 1, strings.Count(string(got), "@.punt-labs/ethos/CLAUDE.md"), "round %d: %q", round, got)
		assert.Equal(t, 1, strings.Count(string(got), other), "round %d: the other tool's import was lost: %q", round, got)

		raw, err := os.ReadFile(filepath.Join(se.repo, ".claude", "settings.json"))
		require.NoError(t, err)
		var settings struct {
			Permissions struct {
				Allow []string `json:"allow"`
			} `json:"permissions"`
		}
		require.NoError(t, json.Unmarshal(raw, &settings), "settings.json is torn: %q", raw)
		assert.Subset(t, settings.Permissions.Allow, []string{"Bash(ethos:*)", "Skill(ethos:*)", "mcp__plugin_ethos_self__*"}, "round %d", round)
	}
}
