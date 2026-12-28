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
	Base       string   `json:"base"`
	Head       string   `json:"head"`
	CodePaths  []string `json:"code_paths"`
	Manifests  []string `json:"manifests"`
	Exemptions []string `json:"exemptions"`
	Passed     bool     `json:"passed"`
}

// Check reports whether HEAD, measured from its merge base with base, may
// merge: it changes no code, adds a file under Directory, or carries an
// ExemptTrailer with a reason. It does not verify the manifest; VerifyCommit
// does. It returns an error when the range cannot be read.
func (r Repository) Check(ctx context.Context, base string) (CheckResult, error) {
	res := CheckResult{CodePaths: []string{}, Manifests: []string{}, Exemptions: []string{}}
	var err error
	if res.Base, err = r.Resolve(ctx, base); err != nil {
		return res, fmt.Errorf("resolving base %q: %w", base, err)
	}
	if res.Head, err = r.Resolve(ctx, "HEAD"); err != nil {
		return res, fmt.Errorf("resolving HEAD: %w", err)
	}
	if _, err = r.checkRange(ctx, res.Base, res.Head); err != nil {
		return res, err
	}
	// Without rename detection, code moved to an exempt name still shows as a
	// deleted code path.
	out, err := r.git(ctx, "diff", "--name-status", "--no-renames", "-z", res.Base+"..."+res.Head, "--")
	if err != nil {
		return res, fmt.Errorf("listing changes since %s: %w", base, err)
	}
	// -z output alternates status and path, each NUL-terminated.
	fields := strings.Split(string(out), "\x00")
	for i := 0; i+1 < len(fields); i += 2 {
		status, p := fields[i], fields[i+1]
		if status == "A" && strings.HasPrefix(p, Directory) {
			res.Manifests = append(res.Manifests, p)
		}
		if isCode(p) {
			res.CodePaths = append(res.CodePaths, p)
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
	res.Passed = len(res.CodePaths) == 0 || len(res.Manifests) > 0 || len(res.Exemptions) > 0
	return res, nil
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
