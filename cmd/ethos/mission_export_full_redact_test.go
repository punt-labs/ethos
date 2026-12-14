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

// TestMissionExportFull_RedactsPlantedValues plants a home path, an address and
// a credential in the contract and a reflection, as an older ethos could have
// left them, and runs the real binary. The fixture's delegation prompt already
// holds a home path and a token; its digest is captured, so the test cannot
// edit it in place. Nothing planted may reach an exported file. It is the byte
// test behind the writer coverage scan's claim about the export row: the scan
// checks that the export's bytes come from a redactor, this checks what the
// redactor does to them.
func TestMissionExportFull_RedactsPlantedValues(t *testing.T) {
	se, s, id := fullExportFixture(t)
	p, ok := s.RepositoryPolicy()
	require.True(t, ok)
	secret := "ghp_" + strings.Repeat("a1B2", 9)
	address := "jane@example.com"
	leak := filepath.Join(se.home, "work", "notes") + " " + address + " " + secret

	plant := func(path, from, to string) {
		t.Helper()
		raw, err := os.ReadFile(path)
		require.NoError(t, err)
		require.Contains(t, string(raw), from, "%s must hold the text to replace", path)
		require.NoError(t, os.WriteFile(path, []byte(strings.Replace(string(raw), from, to, 1)), 0o600))
	}
	plant(filepath.Join(p.RecordRoot(), "missions", id, "contract.yaml"), "- checked", "- '"+leak+"'")
	trace := filepath.Join(p.LocalRoot(), "trace", "missions", id)
	plant(filepath.Join(trace, "reflection-1.yaml"), "private-reflection-signal", "'private-reflection-signal "+leak+"'")

	_, stderr, exit := runCLI(t, se, "mission", "export", id, "--full", "--dir", "exported")
	require.Equal(t, 0, exit, stderr)

	var all strings.Builder
	files := map[string]bool{}
	err := filepath.WalkDir(filepath.Join(se.repo, "exported"), func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		files[entry.Name()] = true
		b, rerr := os.ReadFile(path)
		all.Write(b)
		return rerr
	})
	require.NoError(t, err)
	for _, name := range []string{id + ".contract.yaml", "prompt.md", "reflections.yaml"} {
		assert.True(t, files[name], "export --full must write %s; wrote %v", name, files)
	}
	for _, planted := range []string{se.home, address, secret, "ghp_abcdefghijklmnopqrstuvwxyz0123456789abcd"} {
		assert.NotContains(t, all.String(), planted, "a planted value reached an exported file")
	}
	assert.Contains(t, all.String(), "private-prompt-signal", "redaction must keep the text around a leak")
	assert.Contains(t, all.String(), "private-reflection-signal")
}
