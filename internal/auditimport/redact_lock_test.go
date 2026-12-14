package auditimport

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/session"
)

const appendedLine = `{"ts":"2026-11-09T23:03:00Z","session":"s1","tool":"Bash","tool_input_preview":"APPENDED"}` + "\n"

// The append path writes under the per-session lock. Redaction takes the same
// lock from before its read until the file is replaced, so an entry appended
// mid-redaction is neither lost nor overwritten.
func TestRedactGlobalAuditKeepsAnEntryAppendedDuringRedaction(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "sessions")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	file := filepath.Join(dir, "s1.audit.jsonl")
	require.NoError(t, os.WriteFile(file, []byte(tokenLine), 0o600))

	appended := make(chan struct{})
	var once sync.Once
	afterRedactRead = func() {
		once.Do(func() {
			go func() {
				defer close(appended)
				_ = session.NewStore(root).WithSessionLock("s1", func() error {
					f, err := os.OpenFile(file, os.O_APPEND|os.O_WRONLY, 0o600)
					if err != nil {
						return err
					}
					defer f.Close()
					_, err = f.WriteString(appendedLine)
					return err
				})
			}()
			time.Sleep(200 * time.Millisecond) // the append runs, or waits on the lock
		})
	}
	t.Cleanup(func() { afterRedactRead = func() {} })

	done, failed, err := RedactGlobalAudit(context.Background(), dir)
	require.NoError(t, err)
	assert.Empty(t, failed)
	assert.Equal(t, []string{"s1"}, done)
	<-appended

	got, rerr := os.ReadFile(file)
	require.NoError(t, rerr)
	assert.Contains(t, string(got), "APPENDED", "the appended entry was lost")
	assert.False(t, strings.Contains(string(got), "ghp_FAKE"), "the token survived")
}

// A session whose lock another process holds for the whole budget is deferred,
// not rewritten without the lock.
func TestRedactGlobalAuditDefersASessionWhoseLockIsBusy(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "sessions")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	file := filepath.Join(dir, "s1.audit.jsonl")
	require.NoError(t, os.WriteFile(file, []byte(tokenLine), 0o600))
	old := redactLockBudget
	redactLockBudget = 50 * time.Millisecond
	t.Cleanup(func() { redactLockBudget = old })

	var done []string
	var failed []AuditImportFailure
	require.NoError(t, session.NewStore(root).WithSessionLock("s1", func() error {
		var err error
		done, failed, err = RedactGlobalAudit(context.Background(), dir)
		return err
	}))
	assert.Empty(t, done)
	require.Len(t, failed, 1)
	assert.Equal(t, "s1", failed[0].Session)
	assert.ErrorIs(t, failed[0].Err, session.ErrLockBusy)
	got, rerr := os.ReadFile(file)
	require.NoError(t, rerr)
	assert.Equal(t, tokenLine, string(got), "a busy session was rewritten")
}
