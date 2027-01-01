package mission

import (
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/punt-labs/ethos/v4/internal/gitenv"
)

// What a run's history says about its passed stages: the commit on the default
// branch that brought each stage's mission, and its pull request.

var (
	squashSubject = regexp.MustCompile(`\(#(\d+)\)$`)
	mergeSubject  = regexp.MustCompile(`^Merge pull request #(\d+) `)
)

// historyCommit is one commit of a log, with the paths it changed against its
// first parent.
type historyCommit struct {
	sha, message string
	parents      []string
	files        []string
	merged       bool // a merge brought it in
}

// recordPaths are what Ethos writes about work, under EthosRepoStateRoot. The
// rest of that tree, such as roles and teams, is source.
var recordPaths = []string{"missions/", "missions.jsonl", "provenance/", "runs/", "adrs/"}

// recordsOnly reports a commit that changes only Ethos records. It may name
// any mission, and brings none of their work.
func (c historyCommit) recordsOnly() bool {
	return len(c.files) > 0 && !slices.ContainsFunc(c.files, func(f string) bool {
		rest, ok := strings.CutPrefix(f, EthosRepoStateRoot+"/")
		return !ok || !slices.ContainsFunc(recordPaths, func(p string) bool {
			return rest == p || strings.HasSuffix(p, "/") && strings.HasPrefix(rest, p)
		})
	})
}

// --first-parent visits one commit for each landing, so what a merge brought
// is read once, by carried. --since-as-filter needs git 2.37; an older git
// refuses it, which addMerges reports.

// addMerges fills each passed stage's merge commit and pull request from the
// first-parent history of the default branch, and returns what it could not
// read. A commit carries a mission when its message, or that of a commit it
// merges, has a "Mission: <id>" line or an "Ethos-Provenance:" line naming a
// manifest that lists it. The newest such commit wins.
func (s *Store) addMerges(st *RunStatus) []string {
	want := map[string]*StageStatus{}
	for i := range st.Stages {
		// A stage that starts pipelines has no mission of its own.
		if st.Stages[i].State == RunPassed && st.Stages[i].Mission != "" {
			want[st.Stages[i].Mission] = &st.Stages[i]
		}
	}
	if len(want) == 0 || s.checkoutRoot == "" {
		return nil
	}
	const unknown = "pull request and merge commit unknown: "
	ref, problems := s.defaultBranch()
	for i := range problems {
		problems[i] = unknown + problems[i]
	}
	if ref == "" {
		return problems
	}
	commits, err := s.history("--first-parent", "--since-as-filter="+st.CreatedAt, ref)
	if err != nil {
		return append(problems, unknown+err.Error())
	}
	said := map[string]bool{}
	report := func(p string) {
		if !said[p] {
			said[p] = true
			problems = append(problems, p)
		}
	}
	for _, c := range commits {
		for _, id := range s.carried(c, report) {
			stage := want[id]
			if stage == nil {
				continue
			}
			// Another machine's run can hand out the same mission ID.
			if run, ok := s.pipelineAt(c.sha, id); ok && run != st.ID {
				continue
			}
			delete(want, id)
			stage.MergeCommit = c.sha
			subject, _, _ := strings.Cut(c.message, "\n")
			// The number the run recorded stands.
			if stage.PullRequest != 0 {
				continue
			}
			m := squashSubject.FindStringSubmatch(subject)
			if m == nil {
				m = mergeSubject.FindStringSubmatch(subject)
			}
			if m == nil {
				continue
			}
			if stage.PullRequest, err = strconv.Atoi(m[1]); err != nil {
				report(fmt.Sprintf("commit %s: pull request number: %v", c.sha, err))
			}
		}
	}
	if len(want) == 0 {
		return problems
	}
	out, err := gitenv.Output(s.checkoutRoot, "git", "rev-parse", "--is-shallow-repository")
	switch {
	case err != nil:
		report(unknown + gitFailure(err).Error())
	case strings.TrimSpace(string(out)) == "true":
		report(unknown + "for some stages: this repository is shallow, so its history is incomplete")
	}
	return problems
}

// pipelineAt returns the run the contract of mission id names at commit sha,
// and whether that commit holds a readable contract for it.
func (s *Store) pipelineAt(sha, id string) (string, bool) {
	if !missionIDPattern.MatchString(id) {
		return "", false
	}
	data, err := gitenv.Output(s.checkoutRoot, "git", "show", sha+":"+EthosRepoStateRoot+"/missions/"+id+"/contract.yaml")
	if err != nil {
		return "", false
	}
	var c struct {
		Pipeline string `yaml:"pipeline"`
	}
	if err := yaml.Unmarshal(data, &c); err != nil {
		return "", false
	}
	return c.Pipeline, true
}

// carried returns the missions c brought: those it names, and those named by
// the commits a merge brought in.
func (s *Store) carried(c historyCommit, report func(string)) []string {
	ids := s.commitMissions(c, report)
	for _, m := range s.mergedBy(c, report) {
		ids = append(ids, s.commitMissions(m, report)...)
	}
	return ids
}

// mergedBy returns the commits c merged in; none for a commit that is not a
// merge.
func (s *Store) mergedBy(c historyCommit, report func(string)) []historyCommit {
	var all []historyCommit
	for i := 1; i < len(c.parents); i++ {
		// The landing already changes more than records, so a records-only
		// commit it merged counts: it is the publication of that work.
		merged, err := s.gitLog(c.parents[0] + ".." + c.parents[i])
		if err != nil {
			report(fmt.Sprintf("commit %s: reading what it merged: %v", c.sha, err))
			continue
		}
		for _, m := range merged {
			m.merged = true
			all = append(all, m)
		}
	}
	return all
}

// history returns the commits git log selects with args, newest first, without
// those that change only Ethos records.
func (s *Store) history(args ...string) ([]historyCommit, error) {
	commits, err := s.gitLog(args...)
	return slices.DeleteFunc(commits, historyCommit.recordsOnly), err
}

// gitLog returns every commit git log lists for args.
func (s *Store) gitLog(args ...string) ([]historyCommit, error) {
	full := append([]string{"-c", "core.quotePath=false", "log", "--no-renames", "--no-show-signature", "--name-only",
		"--diff-merges=first-parent", "--format=%x01%H%x02%P%x02%B%x02"}, args...)
	out, err := gitenv.Output(s.checkoutRoot, "git", append(full, "--")...)
	if err != nil {
		return nil, gitFailure(err)
	}
	var commits []historyCommit
	for _, chunk := range strings.Split(string(out), "\x01")[1:] {
		f := strings.SplitN(chunk, "\x02", 4)
		if len(f) != 4 {
			return nil, fmt.Errorf("unreadable git log entry %.40q", chunk)
		}
		c := historyCommit{sha: f[0], parents: strings.Fields(f[1]), message: f[2], files: strings.FieldsFunc(f[3], func(r rune) bool { return r == '\n' })}
		commits = append(commits, c)
	}
	return commits, nil
}

// gitFailure adds to a git error what git said.
func gitFailure(err error) error {
	var exit *exec.ExitError
	if errors.As(err, &exit) && len(exit.Stderr) > 0 {
		return fmt.Errorf("git: %s: %w", strings.TrimSpace(string(exit.Stderr)), err)
	}
	return err
}

// defaultBranch names the branch pull requests merge into, or "" when there is
// none to read. It says which of the two it is: a repository without one of
// the usual branches, or a git that cannot read one.
func (s *Store) defaultBranch() (string, []string) {
	var problems []string
	for _, ref := range []string{"refs/remotes/origin/HEAD", "refs/remotes/origin/main",
		"refs/remotes/origin/master", "refs/heads/main", "refs/heads/master"} {
		_, err := gitenv.Output(s.checkoutRoot, "git", "rev-parse", "--verify", "--quiet", ref+"^{commit}")
		if err == nil {
			return ref, problems
		}
		// Quiet and exit 1 is git's answer for a ref that does not exist.
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 1 && len(exit.Stderr) == 0 {
			continue
		}
		problems = append(problems, fmt.Sprintf("git cannot read %s: %v", ref, gitFailure(err)))
	}
	if problems == nil {
		problems = []string{"no default branch: none of origin/HEAD, origin/main, origin/master, main or master exists"}
	}
	return "", problems
}

// commitMissions returns the missions a commit's message claims. A manifest it
// cannot read is reported, and the message's other claims still count.
func (s *Store) commitMissions(c historyCommit, report func(string)) []string {
	ids := s.manifestMissions(c, report)
	for _, line := range strings.Split(c.message, "\n") {
		if key, value, ok := strings.Cut(strings.TrimSpace(line), ": "); ok && key == "Mission" {
			ids = append(ids, value)
		}
	}
	return ids
}

// manifestMissions returns the missions listed by the manifests a commit's
// message names.
func (s *Store) manifestMissions(c historyCommit, report func(string)) []string {
	var ids []string
	lines := strings.Split(c.message, "\n")
	// A publication commit merged as it is names its manifest nowhere but in
	// what it adds.
	if c.merged && !strings.Contains(c.message, "Ethos-Provenance: ") {
		for _, file := range c.files {
			if strings.HasPrefix(file, EthosRepoStateRoot+"/provenance/") {
				lines = append(lines, "Ethos-Provenance: "+file)
			}
		}
	}
	for _, line := range lines {
		key, value, ok := strings.Cut(strings.TrimSpace(line), ": ")
		switch {
		case !ok:
		case key == "Ethos-Provenance" && strings.HasPrefix(value, EthosRepoStateRoot+"/provenance/"):
			data, err := gitenv.Output(s.checkoutRoot, "git", "show", c.sha+":"+value)
			if err != nil {
				report(fmt.Sprintf("commit %s names a manifest it does not contain: %s", c.sha, value))
				continue
			}
			var manifest struct {
				Missions []string `yaml:"missions"`
			}
			if err := yaml.Unmarshal(data, &manifest); err != nil {
				report(fmt.Sprintf("commit %s: decoding %s: %v", c.sha, value, err))
				continue
			}
			ids = append(ids, manifest.Missions...)
		}
	}
	return ids
}
