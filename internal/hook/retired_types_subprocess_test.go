//go:build linux || darwin

package hook

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/punt-labs/ethos/v4/internal/mission"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// A mission stored with a type ethos no longer ships still loads, lists and
// shows on a host that has only what `ethos seed` writes today, and no new
// mission can be created with that type.
func TestSubprocess_RetiredMissionTypes(t *testing.T) {
	require.NotEmpty(t, ethosBinary, "ethos binary was not built")
	se := setupSubprocessEnv(t)

	run := func(args ...string) (string, error) {
		cmd := exec.Command(ethosBinary, args...)
		cmd.Dir = se.repo
		cmd.Env = se.env
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	out, err := run("seed")
	require.NoError(t, err, out)

	retired := []struct {
		typ      string
		writeSet []string
	}{
		{"audit", nil},
		{"design", []string{"docs/x.md"}},
		{"orchestrate", nil},
		{"report", nil},
		{"test", []string{"x_test.go"}},
	}
	ids := make(map[string]string, len(retired))
	for i, r := range retired {
		assert.NoFileExists(t, filepath.Join(se.home, ".punt-labs", "ethos", "archetypes", r.typ+".yaml"))

		id := "m-2026-09-06-00" + string(rune('1'+i))
		ids[r.typ] = id
		data, err := yaml.Marshal(&mission.Contract{
			MissionID:       id,
			Status:          mission.StatusClosed,
			Type:            r.typ,
			CreatedAt:       "2026-09-06T11:00:00Z",
			UpdatedAt:       "2026-09-06T12:00:00Z",
			ClosedAt:        "2026-09-06T12:00:00Z",
			Leader:          "claude",
			Worker:          "bwk",
			Evaluator:       mission.Evaluator{Handle: "djb", PinnedAt: "2026-09-06T11:00:00Z"},
			WriteSet:        r.writeSet,
			SuccessCriteria: []string{"done"},
			Budget:          mission.Budget{Rounds: 1},
			CurrentRound:    1,
			Context:         "stored before the type was retired",
		})
		require.NoError(t, err)
		path := mission.RepoStatePath(se.repo, "missions", id, "contract.yaml")
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, data, 0o600))
	}

	list, err := run("mission", "list", "--status", "all")
	require.NoError(t, err, list)
	for typ, id := range ids {
		assert.Contains(t, list, id, "list names the %s mission", typ)
		out, err := run("mission", "show", id)
		assert.NoError(t, err, "show %s mission: %s", typ, out)
		assert.Contains(t, out, id)

		// Both ways of making a mission refuse the type, by name, and
		// neither offers a retired type among those available.
		file := filepath.Join(se.repo, ".tmp", typ+".yaml")
		require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o700))
		require.NoError(t, os.WriteFile(file, []byte("type: "+typ+`
leader: claude
worker: bwk
evaluator:
  handle: test-agent
write_set:
  - x.md
success_criteria:
  - done
budget:
  rounds: 1
context: new work
`), 0o600))
		for _, args := range [][]string{
			{"mission", "create", "--file", file},
			{"mission", "dispatch", "--type", typ, "--worker", "bwk", "--evaluator", "test-agent",
				"--write-set", "x.md", "--criteria", "done", "--context", "new work"},
		} {
			out, err := run(args...)
			assert.Error(t, err, "%s: a new %s mission was made", args[1], typ)
			assert.Contains(t, out, `unknown mission type "`+typ+`"`, args[1])
			_, available, found := strings.Cut(out, "available archetypes: ")
			assert.True(t, found, out)
			for _, r := range retired {
				assert.NotContains(t, available, r.typ, "%s offers a retired type", args[1])
			}
		}
	}

	pipelines, err := run("mission", "pipeline", "list")
	require.NoError(t, err, pipelines)
	for _, name := range []string{"coe", "coverage", "docs", "formal", "full", "product", "quick", "standard"} {
		assert.NotRegexp(t, `(?m)^`+name+`\s`, pipelines, "retired template listed")
	}
}
