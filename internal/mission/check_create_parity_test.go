package mission

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// CheckCreate must refuse what Create refuses for the content of the
// record, so a pipeline check that passes cannot fail in Create on a stage's
// own content.
func TestCheckCreate_RefusesWhatCreateRefuses(t *testing.T) {
	for name, tc := range map[string]struct {
		mutate func(c *Contract)
		home   string // when set, HOME for the test; "-" unsets it
		want   string
	}{
		"redaction refuses invalid UTF-8": {
			mutate: func(c *Contract) { c.Context = "bad \xff byte" },
			want:   "not valid UTF-8",
		},
		"redaction refuses this machine's dash-encoded home": {
			mutate: func(c *Contract) {
				c.WriteSet = []string{strings.ReplaceAll(os.Getenv("HOME"), "/", "-") + "/x.go"}
			},
			want: "dash-encoded home",
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := testStore(t)
			c := newContract("m-2026-04-07-001")
			tc.mutate(c)

			createErr := s.Create(c)
			require.Error(t, createErr, "the case must be one Create refuses")
			err := s.CheckCreate(c)
			require.Error(t, err, "CheckCreate must refuse what Create refuses: %v", createErr)
			assert.Contains(t, err.Error(), tc.want)
			assert.Contains(t, createErr.Error(), tc.want)

			ids, lerr := s.List()
			require.NoError(t, lerr)
			assert.Empty(t, ids, "neither call stores anything")
		})
	}
}

func TestCheckCreate_RefusesMissingHome(t *testing.T) {
	t.Setenv("HOME", "")
	s := testStore(t)
	c := newContract("m-2026-04-07-001")
	createErr := s.Create(c)
	require.Error(t, createErr, "a missing HOME is a Create refusal")
	err := s.CheckCreate(c)
	require.Error(t, err, "CheckCreate must refuse what Create refuses: %v", createErr)
}

func TestCheckCreate_AcceptsWhatCreateAccepts(t *testing.T) {
	s := testStore(t)
	c := newContract("m-2026-04-07-001")
	require.NoError(t, s.CheckCreate(c))
	require.NoError(t, s.Create(c))
}

// seedCounter sets today's mission counter under root to n.
func seedCounter(t *testing.T, root string, now time.Time, n string) {
	t.Helper()
	dir := filepath.Join(root, "counters")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	file := filepath.Join(dir, NamespaceMissions+"-"+now.UTC().Format(counterDateFormat))
	require.NoError(t, os.WriteFile(file, []byte(n+"\n"), 0o600))
}

// The daily counter has three digits. A run that needs more IDs than are
// left must be refused before the first stage is stored.
func TestCheckPipelineMissions_RefusesWhenCounterCannotCoverAllStages(t *testing.T) {
	root := t.TempDir()
	s := NewStore(root)
	now := time.Now()
	seedCounter(t, root, now, "998")
	p, contracts := expandedTwoStage(t)

	err := CheckPipelineMissions(s, sourcesFor("e"), p, contracts, now)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "2 stages")
	assert.Contains(t, err.Error(), "999")

	err = CreatePipelineMissions(s, sourcesFor("e"), p, contracts, now)
	require.Error(t, err)
	ids, lerr := s.List()
	require.NoError(t, lerr)
	assert.Empty(t, ids, "no stage is stored when the counter cannot cover them all")

	seedCounter(t, root, now, "997")
	require.NoError(t, CheckPipelineMissions(s, sourcesFor("e"), p, contracts, now), "exactly enough IDs is enough")
}
