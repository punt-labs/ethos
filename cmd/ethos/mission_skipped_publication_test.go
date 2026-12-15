//go:build linux || darwin

package main

import (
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

// TestCLIMissionCorrectJSONReportsAPublicationSkippedForAStagedCopy: the seal
// after a correction publishes nothing while a staged copy holds an address.
// The --json response carries the refusal in its warnings.
func TestCLIMissionCorrectJSONReportsAPublicationSkippedForAStagedCopy(t *testing.T) {
	require.NotEmpty(t, ethosBinary, "acceptance requires the real CLI")
	se := setupCLISubprocessEnv(t)
	markHookFixtureEnabled(t, se.repo)
	require.NoError(t, os.WriteFile(filepath.Join(se.repo, ".punt-labs", "ethos.yaml"), []byte("record: full\n"), 0o600))
	p, err := layout.NewRepository(se.repo, se.repo, layout.RecordFull)
	require.NoError(t, err)
	s := mission.NewRepositoryStore(p, filepath.Join(se.home, ".punt-labs", "ethos")).WithSessionID("skipped-publication")
	id := "m-2026-11-04-972"
	stamp := "2026-11-04T10:00:00Z"
	require.NoError(t, s.Create(&mission.Contract{MissionID: id, Status: mission.StatusOpen,
		CreatedAt: stamp, UpdatedAt: stamp, Leader: "test-agent", Worker: "bwk",
		Evaluator: mission.Evaluator{Handle: "djb", PinnedAt: stamp}, WriteSet: []string{"source.go"},
		SuccessCriteria: []string{"checked"}, Budget: mission.Budget{Rounds: 3}, CurrentRound: 1}))
	_, _, err = s.AbandonWithOutcome(id, "cancelled")
	require.NoError(t, err)

	file := filepath.Join(p.CheckoutRecordRoot(), "sessions", "2026-11-02-elsewhere", audit.SessionChunkFile(10, 10))
	writeFile(t, file, `{"ts":"`+audit.FormatLineTS(10)+`","session":"elsewhere","tool":"Grep","tool_input":{"pattern":"mail `+withheldAddr+`"},"record":"full"}`+"\n")
	add := exec.Command("git", "add", "-f", "--", filepath.ToSlash(relTo(t, se.repo, file)))
	add.Dir = se.repo
	out, err := add.CombinedOutput()
	require.NoError(t, err, string(out))
	require.NoError(t, os.Remove(file))

	body, err := yaml.Marshal(mission.Correction{Mission: id, Author: "test-agent", Kind: mission.CorrectionDecision, Corrected: "new annotation"})
	require.NoError(t, err)
	corrFile := filepath.Join(t.TempDir(), "correct.yaml")
	require.NoError(t, os.WriteFile(corrFile, body, 0o600))

	stdout, stderr, exit := runCLI(t, se, "mission", "correct", id, "--file", corrFile, "--json")

	require.Equal(t, 0, exit, stderr)
	var payload struct {
		Warnings []string `json:"warnings"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &payload), stdout)
	joined := strings.Join(payload.Warnings, "\n")
	assert.Contains(t, joined, "publication skipped", "the JSON response carries the refusal")
	assert.Contains(t, joined, "git rm --cached -f --", "and the command that unstages the copy")
}
