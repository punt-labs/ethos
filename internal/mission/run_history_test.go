package mission

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/testhelpers"
)

// landed is a run in a repository whose first stage has passed.
type landed struct {
	s    *Store
	a    *Contract
	repo string
}

func newLanded(t *testing.T) landed {
	t.Helper()
	l := landed{repo: t.TempDir()}
	l.git(t, "init", "-q", "-b", "main")
	l.git(t, "commit", "-q", "--allow-empty", "-m", "initial")
	l.s = testStore(t).WithRepoRoot(l.repo).WithCheckoutRoot(l.repo)
	l.a, _ = startedRun(t, l.s, RunInput{})
	finish(t, l.s, l.a, VerdictPass, StatusClosed)
	return l
}

func (l landed) git(t *testing.T, args ...string) string {
	t.Helper()
	cmd := testhelpers.GitCommand(append([]string{"-C", l.repo, "-c", "user.name=t", "-c", "user.email=t@example.com",
		"-c", "commit.gpgsign=false"}, args...)...)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %v: %s", args, out)
	return strings.TrimSpace(string(out))
}

// commit writes path and commits it with message, returning the commit.
func (l landed) commit(t *testing.T, path, message string) string {
	t.Helper()
	writeRunFile(t, filepath.Join(l.repo, path), message)
	l.git(t, "add", path)
	l.git(t, "commit", "-q", "-m", message)
	return l.git(t, "rev-parse", "HEAD")
}

func (l landed) status(t *testing.T) (StageStatus, string) {
	t.Helper()
	st, err := l.s.RunStatus("run-1")
	require.NoError(t, err)
	return st.Stages[0], strings.Join(st.Problems, "\n")
}

// A merge commit's default message carries none of the branch's trailers.
func TestRunHistory_MergeCommit(t *testing.T) {
	l := newLanded(t)
	l.git(t, "checkout", "-q", "-b", "feature")
	l.commit(t, "a.go", "feat: a\n\nMission: "+l.a.MissionID)
	l.git(t, "checkout", "-q", "main")
	l.git(t, "merge", "-q", "--no-ff", "-m", "Merge pull request #13 from x/feature", "feature")
	merge := l.git(t, "rev-parse", "HEAD")

	stage, problems := l.status(t)
	assert.Equal(t, merge, stage.MergeCommit)
	assert.Equal(t, 13, stage.PullRequest)
	assert.Empty(t, problems)
}

// A later commit of records alone names the mission and brought no work.
func TestRunHistory_RecordsOnlyCommit(t *testing.T) {
	l := newLanded(t)
	work := l.commit(t, "a.go", "feat: a (#12)\n\nMission: "+l.a.MissionID)
	l.commit(t, ".punt-labs/ethos/missions.jsonl", "chore: records (#30)\n\nMission: "+l.a.MissionID)

	stage, _ := l.status(t)
	assert.Equal(t, work, stage.MergeCommit)
	assert.Equal(t, 12, stage.PullRequest)
}

// One commit naming a manifest it lacks does not hide the older ones.
func TestRunHistory_BadManifest(t *testing.T) {
	l := newLanded(t)
	work := l.commit(t, "a.go", "feat: a (#12)\n\nMission: "+l.a.MissionID)
	l.commit(t, "b.go", "x\n\nEthos-Provenance: .punt-labs/ethos/provenance/gone.yaml")

	stage, problems := l.status(t)
	assert.Equal(t, work, stage.MergeCommit)
	assert.Contains(t, problems, "names a manifest it does not contain: .punt-labs/ethos/provenance/gone.yaml")
}

func TestRunHistory_UnreadableGit(t *testing.T) {
	for name, tc := range map[string]struct {
		damage func(t *testing.T, l landed)
		want   string
	}{
		"no HEAD": {func(t *testing.T, l landed) {
			t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(l.repo))
			require.NoError(t, os.Remove(filepath.Join(l.repo, ".git", "HEAD")))
		}, "git cannot read"},
		"damaged default ref": {func(t *testing.T, l landed) {
			writeRunFile(t, filepath.Join(l.repo, ".git", "refs", "heads", "main"), "garbage\n")
		}, "git cannot read refs/heads/main"},
		"no default branch": {func(t *testing.T, l landed) {
			l.git(t, "branch", "-m", "main", "topic")
		}, "no default branch"},
	} {
		t.Run(name, func(t *testing.T) {
			l := newLanded(t)
			l.commit(t, "a.go", "feat: a (#12)\n\nMission: "+l.a.MissionID)
			stage, _ := l.status(t)
			require.Equal(t, 12, stage.PullRequest)

			tc.damage(t, l)
			stage, problems := l.status(t)
			assert.Empty(t, stage.MergeCommit)
			assert.Contains(t, problems, tc.want)
		})
	}
}

func TestRunHistory_NewestCommitWins(t *testing.T) {
	l := newLanded(t)
	l.commit(t, "a.go", "feat: a (#12)\n\nMission: "+l.a.MissionID)
	newest := l.commit(t, "b.go", "fix: b (#14)\n\nMission: "+l.a.MissionID)

	stage, _ := l.status(t)
	assert.Equal(t, newest, stage.MergeCommit)
	assert.Equal(t, 14, stage.PullRequest)
}

// A commit dated before the run started cannot have brought its work.
func TestRunHistory_IgnoresOlderCommits(t *testing.T) {
	l := newLanded(t)
	t.Setenv("GIT_COMMITTER_DATE", "2020-01-01T00:00:00Z")
	l.commit(t, "a.go", "feat: a (#12)\n\nMission: "+l.a.MissionID)

	stage, _ := l.status(t)
	assert.Empty(t, stage.MergeCommit)
}

// The remote's default branch is read before the local one.
func TestRunHistory_RemoteBranch(t *testing.T) {
	for _, ref := range []string{"refs/remotes/origin/main", "refs/remotes/origin/master", "refs/remotes/origin/HEAD"} {
		t.Run(ref, func(t *testing.T) {
			l := newLanded(t)
			base := l.git(t, "rev-parse", "HEAD")
			merged := l.commit(t, "a.go", "feat: a (#12)\n\nMission: "+l.a.MissionID)
			l.git(t, "reset", "-q", "--hard", base)
			if ref == "refs/remotes/origin/HEAD" {
				l.git(t, "update-ref", "refs/remotes/origin/trunk", merged)
				l.git(t, "symbolic-ref", ref, "refs/remotes/origin/trunk")
			} else {
				l.git(t, "update-ref", ref, merged)
			}
			stage, _ := l.status(t)
			assert.Equal(t, merged, stage.MergeCommit)
		})
	}
}

// Talents, roles and teams live under .punt-labs/ethos/ and are source.
func TestRunHistory_SourceUnderTheRecordTree(t *testing.T) {
	l := newLanded(t)
	work := l.commit(t, ".punt-labs/ethos/talents/go.md", "feat: talent (#12)\n\nMission: "+l.a.MissionID)
	stage, _ := l.status(t)
	assert.Equal(t, work, stage.MergeCommit)
}

// One early-dated commit must not hide the history below it.
func TestRunHistory_EarlyDatedTip(t *testing.T) {
	l := newLanded(t)
	work := l.commit(t, "a.go", "feat: a (#12)\n\nMission: "+l.a.MissionID)
	t.Setenv("GIT_COMMITTER_DATE", "2020-01-01T00:00:00Z")
	l.commit(t, "b.go", "chore: unrelated, dated early")
	stage, _ := l.status(t)
	assert.Equal(t, work, stage.MergeCommit)
}

// A shallow clone may not hold the commit, and says so.
func TestRunHistory_ShallowClone(t *testing.T) {
	l := newLanded(t)
	l.commit(t, "a.go", "feat: a (#12)\n\nMission: "+l.a.MissionID)
	l.commit(t, "b.go", "chore: later")
	dst := filepath.Join(t.TempDir(), "shallow")
	l.git(t, "clone", "-q", "--depth", "1", "file://"+l.repo, dst)
	st, err := l.s.WithCheckoutRoot(dst).RunStatus("run-1")
	require.NoError(t, err)
	assert.Contains(t, strings.Join(st.Problems, "\n"), "this repository is shallow")
}

// With log.showSignature on, git prints each check into the log.
func TestRunHistory_ShowSignature(t *testing.T) {
	l := newLanded(t)
	key := filepath.Join(t.TempDir(), "key")
	out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", key).CombinedOutput()
	require.NoError(t, err, string(out))
	l.git(t, "config", "gpg.format", "ssh")
	l.git(t, "config", "user.signingkey", key+".pub")
	// The work is signed: git prints its check above the entry, which is the
	// end of the newer commit's list of files.
	writeRunFile(t, filepath.Join(l.repo, "a.go"), "package a")
	l.git(t, "add", "a.go")
	l.git(t, "commit", "-q", "-S", "-m", "feat: a (#12)\n\nMission: "+l.a.MissionID)
	work := l.git(t, "rev-parse", "HEAD")
	l.commit(t, ".punt-labs/ethos/provenance/x.yaml", "x")
	l.git(t, "commit", "-q", "--amend", "-m", "chore: records (#30)\n\nMission: "+l.a.MissionID)
	l.git(t, "config", "log.showSignature", "true")

	stage, problems := l.status(t)
	assert.Equal(t, work, stage.MergeCommit)
	assert.Empty(t, problems)
}
