//go:build linux || darwin

package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/audit"
	hooks "github.com/punt-labs/ethos/v4/plugin/hooks"
)

const withheldAddr = "alice@example.com"

// withheldCommit stages a new source file in root and commits it through the
// real pre-commit hook and the built binary. It returns the combined output.
func withheldCommit(t *testing.T, root, name string) string {
	t.Helper()
	bin, hookDir := t.TempDir(), t.TempDir()
	require.NoError(t, os.Symlink(ethosBinary, filepath.Join(bin, "ethos")))
	require.NoError(t, os.WriteFile(filepath.Join(hookDir, "pre-commit"), hooks.PreCommit, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(root, name), []byte("package fixture\n"), 0o600))
	add := exec.Command("git", "add", "--", name)
	add.Dir = root
	out, err := add.CombinedOutput()
	require.NoError(t, err, "%s", out)
	cmd := exec.Command("git", "-c", "core.hooksPath="+hookDir, "-c", "commit.gpgsign=false", "-c", "user.name=fixture", "commit", "-m", "fixture "+name)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"))
	out, err = cmd.CombinedOutput()
	require.NoError(t, err, "the commit must not be blocked: %s", out)
	return string(out)
}

// requireNoAddressInGit fails if any blob of HEAD holds the address.
func requireNoAddressInGit(t *testing.T, root string) {
	t.Helper()
	cmd := exec.Command("git", "grep", "-l", withheldAddr, "HEAD")
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	require.True(t, errors.As(err, &exit) && exit.ExitCode() == 1, "an address reached git: %s", out)
}

// requireLocalArchiveHolds fails unless the stream's archive still holds the
// address, in the row that was withheld from publication.
func requireLocalArchiveHolds(t *testing.T, p interface{ RecordRoot() string }, dir string) {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "audit-*.jsonl"))
	require.NoError(t, err)
	require.NotEmpty(t, files)
	var all strings.Builder
	for _, f := range files {
		b, err := os.ReadFile(f)
		require.NoError(t, err)
		all.Write(b)
	}
	assert.Contains(t, all.String(), withheldAddr, "the local archive keeps the row")
}

// TestFullPublicationWithholdsSealedRowsTheGuardWouldChange: a sealed row an
// earlier release wrote can hold an address in a field that release did not
// sweep (a Grep pattern). Under record: full that row is withheld from
// publication, stays in the local archive, and neither blocks the commit nor
// stops clean rows in the same chunk from being published.
func TestFullPublicationWithholdsSealedRowsTheGuardWouldChange(t *testing.T) {
	require.NotEmpty(t, ethosBinary, "acceptance requires the real CLI")
	p, s := repositoryAuditCLI(t, "full")
	root := filepath.Dir(filepath.Dir(p.RecordRoot()))
	require.NoError(t, os.WriteFile(filepath.Join(p.RecordRoot(), "enabled"), nil, 0o600))
	dir, err := audit.ArchiveDir(p, s, "2026-11-04")
	require.NoError(t, err)
	dirty := `{"ts":"` + audit.FormatLineTS(1000) + `","session":"fixture","tool":"Grep","tool_input":{"pattern":"mail ` + withheldAddr + `"},"record":"full"}`
	clean := `{"ts":"` + audit.FormatLineTS(2000) + `","session":"fixture","tool":"Edit","tool_input":{"file_path":"example.go"},"record":"full"}`
	require.NoError(t, audit.WriteLocalAtomic(p, filepath.Join(dir, audit.SessionChunkFile(1000, 2000)), []byte(dirty+"\n"+clean+"\n")))

	out := withheldCommit(t, root, "a.go")
	assert.Contains(t, out, "withheld 1 sealed audit row(s)")
	requireNoAddressInGit(t, root)
	requireLocalArchiveHolds(t, p, dir)

	files, err := filepath.Glob(filepath.Join(p.CheckoutRecordRoot(), "sessions", "*", "audit-*.jsonl"))
	require.NoError(t, err)
	require.Len(t, files, 1, "the chunk holding only the clean row was published")
	body, err := os.ReadFile(files[0])
	require.NoError(t, err)
	assert.Contains(t, string(body), `"tool":"Edit"`)
	assert.NotContains(t, string(body), withheldAddr)

	out = withheldCommit(t, root, "b.go")
	assert.NotContains(t, out, "withheld", "a later commit does not report the same row again")
	requireNoAddressInGit(t, root)
}

// TestFullPublicationBlocksAStagedCopyHoldingAnAddress: the previous release
// under record: full already staged an eligible copy of the whole chunk,
// including a row whose address it did not sweep. The next commit must not
// carry that copy, and the seal does not edit the user's index: it blocks the
// commit and names the command that unstages the copy. The local archive keeps
// the original row, and once the copy is unstaged the next commit publishes the
// clean row.
func TestFullPublicationBlocksAStagedCopyHoldingAnAddress(t *testing.T) {
	require.NotEmpty(t, ethosBinary, "acceptance requires the real CLI")
	p, s := repositoryAuditCLI(t, "full")
	root := filepath.Dir(filepath.Dir(p.RecordRoot()))
	require.NoError(t, os.WriteFile(filepath.Join(p.RecordRoot(), "enabled"), nil, 0o600))
	dir, err := audit.ArchiveDir(p, s, "2026-11-04")
	require.NoError(t, err)
	dirty := `{"ts":"` + audit.FormatLineTS(1000) + `","session":"fixture","tool":"Grep","tool_input":{"pattern":"mail ` + withheldAddr + `"},"record":"full"}`
	clean := `{"ts":"` + audit.FormatLineTS(2000) + `","session":"fixture","tool":"Edit","tool_input":{"file_path":"example.go"},"record":"full"}`
	chunk := []byte(dirty + "\n" + clean + "\n")
	require.NoError(t, audit.WriteLocalAtomic(p, filepath.Join(dir, audit.SessionChunkFile(1000, 2000)), chunk))

	// The old release's copy: the whole chunk, at the path it chose.
	rel, err := filepath.Rel(audit.ArchiveRoot(p), dir)
	require.NoError(t, err)
	stale := filepath.Join(p.CheckoutRecordRoot(), rel, audit.SessionChunkFile(1000, 2000))
	require.NoError(t, os.MkdirAll(filepath.Dir(stale), 0o700))
	require.NoError(t, os.WriteFile(stale, chunk, 0o600))
	staleRel, err := filepath.Rel(root, stale)
	require.NoError(t, err)
	add := exec.Command("git", "add", "--", staleRel)
	add.Dir = root
	out, err := add.CombinedOutput()
	require.NoError(t, err, "%s", out)

	requireBlocked(t, root, "a.go", "git rm --cached -f -- ':(top,literal)"+filepath.ToSlash(staleRel)+"'")
	gitIn(t, root, "rm", "-q", "--cached", "--", staleRel)

	withheldCommit(t, root, "b.go")

	requireNoAddressInGit(t, root)
	requireLocalArchiveHolds(t, p, dir)
	ls := exec.Command("git", "ls-tree", "-r", "--name-only", "HEAD")
	ls.Dir = root
	tree, err := ls.CombinedOutput()
	require.NoError(t, err, "%s", tree)
	assert.NotContains(t, string(tree), filepath.ToSlash(staleRel), "the dirty staged copy was committed")
	files, err := filepath.Glob(filepath.Join(p.CheckoutRecordRoot(), "sessions", "*", "audit-*.jsonl"))
	require.NoError(t, err)
	var published strings.Builder
	for _, f := range files {
		fr, err := filepath.Rel(root, f)
		require.NoError(t, err)
		show := exec.Command("git", "show", "HEAD:"+filepath.ToSlash(fr))
		show.Dir = root
		b, err := show.CombinedOutput()
		if err == nil {
			published.Write(b)
		}
	}
	assert.Contains(t, published.String(), `"tool":"Edit"`, "the clean row reaches the commit")
}

// TestFullPublicationUpgradeFromThePreviousRelease starts from the audit chunk
// the v4.22.1 corpus holds (written by the release before the address sweep
// grew), consented to full, with one row carrying an address in a field that
// release left alone.
func TestFullPublicationUpgradeFromThePreviousRelease(t *testing.T) {
	require.NotEmpty(t, ethosBinary, "acceptance requires the real CLI")
	const name = "audit-1794198162851372000-1794198163395301000.jsonl"
	src := filepath.Join("..", "..", "internal", "autorepair", "testdata", "corpus", "v4.22.1", "repo",
		".punt-labs", "local", "ethos", "trace", "sessions", "2026-11-09-sess-corpus-0001", name)
	raw, err := os.ReadFile(src)
	require.NoError(t, err)
	body := strings.ReplaceAll(string(raw), `"record":"blame"`, `"record":"full"`)
	lines := strings.Split(strings.TrimRight(body, "\n"), "\n")
	require.Len(t, lines, 3)
	lines[1] = strings.Replace(lines[1], `"tool":"Bash","tool_input":{"command":"cat ~/.netrc; echo [redacted-secret] 2"}`,
		`"tool":"Grep","tool_input":{"pattern":"mail `+withheldAddr+`"}`, 1)
	require.Contains(t, lines[1], withheldAddr)

	p, _ := repositoryAuditCLI(t, "full")
	root := filepath.Dir(filepath.Dir(p.RecordRoot()))
	require.NoError(t, os.WriteFile(filepath.Join(p.RecordRoot(), "enabled"), nil, 0o600))
	s := audit.Stream{Namespace: audit.SessionNS, Session: "sess-corpus-0001"}
	dir, err := audit.ArchiveDir(p, s, "2026-11-09")
	require.NoError(t, err)
	require.NoError(t, audit.WriteLocalAtomic(p, filepath.Join(dir, name), []byte(strings.Join(lines, "\n")+"\n")))

	out := withheldCommit(t, root, "a.go")
	assert.Contains(t, out, "withheld 1 sealed audit row(s)")
	requireNoAddressInGit(t, root)
	requireLocalArchiveHolds(t, p, dir)
	files, err := filepath.Glob(filepath.Join(p.CheckoutRecordRoot(), "sessions", "*", "audit-*.jsonl"))
	require.NoError(t, err)
	require.NotEmpty(t, files, "the two clean rows were published")
	published, err := os.ReadFile(files[0])
	require.NoError(t, err)
	assert.Contains(t, string(published), "echo [redacted-secret] 1")
	assert.NotContains(t, string(published), withheldAddr)
}
