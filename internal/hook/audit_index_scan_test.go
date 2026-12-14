package hook

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/audit"
	"github.com/punt-labs/ethos/v4/internal/gitenv"
)

// stageSession stages, without leaving a work-tree file, one audit chunk of a
// session that no archive and no work tree holds. It returns the chunk's path
// relative to the checkout.
func (f blockFixture) stageIndexOnly(t *testing.T, session, body string) string {
	t.Helper()
	file := filepath.Join(f.p.CheckoutRecordRoot(), "sessions", "2026-11-02-"+session, audit.SessionChunkFile(10, 10))
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o700))
	require.NoError(t, os.WriteFile(file, []byte(body), 0o600))
	rel, err := filepath.Rel(f.root, file)
	require.NoError(t, err)
	gitOK(t, f.root, "add", "-f", "--", filepath.ToSlash(rel))
	require.NoError(t, os.Remove(file))
	require.NoError(t, os.Remove(filepath.Dir(file)))
	return filepath.ToSlash(rel)
}

// TestSealBlocksAStagedAddressCopyOfAStreamOnlyTheIndexHolds: the scan reads the
// index, not the archive. A session this run never archived, with no work-tree
// directory, holds an address in a staged copy: the commit is blocked.
func TestSealBlocksAStagedAddressCopyOfAStreamOnlyTheIndexHolds(t *testing.T) {
	f := newBlockFixture(t)
	rel := f.stageIndexOnly(t, "elsewhere", addressRow(10))
	index := gitOK(t, f.root, "ls-files", "-s")

	_, err := f.seal()

	require.Error(t, err, "the commit is blocked")
	assert.Contains(t, err.Error(), "git rm --cached -f -- ':(top,literal)"+rel+"'")
	assert.Equal(t, index, gitOK(t, f.root, "ls-files", "-s"), "the index is unchanged")
}

// TestStagedCopyScanCostsTheSameForAnyNumberOfSessions counts the git processes
// of the scan: the same number for 3 sessions and 200, and the one dirty copy
// among them is still found.
func TestStagedCopyScanCostsTheSameForAnyNumberOfSessions(t *testing.T) {
	scan := func(sessions int) (int, error) {
		f := newBlockFixture(t)
		var rels []string
		for i := 0; i < sessions; i++ {
			body := toolRow(10, "Read")
			if i == 0 {
				body = addressRow(10)
			}
			file := filepath.Join(f.p.CheckoutRecordRoot(), "sessions", fmt.Sprintf("2026-11-02-n%03d", i), audit.SessionChunkFile(10, 10))
			require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o700))
			require.NoError(t, os.WriteFile(file, []byte(body), 0o600))
			rel, err := filepath.Rel(f.root, file)
			require.NoError(t, err)
			rels = append(rels, filepath.ToSlash(rel))
		}
		gitOK(t, f.root, append([]string{"add", "-f", "--"}, rels...)...)
		calls := 0
		orig := gitRun
		gitRun = func(s gitenv.Spec) ([]byte, error) {
			calls++
			return orig(s)
		}
		defer func() { gitRun = orig }()
		err := refuseDirtyStaged(context.Background(), f.p, gitenv.ActualIndexEnv)
		return calls, err
	}
	few, errFew := scan(3)
	many, errMany := scan(200)

	require.Error(t, errFew)
	require.Error(t, errMany)
	assert.Contains(t, errMany.Error(), "n000", "the dirty copy is found among 200 sessions")
	assert.Equal(t, 1, strings.Count(errMany.Error(), "git rm --cached"), "and only it")
	assert.Equal(t, few, many, "the scan makes the same number of git calls for 3 and 200 sessions")
	assert.LessOrEqual(t, many, 3)
}

// TestSealNeverTakesAPathHoldingAFileAtAnAncestorOrADescendant: git add replaces a
// file with a directory of the same name and the reverse, so a publication path
// whose ancestor is a staged file, or that is itself a staged directory, is a
// taken name. The user's entries stay in the index, and the rows are withheld
// and reported.
func TestSealNeverTakesAPathHoldingAFileAtAnAncestorOrADescendant(t *testing.T) {
	for _, tc := range []struct {
		name string
		path func(f blockFixture) string // index-only entry, relative to the checkout
	}{
		{"an ancestor directory is a file", func(f blockFixture) string {
			_, rel := f.publication(t, "2026-11-04", "x")
			return filepath.ToSlash(filepath.Dir(rel))
		}},
		{"the chunk path is a directory", func(f blockFixture) string {
			_, rel := f.publication(t, "2026-11-04", audit.SessionChunkFile(100, 100))
			return rel + "/held"
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newBlockFixture(t)
			rel := tc.path(f)
			file := filepath.Join(f.root, filepath.FromSlash(rel))
			require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o700))
			require.NoError(t, os.WriteFile(file, []byte("the user's file\n"), 0o600))
			gitOK(t, f.root, "add", "-f", "--", rel)
			require.NoError(t, os.Remove(file))
			// Only the index holds the entry; an emptied parent must not stand in
			// the work tree where the seal reads a chunk.
			_ = os.Remove(filepath.Dir(file)) // fails, harmlessly, when the parent is not empty
			before := gitOK(t, f.root, "ls-files", "-s")

			res, err := f.seal()

			require.NoError(t, err, "a taken name never blocks the commit")
			assert.Contains(t, gitOK(t, f.root, "ls-files", "-s"), before, "the user's staged entry is untouched (rows with free names may be added)")
			assert.NotEmpty(t, res.WithheldRows, "the rows whose names are taken are reported")
		})
	}
}
