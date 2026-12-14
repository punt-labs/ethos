package autorepair

import (
	"os"
	"path/filepath"

	"github.com/punt-labs/ethos/v4/internal/resolve"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An environment the index cannot be addressed in is a finding, not silence.
func TestLiveResidualsReportAnUnusableIndexEnvironment(t *testing.T) {
	t.Setenv("GIT_INDEX_FILE", "")
	roots, _ := personalFixture(t)
	var found bool
	for _, r := range LiveResiduals(t.Context(), roots) {
		if r.ID == "index" && strings.Contains(r.Reason, "cannot read the index") {
			found = true
		}
	}
	assert.True(t, found)
}

// The personal guard that cannot read the index says so; it does not skip.
func TestPersonalGuardReportsAnUnreadableIndex(t *testing.T) {
	roots, global := personalFixture(t)
	t.Setenv("GIT_INDEX_FILE", "")
	res, err := EnsureUnbounded(WithPersonalCheckout(t.Context()), roots, global)
	require.NoError(t, err)
	var found bool
	for _, r := range res.Residuals {
		if r.Step == "untrack-local" && r.ID == "guard-index" {
			found = true
		}
	}
	assert.True(t, found, "residuals: %+v", res.Residuals)
}

// A linked worktree has its own index. A machine-local file that only the
// invoking checkout tracks is reported, once, though the shared store's index
// does not hold it.
func TestLiveResidualsReadTheInvokingCheckoutIndex(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	repo := t.TempDir()
	gitIn(t, repo, "init", "-q", "-b", "main")
	require.NoError(t, os.MkdirAll(filepath.Join(repo, ".punt-labs", "ethos"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(repo, "README"), []byte("x\n"), 0o644))
	gitIn(t, repo, "add", "README")
	gitIn(t, repo, "-c", "user.email=t@example.com", "-c", "user.name=t", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "init")
	wt := filepath.Join(t.TempDir(), "wt")
	gitIn(t, repo, "worktree", "add", "-q", "-b", "side", wt)
	tracked := filepath.Join(wt, ".punt-labs", "local", "ethos", "state.txt")
	require.NoError(t, os.MkdirAll(filepath.Dir(tracked), 0o755))
	require.NoError(t, os.WriteFile(tracked, []byte("x\n"), 0o644))
	gitIn(t, wt, "add", "-f", "--", ".punt-labs/local/ethos/state.txt")
	marker := filepath.Join(wt, filepath.FromSlash(resolve.ProjectEnabledFile))
	require.NoError(t, os.MkdirAll(filepath.Dir(marker), 0o755))
	require.NoError(t, os.WriteFile(marker, nil, 0o644))

	var tracking []string
	for _, r := range LiveResiduals(t.Context(), resolve.Located{Store: repo, Checkout: wt}) {
		if r.ID == "index" {
			tracking = append(tracking, r.Reason)
		}
	}
	require.Len(t, tracking, 1, "the invoking checkout's index was not read")
	assert.Contains(t, tracking[0], "1 machine-local file")
}
