//go:build linux || darwin

package repair

import (
	"context"
	"crypto/sha256"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/audit"
)

func TestStreamLockPath(t *testing.T) {
	p := fixture(t)
	session := audit.Stream{Namespace: audit.SessionNS, Session: "s"}
	wantSession, err := p.LockPath("audit-stream", session.Key())
	require.NoError(t, err)

	cases := []struct {
		name    string
		rel     string
		want    string
		wantErr bool
	}{
		{"session chunk", "sessions/2026-11-04-s/" + audit.SessionChunkFile(1, 2), wantSession, false},
		{"session dir too short", "sessions/short/" + audit.SessionChunkFile(1, 2), "", true},
		{"mission chunk", "missions/m-2026-11-04-001/" + audit.MissionChunkFile("s", 1, 2), "", false},
		{"mission file that is no chunk", "missions/m-2026-11-04-001/reflections.yaml", "", true},
		{"wrong depth", "sessions/2026-11-04-s", "", true},
		{"unknown family", "identities/a/b", "", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := StreamLockPath(p, c.rel)
			if c.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			if c.want != "" {
				assert.Equal(t, c.want, got)
			}
			assert.NotEmpty(t, got)
		})
	}
}

func TestItemSHA256IsTheInventoriedDigest(t *testing.T) {
	p := fixture(t)
	body := `{"event":"x"}` + "\n"
	path := filepath.Join(p.RecordRoot(), "sessions", "2026-11-04-s", "audit.jsonl")
	put(t, path, body)

	plan, err := Inventory(context.Background(), p)
	require.NoError(t, err)
	require.Len(t, plan.Items, 1)
	assert.Equal(t, sha256.Sum256([]byte(body)), plan.Items[0].SHA256())
}
