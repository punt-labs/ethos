package provenance

import (
	"context"
	"fmt"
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

// isCode reports whether a change to p needs provenance. The record tree and
// tool deposits, Markdown and docs do not.
func isCode(p string) bool {
	return !strings.HasPrefix(p, ".punt-labs/") && !strings.HasPrefix(p, "docs/") && !strings.HasSuffix(p, ".md")
}
