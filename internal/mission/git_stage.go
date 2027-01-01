package mission

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/punt-labs/ethos/v4/internal/gitenv"
)

// A git stage moves work through the repository: open a branch, open a pull
// request, merge it. Closing one with a pass checks what git and the hosting
// service say before it believes the result.

// gitStageType is the archetype of a git stage.
const gitStageType = "git"

// commitVerifier verifies the provenance manifests that commit sha of the
// repository at root names. internal/provenance, which imports this package,
// sets it.
var commitVerifier func(ctx context.Context, root, sha string, merged bool) error

// keptVerifier checks that commit landing still holds what the manifests of
// commit sha list. It is set beside commitVerifier.
var keptVerifier func(ctx context.Context, root, sha, landing string) error

// SetKeptVerifier sets how the land stage checks the commit that brought a
// verified commit to the default branch.
func SetKeptVerifier(verify func(ctx context.Context, root, sha, landing string) error) {
	keptVerifier = verify
}

// SetCommitVerifier sets how the land stage verifies a merge commit.
func SetCommitVerifier(verify func(ctx context.Context, root, sha string, merged bool) error) {
	commitVerifier = verify
}

// stageCheck is what a passed check found: what to write on the run record and
// what the close has to say.
type stageCheck struct {
	run    string
	branch string // "" leaves the record's branch
	pr     int    // 0 leaves the record's pull request
	notes  []string
}

// gitStage returns c's run record and the name of the stage c stands in, or a
// nil record when c's close is not checked. A replacement stands in the stage
// of the mission it replaces, and that mission's type says whether the stage is
// checked. With that mission's files missing, the type of the nearest one that
// loads says so. notes says what could not be told.
func (s *Store) gitStage(c *Contract) (r *Run, stage string, notes []string, err error) {
	if !PipelineIDValid(c.Pipeline) {
		return nil, "", nil, nil
	}
	path := filepath.Join(s.runsDir(), c.Pipeline+".yaml")
	switch _, err := os.Lstat(path); {
	case errors.Is(err, fs.ErrNotExist):
		if c.Type == gitStageType {
			notes = []string{fmt.Sprintf("run %q has no record here, so no git stage is checked", c.Pipeline)}
		}
		return nil, "", notes, nil
	case err != nil:
		return nil, "", nil, fmt.Errorf("reading the record of run %q: %w", c.Pipeline, err)
	}
	chain, missing, err := s.replacedChain(c)
	if err != nil {
		return nil, "", nil, err
	}
	r, err = s.LoadRun(c.Pipeline)
	if err != nil {
		// Only a mission of a stage needs the record. The IDs are still
		// readable as text in a record that does not decode.
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return nil, "", nil, errors.Join(err, readErr)
		}
		for _, m := range chain {
			if m.Type == gitStageType && bytes.Contains(data, []byte(m.MissionID)) {
				return nil, "", nil, err
			}
		}
		if c.Type == gitStageType && missing != "" && bytes.Contains(data, []byte(missing)) {
			return nil, "", nil, err
		}
		if c.Type == gitStageType {
			notes = []string{fmt.Sprintf("the record of run %q cannot be decoded; it does not name this mission, "+
				"so no git stage is checked: %v", c.Pipeline, err)}
		}
		return nil, "", notes, nil
	}
	for _, m := range chain {
		if name, ok := r.stageOf(m.MissionID); ok {
			if m.Type != gitStageType {
				return nil, "", nil, nil
			}
			return r, checkedStage(name), nil, nil
		}
	}
	if missing == "" {
		return nil, "", nil, nil
	}
	gone := "mission " + missing + ", which this one replaces, has no files here"
	name, ok := r.stageOf(missing)
	switch kind := chain[len(chain)-1].Type; {
	case ok && checkedStage(name) == "":
		return nil, "", nil, nil
	case ok && kind == gitStageType:
		return r, name, []string{gone + ", so stage " + name + " is checked by this mission's type"}, nil
	default:
		return nil, "", []string{gone + ", so no git stage is checked"}, nil
	}
}

// stageOf returns the name of the stage of r that lists mission id, or has
// reserved it: a stopped call of next leaves the ID only in creating.
func (r *Run) stageOf(id string) (string, bool) {
	for _, st := range r.Stages {
		if slices.Contains(st.Missions, id) || id != "" && st.Creating == id {
			return st.Name, true
		}
	}
	return "", false
}

// replacedChain returns c and the missions it replaces, the nearest first, and
// the ID of the first one that has no files here.
func (s *Store) replacedChain(c *Contract) (chain []*Contract, missing string, err error) {
	chain = []*Contract{c}
	seen := map[string]bool{c.MissionID: true}
	for m := c; m.Replaces != "" && !seen[m.Replaces]; {
		seen[m.Replaces] = true
		replaced, err := s.Load(m.Replaces)
		if errors.Is(err, fs.ErrNotExist) {
			return chain, m.Replaces, nil
		}
		if err != nil {
			return nil, "", fmt.Errorf("finding the stage of mission %s: %w", c.MissionID, err)
		}
		m = replaced
		chain = append(chain, m)
	}
	return chain, "", nil
}

// checkedStage returns name when a stage of that name is checked, else "".
func checkedStage(name string) string {
	switch name {
	case "open", "pr", "land":
		return name
	}
	return ""
}

// checkGitStage runs the check closing mission id with status needs. It runs
// before the mission is locked, since a check may ask a remote service. It
// returns nil when there is nothing to check, and leaves a mission the close
// will refuse anyway to that refusal.
func (s *Store) checkGitStage(id, status string) (*stageCheck, error) {
	if status != StatusClosed {
		return nil, nil
	}
	c, err := s.Load(id)
	if err != nil || c.Status != StatusOpen {
		return nil, nil
	}
	r, stage, notes, err := s.gitStage(c)
	switch {
	case err != nil:
		return nil, err
	case r == nil && notes != nil:
		return &stageCheck{notes: notes}, nil
	case r == nil || stage == "":
		return nil, nil
	}
	results, err := s.LoadResults(id)
	if err != nil {
		return nil, err
	}
	passed := false
	for _, res := range results {
		passed = passed || res.Round == c.CurrentRound && res.Verdict == VerdictPass
	}
	if !passed {
		return nil, nil
	}
	check := &stageCheck{run: r.ID, notes: notes}
	switch stage {
	case "open":
		err = s.checkOpenStage(check)
	case "pr":
		err = s.checkPRStage(r, check)
	case "land":
		err = s.checkLandStage(r, check)
	}
	var final finalRefusal
	switch {
	case errors.As(err, &final):
		return check, fmt.Errorf("stage %q of run %q: %w", stage, r.ID, err)
	case err != nil:
		return check, fmt.Errorf("stage %q of run %q: %w; then close again: ethos mission close %s", stage, r.ID, err, id)
	}
	return check, nil
}

// checkOpenStage wants a branch other than the default one checked out, and
// records it.
func (s *Store) checkOpenStage(check *stageCheck) error {
	if s.checkoutRoot == "" {
		check.notes = append(check.notes, "not in a git repository, so the branch is not checked")
		return nil
	}
	branch, err := s.checkoutBranch()
	if err != nil {
		return fmt.Errorf("reading the branch: %w", gitFailure(err))
	}
	if branch == "" {
		return errors.New("no branch is checked out; create one with: git switch -c <branch>")
	}
	def, problems := s.namedDefaultBranch()
	for _, p := range problems {
		check.notes = append(check.notes, "reading the default branch: "+p)
	}
	switch def {
	case "":
		check.notes = append(check.notes, "cannot tell which branch is the default one, so "+branch+" is accepted")
	case branch:
		return fmt.Errorf("this checkout is on %s, the default branch; create one with: git switch -c <branch> "+
			"(if another worktree has the branch, close from there)", def)
	}
	check.branch = branch
	check.notes = append(check.notes, "recorded branch "+branch+", checked out in "+s.checkoutRoot)
	return nil
}

// checkPRStage wants a pull request for the run's branch and records its
// number. With no hosting service to ask, the leader's evidence stands.
func (s *Store) checkPRStage(r *Run, check *stageCheck) error {
	h, why, err := s.repositoryHost()
	if err != nil {
		return err
	}
	if h == nil {
		check.notes = append(check.notes, why+", so the pull request is not checked")
		return nil
	}
	branch, err := s.runBranch(r)
	if err != nil {
		return err
	}
	check.branch = branch
	def := s.defaultBranchName()
	current, err := s.checkoutBranch()
	if err != nil {
		return fmt.Errorf("reading the branch: %w", gitFailure(err))
	}
	other := ""
	if current != branch && current != def {
		other = current
	}
	pr, err := h.pullRequest(branch, r)
	// The work may have left the branch the run records: the one checked out
	// is taken when it has the pull request and the recorded one has none.
	if err == nil && pr == nil && other != "" {
		if pr, err = h.pullRequest(other, r); pr != nil {
			check.notes = append(check.notes, fmt.Sprintf("branch %s has no pull request; "+
				"took and recorded %s, which is checked out", branch, other))
			branch, other = other, ""
			check.branch = branch
		}
	}
	switch {
	case err != nil:
		check.notes = append(check.notes, h.name+" could not answer, so the pull request is not checked: "+err.Error())
	case pr != nil:
		check.pr = pr.number
		check.notes = append(check.notes, fmt.Sprintf("recorded pull request #%d of branch %s", pr.number, branch))
	}
	// A branch with its own pull request is kept: name the one checked out too.
	if other != "" {
		check.notes = append(check.notes, "this checkout is on "+other)
	}
	if err == nil && pr == nil {
		return fmt.Errorf("no pull request is open or merged for branch %s; push it with: git push -u origin %s, "+
			"then run: %s", branch, branch, h.createCommand(branch))
	}
	return nil
}

// checkLandStage wants a commit of the default branch that brought a mission
// of the run, with a verified provenance manifest, and no recorded pull request
// still open. A repository whose default branch holds no manifest does not
// publish, and only the hosting service is asked for its merge. The land
// stage's own record cannot be in the commit and is not asked for.
func (s *Store) checkLandStage(r *Run, check *stageCheck) error {
	if s.checkoutRoot == "" {
		check.notes = append(check.notes, "not in a git repository, so the merge is not checked")
		return nil
	}
	ref, problems := s.defaultBranch()
	if ref == "" {
		check.notes = append(check.notes, "the merge is not checked: "+strings.Join(problems, "; "))
		return nil
	}
	for _, p := range problems {
		check.notes = append(check.notes, "reading the default branch: "+p)
	}
	name := strings.TrimPrefix(strings.TrimPrefix(ref, "refs/remotes/"), "refs/heads/")
	if name == "origin/HEAD" {
		name = "origin/" + s.defaultBranchName()
	}
	publishes, err := s.publishes(ref)
	if err != nil {
		return err
	}
	// Without manifests the history cannot say which run a commit belongs to,
	// so only the hosting service is asked.
	sha, landing := "", ""
	if publishes {
		if sha, landing, err = s.landedCommit(r, ref, check); err != nil {
			return err
		}
	} else {
		check.notes = append(check.notes, name+" holds no provenance manifest, so provenance is not checked")
	}
	// The history may hold an earlier merge of the run, so a recorded pull
	// request is asked about even when a commit was found.
	var h *host
	var pr *pullRequest
	var why string
	if sha == "" || r.PullRequest != 0 {
		if h, pr, why, err = s.runPullRequest(r); err != nil {
			return err
		}
		unchecked := "the pull request"
		switch {
		case r.PullRequest != 0:
			unchecked = fmt.Sprintf("pull request #%d", r.PullRequest)
		case !publishes:
			unchecked = "the merge"
		}
		switch {
		case why != "":
			check.notes = append(check.notes, why+", so "+unchecked+" is not checked")
		case r.PullRequest != 0 && (pr == nil || pr.number != r.PullRequest):
			check.notes = append(check.notes, unchecked+" is not among the open or merged ones of branch "+
				r.Branch+", so it is not checked")
		}
		if pr != nil && pr.state != prMerged {
			return h.notMerged(pr.number)
		}
		// Work merged into another branch can reach the default one later, so
		// the base counts only while the history does not hold the run's work.
		if pr != nil && sha == "" {
			// A merge already on the default branch without a manifest of the
			// run is final: merging it again is not possible.
			if publishes && s.onBranch(pr.mergeCommit, ref) {
				return finalRefusal{fmt.Errorf("pull request #%d is merged and its merge commit %s is on %s, but it "+
					"names no manifest of this run (a merged commit cannot gain one; to end the stage without it, "+
					"close with --status escalated)", pr.number, pr.mergeCommit, name)}
			}
			if err := s.mergedIntoDefault(r, pr, publishes, check); err != nil {
				return err
			}
		}
	}
	if sha == "" {
		switch {
		case !publishes && why == "" && pr == nil:
			return fmt.Errorf("no pull request for branch %s is merged; merge the run's work", r.Branch)
		case !publishes:
			return nil
		}
		fetch := ""
		if strings.HasPrefix(ref, "refs/remotes/") {
			fetch = ", then run: git fetch origin"
		}
		return s.unlessShallow(check, fmt.Errorf("no commit on %s brought a mission of this run; "+
			"merge the run's pull request%s", name, fetch))
	}
	if !publishes {
		return nil
	}
	// With no pull request to go by, one commit of the run is enough, so say
	// which passed work it left behind.
	if pr == nil {
		left, err := s.notOnBranch(r, ref, check)
		if err != nil {
			check.notes = append(check.notes, "which passed missions are not on "+name+" is not checked: "+err.Error())
		}
		if len(left) > 0 {
			check.notes = append(check.notes, "these missions of the run passed and are not on "+name+": "+
				strings.Join(left, ", "))
		}
	}
	if commitVerifier == nil || keptVerifier == nil {
		return errors.New("this build cannot verify provenance manifests")
	}
	if err := commitVerifier(context.Background(), s.checkoutRoot, sha, landing != sha); err != nil {
		return finalRefusal{fmt.Errorf("the merge commit %s carries no verified provenance manifest: %w; see: "+
			"ethos provenance verify %s (a merged commit cannot gain one; to end the stage without it, "+
			"close with --status escalated)", sha, err, sha)}
	}
	// A merge can drop or change what the merged commit published. Later
	// commits may change records properly, so only the landing one is read.
	if landing != sha {
		if err := keptVerifier(context.Background(), s.checkoutRoot, sha, landing); err != nil {
			return finalRefusal{fmt.Errorf("commit %s on %s does not keep what its merged commit %s published: %w "+
				"(a merged commit cannot change; to end the stage without it, close with --status escalated)",
				landing, name, sha, err)}
		}
	}
	return nil
}

var commitID = regexp.MustCompile(`^[0-9a-f]{40,64}$`)

// onBranch reports whether commit sha is here and part of ref.
func (s *Store) onBranch(sha, ref string) bool {
	if !commitID.MatchString(sha) {
		return false
	}
	_, err := gitenv.Output(s.checkoutRoot, "git", "merge-base", "--is-ancestor", sha, ref)
	return err == nil
}

// mergedIntoDefault refuses the merged pull request pr when it went into a
// branch other than the default one. Where nothing is published, the recorded
// one stays the run's answer, so closing again cannot lift its refusal.
func (s *Store) mergedIntoDefault(r *Run, pr *pullRequest, publishes bool, check *stageCheck) error {
	def := s.defaultBranchName()
	switch {
	case pr.base == "":
		check.notes = append(check.notes, fmt.Sprintf("pull request #%d names no base branch, "+
			"so it is not checked", pr.number))
		return nil
	case def == "" || pr.base == def:
		return nil
	}
	elsewhere := fmt.Sprintf("pull request #%d merged into %s, not the default branch %s", pr.number, pr.base, def)
	if !publishes && pr.number == r.PullRequest {
		return finalRefusal{fmt.Errorf("%s (to end the stage, close with --status escalated)", elsewhere)}
	}
	return fmt.Errorf("%s; merge the work into %s", elsewhere, def)
}

// finalRefusal is a refusal that closing again cannot lift.
type finalRefusal struct{ error }

func (f finalRefusal) Unwrap() error { return f.error }

// publishes reports whether ref holds any provenance manifest.
func (s *Store) publishes(ref string) (bool, error) {
	out, err := gitenv.Output(s.checkoutRoot, "git", "ls-tree", "--name-only", ref, "--",
		EthosRepoStateRoot+"/provenance/")
	if err != nil {
		return false, fmt.Errorf("looking for provenance manifests on %s: %w", ref, gitFailure(err))
	}
	return len(out) > 0, nil
}

// runPullRequest asks the hosting service for the pull request of the run's
// branch. why says why it cannot answer.
func (s *Store) runPullRequest(r *Run) (h *host, pr *pullRequest, why string, err error) {
	h, why, err = s.repositoryHost()
	if err != nil || h == nil {
		return nil, nil, why, err
	}
	if r.Branch == "" || r.Branch == s.defaultBranchName() {
		return nil, nil, "the run has no branch of its own recorded", nil
	}
	pr, err = h.pullRequest(r.Branch, r)
	if err != nil {
		return nil, nil, h.name + " could not answer: " + err.Error(), nil
	}
	return h, pr, "", nil
}

// pullRequest is the run's pull request from branch, or nil when there is none.
func (h *host) pullRequest(branch string, r *Run) (*pullRequest, error) {
	since, err := time.Parse(time.RFC3339, r.CreatedAt)
	if err != nil {
		return nil, fmt.Errorf("reading when run %q started: %w", r.ID, err)
	}
	prs, err := h.pullRequests(branch, since)
	if err != nil {
		return nil, err
	}
	return choosePullRequest(prs, r.PullRequest), nil
}

// notMerged refuses an unmerged pull request.
func (h *host) notMerged(number int) error {
	return fmt.Errorf("pull request #%d is not merged; write the body with: ethos provenance message HEAD, "+
		"then merge with: %s", number, h.mergeCommand(number))
}

// landedCommit looks through ref since the run started for the newest commit
// that names a manifest listing a mission of the run, which may be a commit a
// merge brought in. It returns that commit and the one on ref that brought it,
// which are the same unless a merge did. Mission IDs come from a counter on each machine, so a
// listed mission is the run's only when its contract at that commit names the
// run. With no such commit, it returns the newest whose Mission line names one,
// unless a contract there says otherwise: that commit cannot pass, having no
// manifest. "" when there is neither.
func (s *Store) landedCommit(r *Run, ref string, check *stageCheck) (work, landing string, err error) {
	ended, open, err := s.RunMissions(r.ID)
	if err != nil {
		return "", "", err
	}
	ids := append(ended, open...)
	for _, stage := range r.Stages {
		ids = append(ids, stage.Missions...)
	}
	commits, err := s.history("--first-parent", "--since-as-filter="+r.CreatedAt, ref)
	if err != nil {
		return "", "", err
	}
	report := func(p string) {
		if !slices.Contains(check.notes, p) {
			check.notes = append(check.notes, p)
		}
	}
	claimed := ""
	for _, c := range commits {
		for _, m := range append([]historyCommit{c}, s.mergedBy(c, report)...) {
			for _, id := range s.manifestMissions(m, report) {
				if run, ok := s.pipelineAt(m.sha, id); ok && run == r.ID {
					return m.sha, c.sha, nil
				}
			}
		}
		if claimed == "" && slices.ContainsFunc(s.carried(c, report), func(id string) bool {
			run, ok := s.pipelineAt(c.sha, id)
			return slices.Contains(ids, id) && (!ok || run == r.ID)
		}) {
			claimed = c.sha
		}
	}
	return claimed, claimed, nil
}

// notOnBranch returns the missions of the run that passed before its pr stage
// and that no manifest on ref lists for the run.
func (s *Store) notOnBranch(r *Run, ref string, check *stageCheck) ([]string, error) {
	ended, _, err := s.RunMissions(r.ID)
	if err != nil {
		return nil, err
	}
	var want []string
	for _, id := range ended {
		if stage, ok := r.stageOf(id); ok && (stage == "pr" || stage == "land") {
			continue
		}
		c, err := s.Load(id)
		if err != nil {
			return nil, fmt.Errorf("loading mission %s: %w", id, err)
		}
		why, err := s.unpassedState(c)
		if err != nil {
			return nil, fmt.Errorf("loading mission %s: %w", id, err)
		}
		if why == "" {
			want = append(want, id)
		}
	}
	commits, err := s.history("--first-parent", "--since-as-filter="+r.CreatedAt, ref)
	if err != nil {
		return nil, err
	}
	report := func(p string) {
		if !slices.Contains(check.notes, p) {
			check.notes = append(check.notes, p)
		}
	}
	for _, c := range commits {
		for _, m := range append([]historyCommit{c}, s.mergedBy(c, report)...) {
			for _, id := range s.manifestMissions(m, report) {
				if run, ok := s.pipelineAt(m.sha, id); ok && run == r.ID {
					want = slices.DeleteFunc(want, func(w string) bool { return w == id })
				}
			}
		}
	}
	return want, nil
}

// unlessShallow returns refusal, or notes it in a shallow repository, whose
// history cannot answer.
func (s *Store) unlessShallow(check *stageCheck, refusal error) error {
	out, err := gitenv.Output(s.checkoutRoot, "git", "rev-parse", "--is-shallow-repository")
	if err != nil {
		return fmt.Errorf("%w (and git cannot say whether the repository is shallow: %v)", refusal, gitFailure(err))
	}
	if strings.TrimSpace(string(out)) != "true" {
		return refusal
	}
	check.notes = append(check.notes, "this repository is shallow, so the merge is not checked: "+refusal.Error())
	return nil
}

// runBranch is the branch the run's work is on: the recorded one, else the one
// checked out. The default branch is neither.
func (s *Store) runBranch(r *Run) (string, error) {
	def := s.defaultBranchName()
	if r.Branch != "" && r.Branch != def {
		return r.Branch, nil
	}
	branch, err := s.checkoutBranch()
	if err != nil {
		return "", fmt.Errorf("reading the branch: %w", gitFailure(err))
	}
	if branch == "" || branch == def {
		return "", errors.New("the run has no branch recorded; check its branch out with: git switch <branch>")
	}
	return branch, nil
}

// defaultBranchName is the short name of the default branch, or "".
func (s *Store) defaultBranchName() string {
	name, _ := s.namedDefaultBranch()
	return name
}

// namedDefaultBranch is defaultBranchName with what could not be read on the
// way. origin/HEAD counts only while the branch it names exists.
func (s *Store) namedDefaultBranch() (string, []string) {
	ref, problems := s.defaultBranch()
	if ref == "refs/remotes/origin/HEAD" {
		out, err := gitenv.Output(s.checkoutRoot, "git", "symbolic-ref", "--quiet", ref)
		if err != nil {
			return "", append(problems, "git cannot read "+ref+": "+gitFailure(err).Error())
		}
		ref = strings.TrimSpace(string(out))
	}
	ref = strings.TrimPrefix(ref, "refs/remotes/origin/")
	return strings.TrimPrefix(ref, "refs/heads/"), problems
}

// recordStage writes what check found on its run record, under a lock of the
// run's own: two stages of a run can close at once. undo takes the write back,
// for a close that fails after it.
func (s *Store) recordStage(check *stageCheck, out *MutationOutcome) (undo func() error, err error) {
	undo = func() error { return nil }
	if check.branch == "" && check.pr == 0 {
		return undo, nil
	}
	err = s.withRunLock(check.run, func() error {
		r, err := s.LoadRun(check.run)
		if err != nil {
			return err
		}
		was, wasPR := r.Branch, r.PullRequest
		if check.branch != "" {
			r.Branch = check.branch
			if _, _, _, err := s.encodeRun(r); err != nil {
				out.warn("the branch name is left out of the run record: " + err.Error())
				r.Branch = was
			}
		}
		if check.pr != 0 {
			r.PullRequest = check.pr
		}
		branch, pr := r.Branch, r.PullRequest
		if branch == was && pr == wasPR {
			return nil
		}
		r.Revision++
		if err := s.writeRun(r); err != nil {
			return err
		}
		undo = func() error { return s.restoreRun(check.run, branch, was, pr, wasPR) }
		return nil
	})
	return undo, err
}

// restoreRun puts back the branch and pull request of run id that recordStage
// replaced, each only while it still holds what was written.
func (s *Store) restoreRun(id, branch, was string, pr, wasPR int) error {
	err := s.withRunLock(id, func() error {
		r, err := s.LoadRun(id)
		if err != nil {
			return err
		}
		if r.Branch == branch {
			r.Branch = was
		}
		if r.PullRequest == pr {
			r.PullRequest = wasPR
		}
		r.Revision--
		return s.writeRun(r)
	})
	if err != nil {
		return fmt.Errorf("the record of run %q keeps what this close wrote: %w", id, err)
	}
	return nil
}

// withRunLock runs fn under the lock of run id's record.
func (s *Store) withRunLock(id string, fn func() error) error {
	return s.withRunFileLock("pipeline-run", "", id, fn)
}

// withRunFileLock runs fn under one of run id's locks. domain names it in
// two-tree storage, and suffix in the single tree.
func (s *Store) withRunFileLock(domain, suffix, id string, fn func() error) error {
	lock := filepath.Join(s.runsDir(), "."+filepath.Base(id)+suffix+".lock")
	if s.twoTreeStorage {
		var err error
		if lock, err = s.policy.LockPath(domain, id); err != nil {
			return err
		}
	}
	return s.withStateFileLock(lock, s.twoTreeStorage, fn)
}

// The hosting service is asked through the CLI the repository already uses: gh
// for a GitHub origin, glab for another remote host.

// hostTimeout bounds each call of the hosting CLI.
var hostTimeout atomic.Int64

func init() { hostTimeout.Store(int64(15 * time.Second)) }

// SetHostTimeout sets the bound on a hosting CLI call and returns the previous
// one, for a test that must not wait for a CLI that hangs.
func SetHostTimeout(d time.Duration) time.Duration {
	return time.Duration(hostTimeout.Swap(int64(d)))
}

// A pull request's state, whichever service holds it.
const (
	prOpen   = "open"
	prMerged = "merged"
	prClosed = "closed" // without merging
)

type pullRequest struct {
	number int
	state  string
	base   string // the branch it merges into, "" when the answer has none

	mergeCommit string // the commit the merge made, "" when the answer has none
}

// host is the hosting CLI of the repository. project is the path of the origin
// remote, such as "owner/repo".
type host struct{ name, path, dir, project string }

// repositoryHost returns the CLI for the origin remote. With none to ask, why
// says so.
func (s *Store) repositoryHost() (h *host, why string, err error) {
	if s.checkoutRoot == "" {
		return nil, "not in a git repository", nil
	}
	out, err := gitenv.Output(s.checkoutRoot, "git", "remote", "get-url", "origin")
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 2 {
		return nil, "there is no origin remote", nil
	}
	if err != nil {
		return nil, "", fmt.Errorf("reading the origin remote: %w", gitFailure(err))
	}
	remote := strings.TrimSpace(string(out))
	name := hostCLIName(remote)
	if name == "" {
		return nil, "the origin remote is not on a hosting service", nil
	}
	path, err := exec.LookPath(name)
	if err != nil {
		return nil, whyNoCLI(name, err), nil
	}
	_, project := splitRemote(remote)
	return &host{name: name, path: path, dir: s.checkoutRoot, project: project}, "", nil
}

// whyNoCLI says why the CLI name cannot be used, after LookPath failed with
// err: one that is on PATH and cannot run is installed.
func whyNoCLI(name string, err error) string {
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		path := filepath.Join(dir, name)
		if info, statErr := os.Stat(path); statErr == nil && !info.IsDir() {
			return name + " at " + path + " cannot be run"
		}
	}
	if !errors.Is(err, exec.ErrNotFound) {
		return name + " cannot be run: " + err.Error()
	}
	return name + " is not installed"
}

// hostCLIName is the CLI for a remote URL: "" for a path on this machine, gh
// for GitHub, else glab.
func hostCLIName(remote string) string {
	hostname, path := splitRemote(remote)
	switch {
	case hostname == "":
		return ""
	case strings.Contains(hostname, "github"), strings.HasPrefix(path, "github/"):
		return "gh"
	}
	return "glab"
}

// splitRemote returns the host and the project path of a remote URL, both ""
// for a path on this machine.
func splitRemote(remote string) (hostname, path string) {
	if u, err := url.Parse(remote); err == nil && strings.Contains(remote, "://") {
		hostname, path = u.Hostname(), u.Path
	} else if at, rest, ok := strings.Cut(remote, ":"); ok && !strings.ContainsAny(at, `/\`) && len(at) > 1 {
		hostname, path = at[strings.LastIndex(at, "@")+1:], rest
	}
	return hostname, strings.TrimSuffix(strings.Trim(path, "/"), ".git")
}

// pullRequests returns the pull requests from branch that are not a stranger's
// and not already merged at since. A branch of the same name in someone else's
// fork is not the run's, and a pull request merged before the run started is an
// earlier one.
func (h *host) pullRequests(branch string, since time.Time) ([]pullRequest, error) {
	args := []string{"pr", "list", "--head", branch, "--state", "all", "--json",
		"number,state,mergedAt,isCrossRepository,headRepositoryOwner,baseRefName,mergeCommit"}
	if h.name == "glab" {
		args = []string{"mr", "list", "--source-branch", branch, "--all", "--output", "json"}
	}
	limit := time.Duration(hostTimeout.Load())
	out, err := gitenv.Run(gitenv.Spec{
		Git: h.path, Dir: h.dir, Args: args,
		Env:   append(os.Environ(), "GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1", "NO_PROMPT=1", "NO_COLOR=1"),
		Limit: limit,
	})
	if errors.Is(err, gitenv.ErrTimeout) {
		return nil, fmt.Errorf("%s did not answer within %v", h.name, limit)
	}
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && len(exit.Stderr) > 0 {
			said, _, _ := strings.Cut(strings.TrimSpace(string(exit.Stderr)), "\n")
			return nil, fmt.Errorf("%s: %s: %w", h.name, said, err)
		}
		return nil, err
	}
	return h.readPullRequests(out, since)
}

// readPullRequests reads what gh or glab listed. An answer that is not a list
// of pull requests is an error: it must not read as "none".
func (h *host) readPullRequests(out []byte, since time.Time) ([]pullRequest, error) {
	name := h.name
	var rows []struct {
		State string `json:"state"`
		// gh
		Number   int    `json:"number"`
		MergedAt string `json:"mergedAt"`
		Fork     bool   `json:"isCrossRepository"`
		Base     string `json:"baseRefName"`
		Commit   struct {
			OID string `json:"oid"`
		} `json:"mergeCommit"`
		Owner struct {
			Login string `json:"login"`
		} `json:"headRepositoryOwner"`
		// glab, which answers with the fields of GitLab's REST API
		IID           int    `json:"iid"`
		GitLabMerged  string `json:"merged_at"`
		SourceProject int    `json:"source_project_id"`
		TargetProject int    `json:"target_project_id"`
		WebURL        string `json:"web_url"`
		TargetBranch  string `json:"target_branch"`
		MergeSHA      string `json:"merge_commit_sha"`
		SquashSHA     string `json:"squash_commit_sha"`
	}
	if err := json.Unmarshal(out, &rows); err != nil {
		return nil, fmt.Errorf("reading what %s answered: %w", name, err)
	}
	if rows == nil {
		return nil, fmt.Errorf("%s answered no list", name)
	}
	prs := make([]pullRequest, 0, len(rows))
	for _, r := range rows {
		pr := pullRequest{number: max(r.Number, r.IID), base: cmp.Or(r.Base, r.TargetBranch),
			mergeCommit: cmp.Or(r.Commit.OID, r.MergeSHA, r.SquashSHA)}
		if pr.number <= 0 {
			return nil, fmt.Errorf("%s answered a pull request with no number", name)
		}
		switch strings.ToLower(r.State) {
		case "open", "opened", "locked":
			pr.state = prOpen
		case "merged":
			pr.state = prMerged
		case "closed":
			pr.state = prClosed
		default:
			return nil, fmt.Errorf("%s answered pull request #%d with the state %q", name, pr.number, r.State)
		}
		if r.Fork && !strings.EqualFold(r.Owner.Login, h.owner()) {
			continue
		}
		if r.SourceProject != r.TargetProject {
			target, err := h.isOrigin(r.WebURL)
			if err != nil {
				return nil, fmt.Errorf("%s answered pull request #%d from a fork with %w", name, pr.number, err)
			}
			if target {
				continue
			}
		}
		if pr.state == prMerged {
			merged, err := time.Parse(time.RFC3339, cmp.Or(r.MergedAt, r.GitLabMerged))
			if err != nil {
				return nil, fmt.Errorf("%s answered pull request #%d with no time it merged: %w", name, pr.number, err)
			}
			if merged.Before(since) {
				continue
			}
		}
		prs = append(prs, pr)
	}
	return prs, nil
}

// owner is the account that holds origin.
func (h *host) owner() string {
	parts := strings.Split(h.project, "/")
	if len(parts) < 2 {
		return ""
	}
	return parts[len(parts)-2]
}

// isOrigin reports whether the merge request at webURL belongs to origin's
// project. When it does not, origin is the fork the request comes from. Either
// path may carry a prefix the other lacks, as behind a gateway.
func (h *host) isOrigin(webURL string) (bool, error) {
	_, path := splitRemote(webURL)
	project, _, ok := strings.Cut(path, "/-/")
	if !ok {
		return false, fmt.Errorf("no web_url that names a project: %q", webURL)
	}
	a, b := "/"+strings.ToLower(h.project), "/"+strings.ToLower(project)
	return strings.HasSuffix(a, b) || strings.HasSuffix(b, a), nil
}

// choosePullRequest returns the pull request numbered recorded, else the newest
// that is open or merged; nil when there is none.
func choosePullRequest(prs []pullRequest, recorded int) *pullRequest {
	var newest *pullRequest
	for i := range prs {
		pr := &prs[i]
		if pr.number == recorded && pr.state != prClosed {
			return pr
		}
		if pr.state != prClosed && (newest == nil || pr.number > newest.number) {
			newest = pr
		}
	}
	return newest
}

// mergeCommand is the command that squash merges pull request number.
func (h *host) mergeCommand(number int) string {
	if h.name == "glab" {
		return fmt.Sprintf("glab mr merge %d --squash --squash-message <body>", number)
	}
	return fmt.Sprintf("gh pr merge %d --squash --body-file <body>", number)
}

// createCommand is the command that opens a pull request for branch.
func (h *host) createCommand(branch string) string {
	if h.name == "glab" {
		return "glab mr create --source-branch " + branch
	}
	return "gh pr create --head " + branch
}
