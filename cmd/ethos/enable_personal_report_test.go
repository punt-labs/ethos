//go:build linux || darwin

package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Personal enable and disable report every file they write or remove, as
// project scope does (TED-15: the command says what it changed).
func TestCLI_PersonalEnableAndDisableReportEveryFile(t *testing.T) {
	if ethosBinary == "" {
		t.Skip("ethos binary not built")
	}
	se := enableSubprocessRepo(t)
	host := filepath.Join(se.repo, "CLAUDE.local.md")
	guide := filepath.Join(se.repo, ".punt-labs", "local", "ethos", "CLAUDE.md")
	marker := filepath.Join(se.repo, ".punt-labs", "local", "ethos", "enabled")

	stdout, stderr, code := runCLI(t, se, "enable")
	require.Equal(t, 0, code, stderr)
	for _, want := range []string{"vendored", "import", "permissions", "marker"} {
		assert.Contains(t, stdout, want, "enable prints a %s line:\n%s", want, stdout)
	}
	assert.FileExists(t, guide)
	assert.FileExists(t, host)

	stdout, stderr, code = runCLI(t, se, "disable")
	require.Equal(t, 0, code, stderr)
	for _, want := range []string{"import", "permissions", "marker"} {
		assert.Contains(t, stdout, want, "disable prints a %s line:\n%s", want, stdout)
	}
	assert.NoFileExists(t, marker)
	assert.NoFileExists(t, host, "CLAUDE.local.md held only ethos's import and is removed")
	assert.Contains(t, stdout, "CLAUDE.local.md")
}

// A CLAUDE.local.md that existed before ethos keeps its other lines.
func TestCLI_PersonalDisableKeepsAHostFileThatHeldOtherLines(t *testing.T) {
	if ethosBinary == "" {
		t.Skip("ethos binary not built")
	}
	se := enableSubprocessRepo(t)
	host := filepath.Join(se.repo, "CLAUDE.local.md")
	require.NoError(t, os.WriteFile(host, []byte("my note\n"), 0o644))
	_, stderr, code := runCLI(t, se, "enable")
	require.Equal(t, 0, code, stderr)
	_, stderr, code = runCLI(t, se, "disable")
	require.Equal(t, 0, code, stderr)
	data, err := os.ReadFile(host)
	require.NoError(t, err)
	assert.Equal(t, "my note\n", string(data))
}
