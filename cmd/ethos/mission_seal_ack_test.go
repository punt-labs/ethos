//go:build linux || darwin

package main

import (
	"bytes"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/audit"
	"github.com/punt-labs/ethos/v4/internal/hook"
	"github.com/punt-labs/ethos/v4/internal/mission"
)

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("broken pipe") }

// TestSealedMissionOutputAcknowledgesOnlyOnceItIsWritten: the withheld rows of a
// seal are recorded as reported when the notice reached the user. A write that
// fails leaves the record unchanged, so the next seal reports the rows again.
func TestSealedMissionOutputAcknowledgesOnlyOnceItIsWritten(t *testing.T) {
	for _, jsonMode := range []bool{false, true} {
		name := "text"
		if jsonMode {
			name = "json"
		}
		t.Run(name, func(t *testing.T) {
			old := jsonOutput
			jsonOutput = jsonMode
			t.Cleanup(func() { jsonOutput = old })
			p, s := repositoryAuditCLI(t, "full")
			dir, err := audit.ArchiveDir(p, s, "2026-11-04")
			require.NoError(t, err)
			dirty := `{"ts":"` + audit.FormatLineTS(1000) + `","session":"fixture","tool":"Grep","tool_input":{"pattern":"mail ` + withheldAddr + `"},"record":"full"}` + "\n"
			require.NoError(t, audit.WriteLocalAtomic(p, filepath.Join(dir, audit.SessionChunkFile(1000, 1000)), []byte(dirty)))
			res, err := hook.SealRepoWithPolicy(p, time.Now().UTC(), hook.SealOptions{})
			require.NoError(t, err)
			require.Equal(t, 1, res.Withheld)
			var outcome mission.MutationOutcome
			addSealNotice(&outcome, res)
			cursors := func() []string {
				files, err := filepath.Glob(filepath.Join(p.LocalRoot(), "cursors", "withheld-*"))
				require.NoError(t, err)
				return files
			}
			require.Empty(t, cursors(), "nothing is recorded before the output is written")

			err = writeSealedMission(failingWriter{}, failingWriter{}, outcome, map[string]any{}, "closed\n")
			require.Error(t, err)
			finishSealedMission("mission close", res, err)
			assert.Empty(t, cursors(), "a failed write leaves the record unchanged")

			var out, errOut bytes.Buffer
			err = writeSealedMission(&out, &errOut, outcome, map[string]any{}, "closed\n")
			require.NoError(t, err)
			finishSealedMission("mission close", res, err)
			assert.NotEmpty(t, cursors(), "a written notice is recorded as reported")
		})
	}
}
