package seed

import (
	"errors"
	"io/fs"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// brokenFS.Open always fails, simulating a build-broken embed.
type brokenFS struct{}

func (brokenFS) Open(string) (fs.File, error) {
	return nil, errors.New("broken fs")
}

func TestChecklistAgentNames(t *testing.T) {
	t.Run("the real embed resolves the three seeded handles", func(t *testing.T) {
		names, err := ChecklistAgentNames(Agents, "sidecar/agents")
		require.NoError(t, err)
		assert.Contains(t, names, "code-reviewer")
		assert.Contains(t, names, "silent-failure-hunter")
		assert.Contains(t, names, "invariant-completeness-reviewer")
		assert.NotContains(t, names, "README",
			"README.md must not be treated as an exempted agent handle")
	})

	t.Run("a ReadDir failure is surfaced, not swallowed", func(t *testing.T) {
		names, err := ChecklistAgentNames(brokenFS{}, "sidecar/agents")
		require.Error(t, err)
		assert.Nil(t, names)
	})
}

// checklistAgent splits a shipped checklist agent into its decoded
// frontmatter and its Markdown body.
func checklistAgent(t *testing.T, handle string) (map[string]any, string) {
	t.Helper()
	data, err := fs.ReadFile(Agents, "sidecar/agents/"+handle+".md")
	require.NoError(t, err)
	rest, ok := strings.CutPrefix(string(data), "---\n")
	require.True(t, ok, "%s must open with a frontmatter fence", handle)
	frontmatter, body, found := strings.Cut(rest, "\n---\n")
	require.True(t, found, "%s frontmatter must have a closing fence", handle)
	var fm map[string]any
	require.NoError(t, yaml.Unmarshal([]byte(frontmatter), &fm), "%s frontmatter must be valid YAML", handle)
	return fm, body
}

// TestChecklistAgentsInheritSessionModel guards against a seeded review
// agent pinning a model. A pinned model (for example `model: opus`)
// overrides the model the user chose for the session every time the agent
// runs; `inherit` keeps the user's choice. The handle set comes from the
// embed, so a fourth checklist agent is covered without editing this test.
func TestChecklistAgentsInheritSessionModel(t *testing.T) {
	names, err := ChecklistAgentNames(Agents, "sidecar/agents")
	require.NoError(t, err)
	require.NotEmpty(t, names)
	for handle := range names {
		t.Run(handle, func(t *testing.T) {
			fm, _ := checklistAgent(t, handle)
			assert.Equal(t, "inherit", fm["model"],
				"%s must use `model: inherit` so it runs on the session's model", handle)
		})
	}
}

// TestCodeReviewerScopeCoversSubmittedWork guards the code-reviewer's
// default scope. Reviewing only unstaged `git diff` output silently skips
// staged files, untracked files, and commits already on the branch, so a
// pre-PR review can report "no findings" on work it never read.
func TestCodeReviewerScopeCoversSubmittedWork(t *testing.T) {
	fm, body := checklistAgent(t, "code-reviewer")
	_, after, found := strings.Cut(body, "\n## Review Scope\n")
	require.True(t, found, "code-reviewer must keep its Review Scope section")
	scope, _, _ := strings.Cut(after, "\n## ")

	assert.NotContains(t, scope, "By default, review unstaged changes",
		"an unstaged-only default skips staged, untracked and committed work")
	for _, want := range []string{
		"unstaged, staged, and untracked files",
		"`git diff --staged`",
		"`git diff <base>...HEAD`",
		"state the exact scope",
	} {
		assert.Contains(t, scope, want, "Review Scope must cover %q", want)
	}

	// The description is what the caller reads when deciding what scope to
	// hand the agent, so it must say the same thing as the body.
	desc, ok := fm["description"].(string)
	require.True(t, ok, "code-reviewer description must be a string")
	assert.NotContains(t, desc, "which is unstaged in git",
		"the description must not tell callers the scope is unstaged work only")
	for _, want := range []string{
		"unstaged, staged, and untracked work",
		"diffed against its base",
	} {
		assert.Contains(t, desc, want, "description must cover %q", want)
	}
}
