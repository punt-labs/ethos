package mission

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/punt-labs/ethos/v4/internal/gitenv"
)

// A git stage moves work through the repository: open a branch, open a pull
// request, merge it. Closing one with a pass checks what git and the hosting
// service say before it believes the result.

// gitStageType is the archetype of a git stage.
const gitStageType = "git"

// stageCheck is what a passed check found: what to write on the run record and
// what the close has to say.
type stageCheck struct {
	run    string
	branch string // "" leaves the record's branch
	pr     int    // 0 leaves the record's pull request
	notes  []string
}

// gitStage returns c's run record and the name of the stage c stands in, or a
// nil record when c's close is not checked: another type, no run record, or a
// mission that belongs to no checked stage.
func (s *Store) gitStage(c *Contract) (*Run, string, error) {
	if c.Type != gitStageType || !PipelineIDValid(c.Pipeline) {
		return nil, "", nil
	}
	path := filepath.Join(s.runsDir(), c.Pipeline+".yaml")
	switch _, err := os.Lstat(path); {
	case errors.Is(err, fs.ErrNotExist):
		return nil, "", nil
	case err != nil:
		return nil, "", fmt.Errorf("reading the record of run %q: %w", c.Pipeline, err)
	}
	r, err := s.LoadRun(c.Pipeline)
	if err != nil {
		return nil, "", err
	}
	// A replacement stands in the stage of the mission it replaces.
	seen := map[string]bool{}
	for m := c; !seen[m.MissionID]; {
		seen[m.MissionID] = true
		for _, stage := range r.Stages {
			for _, id := range stage.Missions {
				if id == m.MissionID {
					return r, checkedStage(stage.Name), nil
				}
			}
		}
		if m.Replaces == "" {
			break
		}
		replaced, err := s.Load(m.Replaces)
		if errors.Is(err, fs.ErrNotExist) {
			break
		}
		if err != nil {
			return nil, "", fmt.Errorf("finding the stage of mission %s: %w", c.MissionID, err)
		}
		m = replaced
	}
	return nil, "", nil
}

// checkedStage returns name when a stage of that name is checked, else "".
func checkedStage(name string) string {
	if name == "open" || name == "pr" {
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
	r, stage, err := s.gitStage(c)
	if err != nil || r == nil || stage == "" {
		return nil, err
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
	check := &stageCheck{run: r.ID}
	switch stage {
	case "open":
		err = s.checkOpenStage(check)
	case "pr":
		err = s.checkPRStage(r, check)
	}
	if err != nil {
		return nil, fmt.Errorf("stage %q of run %q: %w; then close again: ethos mission close %s", stage, r.ID, err, id)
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
	switch def := s.defaultBranchName(); def {
	case "":
		check.notes = append(check.notes, "cannot tell which branch is the default one, so "+branch+" is accepted")
	case branch:
		return fmt.Errorf("this checkout is on %s, the default branch; create one with: git switch -c <branch> "+
			"(if another worktree has the branch, close from there)", def)
	}
	check.branch = branch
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
	prs, err := h.pullRequests(branch)
	if err != nil {
		check.notes = append(check.notes, h.name+" could not answer, so the pull request is not checked: "+err.Error())
		return nil
	}
	pr := choosePullRequest(prs, r.PullRequest)
	if pr == nil {
		return fmt.Errorf("no pull request is open or merged for branch %s; push it with: git push -u origin %s, "+
			"then run: %s", branch, branch, h.createCommand(branch))
	}
	check.pr = pr.number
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
	out, err := gitenv.Output(s.checkoutRoot, "git", "symbolic-ref", "--quiet", "refs/remotes/origin/HEAD")
	if err == nil {
		return strings.TrimPrefix(strings.TrimSpace(string(out)), "refs/remotes/origin/")
	}
	ref, _ := s.defaultBranch()
	ref = strings.TrimPrefix(ref, "refs/remotes/origin/")
	return strings.TrimPrefix(ref, "refs/heads/")
}

// recordStage writes what check found on its run record, under a lock of the
// run's own: two stages of a run can close at once.
func (s *Store) recordStage(check *stageCheck, out *MutationOutcome) error {
	for _, note := range check.notes {
		out.warn(note)
	}
	if check.branch == "" && check.pr == 0 {
		return nil
	}
	createLock, err := s.checkedCreateLockPath()
	if err != nil {
		return err
	}
	lock := filepath.Join(filepath.Dir(createLock), "run-"+check.run+".lock")
	return s.withStateFileLock(lock, s.twoTreeStorage, func() error {
		r, err := s.LoadRun(check.run)
		if err != nil {
			return err
		}
		was := r.Branch
		if check.branch != "" {
			r.Branch = check.branch
			if _, _, _, err := s.encodeRun(r); err != nil {
				out.warn("the branch name is left out of the run record: " + err.Error())
				r.Branch = was
			}
		}
		if r.Branch == was && (check.pr == 0 || check.pr == r.PullRequest) {
			return nil
		}
		if check.pr != 0 {
			r.PullRequest = check.pr
		}
		return s.writeRun(r)
	})
}
