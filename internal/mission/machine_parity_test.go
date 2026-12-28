package mission_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/punt-labs/ethos/v4/internal/mission"
	"github.com/punt-labs/ethos/v4/internal/resolve"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// mission cannot import resolve, so machineLayer reads the repository's
// configuration itself. It accepts and refuses what resolve does, and reads
// the machine store exactly when resolve's resolution is layered.
func TestMachineLayerAgreesWithResolve(t *testing.T) {
	const current, legacy = ".punt-labs/ethos.yaml", ".punt-labs/ethos/config.yaml"
	files := func(path, body string) map[string]string { return map[string]string{path: body} }
	tests := []struct {
		name  string
		files map[string]string
		link  string // a dangling symlink at this path
	}{
		{name: "no config"},
		{name: "empty file", files: files(current, "")},
		{name: "null document", files: files(current, "null\n")},
		{name: "layered", files: files(current, "resolution: layered\n")},
		{name: "repo-only", files: files(current, "resolution: repo-only\n")},
		{name: "legacy repo-only", files: files(legacy, "resolution: repo-only\n")},
		{name: "current wins over legacy", files: map[string]string{current: "agent: a\n", legacy: "resolution: repo-only\n"}},
		{name: "unknown resolution", files: files(current, "resolution: repo_only\n")},
		{name: "resolution is a number", files: files(current, "resolution: 5\n")},
		{name: "resolution is a list", files: files(current, "resolution: [a]\n")},
		{name: "not yaml", files: files(current, "resolution: [\n")},
		{name: "a list document", files: files(current, "- a\n")},
		{name: "a scalar document", files: files(current, "repo-only\n")},
		{name: "duplicate resolution", files: files(current, "resolution: layered\nresolution: repo-only\n")},
		{name: "duplicate unknown key", files: files(current, "x: 1\nx: 2\n")},
		{name: "unknown key", files: files(current, "x: 1\n")},
		{name: "record full", files: files(current, "record: full\n")},
		{name: "record empty", files: files(current, "record: \"\"\n")},
		{name: "record unknown", files: files(current, "record: everything\n")},
		{name: "record null", files: files(current, "record:\n")},
		{name: "record a number", files: files(current, "record: 1\n")},
		{name: "record a list", files: files(current, "record: [full]\n")},
		{name: "record by alias", files: files(current, "x: &r full\nrecord: *r\n")},
		{name: "tracker", files: files(current, "tracker: \"Linear: PL\"\n")},
		{name: "tracker null", files: files(current, "tracker:\n")},
		{name: "tracker a number", files: files(current, "tracker: 7\n")},
		{name: "tracker two lines", files: files(current, "tracker: \"a\\nb\"\n")},
		{name: "tracker line separator", files: files(current, "tracker: \"a\\u2028b\"\n")},
		{name: "depth a word", files: files(current, "max_delegation_depth: deep\n")},
		{name: "depth a number", files: files(current, "max_delegation_depth: 3\n")},
		{name: "agent a list", files: files(current, "agent: [a]\n")},
		{name: "team a map", files: files(current, "team: {a: b}\n")},
		{name: "active_bundle a list", files: files(current, "active_bundle: [a]\n")},
		{name: "checks a list", files: files(current, "checks: [a]\n")},
		{name: "dangling config", link: current},
		{name: "dangling legacy config", link: legacy},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			repo, global := t.TempDir(), t.TempDir()
			for rel, body := range tc.files {
				path := filepath.Join(repo, rel)
				require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
				require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
			}
			if tc.link != "" {
				path := filepath.Join(repo, tc.link)
				require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
				require.NoError(t, os.Symlink(path+".gone", path))
			}

			cfg, err := resolve.ConfigOf(repo)
			var mode string
			if err == nil {
				mode, err = resolve.ResolutionFromConfig(cfg)
			}
			got, gotErr := mission.MachineLayer(filepath.Join(repo, ".punt-labs", "ethos"), global)

			if err != nil {
				assert.Error(t, gotErr, "resolve refuses: %v", err)
				assert.Empty(t, got)
				return
			}
			require.NoError(t, gotErr, "resolve accepts")
			want := global
			if mode == resolve.ResolutionRepoOnly {
				want = ""
			}
			assert.Equal(t, want, got)
		})
	}
}
