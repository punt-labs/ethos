package mission

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestHostCLIName(t *testing.T) {
	for remote, want := range map[string]string{
		"https://github.com/o/r.git":         "gh",
		"git@github.com:o/r.git":             "gh",
		"ssh://git@ssh.github.com:443/o/r":   "gh",
		"http://10.0.0.1:8081/github/o/r":    "gh",
		"git@gitlab.com:o/r.git":             "glab",
		"https://git.example.com/group/r":    "glab",
		"/srv/git/r.git":                     "",
		"../r":                               "",
		"file:///srv/git/r.git":              "",
		`C:\repos\r`:                         "",
		"host-alias:o/r.git":                 "glab",
		"https://gitlab.com/o/github-mirror": "glab",
	} {
		assert.Equal(t, want, hostCLIName(remote), remote)
	}
}

func TestChoosePullRequest(t *testing.T) {
	prs := []pullRequest{{number: 3, state: prMerged}, {number: 9, state: prClosed}, {number: 5, state: prOpen}}
	assert.Equal(t, 5, choosePullRequest(prs, 0).number, "the newest open or merged one")
	assert.Equal(t, 3, choosePullRequest(prs, 3).number, "the recorded one")
	assert.Equal(t, 5, choosePullRequest(prs, 9).number, "a recorded one closed unmerged is passed over")
	assert.Nil(t, choosePullRequest([]pullRequest{{number: 9, state: prClosed}}, 0))
}
