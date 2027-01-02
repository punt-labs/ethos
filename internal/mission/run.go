package mission

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"gopkg.in/yaml.v3"

	"github.com/punt-labs/ethos/v4/internal/gitenv"
)

// A run's state, and a stage's. Both are derived from the missions on every
// read; neither is stored.
const (
	RunOpen      = "open"
	RunPassed    = "passed"
	RunFailed    = "failed"
	RunAbandoned = "abandoned"
	// RunUnknown: a mission the answer depends on is not in this copy or
	// cannot be read.
	RunUnknown = "unknown"
	// StageWaiting and StageReady are the states of a stage that has no
	// mission yet: the stage it waits on has not passed, or has.
	StageWaiting = "waiting"
	StageReady   = "ready"
)

// Run is the record of one pipeline start. Start writes it, and a git stage
// that closes with a pass may write it again.
type Run struct {
	ID           string `yaml:"run" json:"run" redact:"keep"`
	Pipeline     string `yaml:"pipeline" json:"pipeline" redact:"keep"`
	TemplateHash string `yaml:"template_hash" json:"template_hash" redact:"keep"`
	CreatedAt    string `yaml:"created_at" json:"created_at" redact:"keep"`
	Leader       string `yaml:"leader" json:"leader" redact:"handle"`
	Ticket       string `yaml:"ticket,omitempty" json:"ticket,omitempty"`
	// Branch is the branch of the checkout that started the run, until a git
	// stage records the branch of the run's work; empty on a detached HEAD or
	// outside a repository.
	Branch string `yaml:"branch,omitempty" json:"branch,omitempty"`
	// PullRequest is the run's pull request, recorded when its pr stage passed.
	PullRequest int `yaml:"pull_request,omitempty" json:"pull_request,omitempty"`
	// Revision counts the writes git stages have made since the start. Of two
	// copies of a record, the higher one is the later.
	Revision  int               `yaml:"revision,omitempty" json:"revision,omitempty"`
	ParentRun string            `yaml:"parent_run,omitempty" json:"parent_run,omitempty" redact:"keep"`
	Vars      map[string]string `yaml:"vars,omitempty" json:"vars,omitempty"`
	// Context is the context every stage shares, stored once for the stages
	// whose missions are not yet created.
	Context string     `yaml:"context,omitempty" json:"context,omitempty"`
	Stages  []RunStage `yaml:"stages" json:"stages"`
	// Notes are what the start has to tell its caller. They are not stored.
	Notes []string `yaml:"-" json:"-"`
}

// RunStage is one stage of a run. Missions holds the mission created for it,
// and until there is one Plan holds what it will be made from. Missions that
// replace it are found on read, through their replaces field.
type RunStage struct {
	Name string `yaml:"name" json:"name" redact:"keep"`
	// After is the stage this one takes its input from; empty for none.
	After    string     `yaml:"after,omitempty" json:"after,omitempty" redact:"keep"`
	Missions []string   `yaml:"missions,omitempty" json:"missions,omitempty" redact:"keep"`
	Plan     *StagePlan `yaml:"plan,omitempty" json:"plan,omitempty"`
	// Creating is the mission ID next has reserved for the stage and not yet
	// recorded.
	Creating string `yaml:"creating,omitempty" json:"creating,omitempty" redact:"keep"`
	// Pipeline is the template the stage starts child runs of, in place of a
	// mission; Items holds one entry for each.
	Pipeline string    `yaml:"pipeline,omitempty" json:"pipeline,omitempty" redact:"keep"`
	Items    []RunItem `yaml:"items,omitempty" json:"items,omitempty"`
	// NoItems records an empty list of items: nothing was chosen.
	NoItems bool `yaml:"no_items,omitempty" json:"no_items,omitempty"`
}

// StagePlan is the contract of a stage that has no mission yet, with the
// variables and roles filled in.
type StagePlan struct {
	Type            string   `yaml:"type" json:"type" redact:"keep"`
	Worker          string   `yaml:"worker" json:"worker" redact:"handle"`
	Evaluator       string   `yaml:"evaluator" json:"evaluator" redact:"handle"`
	WriteSet        []string `yaml:"write_set" json:"write_set" redact:"path"`
	SuccessCriteria []string `yaml:"success_criteria" json:"success_criteria"`
	Context         string   `yaml:"context,omitempty" json:"context,omitempty"`
	// Added is the context next was given, which follows the run's.
	Added  string `yaml:"added,omitempty" json:"added,omitempty"`
	Ticket string `yaml:"ticket,omitempty" json:"ticket,omitempty" redact:"path"`
	Budget Budget `yaml:"budget" json:"budget"`
}

// missing names a field a mission cannot be made without, or is empty. A write
// set may be empty: the mission's type decides.
func (p *StagePlan) missing() string {
	for _, f := range []struct {
		name   string
		absent bool
	}{
		{"type", p.Type == ""},
		{"worker", p.Worker == ""},
		{"evaluator", p.Evaluator == ""},
		{"success_criteria", len(p.SuccessCriteria) == 0},
		{"budget rounds", p.Budget.Rounds == 0},
	} {
		if f.absent {
			return f.name
		}
	}
	return ""
}

// RunInput is what the run record holds that the contracts do not.
type RunInput struct {
	Vars   map[string]string
	Parent string // the run this one is part of; empty for none
	// Context is what ExpandPipeline appended to every contract.
	Context string
	// Resumable: the caller finishes a start that stops part way, so the error
	// does not say to abandon what was stored.
	Resumable bool
}

// RunStatus is a run record with the state derived from its missions.
type RunStatus struct {
	Run
	State  string        `json:"state"`
	Stages []StageStatus `json:"stages"`
	// OtherMissions are the run's missions that belong to no stage:
	// dispatched into it without replaces.
	OtherMissions []OtherMission `json:"other_missions,omitempty"`
	Problems      []string       `json:"problems,omitempty"`
}

// OtherMission is a mission of a run that belongs to none of its stages.
type OtherMission struct {
	Mission string `json:"mission"`
	State   string `json:"state"`
}

// StageStatus is a stage's state and, once it has ended, what it left.
type StageStatus struct {
	Name  string `json:"name"`
	State string `json:"state"`
	// Mission is the one that decides the state: the stage's own, or the
	// replacement that stands in for it.
	Mission  string   `json:"mission"`
	Missions []string `json:"missions"`
	// After is the stage a stage without a mission waits on.
	After   string `json:"after,omitempty"`
	Verdict string `json:"verdict,omitempty"`
	// MergeCommit is read from the default branch's history. PullRequest is the
	// number on the run record for a passed pr stage, else the one the merge
	// commit's subject names. Each is absent when neither says.
	PullRequest int    `json:"pull_request,omitempty"`
	MergeCommit string `json:"merge_commit,omitempty"`
	// Pipeline is the template a stage starts runs of; Children are those runs.
	Pipeline string        `json:"pipeline,omitempty"`
	Children []ChildStatus `json:"children,omitempty"`
	NoItems  bool          `json:"no_items,omitempty"`
}

// CheckRun runs the checks StartRun runs on the run record itself: the parent
// run has a record, and the record can be redacted. Nothing is stored.
func CheckRun(ms *Store, p *Pipeline, contracts []*Contract, in RunInput, now time.Time) (notes []string, err error) {
	r, err := checkedRun(ms, p, contracts, in, now)
	if err != nil {
		return nil, err
	}
	return r.Notes, nil
}

// StartRun creates the missions of the stages that wait on no other and then
// writes the run's record, which plans the rest. A refusal creates nothing. When a stage fails part way, the missions already
// stored remain and no record is written.
func StartRun(ms *Store, sources HashSources, p *Pipeline, contracts []*Contract, in RunInput, now time.Time) (*Run, error) {
	r, err := checkedRun(ms, p, contracts, in, now)
	if err != nil {
		return nil, err
	}
	if err := CreatePipelineMissions(ms, sources, p, contracts, now); err != nil {
		if in.Resumable {
			return nil, err
		}
		return nil, ms.stoppedPartWay(r.ID, contracts, err)
	}
	// The create path assigns the mission IDs. A stage not created keeps no ID
	// and waits on a stage, not on a mission.
	for i, c := range contracts {
		if p.Stages[i].InputsFrom == "" {
			r.Stages[i].Missions = []string{c.MissionID}
			continue
		}
		c.MissionID, c.DependsOn = "", nil
		if j := stageIndex(p, p.Stages[i].InputsFrom); len(r.Stages[j].Missions) > 0 {
			c.DependsOn = []string{contracts[j].MissionID}
		}
	}
	if err := ms.writeRun(r); err != nil {
		err = fmt.Errorf("writing the run record: %w", err)
		if in.Resumable {
			return nil, err
		}
		return nil, ms.stoppedPartWay(r.ID, contracts, err)
	}
	return r, nil
}

// addBranch records the checkout's branch in r. A name the record cannot hold
// is left out, with a note: it must not stop the start.
func (s *Store) addBranch(r *Run) error {
	branch, err := s.checkoutBranch()
	if err != nil {
		return fmt.Errorf("pipeline start: reading the branch: %w", err)
	}
	r.Branch = branch
	if _, _, _, err := s.encodeRun(r); err != nil {
		r.Branch = ""
		r.Notes = append(r.Notes, "the branch name is left out of the run record: "+err.Error())
	}
	return nil
}

// stoppedPartWay adds to cause what a start that stored some missions leaves
// and what to do about it. With none stored it returns cause.
func (s *Store) stoppedPartWay(run string, contracts []*Contract, cause error) error {
	var stored, unsure []string
	for _, c := range contracts {
		// A contract the create path never reached carries a stand-in ID,
		// which names no mission.
		if !missionIDPattern.MatchString(c.MissionID) {
			continue
		}
		switch m, err := s.Load(c.MissionID); {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			unsure = append(unsure, c.MissionID)
		case m.Pipeline == run:
			stored = append(stored, c.MissionID)
		}
	}
	var left []string
	if len(stored) > 0 {
		left = append(left, "stored missions: "+strings.Join(stored, ", "))
	}
	if len(unsure) > 0 {
		left = append(left, "may be stored, but cannot be read: "+strings.Join(unsure, ", "))
	}
	if len(left) == 0 {
		return cause
	}
	return fmt.Errorf("pipeline start: run %q stopped part way and has no record; %s; "+
		"abandon each (ethos mission abandon <id> --reason <why>) and start again with another --id: %w",
		run, strings.Join(left, "; "), cause)
}

// checkedRun builds the record from the expanded contracts, one per stage,
// and checks it. The stages have no mission IDs yet.
func checkedRun(ms *Store, p *Pipeline, contracts []*Contract, in RunInput, now time.Time) (*Run, error) {
	if in.Parent != "" {
		if _, err := ms.LoadRun(in.Parent); err != nil {
			return nil, fmt.Errorf("pipeline start: parent run: %w", err)
		}
	}
	if len(contracts) == 0 || len(contracts) != len(p.Stages) {
		return nil, fmt.Errorf("pipeline start: %d contracts for %d stages", len(contracts), len(p.Stages))
	}
	hash, err := templateHash(p)
	if err != nil {
		return nil, fmt.Errorf("pipeline start: %w", err)
	}
	r := &Run{
		ID:           contracts[0].Pipeline,
		Pipeline:     p.Name,
		TemplateHash: hash,
		CreatedAt:    now.UTC().Format(time.RFC3339),
		Leader:       contracts[0].Leader,
		Ticket:       contracts[0].Inputs.Ticket,
		ParentRun:    in.Parent,
		Vars:         usedVars(p, in.Vars),
		Context:      in.Context,
		Stages:       make([]RunStage, len(contracts)),
	}
	for i, c := range contracts {
		stage := RunStage{Name: p.Stages[i].Name, After: p.Stages[i].InputsFrom}
		if stage.After == "" {
			// The ID is a stand-in until the mission is created.
			stage.Missions = []string{"m-1970-01-01-001"}
		} else {
			if j := stageIndex(p, stage.After); j < 0 || j >= i {
				return nil, fmt.Errorf("pipeline start: stage %q references unknown upstream stage %q via inputs_from",
					stage.Name, stage.After)
			}
			if stage.Pipeline = p.Stages[i].Pipeline; stage.Pipeline == "" {
				stage.Plan = planStage(c, in.Context)
			}
		}
		r.Stages[i] = stage
	}
	if err := ms.addBranch(r); err != nil {
		return nil, err
	}
	if err := ms.checkRunRecord(r); err != nil {
		return nil, fmt.Errorf("pipeline start: %w", err)
	}
	notes, err := ms.overlapNotes(p, contracts)
	if err != nil {
		return nil, fmt.Errorf("pipeline start: %w", err)
	}
	r.Notes = append(r.Notes, notes...)
	return r, nil
}

// checkRunRecord runs what writeRun will run into, before any mission exists:
// the file name, the destination and the leak guard.
func (s *Store) checkRunRecord(r *Run) error {
	dest, _, _, err := s.encodeRun(r)
	if artifactType(filepath.Base(dest)) != nil {
		return fmt.Errorf("run id %q: ethos keeps the file name %s for mission records; choose another --id",
			r.ID, filepath.Base(dest))
	}
	if err != nil {
		return fmt.Errorf("run record: %w", err)
	}
	if s.twoTreeStorage && s.repoRoot != "" {
		if err := validateRepositoryRecordPath(s.repoRoot, dest); err != nil {
			return fmt.Errorf("run record: %w", err)
		}
	}
	switch _, err := os.Lstat(dest); {
	case err == nil:
		_, runs, err := s.stored()
		if err != nil {
			return err
		}
		if runs[r.ID] {
			return runIDUsedError(r.ID)
		}
		return fmt.Errorf("run id %q already has a run record; choose another --id", r.ID)
	case !errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("run record: %w", err)
	}
	return nil
}

// encodeRun returns where r's record goes and the bytes the leak guard lets
// through, with the notice to say once they are written.
func (s *Store) encodeRun(r *Run) (dest string, data []byte, say Announcement, err error) {
	dest = filepath.Join(s.runsDir(), filepath.Base(r.ID)+".yaml")
	data, say, err = RedactedYAMLNotify(s.repoRoot, *r)
	if err != nil {
		return dest, nil, nil, err
	}
	data, err = guardWrite(dest, data)
	return dest, data, say, err
}

// templateHash identifies the template as loaded, so that a later edit to it
// is visible. Comments and layout in the file do not change the hash.
func templateHash(p *Pipeline) (string, error) {
	data, err := yaml.Marshal(p)
	if err != nil {
		return "", fmt.Errorf("hashing pipeline %q: %w", p.Name, err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

func (s *Store) checkoutBranch() (string, error) {
	if s.checkoutRoot == "" {
		return "", nil
	}
	out, err := gitenv.Output(s.checkoutRoot, "git", "branch", "--show-current")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// runsDir is where run records live: the shared record tree in a repository,
// the machine store outside one.
func (s *Store) runsDir() string {
	if s.twoTreeStorage && s.repoRoot != "" {
		return RepoStatePath(s.repoRoot, "runs")
	}
	return filepath.Join(s.root, "runs")
}

// writeRun installs r atomically and takes no lock itself. Start needs none: a
// run ID is written only by the start that the create lock admitted it for.
// Every later write holds the run's lock (withRunLock).
func (s *Store) writeRun(r *Run) error {
	if s.policyErr != nil {
		return s.policyErr
	}
	// Redacted here, in the writer itself; the write below runs the guard.
	data, say, err := RedactedYAMLNotify(s.repoRoot, *r)
	if err != nil {
		return err
	}
	dest := filepath.Join(s.runsDir(), filepath.Base(r.ID)+".yaml")
	if s.twoTreeStorage && s.repoRoot != "" {
		err = s.writeBytes(dest, data)
	} else if err = os.MkdirAll(filepath.Dir(dest), 0o700); err == nil {
		err = writeContractFile(dest, data)
	}
	if err != nil {
		return err
	}
	say.Say()
	return nil
}

// LoadRun reads the record of run id. A run that has missions and no record
// is reported as such.
func (s *Store) LoadRun(id string) (*Run, error) {
	if s.policyErr != nil {
		return nil, s.policyErr
	}
	if !PipelineIDValid(id) {
		return nil, fmt.Errorf("run id %q: must match ^[a-z0-9][a-z0-9-]*$ (max 128 chars)", id)
	}
	path := filepath.Join(s.runsDir(), id+".yaml")
	if s.twoTreeStorage && s.repoRoot != "" {
		if err := validateRepositoryRecordPath(s.repoRoot, path); err != nil {
			return nil, err
		}
	}
	data, err := publicationRead(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, s.noRunRecord(id)
	}
	if err != nil {
		return nil, fmt.Errorf("reading run %q: %w", id, err)
	}
	return DecodeRun(id, data)
}

func (s *Store) noRunRecord(id string) error {
	_, runs, err := s.stored()
	if err != nil {
		return fmt.Errorf("run %q has no run record: %w", id, err)
	}
	if runs[id] {
		return fmt.Errorf("run %q has no run record: it was started before ethos wrote them, "+
			"or its start failed part way; list its missions with: ethos mission list --pipeline %s --status all", id, id)
	}
	scan, err := s.scanMissions()
	if err != nil {
		return fmt.Errorf("run %q has no run record: %w", id, err)
	}
	if len(scan.unread) > 0 {
		return fmt.Errorf("run %q has no run record; these mission files could not be read, so it may have missions: %s",
			id, strings.Join(scan.unread, ", "))
	}
	if listed := scan.listed[id]; len(listed) > 0 {
		return fmt.Errorf("run %q has no run record here; missions.jsonl lists %s of it, which this copy does not hold",
			id, strings.Join(listed, ", "))
	}
	if scan.listedErr != nil {
		return fmt.Errorf("run %q has no run record, and missions.jsonl was not fully read: %w", id, scan.listedErr)
	}
	return fmt.Errorf("no run %q", id)
}

// DecodeRun parses the record of run id, refusing unknown fields and a record
// that names another run or a malformed mission.
func DecodeRun(id string, data []byte) (*Run, error) {
	var r Run
	if err := publicationDecode(data, &r); err != nil {
		return nil, fmt.Errorf("decoding run %q: %w", id, err)
	}
	if r.ID != id {
		return nil, fmt.Errorf("decoding run %q: the record names run %q", id, r.ID)
	}
	if len(r.Stages) == 0 {
		return nil, fmt.Errorf("decoding run %q: no stages", id)
	}
	for _, f := range []struct{ name, value string }{
		{"pipeline", r.Pipeline}, {"template_hash", r.TemplateHash}, {"leader", r.Leader},
	} {
		if f.value == "" {
			return nil, fmt.Errorf("decoding run %q: no %s", id, f.name)
		}
	}
	if _, err := time.Parse(time.RFC3339, r.CreatedAt); err != nil {
		return nil, fmt.Errorf("decoding run %q: created_at: %w", id, err)
	}
	runs := map[string]bool{} // of the items of every stage
	for i, stage := range r.Stages {
		if stage.Name == "" {
			return nil, fmt.Errorf("decoding run %q: stage %d has no name", id, i+1)
		}
		if stage.Pipeline == "" && len(stage.Items) > 0 {
			return nil, fmt.Errorf("decoding run %q: stage %q has items and no pipeline", id, stage.Name)
		}
		if stage.NoItems && (stage.Pipeline == "" || len(stage.Items) > 0) {
			return nil, fmt.Errorf("decoding run %q: stage %q has no_items and is not an empty pipeline stage", id, stage.Name)
		}
		if stage.Pipeline != "" && (len(stage.Missions) > 0 || stage.Plan != nil) {
			return nil, fmt.Errorf("decoding run %q: stage %q has a pipeline and a mission", id, stage.Name)
		}
		tickets := map[string]bool{}
		for _, item := range stage.Items {
			switch {
			case !PipelineIDValid(item.Run):
				return nil, fmt.Errorf("decoding run %q: stage %q: item run %q is not a run id", id, stage.Name, item.Run)
			case item.Ticket == "":
				return nil, fmt.Errorf("decoding run %q: stage %q: the item of run %q has no ticket", id, stage.Name, item.Run)
			case tickets[item.Ticket]:
				return nil, fmt.Errorf("decoding run %q: stage %q: two items have ticket %s", id, stage.Name, Printable(item.Ticket))
			case runs[item.Run]:
				return nil, fmt.Errorf("decoding run %q: stage %q: two items have run %s", id, stage.Name, item.Run)
			}
			tickets[item.Ticket], runs[item.Run] = true, true
		}
		if len(stage.Missions) == 0 {
			if stage.Pipeline == "" {
				if stage.Plan == nil {
					return nil, fmt.Errorf("decoding run %q: stage %q has no mission and no plan", id, stage.Name)
				}
				if missing := stage.Plan.missing(); missing != "" {
					return nil, fmt.Errorf("decoding run %q: stage %q: its plan has no %s", id, stage.Name, missing)
				}
			}
			if !slices.ContainsFunc(r.Stages[:i], func(s RunStage) bool { return s.Name == stage.After }) {
				return nil, fmt.Errorf("decoding run %q: stage %q waits on %q, which is not an earlier stage",
					id, stage.Name, stage.After)
			}
		}
		for _, m := range stage.Missions {
			if err := checkMissionID(m); err != nil {
				return nil, fmt.Errorf("decoding run %q: stage %q: %w", id, stage.Name, err)
			}
		}
	}
	return &r, nil
}

// RunRecordDir is where a repository keeps run records, relative to its root.
const RunRecordDir = EthosRepoStateRoot + "/runs/"

// PublicationRun reads the record of run id in repoRoot as the bytes to
// publish: checked and redacted. The error matches fs.ErrNotExist when the run
// has no record.
func PublicationRun(repoRoot, id string) (PublicationRecord, error) {
	var none PublicationRecord
	if !PipelineIDValid(id) {
		return none, fmt.Errorf("run %q: not a run id", id)
	}
	path := RepoStatePath(repoRoot, "runs", id+".yaml")
	if err := validateRepositoryRecordPath(repoRoot, path); err != nil {
		return none, fmt.Errorf("run %q: %w", id, err)
	}
	data, err := publicationRead(path)
	if err != nil {
		return none, fmt.Errorf("run %q: %w", id, err)
	}
	r, err := DecodeRun(id, data)
	if err != nil {
		return none, err
	}
	if data, err = RedactedYAML(repoRoot, *r); err != nil {
		return none, fmt.Errorf("run %q: %w", id, err)
	}
	if data, err = guardWrite(path, data); err != nil {
		return none, err
	}
	return PublicationRecord{Path: RunRecordDir + id + ".yaml", Data: data}, nil
}

// ListRuns returns the IDs of the runs that have a record, sorted.
func (s *Store) ListRuns() ([]string, error) {
	ids, _, err := s.listRuns()
	return ids, err
}

// listRuns also returns the record files whose names are no run ID.
func (s *Store) listRuns() (ids, stray []string, err error) {
	if s.policyErr != nil {
		return nil, nil, s.policyErr
	}
	entries, err := os.ReadDir(s.runsDir())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("listing runs: %w", err)
	}
	for _, e := range entries {
		switch id, ok := strings.CutSuffix(e.Name(), ".yaml"); {
		case !ok:
		case PipelineIDValid(id):
			ids = append(ids, id)
		default:
			stray = append(stray, e.Name())
		}
	}
	sort.Strings(ids)
	return ids, stray, nil
}

// RunStatus reads run id and derives its state from its missions. A mission
// that is not in this copy makes its stage unknown; a damaged one is an error.
func (s *Store) RunStatus(id string) (*RunStatus, error) {
	r, err := s.LoadRun(id)
	if err != nil {
		return nil, err
	}
	scan, err := s.scanMissions()
	if err != nil {
		return nil, fmt.Errorf("run %q: %w", id, err)
	}
	st, damaged := s.derive(r, scan)
	if damaged != nil {
		return nil, fmt.Errorf("run %q: %w", id, damaged)
	}
	st.Problems = append(st.Problems, s.addMerges(st)...)
	return st, nil
}

// Printable returns s as it can be printed on one line of a report: quoted,
// with its control characters escaped, when it holds any.
func Printable(s string) string {
	if strings.IndexFunc(s, unicode.IsControl) < 0 {
		return s
	}
	return strconv.Quote(s)
}

// RunList returns every run that has a readable record, without pull requests
// and merge commits. A damaged mission makes its stage unknown and is named in
// the run's problems. The error names the records that could not be read; the
// runs returned with it are still good.
func (s *Store) RunList() ([]*RunStatus, error) {
	ids, stray, err := s.listRuns()
	if err != nil {
		return nil, err
	}
	scan, err := s.scanMissions()
	if err != nil {
		return nil, err
	}
	runs := []*RunStatus{}
	var failed []error
	for _, name := range stray {
		failed = append(failed, fmt.Errorf("run record file %q is not named for a run id, so it is not listed", name))
	}
	for _, id := range ids {
		r, err := s.LoadRun(id)
		if err != nil {
			failed = append(failed, err)
			continue
		}
		st, damaged := s.derive(r, scan)
		if damaged != nil {
			st.Problems = append(st.Problems, damaged.Error())
		}
		runs = append(runs, st)
	}
	// Every date is RFC 3339 in UTC, so the strings order as the times do.
	slices.SortStableFunc(runs, func(a, b *RunStatus) int { return cmp.Compare(a.CreatedAt, b.CreatedAt) })
	return runs, errors.Join(failed...)
}

// missionScan is every stored mission, read once.
type missionScan struct {
	bare      []string            // repository mission directories that List passes over
	listed    map[string][]string // by run, from missions.jsonl
	listedErr error
	contracts map[string]*Contract
	ids       []string // the IDs in contracts, in List order
	damaged   map[string]error
	unread    []string // the IDs in damaged, in List order
	// replacedBy maps a run and a mission to the missions that replace it.
	replacedBy map[[2]string][]*Contract
}

func (s *Store) scanMissions() (*missionScan, error) {
	ids, err := s.List()
	if err != nil {
		return nil, fmt.Errorf("listing missions: %w", err)
	}
	scan := &missionScan{
		contracts:  make(map[string]*Contract, len(ids)),
		damaged:    map[string]error{},
		replacedBy: map[[2]string][]*Contract{},
	}
	for _, id := range ids {
		c, err := s.Load(id)
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			scan.damaged[id] = err
			scan.unread = append(scan.unread, id)
		default:
			scan.contracts[id] = c
			scan.ids = append(scan.ids, id)
			if c.Replaces != "" {
				key := [2]string{c.Pipeline, c.Replaces}
				scan.replacedBy[key] = append(scan.replacedBy[key], c)
			}
		}
	}
	if scan.bare, err = s.bareMissionDirs(scan); err != nil {
		return nil, err
	}
	if scan.listed, err = s.listedMissions(); err != nil {
		scan.listedErr = err
	}
	return scan, nil
}

// bareMissionDirs returns the mission directories of the repository whose
// contract cannot be found, which List leaves out.
func (s *Store) bareMissionDirs(scan *missionScan) ([]string, error) {
	if !s.twoTreeStorage || s.repoRoot == "" {
		return nil, nil
	}
	entries, err := os.ReadDir(s.repoMissionsDir())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("listing mission directories: %w", err)
	}
	var bare []string
	for _, e := range entries {
		id := e.Name()
		if e.IsDir() && missionIDPattern.MatchString(id) && scan.contracts[id] == nil && scan.damaged[id] == nil {
			bare = append(bare, id)
		}
	}
	return bare, nil
}

// sinceStart returns the IDs a replacement in a run created at createdAt could
// carry: a replacement is no older than its run. An ID carries the local date
// and createdAt is UTC, so a day earlier still counts. An ID or a time whose
// date cannot be read is kept.
func sinceStart(ids []string, createdAt string) []string {
	start, err := time.Parse(time.RFC3339, createdAt)
	if err != nil {
		return ids
	}
	first := start.UTC().AddDate(0, 0, -1).Format(time.DateOnly)
	var since []string
	for _, id := range ids {
		date := id[len("m-"):len("m-2006-01-02")]
		if _, err := time.Parse(time.DateOnly, date); err != nil || date >= first {
			since = append(since, id)
		}
	}
	return since
}

// of returns the contract of mission id when it is one of run's, else nil.
// Mission IDs restart every day, so a store can hold another run's mission
// under an ID this run names; for this run that mission is not in this copy.
func (scan *missionScan) of(run, id string) *Contract {
	if c := scan.contracts[id]; c != nil && c.Pipeline == run {
		return c
	}
	return nil
}

// listedOnly returns the missions of the run that missions.jsonl names and
// this copy holds no contract of, other than those a stage already names.
func listedOnly(st *RunStatus, scan *missionScan) []string {
	var only []string
	for _, id := range scan.listed[st.ID] {
		staged := slices.ContainsFunc(st.Stages, func(s StageStatus) bool { return slices.Contains(s.Missions, id) })
		if !staged && scan.of(st.ID, id) == nil && scan.damaged[id] == nil && !slices.Contains(only, id) {
			only = append(only, id)
		}
	}
	slices.Sort(only)
	return only
}

// listedMissions reads missions.jsonl as the missions of each run. A closed or
// abandoned mission has a row there even where its contract was not published.
func (s *Store) listedMissions() (map[string][]string, error) {
	if s.repoRoot == "" {
		return nil, nil
	}
	data, err := os.ReadFile(RepoStatePath(s.repoRoot, "missions.jsonl"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	listed := map[string][]string{}
	bad := 0
	for _, line := range bytes.Split(data, []byte{'\n'}) {
		var row TraceSummary
		switch {
		case len(bytes.TrimSpace(line)) == 0:
		case json.Unmarshal(line, &row) != nil:
			bad++
		case row.Pipeline != "" && missionIDPattern.MatchString(row.ID):
			listed[row.Pipeline] = append(listed[row.Pipeline], row.ID)
		}
	}
	if bad > 0 {
		return listed, fmt.Errorf("%d lines cannot be read", bad)
	}
	return listed, nil
}

// derive states r from scan. A stage that needs a damaged file is unknown, and
// the returned error says which.
func (s *Store) derive(r *Run, scan *missionScan) (*RunStatus, error) {
	return s.deriveUnder(r, scan, nil)
}

// deriveUnder is derive for a child of the runs in above.
func (s *Store) deriveUnder(r *Run, scan *missionScan, above []string) (*RunStatus, error) {
	st := &RunStatus{Run: *r, Stages: make([]StageStatus, len(r.Stages))}
	var damaged []error
	var absent []string
	var ofChildren []string
	for i, stage := range r.Stages {
		// A mission next made and did not record is still its stage's.
		if len(stage.Missions) == 0 && stage.Creating != "" && scan.of(r.ID, stage.Creating) != nil {
			stage.Missions = []string{stage.Creating}
		}
		if len(stage.Missions) == 0 {
			// An earlier stage, so its state is already set.
			out := StageStatus{Name: stage.Name, After: stage.After, State: StageWaiting, Missions: []string{}}
			if slices.ContainsFunc(st.Stages[:i], func(u StageStatus) bool { return u.Name == stage.After && u.State == RunPassed }) {
				out.State = StageReady
			}
			if out.Pipeline = stage.Pipeline; len(stage.Items) > 0 {
				children, problems := s.childStatuses(stage, scan, append(slices.Clip(above), r.ID))
				out.Children, out.State = children, childrenState(children)
				ofChildren = append(ofChildren, problems...)
			}
			if stage.NoItems {
				out.State, out.NoItems = RunPassed, true
			}
			st.Stages[i] = out
			continue
		}
		out, missing, err := s.stageStatus(r.ID, stage, scan)
		if err != nil {
			damaged = append(damaged, fmt.Errorf("stage %q: %w", stage.Name, err))
			out.State, out.Verdict = RunUnknown, ""
		}
		if out.State == RunUnknown {
			absent = append(absent, missing...)
		}
		// The record knows the pull request before history does.
		if out.Name == "pr" && out.State == RunPassed {
			out.PullRequest = r.PullRequest
		}
		st.Stages[i] = out
		if p := noResult(out, scan.contracts[out.Mission]); p != "" {
			st.Problems = append(st.Problems, p)
		}
	}
	if ids := listedOnly(st, scan); len(ids) > 0 {
		st.Problems = append(st.Problems, "missions.jsonl lists "+strings.Join(ids, ", ")+
			" of this run, which this copy does not hold; a stage's state may not count them")
	}
	ended := slices.ContainsFunc(st.Stages, func(s StageStatus) bool { return s.State == RunFailed || s.State == RunAbandoned })
	if bare := sinceStart(scan.bare, r.CreatedAt); ended && len(bare) > 0 {
		st.Problems = append(st.Problems, "these mission directories hold no readable contract and may be replacements: "+
			strings.Join(bare, ", "))
	}
	st.State = runState(st.Stages)
	st.Problems = append(st.Problems, ofChildren...)
	if err := s.addOthers(st, scan); err != nil {
		damaged = append(damaged, err)
		st.State = RunUnknown
	}
	if len(absent) > 0 {
		st.Problems = append(st.Problems, "these missions are not in this copy: "+strings.Join(absent, ", ")+
			"; they may not be published or fetched yet")
	}
	if scan.listedErr != nil {
		st.Problems = append(st.Problems, "missions.jsonl was not fully read: "+scan.listedErr.Error())
	}
	err := errors.Join(damaged...)
	// A file the damage above already names gets no second line.
	unread := slices.DeleteFunc(slices.Clone(scan.unread), func(id string) bool {
		return err != nil && strings.Contains(err.Error(), id)
	})
	if len(unread) > 0 {
		st.Problems = append(st.Problems, "these mission files could not be read and were not searched for replacements: "+
			strings.Join(unread, ", "))
	}
	return st, err
}

// addOthers lists the run's missions that are in no stage. An open one keeps a
// run from being passed; an ended one changes nothing.
func (s *Store) addOthers(st *RunStatus, scan *missionScan) error {
	staged := map[string]bool{}
	for _, stage := range st.Stages {
		for _, id := range stage.Missions {
			staged[id] = true
		}
	}
	for _, id := range scan.ids {
		c := scan.contracts[id]
		if c.Pipeline != st.ID || staged[id] {
			continue
		}
		why, err := s.unpassedState(c)
		if err != nil {
			return fmt.Errorf("loading mission %s: %w", id, err)
		}
		other := OtherMission{Mission: id, State: RunFailed}
		switch {
		case why == "":
			other.State = RunPassed
		case c.Status == StatusOpen:
			other.State = RunOpen
			if st.State == RunPassed {
				st.State = RunOpen
			}
		case c.Status == StatusAbandoned:
			other.State = RunAbandoned
		}
		st.OtherMissions = append(st.OtherMissions, other)
		if other.State == RunFailed {
			results, err := s.LoadResults(id)
			if err != nil {
				return fmt.Errorf("loading mission %s: %w", id, err)
			}
			if !slices.ContainsFunc(results, func(r Result) bool { return r.Round == c.CurrentRound }) {
				st.Problems = append(st.Problems, fmt.Sprintf(
					"mission %s ended without a result for round %d; its results file may be missing", id, c.CurrentRound))
			}
		}
		if c.Replaces != "" && scan.of(st.ID, c.Replaces) == nil {
			st.Problems = append(st.Problems, fmt.Sprintf(
				"mission %s replaces %s, which is not in this copy, so its stage is not known", id, c.Replaces))
		}
	}
	return nil
}

// runState: unknown when any stage is; passed when every stage passed; else
// open while any stage is open or ready; else failed when any stage failed;
// else abandoned when any stage was; else open. A waiting stage alone does not
// keep a run open: the stage it waits on has ended without a pass.
func runState(stages []StageStatus) string {
	has := map[string]bool{}
	for _, s := range stages {
		has[s.State] = true
	}
	if has[StageReady] && !has[RunUnknown] {
		return RunOpen
	}
	for _, state := range []string{RunUnknown, RunOpen, RunFailed, RunAbandoned} {
		if has[state] {
			return state
		}
	}
	if has[StageWaiting] {
		return RunOpen
	}
	return RunPassed
}

// stageStatus follows the stage's missions through their replacements. A
// passed mission decides the stage; else any mission missing from this copy
// makes it unknown; else the newest open one decides; else the newest one. It
// also returns the missing missions.
func (s *Store) stageStatus(run string, stage RunStage, scan *missionScan) (StageStatus, []string, error) {
	chain := slices.Clone(stage.Missions)
	for i := 0; i < len(chain); i++ {
		for _, r := range scan.replacedBy[[2]string{run, chain[i]}] {
			if !slices.Contains(chain, r.MissionID) {
				chain = append(chain, r.MissionID)
			}
		}
	}
	// Oldest first, so the last one seen below is the newest: a replacement
	// of an earlier mission can be newer than one deeper in the chain. A
	// mission not in this copy has no creation time and sorts first.
	created := func(id string) string {
		if c := scan.of(run, id); c != nil {
			return c.CreatedAt
		}
		return ""
	}
	out := StageStatus{Name: stage.Name, Mission: chain[0]}
	slices.SortStableFunc(chain, func(a, b string) int {
		return cmp.Or(cmp.Compare(created(a), created(b)), cmp.Compare(a, b))
	})
	out.Missions = chain
	var missing []string
	var decides, open, newest, passed *Contract
	for _, id := range chain {
		if err := scan.damaged[id]; err != nil {
			return out, nil, fmt.Errorf("loading mission %s: %w", id, err)
		}
		c := scan.of(run, id)
		if c == nil {
			missing = append(missing, id)
			continue
		}
		why, err := s.unpassedState(c)
		if err != nil {
			return out, nil, err
		}
		if why == "" {
			passed = c
		}
		if c.Status == StatusOpen {
			open = c
		}
		newest = c
	}
	switch {
	case passed != nil:
		decides, out.State = passed, RunPassed
	case len(missing) > 0:
		out.Mission, out.State = missing[0], RunUnknown
		return out, missing, nil
	case open != nil:
		decides, out.State = open, RunOpen
	case newest.Status == StatusAbandoned:
		decides, out.State = newest, RunAbandoned
	default:
		decides, out.State = newest, RunFailed
	}
	out.Mission = decides.MissionID
	if out.State == RunOpen {
		return out, nil, nil
	}
	results, err := s.LoadResults(decides.MissionID)
	if err != nil {
		return out, nil, err
	}
	for _, res := range results {
		if res.Round == decides.CurrentRound {
			out.Verdict = res.Verdict
		}
	}
	return out, nil, nil
}

// noResult says which ended mission of st has no result for its round, so
// that a failed state it may not have is not taken as read.
func noResult(stage StageStatus, c *Contract) string {
	if c == nil || stage.State != RunFailed || stage.Verdict != "" {
		return ""
	}
	return fmt.Sprintf("stage %q: mission %s ended without a result for round %d; its results file may be missing",
		stage.Name, c.MissionID, c.CurrentRound)
}

// RunMissionIDs returns the missions of run that the store at repoRoot holds
// or that the run's record names, sorted. unread are the contracts that could
// not be read, which may be missions of the run too.
func RunMissionIDs(repoRoot, run string) (ids, unread []string, err error) {
	dirs, err := os.ReadDir(RepoStatePath(repoRoot, "missions"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, nil, fmt.Errorf("run %q: listing missions: %w", run, err)
	}
	found := map[string]bool{}
	for _, d := range dirs {
		if !d.IsDir() || !missionIDPattern.MatchString(d.Name()) {
			continue
		}
		var c Contract
		data, err := os.ReadFile(RepoStatePath(repoRoot, "missions", d.Name(), "contract.yaml"))
		if err == nil {
			err = yaml.Unmarshal(data, &c)
		}
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			unread = append(unread, d.Name())
		case c.Pipeline == run:
			found[d.Name()] = true
		}
	}
	record, err := PublicationRun(repoRoot, run)
	if errors.Is(err, fs.ErrNotExist) {
		return slices.Sorted(maps.Keys(found)), unread, nil
	}
	if err != nil {
		return nil, nil, err
	}
	r, err := DecodeRun(run, record.Data)
	if err != nil {
		return nil, nil, err
	}
	for _, stage := range r.Stages {
		for _, id := range stage.Missions {
			found[id] = true
		}
	}
	return slices.Sorted(maps.Keys(found)), unread, nil
}

// RunMissions returns the missions of run that this store holds, split into
// those that have ended and those still open: the stages' own, replacements and
// missions dispatched into the run. A run with no mission is an error, and so
// is one with a mission file that cannot be read.
func (s *Store) RunMissions(run string) (ended, open []string, err error) {
	if !PipelineIDValid(run) {
		return nil, nil, fmt.Errorf("run id %q: must match ^[a-z0-9][a-z0-9-]*$ (max 128 chars)", run)
	}
	scan, err := s.scanMissions()
	if err != nil {
		return nil, nil, fmt.Errorf("run %q: %w", run, err)
	}
	if unread := s.unreadSince(run, scan.unread); len(unread) > 0 {
		return nil, nil, fmt.Errorf("run %q: these mission files cannot be read and may be its missions: %s",
			run, strings.Join(unread, ", "))
	}
	for _, id := range scan.ids {
		switch c := scan.contracts[id]; {
		case c.Pipeline != run:
		case c.Status == StatusOpen:
			open = append(open, id)
		default:
			ended = append(ended, id)
		}
	}
	if len(ended) == 0 && len(open) == 0 {
		return nil, nil, fmt.Errorf("no run %q: no mission here belongs to it", run)
	}
	return ended, open, nil
}

// unreadSince drops from unread the missions created before the run's first:
// none of them can be its own. Mission IDs sort in the order they were made.
// Without a record to say which is first, all are kept.
func (s *Store) unreadSince(run string, unread []string) []string {
	if len(unread) == 0 {
		return nil
	}
	r, err := s.LoadRun(run)
	if err != nil {
		return unread
	}
	first := ""
	for _, stage := range r.Stages {
		for _, id := range stage.Missions {
			if first == "" || id < first {
				first = id
			}
		}
	}
	var since []string
	for _, id := range unread {
		if id >= first {
			since = append(since, id)
		}
	}
	return since
}
