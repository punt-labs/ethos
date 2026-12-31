package provenance

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/layout"
	"github.com/punt-labs/ethos/v4/internal/mission"
)

// runOne is the record of run-1 before any git stage has written to it.
func runOne() mission.Run {
	return mission.Run{ID: "run-1", Pipeline: "build", TemplateHash: "abc", CreatedAt: stamp, Leader: "lead",
		Stages: []mission.RunStage{{Name: "open", Missions: []string{missionA}}}}
}

// staged is runOne after a git stage recorded a branch.
func staged() mission.Run {
	r := runOne()
	r.Branch, r.Revision = "feat/x", 1
	return r
}

// storeRun writes record in root, in the form ethos stores.
func storeRun(t *testing.T, root string, record mission.Run) []byte {
	t.Helper()
	writeTest(t, root, runPath, yamlTest(t, record))
	stored, err := mission.PublicationRun(root, record.ID)
	require.NoError(t, err)
	writeTest(t, root, runPath, stored.Data)
	return stored.Data
}

// only returns the part of the selected snapshot that belongs to mission id.
func only(t *testing.T, s mission.PublicationSnapshot, id string) mission.PublicationSnapshot {
	t.Helper()
	out := mission.PublicationSnapshot{Missions: []string{id}}
	for _, record := range s.Records {
		if strings.Contains(record.Path, "/"+id+"/") {
			out.Records = append(out.Records, record)
		}
	}
	for _, row := range strings.SplitAfter(string(s.Summary), "\n") {
		if strings.Contains(row, id) {
			out.Summary = append(out.Summary, row...)
		}
	}
	require.NoError(t, mission.ValidatePublicationSnapshot(out))
	return out
}

func inRunSnapshot(t *testing.T) mission.PublicationSnapshot {
	t.Helper()
	s := selectedTest(t)
	inRun(t, s)
	return s
}

func manifestsTest(t *testing.T, r Repository) []string {
	t.Helper()
	return strings.Fields(gitTest(t, r, "ls-files", ".punt-labs/ethos/provenance"))
}

// A run published, written to by a git stage and published again with no
// commit between has one manifest, and it verifies.
func TestPublicationAgainReplacesTheUncommittedManifest(t *testing.T) {
	p, base := repositoryTest(t)
	r := p.Repository
	storeRun(t, r.Root, runOne())
	first, err := p.Publish(context.Background(), inRunSnapshot(t), base)
	require.NoError(t, err)

	same, err := p.Publish(context.Background(), inRunSnapshot(t), base)
	require.NoError(t, err)
	assert.Equal(t, first.Manifest, same.Manifest)
	assert.Empty(t, same.Replaced)

	storeRun(t, r.Root, staged())
	second, err := p.Publish(context.Background(), inRunSnapshot(t), base)
	require.NoError(t, err)
	assert.Equal(t, []string{first.Manifest}, second.Replaced)
	assert.Equal(t, []string{second.Manifest}, manifestsTest(t, r))
	assert.NoFileExists(t, filepath.Join(r.Root, first.Manifest))
	assert.Contains(t, gitTest(t, r, "show", ":"+runPath), "branch: feat/x")

	gitTest(t, r, "commit", "-m", "publish\n\nEthos-Provenance: "+second.Manifest)
	_, err = r.VerifyCommit(context.Background(), "HEAD")
	require.NoError(t, err)
}

// A committed publication is left as it is by the next one.
func TestPublicationAfterACommitKeepsTheEarlierManifest(t *testing.T) {
	p, base := repositoryTest(t)
	r := p.Repository
	storeRun(t, r.Root, runOne())
	first, err := p.Publish(context.Background(), inRunSnapshot(t), base)
	require.NoError(t, err)
	gitTest(t, r, "commit", "-m", "publish")

	storeRun(t, r.Root, staged())
	second, err := p.Publish(context.Background(), inRunSnapshot(t), base)
	require.NoError(t, err)
	assert.Empty(t, second.Replaced)
	assert.ElementsMatch(t, []string{first.Manifest, second.Manifest}, manifestsTest(t, r))
}

// A staged manifest that lists no earlier state of the record stays.
func TestPublicationKeepsAnUnrelatedStagedManifest(t *testing.T) {
	p, base := repositoryTest(t)
	storeRun(t, p.Repository.Root, runOne())
	other, err := p.Publish(context.Background(), only(t, selectedTest(t), missionB), base)
	require.NoError(t, err)

	receipt, err := p.Publish(context.Background(), only(t, inRunSnapshot(t), missionA), base)
	require.NoError(t, err)
	assert.Empty(t, receipt.Replaced)
	assert.ElementsMatch(t, []string{other.Manifest, receipt.Manifest}, manifestsTest(t, p.Repository))
}

// A staged manifest with an earlier record and a mission the new publication
// lacks cannot be replaced.
func TestPublicationRefusesToDropAStagedMission(t *testing.T) {
	p, base := repositoryTest(t)
	storeRun(t, p.Repository.Root, runOne())
	first, err := p.Publish(context.Background(), inRunSnapshot(t), base)
	require.NoError(t, err)
	index, before := indexBytesTest(t, p.Repository)

	storeRun(t, p.Repository.Root, staged())
	_, err = p.Publish(context.Background(), only(t, inRunSnapshot(t), missionA), base)
	require.ErrorContains(t, err, "the staged manifest "+first.Manifest)
	require.ErrorContains(t, err, "commit it, then publish again")
	after, readErr := os.ReadFile(index)
	require.NoError(t, readErr)
	assert.Equal(t, before, after)
}

// A staged or checked out record that no git stage can have led from is not
// overwritten.
func TestPublicationRefusesADivergedRunRecord(t *testing.T) {
	for _, where := range []string{"indexed", "checkout"} {
		t.Run(where, func(t *testing.T) {
			p, base := repositoryTest(t)
			r := p.Repository
			store := t.TempDir()
			storeRun(t, store, staged())
			policy, err := layout.NewRepository(store, r.Root, layout.RecordBlame)
			require.NoError(t, err)
			p.Policy = policy
			other := runOne()
			other.Leader = "someone-else"
			storeRun(t, r.Root, other)
			if where == "indexed" {
				gitTest(t, r, "add", runPath)
				require.NoError(t, os.Remove(filepath.Join(r.Root, runPath)))
			}

			_, err = p.Publish(context.Background(), inRunSnapshot(t), base)
			require.ErrorContains(t, err, "selected "+where+" target diverges: "+runPath)
		})
	}
}

// HEAD's record gives way only to one a git stage has written to since.
func TestPublicationOverTheRecordHeadHolds(t *testing.T) {
	for name, tc := range map[string]struct {
		head, store mission.Run
		refused     bool
	}{
		"the store is later":   {head: runOne(), store: staged()},
		"the store is earlier": {head: staged(), store: runOne(), refused: true},
	} {
		t.Run(name, func(t *testing.T) {
			p, base := repositoryTest(t)
			r := p.Repository
			storeRun(t, r.Root, tc.head)
			gitTest(t, r, "add", runPath)
			gitTest(t, r, "commit", "-m", "run record")
			store := t.TempDir()
			want := storeRun(t, store, tc.store)
			storeRun(t, r.Root, tc.head)
			policy, err := layout.NewRepository(store, r.Root, layout.RecordBlame)
			require.NoError(t, err)
			p.Policy = policy

			_, err = p.Publish(context.Background(), inRunSnapshot(t), base)
			if tc.refused {
				require.ErrorContains(t, err, "differs from the one HEAD holds")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, strings.TrimSpace(string(want)), gitTest(t, r, "show", ":"+runPath))
		})
	}
}

func TestEarlierRun(t *testing.T) {
	with := func(change func(*mission.Run)) []byte {
		r := staged()
		r.PullRequest, r.Revision = 7, 2
		change(&r)
		return yamlTest(t, r)
	}
	held := yamlTest(t, staged())
	later := with(func(*mission.Run) {})
	for name, tc := range map[string]struct {
		held, stored []byte
		want         bool
	}{
		"written since":        {held, later, true},
		"same revision":        {later, later, false},
		"branch dropped":       {held, with(func(r *mission.Run) { r.Branch = "" }), false},
		"pull request dropped": {later, with(func(r *mission.Run) { r.PullRequest, r.Revision = 0, 3 }), false},
		"something else":       {held, with(func(r *mission.Run) { r.Leader = "other" }), false},
		"held unreadable":      {[]byte("run: ["), later, false},
		"stored unreadable":    {held, []byte("run: ["), false},
	} {
		assert.Equal(t, tc.want, earlierRun("run-1", tc.held, tc.stored), name)
	}
}

// A run record HEAD holds that cannot be decoded is refused by name.
func TestPublicationRefusesADamagedRecordAtHead(t *testing.T) {
	p, base := repositoryTest(t)
	r := p.Repository
	writeTest(t, r.Root, runPath, []byte("run: other\n"))
	gitTest(t, r, "add", runPath)
	gitTest(t, r, "commit", "-m", "damaged record")
	policy, err := layout.NewRepository(t.TempDir(), r.Root, layout.RecordBlame)
	require.NoError(t, err)
	p.Policy = policy

	_, err = p.Publish(context.Background(), inRunSnapshot(t), base)
	require.ErrorContains(t, err, "reading "+runPath+" at HEAD")
}

// Publication refuses what it cannot do safely, and says why.
func TestPublicationRefusals(t *testing.T) {
	snapshot := selectedTest(t)
	for name, tc := range map[string]struct {
		change func(t *testing.T, p *Publisher, base *string)
		says   string
	}{
		"unknown base": {func(_ *testing.T, _ *Publisher, base *string) { *base = "nowhere" }, "nowhere"},
		"base ahead": {func(t *testing.T, p *Publisher, base *string) {
			*base = gitTest(t, p.Repository, "commit-tree", "HEAD^{tree}", "-m", "unrelated")
		}, "publication base must be an ancestor"},
		"another checkout": {func(t *testing.T, p *Publisher, _ *string) { p.Repository.Root = t.TempDir() },
			"requires matching checkout"},
		"index locked": {func(t *testing.T, p *Publisher, _ *string) {
			writeTest(t, p.Repository.Root, ".git/index.lock", nil)
		}, "acquiring actual index lock"},
		"a directory where a record goes": {func(t *testing.T, p *Publisher, _ *string) {
			i := slices.IndexFunc(snapshot.Records, func(r mission.PublicationRecord) bool {
				return strings.HasSuffix(r.Path, "/contract.yaml")
			})
			require.NoError(t, os.MkdirAll(filepath.Join(p.Repository.Root, snapshot.Records[i].Path), 0o700))
		}, "nonregular publication target"},
	} {
		t.Run(name, func(t *testing.T) {
			p, base := repositoryTest(t)
			tc.change(t, &p, &base)
			_, err := p.Publish(context.Background(), snapshot, base)
			require.ErrorContains(t, err, tc.says)
		})
	}
}

// A replaced manifest is removed from the checkout, so one edited there is not
// replaced.
func TestPublicationRefusesAnEditedReplacedManifest(t *testing.T) {
	p, base := repositoryTest(t)
	r := p.Repository
	storeRun(t, r.Root, runOne())
	first, err := p.Publish(context.Background(), inRunSnapshot(t), base)
	require.NoError(t, err)
	edited := []byte("edited by hand\n")
	writeTest(t, r.Root, first.Manifest, edited)
	record := storeRun(t, r.Root, staged())
	index, before := indexBytesTest(t, r)

	_, err = p.Publish(context.Background(), inRunSnapshot(t), base)

	require.ErrorContains(t, err, "the checkout's "+first.Manifest+" differs from the staged one")
	after, readErr := os.ReadFile(index)
	require.NoError(t, readErr)
	assert.Equal(t, before, after)
	for path, want := range map[string][]byte{first.Manifest: edited, runPath: record} {
		got, err := os.ReadFile(filepath.Join(r.Root, path))
		require.NoError(t, err)
		assert.Equal(t, string(want), string(got), path)
	}
}

// The commit that brought published work must still hold what was published.
func TestVerifyKept(t *testing.T) {
	p, base := repositoryTest(t)
	r := p.Repository
	receipt, err := p.Publish(context.Background(), selectedTest(t), base)
	require.NoError(t, err)
	gitTest(t, r, "commit", "-m", "publish\n\nEthos-Provenance: "+receipt.Manifest)
	published := gitTest(t, r, "rev-parse", "HEAD")
	m, err := r.LoadManifest(context.Background(), published, receipt.Manifest)
	require.NoError(t, err)
	record := m.Records[0].Path
	require.NoError(t, r.VerifyKept(context.Background(), published, published))

	for name, tc := range map[string]struct {
		path string
		data []byte // nil: the file is removed
		says string
	}{
		"no manifest":     {receipt.Manifest, nil, receipt.Manifest},
		"no record":       {record, nil, "required record missing: " + record},
		"no summaries":    {SummaryPath, nil, "required record missing: " + SummaryPath},
		"altered":         {record, []byte("resolved: true\n"), "required record altered: " + record},
		"row lost":        {SummaryPath, []byte("\n"), "selected summary missing or altered in " + SummaryPath},
		"rows unreadable": {SummaryPath, []byte("{\n"), "reading " + SummaryPath},
	} {
		t.Run(name, func(t *testing.T) {
			gitTest(t, r, "reset", "-q", "--hard", published)
			if tc.data == nil {
				gitTest(t, r, "rm", "-q", tc.path)
			} else {
				writeTest(t, r.Root, tc.path, tc.data)
				gitTest(t, r, "add", tc.path)
			}
			gitTest(t, r, "commit", "-q", "-m", name)
			require.ErrorContains(t, r.VerifyKept(context.Background(), published, "HEAD"), tc.says)
		})
	}
}

// A publication commit a merge brought in names no manifest in its message, so
// the manifests it adds are the ones verified and kept. A commit that does not
// come from a merge must name them.
func TestLandVerifiesAPublicationThatNamesNothing(t *testing.T) {
	p, base := repositoryTest(t)
	r := p.Repository
	receipt, err := p.Publish(context.Background(), selectedTest(t), base)
	require.NoError(t, err)
	gitTest(t, r, "commit", "-m", "records")
	sha := gitTest(t, r, "rev-parse", "HEAD")
	ctx := context.Background()

	require.NoError(t, r.verifyMerged(ctx, sha))
	require.NoError(t, r.VerifyKept(ctx, sha, sha))
	_, err = r.VerifyCommit(ctx, sha)
	require.ErrorContains(t, err, "no Ethos-Provenance reference")

	gitTest(t, r, "rm", "-q", receipt.Manifest)
	gitTest(t, r, "commit", "-q", "-m", "removed")
	require.ErrorContains(t, r.VerifyKept(ctx, sha, "HEAD"), receipt.Manifest)
	require.ErrorContains(t, r.verifyMerged(ctx, "HEAD"), "adds no manifest")

	writeTest(t, r.Root, Directory+"bad.yaml", []byte("not: a manifest\n"))
	gitTest(t, r, "add", Directory+"bad.yaml")
	gitTest(t, r, "commit", "-q", "-m", "bad")
	require.ErrorContains(t, r.verifyMerged(ctx, "HEAD"), "bad.yaml")
	require.Error(t, r.verifyMerged(ctx, "nowhere"))
	require.Error(t, r.VerifyKept(ctx, "nowhere", "HEAD"))
}
