package provenance

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/punt-labs/ethos/v4/internal/gitenv"
	"github.com/punt-labs/ethos/v4/internal/mission"
)

// The land stage of a pipeline run verifies its merge commit through this.
func init() {
	mission.SetCommitVerifier(func(ctx context.Context, root, sha string, merged bool) error {
		r := Repository{Root: root, Env: gitenv.Parsed()}
		if !merged {
			_, err := r.VerifyCommit(ctx, sha)
			return err
		}
		return r.verifyMerged(ctx, sha)
	})
	mission.SetKeptVerifier(func(ctx context.Context, root, sha, landing string) error {
		return Repository{Root: root, Env: gitenv.Parsed()}.VerifyKept(ctx, sha, landing)
	})
}

// recordRoot holds every record a manifest may list.
const recordRoot = ".punt-labs/ethos/"

type Verification struct {
	Commit    string   `json:"commit"`
	Manifests []string `json:"manifests"`
}

// StagedManifests selects only added or modified provenance paths in the
// supplied index versus HEAD. An unborn branch compares against the empty tree,
// as git diff --cached does without an explicit revision. Historical manifests
// are not reverified against today's mutable mission records.
//
// While a merge is in progress, a manifest is not selected when the manifest,
// every record it lists and every summary row it names match MERGE_HEAD: the
// merged branch already accepted them. It is still selected when one of its
// missions has a blame record it does not list that differs from both HEAD and
// MERGE_HEAD. Sources are not compared, because later
// commits there may have changed the files the manifest names.
func (r Repository) StagedManifests(ctx context.Context) ([]string, error) {
	names, err := r.stagedProvenance(ctx, "--diff-filter=AMT")
	if err != nil {
		return nil, fmt.Errorf("selecting staged provenance manifests: %w", err)
	}
	if len(names) == 0 {
		return nil, nil
	}
	merged, err := r.mergeHead(ctx)
	if err != nil {
		return nil, err
	}
	if merged == "" {
		return names, nil
	}
	return r.unmerged(ctx, merged, names)
}

// unmerged returns the named manifests whose claims differ from the merged
// commit's.
func (r Repository) unmerged(ctx context.Context, merged string, names []string) ([]string, error) {
	paths, err := r.stagedPaths(ctx, merged, recordRoot)
	if err != nil {
		return nil, fmt.Errorf("comparing staged records with MERGE_HEAD: %w", err)
	}
	differs := map[string]bool{}
	for _, p := range paths {
		differs[p] = true
	}
	ours, err := r.stagedPaths(ctx, "HEAD", recordRoot)
	if err != nil {
		return nil, fmt.Errorf("comparing staged records with HEAD: %w", err)
	}
	// added holds the paths that neither side of the merge has as staged.
	added := map[string]bool{}
	for _, p := range ours {
		added[p] = differs[p]
	}
	var selected []string
	for _, name := range names {
		same := !differs[name]
		if same {
			if same, err = r.sameClaims(ctx, merged, name, differs, added); err != nil {
				return nil, fmt.Errorf("comparing %s with MERGE_HEAD: %w", name, err)
			}
		}
		if !same {
			selected = append(selected, name)
		}
	}
	return selected, nil
}

// sameClaims reports whether the records and summary rows the staged manifest
// names match the merged commit's, and its missions have no unlisted blame
// record in added. Both branches add rows to the summary file,
// so the named rows are compared, not the file.
func (r Repository) sameClaims(ctx context.Context, merged, name string, differs, added map[string]bool) (bool, error) {
	m, err := r.LoadManifest(ctx, ":", name)
	if err != nil {
		return false, err
	}
	listed := map[string]bool{}
	for _, record := range m.Records {
		if differs[record.Path] {
			return false, nil
		}
		listed[record.Path] = true
	}
	for _, id := range m.Missions {
		prefix := missionPrefix(id)
		paths, err := r.missionPaths(ctx, ":", prefix)
		if err != nil {
			return false, err
		}
		for _, p := range paths {
			if added[p] && !listed[p] && blameRecord(strings.TrimPrefix(p, prefix)) {
				return false, nil
			}
		}
	}
	if len(m.Summaries) == 0 || !differs[SummaryPath] {
		return true, nil
	}
	index, err := r.optionalIndex(ctx, SummaryPath)
	if err != nil {
		return false, err
	}
	commit, err := r.optionalCommit(ctx, merged, SummaryPath)
	if err != nil {
		return false, err
	}
	staged, _, err := SummaryRows(index.data)
	if err != nil {
		return false, err
	}
	theirs, _, err := SummaryRows(commit.data)
	if err != nil {
		return false, err
	}
	for _, row := range m.Summaries {
		if !bytes.Equal(staged[row.Mission], theirs[row.Mission]) {
			return false, nil
		}
	}
	return true, nil
}

// stagedProvenance lists the provenance paths git diff --cached reports with
// the given diff filter against HEAD.
func (r Repository) stagedProvenance(ctx context.Context, filter string) ([]string, error) {
	names, err := r.stagedPaths(ctx, filter, Directory)
	if err != nil {
		return nil, err
	}
	for _, name := range names {
		if !strings.HasPrefix(name, Directory) || !safePath(name) {
			return nil, fmt.Errorf("invalid staged provenance path %q", name)
		}
	}
	return names, nil
}

// stagedPaths lists the paths under dir that git diff --cached reports with the
// given selector: a diff filter against HEAD, or another commit.
func (r Repository) stagedPaths(ctx context.Context, selector, dir string) ([]string, error) {
	out, err := r.git(ctx, "diff", "--cached", "--name-only", "--no-renames", "-z", selector, "--", dir)
	if err != nil || len(out) == 0 {
		return nil, err
	}
	if out[len(out)-1] != 0 {
		return nil, fmt.Errorf("malformed staged path list")
	}
	return strings.Split(string(out[:len(out)-1]), "\x00"), nil
}

// mergeHead returns the commit the checkout is merging, or "" when there is no
// merge to conclude. It reads the object id from the MERGE_HEAD file in the
// worktree's own git directory: git resolves the name MERGE_HEAD to a tag or
// branch when the file holds no object id. An octopus merge lists several heads;
// the first is returned.
func (r Repository) mergeHead(ctx context.Context) (string, error) {
	out, err := r.git(ctx, "rev-parse", "--path-format=absolute", "--git-path", "MERGE_HEAD")
	if err != nil {
		return "", fmt.Errorf("locating MERGE_HEAD: %w", err)
	}
	data, err := os.ReadFile(strings.TrimSuffix(string(out), "\n"))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("reading MERGE_HEAD: %w", err)
	}
	id, _, _ := strings.Cut(string(data), "\n")
	if !objectID(id) {
		return "", fmt.Errorf("MERGE_HEAD holds no object id")
	}
	sha, err := r.Resolve(ctx, id)
	if err != nil {
		return "", fmt.Errorf("resolving MERGE_HEAD: %w", err)
	}
	return sha, nil
}

// VerifyIndex checks the selected manifests against the actual committing
// index supplied by the caller's immutable environment, including alternate
// Git indexes. It does not install or repair missing records.
func (r Repository) VerifyIndex(ctx context.Context, names []string) error {
	if len(names) == 0 {
		return fmt.Errorf("index verification requires manifest references")
	}
	for _, name := range names {
		m, err := r.LoadManifest(ctx, ":", name)
		if err != nil {
			return err
		}
		if err := r.verifyManifest(ctx, ":", name, m); err != nil {
			return err
		}
	}
	return nil
}

// VerifyCommit checks explicit references in the REAL commit message, and every
// record/source blob at that commit. It never reads today's canonical store or
// requires documentary branch objects to exist.
func (r Repository) VerifyCommit(ctx context.Context, ref string) (Verification, error) {
	sha, err := r.Resolve(ctx, ref)
	if err != nil {
		return Verification{}, err
	}
	body, err := r.git(ctx, "log", "-1", "--format=%B", sha)
	if err != nil {
		return Verification{}, err
	}
	names := trailerValues(string(body), "Ethos-Provenance")
	if len(names) == 0 {
		return Verification{}, fmt.Errorf("commit %s has no Ethos-Provenance reference", sha)
	}
	result := Verification{Commit: sha}
	seen := map[string]bool{}
	for _, name := range names {
		if seen[name] {
			return Verification{}, fmt.Errorf("duplicate provenance reference %s", name)
		}
		seen[name] = true
		m, err := r.LoadManifest(ctx, sha, name)
		if err != nil {
			return Verification{}, err
		}
		if err := r.verifyManifest(ctx, sha, name, m); err != nil {
			return Verification{}, err
		}
		result.Manifests = append(result.Manifests, name)
	}
	return result, nil
}

// published returns the manifests commit sha names in its message, or those
// it adds when the message names none: a publication commit merged as it is
// names its manifest nowhere else.
func (r Repository) published(ctx context.Context, sha string) ([]string, error) {
	body, err := r.git(ctx, "log", "-1", "--format=%B", sha)
	if err != nil {
		return nil, err
	}
	if names := trailerValues(string(body), "Ethos-Provenance"); len(names) > 0 {
		return names, nil
	}
	out, err := r.git(ctx, "diff-tree", "--root", "--no-commit-id", "--name-only", "--diff-filter=A", "-r", "-z", sha, "--", Directory)
	if err != nil {
		return nil, err
	}
	return strings.FieldsFunc(string(out), func(c rune) bool { return c == 0 }), nil
}

// verifyMerged verifies the manifests of a commit a merge brought in.
func (r Repository) verifyMerged(ctx context.Context, sha string) error {
	names, err := r.published(ctx, sha)
	if err != nil {
		return err
	}
	if len(names) == 0 {
		return fmt.Errorf("commit %s has no Ethos-Provenance reference and adds no manifest", sha)
	}
	for _, name := range names {
		m, err := r.LoadManifest(ctx, sha, name)
		if err != nil {
			return err
		}
		if err := r.verifyManifest(ctx, sha, name, m); err != nil {
			return err
		}
	}
	return nil
}

// VerifyKept checks that commit ref still holds what the manifests commit sha
// published list: each manifest, its records and its summary rows.
// Sources are not compared, since a merge may change them.
func (r Repository) VerifyKept(ctx context.Context, sha, ref string) error {
	names, err := r.published(ctx, sha)
	if err != nil {
		return err
	}
	for _, name := range names {
		// The error names the manifest.
		m, err := r.LoadManifest(ctx, ref, name)
		if err != nil {
			return err
		}
		for _, record := range m.Records {
			data, err := r.record(ctx, ref, record.Path)
			if err != nil {
				return err
			}
			if Digest(data) != record.SHA256 {
				return fmt.Errorf("required record altered: %s", record.Path)
			}
		}
		if len(m.Summaries) == 0 {
			continue
		}
		data, err := r.record(ctx, ref, SummaryPath)
		if err != nil {
			return err
		}
		rows, _, err := SummaryRows(data)
		if err != nil {
			return fmt.Errorf("reading %s: %w", SummaryPath, err)
		}
		for _, row := range m.Summaries {
			if summary, ok := rows[row.Mission]; !ok || Digest(summary) != row.SHA256 {
				return fmt.Errorf("selected summary missing or altered in %s: %s", SummaryPath, row.Mission)
			}
		}
	}
	return nil
}

func (r Repository) LoadManifest(ctx context.Context, ref, name string) (*Manifest, error) {
	if !strings.HasPrefix(name, Directory) || !safePath(name) {
		return nil, fmt.Errorf("invalid provenance reference %q", name)
	}
	data, err := r.record(ctx, ref, name)
	if err != nil {
		return nil, fmt.Errorf("reading referenced manifest %s: %w", name, err)
	}
	return Decode(name, data)
}

// SquashMessage accepts the final publication commit, which must add manifests.
// Obtain a new publication after changing source. Pass this body to gh pr merge
// --squash --match-head-commit <resolved ref> --body-file <generated file>, then
// verify the actual returned/fetched merge commit. No remote command runs here.
func (r Repository) SquashMessage(ctx context.Context, ref string) (string, string, error) {
	sha, err := r.Resolve(ctx, ref)
	if err != nil {
		return "", "", err
	}
	out, err := r.git(ctx, "diff-tree", "--root", "--no-commit-id", "--name-only", "--diff-filter=A", "-r", "-z", sha, "--", Directory)
	if err != nil {
		return "", "", err
	}
	var names []string
	for _, name := range strings.Split(string(out), "\x00") {
		if name == "" {
			continue
		}
		m, err := r.LoadManifest(ctx, sha, name)
		if err != nil {
			return "", "", err
		}
		if err := r.verifyManifest(ctx, sha, name, m); err != nil {
			return "", "", err
		}
		names = append(names, name)
	}
	if len(names) == 0 {
		return "", "", fmt.Errorf("reference must be the final publication commit adding a provenance manifest")
	}
	sort.Strings(names)
	var body strings.Builder
	body.WriteString("Ethos selected blame records and recorded source associations.\n\n")
	for _, name := range names {
		fmt.Fprintf(&body, "Ethos-Provenance: %s\n", name)
	}
	return body.String(), sha, nil
}

func (r Repository) verifyManifest(ctx context.Context, ref, name string, m *Manifest) error {
	if err := validate(*m); err != nil {
		return err
	}
	listed := map[string]bool{}
	runs := map[string][]byte{}
	snapshot := mission.PublicationSnapshot{Missions: m.Missions}
	for _, record := range m.Records {
		data, err := r.record(ctx, ref, record.Path)
		if err != nil {
			return fmt.Errorf("required record missing %s: %w", record.Path, err)
		}
		if Digest(data) != record.SHA256 {
			return fmt.Errorf("required record altered: %s", record.Path)
		}
		listed[record.Path] = true
		if strings.HasPrefix(record.Path, mission.RunRecordDir) {
			runs[record.Path] = data
			continue
		}
		snapshot.Records = append(snapshot.Records, mission.PublicationRecord{Path: record.Path, Data: data})
	}
	if err := verifyRuns(runs, snapshot.Records); err != nil {
		return fmt.Errorf("manifest %s: %w", name, err)
	}
	if err := r.verifyRunsListed(ctx, ref, listed, snapshot.Records); err != nil {
		return fmt.Errorf("manifest %s: %w", name, err)
	}
	for _, id := range m.Missions {
		prefix := missionPrefix(id)
		paths, err := r.missionPaths(ctx, ref, prefix)
		if err != nil {
			return err
		}
		for _, p := range paths {
			rel := strings.TrimPrefix(p, prefix)
			if blameRecord(rel) {
				if !listed[p] {
					return fmt.Errorf("record omitted from inventory: %s", p)
				}
			} else if !supportedTracePath(rel) {
				return fmt.Errorf("unknown selected mission record shape: %s", p)
			}
		}
	}
	for _, a := range m.Associations {
		if _, err := r.AgentAt(ctx, ref, a); err != nil {
			return err
		}
	}
	if len(m.Summaries) > 0 {
		data, err := r.record(ctx, ref, SummaryPath)
		if err != nil {
			return err
		}
		rows, _, err := SummaryRows(data)
		if err != nil {
			return err
		}
		for _, row := range m.Summaries {
			summary, ok := rows[row.Mission]
			if !ok || Digest(summary) != row.SHA256 {
				return fmt.Errorf("selected summary missing or altered: %s", row.Mission)
			}
			snapshot.Summary = append(snapshot.Summary, summary...)
			snapshot.Summary = append(snapshot.Summary, '\n')
		}
	}
	if err := mission.ValidatePublicationSnapshot(snapshot); err != nil {
		return fmt.Errorf("manifest %s: %w", name, err)
	}
	for _, source := range m.Sources {
		blob, err := r.git(ctx, "rev-parse", treePath(ref, source.Path))
		if err != nil {
			return err
		}
		if strings.TrimSpace(string(blob)) != source.Blob {
			return fmt.Errorf("source blob mismatch for %s; regenerate publication before squash", source.Path)
		}
		data, err := r.read(ctx, ref, source.Path)
		if err != nil {
			return err
		}
		lines := bytes.Count(data, []byte{'\n'})
		if len(data) > 0 && data[len(data)-1] != '\n' {
			lines++
		}
		for _, rng := range source.Ranges {
			if rng.End > lines {
				return fmt.Errorf("source range exceeds blob in %s", source.Path)
			}
		}
	}
	return nil
}

// verifyRuns refuses a run record that does not parse or whose run none of
// the listed contracts belongs to.
func verifyRuns(runs map[string][]byte, records []mission.PublicationRecord) error {
	if len(runs) == 0 {
		return nil
	}
	ids, err := pipelines(records)
	if err != nil {
		return err
	}
	for path, data := range runs {
		id := strings.TrimSuffix(strings.TrimPrefix(path, mission.RunRecordDir), ".yaml")
		if !slices.Contains(ids, id) || path != mission.RunRecordDir+id+".yaml" {
			return fmt.Errorf("run record of no selected mission: %s", path)
		}
		if _, err := mission.DecodeRun(id, data); err != nil {
			return err
		}
	}
	return nil
}

// verifyRunsListed refuses a tree that holds the record of a listed
// mission's run when the manifest does not list it.
func (r Repository) verifyRunsListed(ctx context.Context, ref string, listed map[string]bool, records []mission.PublicationRecord) error {
	ids, err := pipelines(records)
	if err != nil || len(ids) == 0 {
		return err
	}
	held, err := r.missionPaths(ctx, ref, mission.RunRecordDir)
	if err != nil {
		return err
	}
	for _, id := range ids {
		path := mission.RunRecordDir + id + ".yaml"
		if !listed[path] && slices.Contains(held, path) {
			return fmt.Errorf("run record omitted from inventory: %s", path)
		}
	}
	return nil
}

func missionPrefix(id string) string {
	return recordRoot + "missions/" + id + "/"
}

// missionPaths lists the files under a mission's prefix at ref, or in the index
// when ref is ":".
func (r Repository) missionPaths(ctx context.Context, ref, prefix string) ([]string, error) {
	args := []string{"ls-tree", "-r", "--name-only", "-z", ref, "--", prefix}
	if ref == ":" {
		args = []string{"ls-files", "-z", "--", prefix}
	}
	out, err := r.git(ctx, args...)
	if err != nil || len(out) == 0 {
		return nil, err
	}
	return strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00"), nil
}

// blameRecord reports whether rel, relative to a mission's prefix, is a record
// a manifest must list.
func blameRecord(rel string) bool {
	switch rel {
	case "contract.yaml", "results.yaml", "corrections.yaml":
		return true
	}
	return strings.HasPrefix(rel, "delegations/") && strings.HasSuffix(rel, "/record.yaml")
}

func supportedTracePath(rel string) bool {
	if rel == "reflections.yaml" || rel == "log.jsonl" || strings.HasPrefix(rel, "artifacts/") {
		return true
	}
	if !strings.Contains(rel, "/") && strings.HasPrefix(rel, "log-") && (strings.HasSuffix(rel, ".jsonl") || strings.HasSuffix(rel, ".quarantine")) {
		return true
	}
	parts := strings.Split(rel, "/")
	return len(parts) >= 3 && parts[0] == "delegations" && component(parts[1]) && (len(parts) == 3 && parts[2] == "prompt.md" || len(parts) >= 4 && parts[2] == "artifacts")
}

func (r Repository) AgentAt(ctx context.Context, ref string, a Association) (string, error) {
	if !component(a.Mission) || !component(a.Delegation) {
		return "", fmt.Errorf("invalid mission/delegation tuple")
	}
	data, err := r.record(ctx, ref, pairPath(a))
	if err != nil {
		return "", err
	}
	var d mission.Delegation
	if err := yaml.Unmarshal(data, &d); err != nil {
		return "", err
	}
	if d.ID != a.Delegation || d.Mission != a.Mission || d.AgentType == "" {
		return "", fmt.Errorf("delegation identity/agent mismatch at %s", pairPath(a))
	}
	return d.AgentType, nil
}

// AtLine uses porcelain's original coordinates and reads snapshots at the
// blamed commit. Legacy attribution requires one trailer pair: no ticket or
// first-delegation heuristics and no today's-mutable-record fallback.
func (r Repository) AtLine(ctx context.Context, commit, p string, line int) ([]Association, error) {
	body, err := r.git(ctx, "log", "-1", "--format=%B", commit)
	if err != nil {
		return nil, err
	}
	names := trailerValues(string(body), "Ethos-Provenance")
	if len(names) == 0 {
		mids, dids := trailerValues(string(body), "Mission"), trailerValues(string(body), "Delegation")
		if len(mids) == 1 && len(dids) == 1 {
			return []Association{{Mission: mids[0], Delegation: dids[0]}}, nil
		}
		return nil, nil
	}
	var result []Association
	seen := map[string]bool{}
	for _, name := range names {
		m, err := r.LoadManifest(ctx, commit, name)
		if err != nil {
			return nil, err
		}
		if err := r.verifyManifest(ctx, commit, name, m); err != nil {
			return nil, err
		}
		blob, err := r.git(ctx, "rev-parse", treePath(commit, p))
		if err != nil {
			return nil, err
		}
		pairs, err := m.Lookup(p, strings.TrimSpace(string(blob)), line)
		if err != nil {
			return nil, err
		}
		for _, a := range pairs {
			if !seen[pairKey(a)] {
				seen[pairKey(a)] = true
				result = append(result, a)
			}
		}
	}
	return result, nil
}
