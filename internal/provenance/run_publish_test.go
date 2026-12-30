package provenance

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/punt-labs/ethos/v4/internal/mission"
)

const runPath = ".punt-labs/ethos/runs/run-1.yaml"

// inRun puts mission A of the snapshot in pipeline run-1.
func inRun(t *testing.T, s mission.PublicationSnapshot) {
	t.Helper()
	for i, record := range s.Records {
		if record.Path == ".punt-labs/ethos/missions/"+missionA+"/contract.yaml" {
			var c mission.Contract
			require.NoError(t, yaml.Unmarshal(record.Data, &c))
			c.Pipeline = "run-1"
			s.Records[i].Data = yamlTest(t, c)
			return
		}
	}
	t.Fatal("no contract for mission A")
}

// The record of a selected mission's run is copied, staged, listed in the
// manifest and verified with it.
func TestPublicationCarriesTheRunRecord(t *testing.T) {
	p, base := repositoryTest(t)
	r := p.Repository
	record := yamlTest(t, mission.Run{ID: "run-1", Pipeline: "build", TemplateHash: "abc", CreatedAt: stamp, Leader: "lead",
		Stages: []mission.RunStage{{Name: "implement", Missions: []string{missionA}}}})
	writeTest(t, r.Root, runPath, record)
	// Rewrite it in the form ethos stores: the guard canonicalizes every write.
	stored, err := mission.PublicationRun(r.Root, "run-1")
	require.NoError(t, err)
	writeTest(t, r.Root, runPath, stored.Data)
	snapshot := selectedTest(t)
	inRun(t, snapshot)

	receipt, err := p.Publish(context.Background(), snapshot, base)
	require.NoError(t, err)

	assert.Contains(t, gitTest(t, r, "ls-files", runPath), runPath, "the run record is staged")
	manifest, err := r.LoadManifest(context.Background(), ":", receipt.Manifest)
	require.NoError(t, err)
	var listed []string
	for _, rec := range manifest.Records {
		listed = append(listed, rec.Path)
	}
	assert.Contains(t, listed, runPath)

	gitTest(t, r, "commit", "-m", "publish")
	_, _, err = r.SquashMessage(context.Background(), "HEAD")
	require.NoError(t, err, "the committed manifest verifies with the run record")
}

// A run without a record, as one started before ethos wrote them, publishes
// its missions alone.
func TestPublicationOfARunWithoutARecord(t *testing.T) {
	p, base := repositoryTest(t)
	snapshot := selectedTest(t)
	inRun(t, snapshot)

	_, err := p.Publish(context.Background(), snapshot, base)
	require.NoError(t, err)
	_, err = os.Stat(filepath.Join(p.Repository.Root, runPath))
	assert.ErrorIs(t, err, os.ErrNotExist)
}

// A damaged record stops the publication instead of being left out.
func TestPublicationRefusesADamagedRunRecord(t *testing.T) {
	p, base := repositoryTest(t)
	writeTest(t, p.Repository.Root, runPath, []byte("run: other\n"))
	snapshot := selectedTest(t)
	inRun(t, snapshot)

	_, err := p.Publish(context.Background(), snapshot, base)
	require.Error(t, err)
	assert.Contains(t, err.Error(), `run "run-1"`)
}

// Verification accepts a run record only for a run one of the listed missions
// belongs to, and only one that parses.
func TestVerifyRuns(t *testing.T) {
	snapshot := selectedTest(t)
	inRun(t, snapshot)
	record := yamlTest(t, mission.Run{ID: "run-1", Pipeline: "build", TemplateHash: "abc", CreatedAt: stamp, Leader: "lead",
		Stages: []mission.RunStage{{Name: "implement", Missions: []string{missionA}}}})

	require.NoError(t, verifyRuns(map[string][]byte{runPath: record}, snapshot.Records))
	err := verifyRuns(map[string][]byte{mission.RunRecordDir + "other.yaml": record}, snapshot.Records)
	assert.ErrorContains(t, err, "run record of no selected mission")
	err = verifyRuns(map[string][]byte{runPath: []byte("run: other\n")}, snapshot.Records)
	assert.ErrorContains(t, err, `run "run-1"`)
}

// The receipt names each run whose record there is none of to publish.
func TestPublicationNamesARunWithoutARecord(t *testing.T) {
	p, base := repositoryTest(t)
	snapshot := selectedTest(t)
	inRun(t, snapshot)

	receipt, err := p.Publish(context.Background(), snapshot, base)
	require.NoError(t, err)
	assert.Equal(t, []string{"run-1"}, receipt.RunsWithoutRecord)
}

// A commit that holds the record of a listed mission's run must list it: an
// unlisted record is checked by nothing.
func TestVerifyRefusesAnUnlistedRunRecord(t *testing.T) {
	p, base := repositoryTest(t)
	r := p.Repository
	snapshot := selectedTest(t)
	inRun(t, snapshot)
	receipt, err := p.Publish(context.Background(), snapshot, base)
	require.NoError(t, err)
	writeTest(t, r.Root, runPath, []byte("run: [damaged\n"))
	gitTest(t, r, "add", runPath)
	gitTest(t, r, "commit", "-m", "publish\n\nEthos-Provenance: "+receipt.Manifest)

	_, err = r.VerifyCommit(context.Background(), "HEAD")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "run record omitted from inventory: "+runPath)
}

// Publishing one mission of a run says which others it leaves behind.
func TestPublicationNamesTheMissionsItDoesNotCarry(t *testing.T) {
	p, base := repositoryTest(t)
	snapshot := selectedTest(t)
	inRun(t, snapshot)
	storeRoot := filepath.Dir(filepath.Dir(p.Policy.RecordRoot()))
	writeTest(t, storeRoot, ".punt-labs/ethos/missions/m-2026-04-07-099/contract.yaml",
		[]byte("mission_id: m-2026-04-07-099\npipeline: run-1\nreplaces: m-2026-04-07-001\n"))

	receipt, err := p.Publish(context.Background(), snapshot, base)
	require.NoError(t, err)
	assert.Equal(t, []RunMissions{{Run: "run-1", Missions: []string{"m-2026-04-07-099"}}}, receipt.NotCarried)
}
