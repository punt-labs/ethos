package provenance

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/punt-labs/ethos/v4/internal/layout"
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

// runRecord writes the record of run id in root, in the form ethos stores.
func runRecord(t *testing.T, root, id, missionID string) []byte {
	t.Helper()
	path := ".punt-labs/ethos/runs/" + id + ".yaml"
	writeTest(t, root, path, yamlTest(t, mission.Run{ID: id, Pipeline: "build", TemplateHash: "abc", CreatedAt: stamp,
		Leader: "lead", Stages: []mission.RunStage{{Name: "implement", Missions: []string{missionID}}}}))
	stored, err := mission.PublicationRun(root, id)
	require.NoError(t, err)
	writeTest(t, root, path, stored.Data)
	return stored.Data
}

// inRunAs puts the contract of mission id in run.
func inRunAs(t *testing.T, s mission.PublicationSnapshot, id, run string) {
	t.Helper()
	for i, record := range s.Records {
		if record.Path == ".punt-labs/ethos/missions/"+id+"/contract.yaml" {
			var c mission.Contract
			require.NoError(t, yaml.Unmarshal(record.Data, &c))
			c.Pipeline = run
			s.Records[i].Data = yamlTest(t, c)
			return
		}
	}
	t.Fatal("no contract for " + id)
}

func TestPublicationCarriesEveryRunsRecord(t *testing.T) {
	p, base := repositoryTest(t)
	r := p.Repository
	runRecord(t, r.Root, "run-1", missionA)
	runRecord(t, r.Root, "run-2", missionB)
	snapshot := selectedTest(t)
	inRunAs(t, snapshot, missionA, "run-1")
	inRunAs(t, snapshot, missionB, "run-2")

	_, err := p.Publish(context.Background(), snapshot, base)
	require.NoError(t, err)
	staged := gitTest(t, r, "ls-files", ".punt-labs/ethos/runs")
	assert.Contains(t, staged, "run-1.yaml")
	assert.Contains(t, staged, "run-2.yaml")
}

// In a linked worktree the record is in the shared store, not the checkout.
func TestPublicationReadsTheRecordFromTheSharedStore(t *testing.T) {
	p, base := repositoryTest(t)
	r := p.Repository
	store := t.TempDir()
	runRecord(t, store, "run-1", missionA)
	policy, err := layout.NewRepository(store, r.Root, layout.RecordBlame)
	require.NoError(t, err)
	p.Policy = policy
	snapshot := selectedTest(t)
	inRun(t, snapshot)

	_, err = p.Publish(context.Background(), snapshot, base)
	require.NoError(t, err)
	assert.Contains(t, gitTest(t, r, "ls-files", runPath), runPath)
}

// Verification checks a listed record itself, not only the helper.
func TestVerifyCommitChecksTheListedRunRecord(t *testing.T) {
	p, base := repositoryTest(t)
	r := p.Repository
	good := runRecord(t, r.Root, "run-1", missionA)
	snapshot := selectedTest(t)
	inRun(t, snapshot)
	receipt, err := p.Publish(context.Background(), snapshot, base)
	require.NoError(t, err)

	bad := []byte("run: run-1\n")
	manifest, err := os.ReadFile(filepath.Join(r.Root, receipt.Manifest))
	require.NoError(t, err)
	writeTest(t, r.Root, runPath, bad)
	changed := []byte(strings.Replace(string(manifest), Digest(good), Digest(bad), 1))
	// A manifest is named for its content.
	name := strings.Replace(receipt.Manifest, Digest(manifest), Digest(changed), 1)
	require.NotEqual(t, receipt.Manifest, name)
	writeTest(t, r.Root, name, changed)
	gitTest(t, r, "add", runPath, name)
	gitTest(t, r, "commit", "-m", "publish\n\nEthos-Provenance: "+name)

	_, err = r.VerifyCommit(context.Background(), "HEAD")
	require.Error(t, err)
	assert.Contains(t, err.Error(), `decoding run "run-1"`)
}

// A mission the base already holds is not missing.
func TestPublicationDoesNotNameWhatTheBaseHolds(t *testing.T) {
	p, _ := repositoryTest(t)
	r := p.Repository
	snapshot := selectedTest(t)
	inRun(t, snapshot)
	contract := []byte("mission_id: m-2026-04-07-098\npipeline: run-1\n")
	writeTest(t, r.Root, ".punt-labs/ethos/missions/m-2026-04-07-098/contract.yaml", contract)
	gitTest(t, r, "add", ".punt-labs/ethos/missions")
	gitTest(t, r, "commit", "-m", "an earlier publication")
	base := gitTest(t, r, "rev-parse", "HEAD")
	storeRoot := filepath.Dir(filepath.Dir(p.Policy.RecordRoot()))
	writeTest(t, storeRoot, ".punt-labs/ethos/missions/m-2026-04-07-099/contract.yaml",
		[]byte("mission_id: m-2026-04-07-099\npipeline: run-1\n"))

	receipt, err := p.Publish(context.Background(), snapshot, base)
	require.NoError(t, err)
	assert.Equal(t, []RunMissions{{Run: "run-1", Missions: []string{"m-2026-04-07-099"}}}, receipt.NotCarried)
}

// A mission HEAD holds is not missing, though the base predates it: that is a
// run published one mission at a time.
func TestPublicationDoesNotNameWhatHeadHolds(t *testing.T) {
	p, base := repositoryTest(t)
	r := p.Repository
	snapshot := selectedTest(t)
	inRun(t, snapshot)
	writeTest(t, r.Root, ".punt-labs/ethos/missions/m-2026-04-07-098/contract.yaml",
		[]byte("mission_id: m-2026-04-07-098\npipeline: run-1\n"))
	gitTest(t, r, "add", ".punt-labs/ethos/missions")
	gitTest(t, r, "commit", "-m", "an earlier publication")
	storeRoot := filepath.Dir(filepath.Dir(p.Policy.RecordRoot()))
	writeTest(t, storeRoot, ".punt-labs/ethos/missions/m-2026-04-07-099/contract.yaml",
		[]byte("mission_id: m-2026-04-07-099\npipeline: run-1\n"))

	receipt, err := p.Publish(context.Background(), snapshot, base)
	require.NoError(t, err)
	assert.Equal(t, []RunMissions{{Run: "run-1", Missions: []string{"m-2026-04-07-099"}}}, receipt.NotCarried)
}

// A mission of another run under an ID this run names carries nothing for this
// run, whether HEAD holds it or the publication selects it.
func TestPublicationDoesNotCountAnotherRunsMission(t *testing.T) {
	p, base := repositoryTest(t)
	r := p.Repository
	const held = "m-2026-04-07-098"
	writeTest(t, r.Root, runPath, yamlTest(t, mission.Run{ID: "run-1", Pipeline: "build", TemplateHash: "abc", CreatedAt: stamp,
		Leader: "lead", Stages: []mission.RunStage{{Name: "a", Missions: []string{missionA}},
			{Name: "b", Missions: []string{missionB}}, {Name: "c", Missions: []string{held}}}}))
	stored, err := mission.PublicationRun(r.Root, "run-1")
	require.NoError(t, err)
	writeTest(t, r.Root, runPath, stored.Data)
	writeTest(t, r.Root, ".punt-labs/ethos/missions/"+held+"/contract.yaml",
		[]byte("mission_id: "+held+"\npipeline: run-2\n"))
	gitTest(t, r, "add", ".punt-labs/ethos/missions")
	gitTest(t, r, "commit", "-m", "another run's mission")
	snapshot := selectedTest(t)
	inRun(t, snapshot)
	inRunAs(t, snapshot, missionB, "run-2")

	receipt, err := p.Publish(context.Background(), snapshot, base)
	require.NoError(t, err)
	assert.Equal(t, []RunMissions{{Run: "run-1", Missions: []string{held, missionB}}}, receipt.NotCarried)
}

// branchRecord commits the record of run-1 on the branch and returns a
// publisher whose shared store is elsewhere, as a linked worktree's is when
// the main checkout does not have the record.
func branchRecord(t *testing.T, p Publisher, stages ...mission.RunStage) (Publisher, string) {
	t.Helper()
	r := p.Repository
	writeTest(t, r.Root, runPath, yamlTest(t, mission.Run{ID: "run-1", Pipeline: "build", TemplateHash: "abc",
		CreatedAt: stamp, Leader: "lead", Stages: stages}))
	stored, err := mission.PublicationRun(r.Root, "run-1")
	require.NoError(t, err)
	writeTest(t, r.Root, runPath, stored.Data)
	gitTest(t, r, "add", runPath)
	gitTest(t, r, "commit", "-m", "run record")
	store := t.TempDir()
	policy, err := layout.NewRepository(store, r.Root, layout.RecordBlame)
	require.NoError(t, err)
	p.Policy = policy
	return p, store
}

// The record HEAD holds is the run's record when the shared store has none.
func TestPublicationCarriesTheRecordHeadHolds(t *testing.T) {
	p, base := repositoryTest(t)
	p, _ = branchRecord(t, p, mission.RunStage{Name: "a", Missions: []string{missionA}},
		mission.RunStage{Name: "b", Missions: []string{"m-2026-04-07-097"}})
	snapshot := selectedTest(t)
	inRun(t, snapshot)

	receipt, err := p.Publish(context.Background(), snapshot, base)
	require.NoError(t, err)
	assert.Empty(t, receipt.RunsWithoutRecord)
	// The stages HEAD's record names count as the run's.
	assert.Equal(t, []RunMissions{{Run: "run-1", Missions: []string{"m-2026-04-07-097"}}}, receipt.NotCarried)
	require.NoError(t, p.Repository.VerifyIndex(context.Background(), []string{receipt.Manifest}))
}

// A store and a HEAD that disagree about a run are not chosen between.
func TestPublicationRefusesTwoDifferentRunRecords(t *testing.T) {
	p, base := repositoryTest(t)
	p, store := branchRecord(t, p, mission.RunStage{Name: "a", Missions: []string{missionA}})
	runRecord(t, store, "run-1", missionB)
	snapshot := selectedTest(t)
	inRun(t, snapshot)

	_, err := p.Publish(context.Background(), snapshot, base)
	require.Error(t, err)
	assert.Contains(t, err.Error(), `run "run-1": its record in `+store)
	assert.Contains(t, err.Error(), "differs from the one HEAD holds")
}

// A record that redaction would now change, because HOME differs from the
// writer's, is still the record HEAD holds: the files are the same. What is
// published is the redacted one.
func TestPublicationAcceptsTheRecordFileHeadHolds(t *testing.T) {
	p, base := repositoryTest(t)
	r := p.Repository
	p, store := branchRecord(t, p, mission.RunStage{Name: "a", Missions: []string{missionA}})
	record := yamlTest(t, mission.Run{ID: "run-1", Pipeline: "build", TemplateHash: "abc", CreatedAt: stamp,
		Leader: "lead", Vars: map[string]string{"feature": "/srv/agent/work"},
		Stages: []mission.RunStage{{Name: "a", Missions: []string{missionA}}}})
	writeTest(t, r.Root, runPath, record)
	writeTest(t, store, runPath, record)
	gitTest(t, r, "add", runPath)
	gitTest(t, r, "commit", "-m", "run record with a path")
	t.Setenv("HOME", "/srv/agent")
	snapshot := selectedTest(t)
	inRun(t, snapshot)

	receipt, err := p.Publish(context.Background(), snapshot, base)
	require.NoError(t, err)

	published := gitTest(t, r, "show", ":"+runPath)
	assert.Contains(t, published, "feature:")
	assert.NotContains(t, published, "/srv/agent", "publishing does not undo a redaction")
	require.NoError(t, r.VerifyIndex(context.Background(), []string{receipt.Manifest}))
	gitTest(t, r, "commit", "-m", "publish\n\nEthos-Provenance: "+receipt.Manifest)
	_, err = r.VerifyCommit(context.Background(), "HEAD")
	require.NoError(t, err)
}
