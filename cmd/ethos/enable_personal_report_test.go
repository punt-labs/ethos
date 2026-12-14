//go:build linux || darwin

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/testhelpers"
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
	record := filepath.Join(se.repo, ".punt-labs", "local", "ethos", "created-host")
	assert.FileExists(t, record, "enable created CLAUDE.local.md and records it")

	stdout, stderr, code = runCLI(t, se, "disable")
	require.Equal(t, 0, code, stderr)
	for _, want := range []string{"import", "permissions", "marker"} {
		assert.Contains(t, stdout, want, "disable prints a %s line:\n%s", want, stdout)
	}
	assert.NoFileExists(t, marker)
	assert.NoFileExists(t, host, "ethos created CLAUDE.local.md and it held only the import")
	assert.NoFileExists(t, record)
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

// A CLAUDE.local.md that existed before ethos, even an empty one, is never
// deleted: only a file ethos's own enable created is.
func TestCLI_PersonalDisableKeepsAnEmptyHostFileItDidNotCreate(t *testing.T) {
	if ethosBinary == "" {
		t.Skip("ethos binary not built")
	}
	se := enableSubprocessRepo(t)
	host := filepath.Join(se.repo, "CLAUDE.local.md")
	require.NoError(t, os.WriteFile(host, nil, 0o644))
	_, stderr, code := runCLI(t, se, "enable")
	require.Equal(t, 0, code, stderr)
	_, stderr, code = runCLI(t, se, "disable")
	require.Equal(t, 0, code, stderr)
	info, err := os.Stat(host)
	require.NoError(t, err, "a file that existed before enable was deleted")
	assert.Zero(t, info.Size())
	assert.NoFileExists(t, filepath.Join(se.repo, ".punt-labs", "local", "ethos", "created-host"))
}

// A personal enable then disable in a checkout that holds only the legacy
// managed .gitignore block leaves ethos off: the next commands do not run the
// full conversion, so no tracked file changes.
func TestCLI_PersonalDisableWithALegacyBlockLeavesTrackedFilesAlone(t *testing.T) {
	if ethosBinary == "" {
		t.Skip("ethos binary not built")
	}
	const legacy = "# ethos runtime (never track) — DES-058 live zone + mission locks\n.punt-labs/**/*.ethos-tmp*\n"
	se := enableSubprocessRepo(t)
	require.NoError(t, os.WriteFile(filepath.Join(se.repo, ".gitignore"), []byte(legacy), 0o644))
	id := filepath.Join(se.repo, ".punt-labs", "ethos", "identities", "x.yaml")
	require.NoError(t, os.MkdirAll(filepath.Dir(id), 0o755))
	require.NoError(t, os.WriteFile(id, []byte("name: X\nhandle: x\nkind: human\n"), 0o644))
	gitRunEnv(t, se.repo, se.env, "add", ".gitignore", ".punt-labs")
	gitRunEnv(t, se.repo, se.env, "commit", "-q", "-m", "init", "--no-verify")

	for _, args := range [][]string{{"enable"}, {"disable"}, {"doctor"}, {"whoami"}} {
		_, stderr, code := runCLI(t, se, args...)
		if args[0] == "enable" || args[0] == "disable" { // doctor and whoami exit by their findings
			require.Equal(t, 0, code, "%v: %s", args, stderr)
		}
	}
	got, err := os.ReadFile(filepath.Join(se.repo, ".gitignore"))
	require.NoError(t, err)
	assert.Equal(t, legacy, string(got), ".gitignore was rewritten after a personal disable")
	status := testhelpers.GitCommand("-C", se.repo, "status", "--porcelain", "--untracked-files=no")
	status.Env = se.env
	out, err := status.CombinedOutput()
	require.NoError(t, err, string(out))
	assert.Empty(t, strings.TrimSpace(string(out)), "a tracked file changed")
}

// A project enable in a checkout the user disabled personally leaves it off
// (TED-24); the command says so instead of claiming the checkout is on, and
// the marker stays.
func TestCLI_ProjectEnableSaysTheCheckoutStaysOffAfterAPersonalDisable(t *testing.T) {
	if ethosBinary == "" {
		t.Skip("ethos binary not built")
	}
	se := enableSubprocessRepo(t)
	for _, args := range [][]string{{"enable"}, {"disable"}} {
		_, stderr, code := runCLI(t, se, args...)
		require.Equal(t, 0, code, "%v: %s", args, stderr)
	}
	stdout, stderr, code := runCLI(t, se, "enable", "--scope", "project")
	require.Equal(t, 0, code, stderr)
	assert.Contains(t, stdout, "stays off")
	assert.Contains(t, stdout, ".punt-labs/local/ethos/disabled")
	assert.Contains(t, stdout, "`ethos enable`")
	assert.FileExists(t, filepath.Join(se.repo, ".punt-labs", "local", "ethos", "disabled"), "the marker is not deleted")
}

// A personal enable reports the disabled marker it deletes (TED-9), whether or
// not a shared marker is present, and says so when it has nothing to do under
// one.
func TestCLI_PersonalEnableReportsTheDisabledMarkerItDeletes(t *testing.T) {
	if ethosBinary == "" {
		t.Skip("ethos binary not built")
	}
	disabled := ".punt-labs/local/ethos/disabled"
	t.Run("personal path", func(t *testing.T) {
		se := enableSubprocessRepo(t)
		for _, args := range [][]string{{"enable"}, {"disable"}} {
			_, stderr, code := runCLI(t, se, args...)
			require.Equal(t, 0, code, "%v: %s", args, stderr)
		}
		stdout, stderr, code := runCLI(t, se, "enable")
		require.Equal(t, 0, code, stderr)
		assert.Contains(t, stdout, "deleted "+disabled)
		assert.NoFileExists(t, filepath.Join(se.repo, filepath.FromSlash(disabled)))
	})
	t.Run("shared marker present", func(t *testing.T) {
		se := enableSubprocessRepo(t)
		for _, args := range [][]string{{"enable", "--scope", "project"}, {"disable"}} {
			_, stderr, code := runCLI(t, se, args...)
			require.Equal(t, 0, code, "%v: %s", args, stderr)
		}
		require.FileExists(t, filepath.Join(se.repo, filepath.FromSlash(disabled)))
		stdout, stderr, code := runCLI(t, se, "enable")
		require.Equal(t, 0, code, stderr)
		assert.Contains(t, stdout, "deleted "+disabled)
		assert.NoFileExists(t, filepath.Join(se.repo, filepath.FromSlash(disabled)))

		stdout, stderr, code = runCLI(t, se, "enable")
		require.Equal(t, 0, code, stderr)
		assert.Contains(t, stdout, "nothing to change")
	})
}
