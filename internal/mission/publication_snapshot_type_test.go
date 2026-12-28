package mission

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Publication judges an empty write set by the mission's type, as the store
// does when it writes the contract.
func TestPublicationSnapshotEmptyWriteSetFollowsMissionType(t *testing.T) {
	const override = "name: review\nallow_empty_write_set: true\nbudget_default:\n  rounds: 1\n"

	tests := []struct {
		name     string
		typ      string
		override string
		wantErr  string
	}{
		{name: "built-in type that allows it", typ: "git"},
		{name: "repository override that allows it", typ: "review", override: override},
		{name: "type that requires a write set", typ: "implement", wantErr: "write_set must contain at least one entry"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, dir := publicationStore(t)
			if tt.override != "" {
				publicationWrite(t, filepath.Join(s.repoRoot, ".punt-labs", "ethos", "archetypes", tt.typ+".yaml"), []byte(tt.override))
			}
			path := filepath.Join(dir, "contract.yaml")
			data, err := os.ReadFile(path)
			require.NoError(t, err)
			c, err := DecodeContractStrict(data, publicationID)
			require.NoError(t, err)
			c.Type, c.WriteSet = tt.typ, nil
			publicationWrite(t, path, publicationYAML(t, *c))

			snapshot, err := s.SnapshotSelection(context.Background(), []string{publicationID}, nil)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			// Verifiers call this with no store, so no type files.
			assert.NoError(t, ValidatePublicationSnapshot(snapshot))
		})
	}
}
