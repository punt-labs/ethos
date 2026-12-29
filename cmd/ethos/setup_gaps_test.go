//go:build linux || darwin

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A gap in a file setup does not copy is named, and setup finishes.
func TestSetup_WarnsOfGapsItDoesNotCopy(t *testing.T) {
	for _, tc := range []struct{ name, file, body, want string }{
		{
			"outside identity", "identities/zed.yaml", "name: Zed\nhandle: zed\nkind: agent\npersonality: zed-only\n",
			`.punt-labs/ethos/identities/zed.yaml names personalities/zed-only, which the repository lacks`,
		},
		{
			"manifest check", ".vendor.yaml", "version: 1\nchecks: [zed-c]\n",
			`.punt-labs/ethos/.vendor.yaml names check-set/zed-c, which the repository lacks`,
		},
		{
			"manifest extension", ".vendor.yaml", "version: 1\nidentities:\n  - handle: zed\n    ext: [beadle.yaml, vox.yaml]\n",
			".punt-labs/ethos/.vendor.yaml names extension file identities/zed.ext/vox.yaml, which the repository lacks",
		},
	} {
		for _, dev := range []struct{ name, answers, handle string }{
			{"first developer", janeAnswers, "jane"},
			{"second developer", bobAnswers, "bob"},
		} {
			t.Run(tc.name+"/"+dev.name, func(t *testing.T) {
				home, repo := setupTestEnv(t)
				writeSetupFile(t, filepath.Join(home, ".punt-labs", "ethos", "personalities", "zed-only.md"), "# Zed\n")
				ethos := filepath.Join(repo, ".punt-labs", "ethos")
				if dev.handle == "bob" {
					mustSetup(t, janeAnswers)
				}
				writeSetupFile(t, filepath.Join(ethos, filepath.FromSlash(tc.file)), tc.body)

				stderr := mustSetup(t, dev.answers)

				assert.Equal(t, 1, strings.Count(stderr, "ethos: warning: "+tc.want), "stderr: %s", stderr)
				assert.FileExists(t, filepath.Join(ethos, "identities", dev.handle+".yaml"))
				assert.FileExists(t, filepath.Join(ethos, "teams", "foundation.yaml"))
				_, err := os.Stat(filepath.Join(repo, ".claude", "agents"))
				require.NoError(t, err)
			})
		}
	}
}
