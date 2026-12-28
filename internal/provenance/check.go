package provenance

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// ExemptTrailer opts a range out of Check, with a reason. It is distinct from
// Ethos-Provenance, which VerifyCommit reads as a manifest reference.
const ExemptTrailer = "Ethos-Provenance-Exempt"

// CheckResult is what Check found between the base and HEAD.
type CheckResult struct {
	Base      string   `json:"base"`
	Head      string   `json:"head"`
	Commits   int      `json:"commits"` // commits in base..head
	CodePaths []string `json:"code_paths"`
	Manifests []string `json:"manifests"`
	// DeletedManifests are the files the range deletes or renames away under
	// Directory. Any one of them stops Manifests from counting.
	DeletedManifests []string `json:"deleted_manifests"`
	Exemptions       []string `json:"exemptions"`
	Passed           bool     `json:"passed"`
}

// Check reports whether HEAD, measured from its merge base with base, may
// merge: it changes no code, adds a file under Directory while deleting none
// there, or carries an ExemptTrailer with a reason. It does not verify the
// manifest; VerifyCommit does. It returns an error when the range cannot be
// read, the repository is shallow, or base is older than history merged into
// HEAD.
func (r Repository) Check(ctx context.Context, base string) (CheckResult, error) {
	res := CheckResult{CodePaths: []string{}, Manifests: []string{}, DeletedManifests: []string{}, Exemptions: []string{}}
	// Truncated history gives a wrong merge base and hides trailers.
	out, err := r.git(ctx, "rev-parse", "--is-shallow-repository")
	if err != nil {
		return res, fmt.Errorf("checking for a shallow repository: %w", err)
	}
	if strings.TrimSpace(string(out)) != "false" {
		return res, fmt.Errorf("repository is shallow; fetch the full history (actions/checkout: fetch-depth: 0, or git fetch --unshallow)")
	}
	if res.Base, err = r.Resolve(ctx, base); err != nil {
		return res, fmt.Errorf("resolving base %q: %w", base, err)
	}
	if res.Head, err = r.Resolve(ctx, "HEAD"); err != nil {
		return res, fmt.Errorf("resolving HEAD: %w", err)
	}
	if res.Commits, err = r.checkRange(ctx, res.Base, res.Head); err != nil {
		return res, err
	}
	// Without rename detection, code moved to an exempt name still shows as a
	// deleted code path.
	out, err = r.git(ctx, "diff", "--name-status", "--no-renames", "-z", res.Base+"..."+res.Head, "--")
	if err != nil {
		return res, fmt.Errorf("listing changes since %s: %w", base, err)
	}
	changes, err := parseNameStatus(out)
	if err != nil {
		return res, fmt.Errorf("listing changes since %s: %w", base, err)
	}
	for _, c := range changes {
		if strings.HasPrefix(c.path, Directory) {
			switch c.status {
			case 'A':
				res.Manifests = append(res.Manifests, c.path)
			case 'D':
				res.DeletedManifests = append(res.DeletedManifests, c.path)
			}
		}
		if isCode(c.path) {
			res.CodePaths = append(res.CodePaths, c.path)
		}
	}
	out, err = r.git(ctx, "log", "--no-show-signature",
		"--format=%(trailers:key="+ExemptTrailer+",valueonly,unfold)", res.Base+".."+res.Head, "--")
	if err != nil {
		return res, fmt.Errorf("reading %s trailers: %w", ExemptTrailer, err)
	}
	for _, line := range strings.Split(string(out), "\n") {
		if reason := strings.TrimSpace(line); reason != "" {
			res.Exemptions = append(res.Exemptions, reason)
		}
	}
	published := len(res.Manifests) > 0 && len(res.DeletedManifests) == 0
	res.Passed = len(res.CodePaths) == 0 || published || len(res.Exemptions) > 0
	return res, nil
}

type change struct {
	status byte
	path   string
}

// parseNameStatus reads git diff --name-status --no-renames -z output, which
// alternates a status letter and a path, each NUL-terminated.
func parseNameStatus(out []byte) ([]change, error) {
	if len(out) == 0 {
		return nil, nil
	}
	fields := strings.Split(string(out), "\x00")
	// A well-formed list ends with NUL, so Split leaves one empty last field.
	last := len(fields) - 1
	if fields[last] != "" || last%2 != 0 {
		return nil, fmt.Errorf("malformed git diff output: unpaired or unterminated field")
	}
	changes := make([]change, 0, last/2)
	for i := 0; i < last; i += 2 {
		status, p := fields[i], fields[i+1]
		if len(status) != 1 || p == "" {
			return nil, fmt.Errorf("malformed git diff output: status %q, path %q", status, p)
		}
		changes = append(changes, change{status[0], p})
	}
	return changes, nil
}

// checkRange returns the number of commits in base..head. It refuses a base
// older than history merged into head: the diff and the trailers would then
// include that history's manifests and exemptions. Against a current base,
// every commit in the range is on head's first-parent chain. A branch that
// merged another unmerged branch is refused too.
func (r Repository) checkRange(ctx context.Context, base, head string) (int, error) {
	all, err := r.countCommits(ctx, base+".."+head)
	if err != nil {
		return 0, err
	}
	firstParent, err := r.countCommits(ctx, "--first-parent", base+".."+head)
	if err != nil {
		return 0, err
	}
	if all != firstParent {
		return 0, fmt.Errorf("base %s is older than history merged into HEAD: %d commit(s) since it arrived by a merge; "+
			"pass the base branch's current tip (git fetch, then --base origin/<branch>). "+
			"A branch that merged another unmerged branch is refused too", base, all-firstParent)
	}
	return all, nil
}

func (r Repository) countCommits(ctx context.Context, args ...string) (int, error) {
	out, err := r.git(ctx, append(append([]string{"rev-list", "--count"}, args...), "--")...)
	if err != nil {
		return 0, fmt.Errorf("counting commits: %w", err)
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		return 0, fmt.Errorf("counting commits: %w", err)
	}
	return n, nil
}

// isCode reports whether a change to p needs provenance. The record tree and
// tool deposits, Markdown and docs do not.
func isCode(p string) bool {
	return !strings.HasPrefix(p, ".punt-labs/") && !strings.HasPrefix(p, "docs/") && !strings.HasSuffix(p, ".md")
}
