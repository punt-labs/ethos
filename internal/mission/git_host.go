package mission

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"time"

	"github.com/punt-labs/ethos/v4/internal/gitenv"
)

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
	number      int
	state       string
	mergeCommit string // "" until merged
}

// host is the hosting CLI of the repository.
type host struct{ name, path, dir string }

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
	name := hostCLIName(strings.TrimSpace(string(out)))
	if name == "" {
		return nil, "the origin remote is not on a hosting service", nil
	}
	path, err := exec.LookPath(name)
	if err != nil {
		return nil, name + " is not installed", nil
	}
	return &host{name: name, path: path, dir: s.checkoutRoot}, "", nil
}

// hostCLIName is the CLI for a remote URL: "" for a path on this machine, gh
// for GitHub, else glab.
func hostCLIName(remote string) string {
	var hostname, path string
	if u, err := url.Parse(remote); err == nil && strings.Contains(remote, "://") {
		hostname, path = u.Hostname(), u.Path
	} else if at, rest, ok := strings.Cut(remote, ":"); ok && !strings.ContainsAny(at, `/\`) && len(at) > 1 {
		hostname, path = at[strings.LastIndex(at, "@")+1:], rest
	}
	switch {
	case hostname == "":
		return ""
	case strings.Contains(hostname, "github"), strings.HasPrefix(strings.TrimPrefix(path, "/"), "github/"):
		return "gh"
	}
	return "glab"
}

// pullRequests returns the pull requests whose source is branch.
func (h *host) pullRequests(branch string) ([]pullRequest, error) {
	args := []string{"pr", "list", "--head", branch, "--state", "all", "--json", "number,state,mergeCommit"}
	if h.name == "glab" {
		args = []string{"mr", "list", "--source-branch", branch, "--all", "--output", "json"}
	}
	out, err := gitenv.Run(gitenv.Spec{
		Git: h.path, Dir: h.dir, Args: args,
		Env:   append(os.Environ(), "GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1", "NO_PROMPT=1", "NO_COLOR=1"),
		Limit: time.Duration(hostTimeout.Load()),
	})
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && len(exit.Stderr) > 0 {
			said, _, _ := strings.Cut(strings.TrimSpace(string(exit.Stderr)), "\n")
			return nil, fmt.Errorf("%s: %s: %w", h.name, said, err)
		}
		return nil, err
	}
	var rows []struct {
		Number      int    `json:"number"` // gh
		IID         int    `json:"iid"`    // glab
		State       string `json:"state"`
		MergeCommit *struct {
			OID string `json:"oid"`
		} `json:"mergeCommit"`
		SquashSHA string `json:"squash_commit_sha"`
		MergeSHA  string `json:"merge_commit_sha"`
	}
	if err := json.Unmarshal(out, &rows); err != nil {
		return nil, fmt.Errorf("reading what %s answered: %w", h.name, err)
	}
	prs := make([]pullRequest, 0, len(rows))
	for _, r := range rows {
		pr := pullRequest{number: max(r.Number, r.IID), state: strings.ToLower(r.State)}
		switch pr.state {
		case "opened", "locked":
			pr.state = prOpen
		}
		switch {
		case r.MergeCommit != nil:
			pr.mergeCommit = r.MergeCommit.OID
		case r.MergeSHA != "":
			pr.mergeCommit = r.MergeSHA
		default:
			pr.mergeCommit = r.SquashSHA
		}
		prs = append(prs, pr)
	}
	return prs, nil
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
