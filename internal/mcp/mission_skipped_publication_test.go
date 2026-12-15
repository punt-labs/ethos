package mcp

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/punt-labs/ethos/v4/internal/audit"
	"github.com/punt-labs/ethos/v4/internal/layout"
	"github.com/punt-labs/ethos/v4/internal/mission"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// TestMissionCorrectRecordsWithheldRowsOnceTheResultIsBuilt: the withheld rows
// are in the tool result's warnings, and only then recorded as reported.
func TestMissionCorrectRecordsWithheldRowsOnceTheResultIsBuilt(t *testing.T) {
	root := testRepoRoot(t)
	cmd := exec.Command("git", "init", "-q")
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	p, err := layout.NewRepository(root, root, layout.RecordFull)
	require.NoError(t, err)
	s := mission.NewRepositoryStore(p, t.TempDir()).WithSessionID("withheld-ack")
	srv, identities := fullServer(t, WithMissionStore(s))
	recoveryWarningAuthor(t, identities)
	id := "m-2026-11-04-973"
	mutationWarningMission(t, s, id)
	_, _, err = s.AbandonWithOutcome(id, "cancelled")
	require.NoError(t, err)
	stream := audit.Stream{Namespace: audit.MissionNS, Mission: id, Session: "withheld-ack"}
	dir, err := audit.ArchiveDir(p, stream, "2026-11-04")
	require.NoError(t, err)
	dirty := `{"ts":"` + audit.FormatLineTS(1000) + `","event":"note","actor":"lead","details":{"detail":"mail alice@example.com"},"record":"full"}` + "\n"
	require.NoError(t, audit.WriteLocalAtomic(p, filepath.Join(dir, audit.MissionChunkFile("withheld-ack", 1000, 1000)), []byte(dirty)))
	body, err := yaml.Marshal(mission.Correction{Mission: id, Author: "author", Kind: mission.CorrectionDecision, Corrected: "new annotation"})
	require.NoError(t, err)

	r, err := srv.GetTool("mission").Handler(context.Background(), callTool(map[string]interface{}{
		"method": "correct", "mission_id": id, "correction": string(body),
	}))

	require.NoError(t, err)
	require.False(t, r.IsError, resultText(t, r))
	var payload struct {
		Warnings []string `json:"warnings"`
	}
	require.NoError(t, json.Unmarshal([]byte(resultText(t, r)), &payload))
	assert.Contains(t, strings.Join(payload.Warnings, "\n"), "withheld 1 sealed audit row(s)")
	files, err := filepath.Glob(filepath.Join(p.LocalRoot(), "cursors", "withheld-*"))
	require.NoError(t, err)
	assert.NotEmpty(t, files, "the rows are recorded as reported after the result was built")
}

// TestMissionCorrectReportsAPublicationSkippedForAStagedCopy: the seal after a
// correction publishes nothing while a staged copy holds an address. The MCP
// response carries that as a warning; stderr is not what this caller shows.
func TestMissionCorrectReportsAPublicationSkippedForAStagedCopy(t *testing.T) {
	root := testRepoRoot(t)
	for _, args := range [][]string{{"init", "-q"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
	}
	p, err := layout.NewRepository(root, root, layout.RecordFull)
	require.NoError(t, err)
	s := mission.NewRepositoryStore(p, t.TempDir()).WithSessionID("skipped-publication")
	srv, identities := fullServer(t, WithMissionStore(s))
	recoveryWarningAuthor(t, identities)
	id := "m-2026-11-04-971"
	mutationWarningMission(t, s, id)
	_, _, err = s.AbandonWithOutcome(id, "cancelled")
	require.NoError(t, err)

	file := filepath.Join(p.CheckoutRecordRoot(), "sessions", "2026-11-02-elsewhere", audit.SessionChunkFile(10, 10))
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o700))
	row := `{"ts":"` + audit.FormatLineTS(10) + `","session":"elsewhere","tool":"Grep","tool_input":{"pattern":"mail alice@example.com"},"record":"full"}` + "\n"
	require.NoError(t, os.WriteFile(file, []byte(row), 0o600))
	rel, err := filepath.Rel(root, file)
	require.NoError(t, err)
	add := exec.Command("git", "add", "-f", "--", filepath.ToSlash(rel))
	add.Dir = root
	out, err := add.CombinedOutput()
	require.NoError(t, err, string(out))
	require.NoError(t, os.Remove(file))

	body, err := yaml.Marshal(mission.Correction{Mission: id, Author: "author", Kind: mission.CorrectionDecision, Corrected: "new annotation"})
	require.NoError(t, err)
	r, err := srv.GetTool("mission").Handler(context.Background(), callTool(map[string]interface{}{
		"method": "correct", "mission_id": id, "correction": string(body),
	}))

	require.NoError(t, err)
	require.False(t, r.IsError, resultText(t, r))
	var payload struct {
		Warnings []string `json:"warnings"`
	}
	require.NoError(t, json.Unmarshal([]byte(resultText(t, r)), &payload))
	joined := strings.Join(payload.Warnings, "\n")
	assert.Contains(t, joined, "publication skipped", "the tool result carries the refusal")
	assert.Contains(t, joined, "git rm --cached -f --", "and the command that unstages the copy")
}
