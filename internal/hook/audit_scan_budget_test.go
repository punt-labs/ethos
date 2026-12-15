package hook

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/gitenv"
)

// TestSlowCleanScanDoesNotSpendTheArchivalBudget: the staged-copy scan runs on
// git's own deadline. A scan that takes longer than the archival budget but
// finds nothing must not leave the archival with no time, or the full-mode hook
// would reject the commit.
func TestSlowCleanScanDoesNotSpendTheArchivalBudget(t *testing.T) {
	f := newBlockFixture(t)
	orig := gitRun
	gitRun = func(s gitenv.Spec) ([]byte, error) {
		if len(s.Args) > 1 && s.Args[1] == "ls-files" {
			time.Sleep(600 * time.Millisecond)
		}
		return orig(s)
	}
	t.Cleanup(func() { gitRun = orig })

	res, err := SealRepoWithPolicy(f.p, f.now, SealOptions{
		BlockStaged:  true,
		CommitBudget: 300 * time.Millisecond,
		StartDate:    func(string) string { return "2026-11-04" },
	})

	require.NoError(t, err, "a clean scan that was slow must not fail the commit")
	assert.Equal(t, 1, res.LinesSealed, "the live row was archived within its own budget")
}
