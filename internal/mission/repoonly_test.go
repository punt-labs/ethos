package mission

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Under resolution: repo-only the machine store answers for neither a
// template nor a mission type; otherwise it does.
func TestStoresReadTheMachineLayerOnlyWhenTheRepositoryAllowsIt(t *testing.T) {
	tests := []struct {
		name   string
		config string
		want   bool
	}{
		{name: "no config", config: "", want: true},
		{name: "layered", config: "resolution: layered\n", want: true},
		{name: "repo-only", config: "resolution: repo-only\n", want: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			repo, global := t.TempDir(), t.TempDir()
			ethos := filepath.Join(repo, ".punt-labs", "ethos")
			require.NoError(t, os.MkdirAll(ethos, 0o700))
			require.NoError(t, os.WriteFile(filepath.Join(repo, ".punt-labs", "ethos.yaml"), []byte(tc.config), 0o600))
			writePipelineFile(t, global, "machine-only", strings.Replace(standardPipelineYAML, "name: standard", "name: machine-only", 1))
			writeArchetypeFile(t, global, "machine-type", "name: machine-type\n")

			ps := NewPipelineStore(ethos, global)
			names, err := ps.List()
			require.NoError(t, err)
			assert.Equal(t, tc.want, slices.Contains(names, "machine-only"), "listed: %v", names)
			assert.Equal(t, tc.want, exists(t, ps, "machine-only"))
			_, err = ps.Load("machine-only")
			assert.Equal(t, tc.want, err == nil, "Load: %v", err)

			as := NewArchetypeStore(ethos, global)
			types, err := as.List()
			require.NoError(t, err)
			assert.Equal(t, tc.want, slices.Contains(types, "machine-type"), "listed: %v", types)
			assert.Equal(t, tc.want, exists(t, as, "machine-type"))
			_, err = as.Load("machine-type")
			assert.Equal(t, tc.want, err == nil, "Load: %v", err)
		})
	}
}
