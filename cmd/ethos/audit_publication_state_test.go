//go:build linux || darwin

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/audit"
	"github.com/punt-labs/ethos/v4/internal/layout"
	"github.com/punt-labs/ethos/v4/internal/session"
)

const stateMission = "m-2026-11-04-001"

// gitIn runs git in root and returns its combined output.
func gitIn(t *testing.T, root string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "core.hooksPath=/dev/null", "-c", "commit.gpgsign=false", "-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid"}, args...)...)
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %v: %s", args, out)
	return string(out)
}

// commitPlain commits the named files without running any hook, as an earlier
// release (or a teammate) would have.
func commitPlain(t *testing.T, root string, rels ...string) {
	t.Helper()
	gitIn(t, root, append([]string{"add", "--"}, rels...)...)
	gitIn(t, root, "commit", "-q", "-m", "earlier commit")
}

// stateRepo returns a record: full repository ready for a hook commit.
func stateRepo(t *testing.T) (layout.Policy, string) {
	t.Helper()
	require.NotEmpty(t, ethosBinary, "acceptance requires the real CLI")
	p, _ := repositoryAuditCLI(t, "full")
	root := filepath.Dir(filepath.Dir(p.RecordRoot()))
	require.NoError(t, os.WriteFile(filepath.Join(p.RecordRoot(), "enabled"), nil, 0o600))
	return p, root
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
}

func missionRow(ts int64, session, detail string) string {
	return `{"ts":"` + audit.FormatLineTS(ts) + `","session":"` + session + `","mission":"` + stateMission + `","event":"note","detail":"` + detail + `","record":"full"}`
}

func headHas(t *testing.T, root, rel string) bool {
	t.Helper()
	cmd := exec.Command("git", "cat-file", "-e", "HEAD:"+filepath.ToSlash(rel))
	cmd.Dir = root
	return cmd.Run() == nil
}

// TestFullPublicationNeverTouchesACommittedChunk: a chunk another session (or
// machine) already committed is shared history. This machine's guard may find
// an address in it, but the seal must not untrack or delete it, and must
// leave a staged change to it alone and say the address is in history.
func TestFullPublicationNeverTouchesACommittedChunk(t *testing.T) {
	p, root := stateRepo(t)
	missions := filepath.Join(p.CheckoutRecordRoot(), "missions", stateMission)
	teammate := filepath.Join(missions, audit.MissionChunkFile("S2", 1000, 1000))
	writeFile(t, teammate, missionRow(1000, "S2", "mail "+withheldAddr)+"\n")
	mine := filepath.Join(audit.ArchiveRoot(p), "missions", stateMission, audit.MissionChunkFile("S1", 2000, 2000))
	require.NoError(t, audit.WriteLocalAtomic(p, mine, []byte(missionRow(2000, "S1", "clean")+"\n")))
	// This machine sealed the teammate's chunk too (a mission archive directory
	// holds every session's chunks), so its row is not pending.
	theirs := filepath.Join(audit.ArchiveRoot(p), "missions", stateMission, audit.MissionChunkFile("S2", 1000, 1000))
	require.NoError(t, audit.WriteLocalAtomic(p, theirs, []byte(missionRow(1000, "S2", "mail "+withheldAddr)+"\n")))
	teammateRel, err := filepath.Rel(root, teammate)
	require.NoError(t, err)
	commitPlain(t, root, teammateRel)

	withheldCommit(t, root, "a.go")

	assert.True(t, headHas(t, root, teammateRel), "%s was removed from the tree", teammateRel)
	_, err = os.Stat(teammate)
	assert.NoError(t, err, "%s was deleted from disk", teammateRel)
}

// TestFullPublicationBlocksAStagedChangeToACommittedChunkHoldingAnAddress: a
// staged change to a chunk of this session that is already in HEAD, and that
// holds an address, is not unstaged or deleted: the seal blocks the commit and
// names the command that restores HEAD's blob.
func TestFullPublicationBlocksAStagedChangeToACommittedChunkHoldingAnAddress(t *testing.T) {
	p, root := stateRepo(t)
	missions := filepath.Join(p.CheckoutRecordRoot(), "missions", stateMission)
	copyPath := filepath.Join(missions, audit.MissionChunkFile("S1", 1000, 1000))
	body := missionRow(1000, "S1", "mail "+withheldAddr) + "\n"
	require.NoError(t, audit.WriteLocalAtomic(p, filepath.Join(audit.ArchiveRoot(p), "missions", stateMission, audit.MissionChunkFile("S1", 1000, 1000)), []byte(body)))
	writeFile(t, copyPath, body)
	rel, err := filepath.Rel(root, copyPath)
	require.NoError(t, err)
	commitPlain(t, root, rel)
	edited := strings.Replace(body, `"event":"note"`, `"event":"note" `, 1)
	writeFile(t, copyPath, edited)
	gitIn(t, root, "add", "--", rel)

	requireBlocked(t, root, "a.go", "git restore --staged -- ':(top,literal)"+filepath.ToSlash(rel)+"'")

	_, err = os.Stat(copyPath)
	assert.NoError(t, err, "a committed copy is never deleted")
	assert.True(t, headHas(t, root, rel))
}

// TestFullPublicationBlocksOnlyOnAuditCopiesAndKeepsTheWorkTree: only a staged
// audit chunk the guard would change blocks the commit; the seal deletes no file.
// A local edit to the copy survives, and an agent-owned artifacts/*.jsonl is
// never an audit copy.
func TestFullPublicationBlocksOnlyOnAuditCopiesAndKeepsTheWorkTree(t *testing.T) {
	p, root := stateRepo(t)
	missions := filepath.Join(p.CheckoutRecordRoot(), "missions", stateMission)
	artifact := filepath.Join(missions, "artifacts", "out.jsonl")
	writeFile(t, artifact, missionRow(1500, "S1", "mail "+withheldAddr)+"\n")
	// A copy this session's stream wrote, holding an address, staged by an earlier
	// release, then edited locally after staging.
	staged := filepath.Join(missions, audit.MissionChunkFile("S1", 1000, 2000))
	stagedBody := missionRow(1000, "S1", "mail "+withheldAddr) + "\n" + missionRow(2000, "S1", "clean") + "\n"
	writeFile(t, staged, stagedBody)
	mine := filepath.Join(audit.ArchiveRoot(p), "missions", stateMission, audit.MissionChunkFile("S1", 1000, 2000))
	require.NoError(t, audit.WriteLocalAtomic(p, mine, []byte(stagedBody)))
	artifactRel, err := filepath.Rel(root, artifact)
	require.NoError(t, err)
	stagedRel, err := filepath.Rel(root, staged)
	require.NoError(t, err)
	gitIn(t, root, "add", "--", artifactRel, stagedRel)
	edited := strings.Replace(stagedBody, `"event":"note"`, `"event":"note" `, 1)
	writeFile(t, staged, edited)

	out := requireBlocked(t, root, "a.go", "git rm --cached -f -- ':(top,literal)"+filepath.ToSlash(stagedRel)+"'")

	assert.NotContains(t, out, artifactRel, "an artifact file is not an audit copy")
	body, err := os.ReadFile(staged)
	require.NoError(t, err, "a locally edited copy must survive")
	assert.Equal(t, edited, string(body))
	_, err = os.Stat(artifact)
	assert.NoError(t, err, "an artifact file is not an audit copy")
}

// TestFullPublicationNeverReplacesACopyWhoseNameWouldCollide: with only an
// interior row withheld, the clean copy has the same first and last timestamps
// as the full copy an earlier release published, so a name taken from the rows
// alone collides with different bytes. The seal only adds. A copy that is only
// staged holds an address and blocks the commit. A committed copy is history:
// the commit succeeds, the copy is untouched, it is reported as published before
// the current guard, and its clean rows, which it already holds, are not
// published again.
func TestFullPublicationNeverReplacesACopyWhoseNameWouldCollide(t *testing.T) {
	for _, committed := range []bool{false, true} {
		name := "staged"
		if committed {
			name = "committed"
		}
		t.Run(name, func(t *testing.T) {
			p, root := stateRepo(t)
			s := audit.Stream{Namespace: audit.SessionNS, Session: "fixture"}
			dir, err := audit.ArchiveDir(p, s, "2026-11-04")
			require.NoError(t, err)
			row := func(ts int64, tool, in string) string {
				return `{"ts":"` + audit.FormatLineTS(ts) + `","session":"fixture","tool":"` + tool + `","tool_input":{"` + in + `"},"record":"full"}`
			}
			chunk := []byte(row(1000, "Edit", `file_path":"a.go`) + "\n" + row(2000, "Grep", `pattern":"mail `+withheldAddr) + "\n" + row(3000, "Edit", `file_path":"b.go`) + "\n")
			require.NoError(t, audit.WriteLocalAtomic(p, filepath.Join(dir, audit.SessionChunkFile(1000, 3000)), chunk))
			rel, err := filepath.Rel(audit.ArchiveRoot(p), dir)
			require.NoError(t, err)
			old := filepath.Join(p.CheckoutRecordRoot(), rel, audit.SessionChunkFile(1000, 3000))
			writeFile(t, old, string(chunk))
			oldRel, err := filepath.Rel(root, old)
			require.NoError(t, err)
			if !committed {
				gitIn(t, root, "add", "--", oldRel)
				requireBlocked(t, root, "a.go", "git rm --cached -f -- ':(top,literal)"+filepath.ToSlash(oldRel)+"'")
				return
			}
			commitPlain(t, root, oldRel)

			out := withheldCommit(t, root, "a.go")

			assert.NotContains(t, out, "audit conflict")
			assert.Contains(t, out, "published before the current guard")
			assert.Equal(t, string(chunk), gitIn(t, root, "show", "HEAD:"+filepath.ToSlash(oldRel)), "the committed copy is untouched")
			// The committed copy already holds the clean rows at 1000 and 3000, so
			// they are published and are not staged again under names of their own.
			assert.Equal(t, filepath.ToSlash(oldRel), strings.TrimSpace(gitIn(t, root, "ls-tree", "-r", "--name-only", "HEAD", "--", filepath.ToSlash(filepath.Dir(oldRel)))),
				"no clean row is published a second time")
		})
	}
}

// TestMissionCloseIsTheFirstToReportAWithheldRow: under record: full, the
// command that first meets a row the guard would change prints the line, and
// the next seal is quiet. Before, the row was marked reported by a seal whose
// caller printed nothing, so no command ever showed it.
func TestMissionCloseIsTheFirstToReportAWithheldRow(t *testing.T) {
	se, _, p, id := terminalPolicyFixture(t, false)
	participant := session.Participant{AgentID: "lead"}
	require.NoError(t, session.NewStore(filepath.Join(se.home, ".punt-labs", "ethos")).CreateInCheckout(
		"terminal-policy", participant, participant, se.repo, se.repo, "fixture"))
	se.env = append(se.env, "ETHOS_SESSION=terminal-policy")
	config := filepath.Join(se.repo, ".punt-labs", "ethos.yaml")
	require.NoError(t, os.WriteFile(config, []byte("record: full\nagent: lead\n"), 0o600))
	input := filepath.Join(t.TempDir(), "result.yaml")
	require.NoError(t, os.WriteFile(input, []byte(fmt.Sprintf("mission: %s\nround: 1\nauthor: bwk\nverdict: pass\nconfidence: 0.9\nevidence:\n  - name: focused check\n    status: pass\n", id)), 0o600))
	_, stderr, exit := runCLI(t, se, "mission", "result", id, "--file", input)
	require.Equal(t, 0, exit, stderr)

	row := `{"ts":"` + audit.FormatLineTS(1000) + `","session":"S9","mission":"` + id + `","event":"note","detail":"mail ` + withheldAddr + `","record":"full"}`
	chunk := filepath.Join(audit.ArchiveRoot(p), "missions", id, audit.MissionChunkFile("S9", 1000, 1000))
	require.NoError(t, audit.WriteLocalAtomic(p, chunk, []byte(row+"\n")))

	_, stderr, exit = runCLI(t, se, "mission", "close", id)
	require.Equal(t, 0, exit, stderr)
	assert.Contains(t, stderr, "withheld 1 sealed audit row(s)", "mission close is the first to meet the row")

	_, stderr, exit = runCLI(t, se, "audit", "seal")
	require.Equal(t, 0, exit, stderr)
	assert.NotContains(t, stderr, "withheld", "the next seal is quiet")
}

// TestFullPublicationNamesTheWithheldRow: the withheld line names the row by
// its timestamp.
func TestFullPublicationNamesTheWithheldRow(t *testing.T) {
	p, root := stateRepo(t)
	s := audit.Stream{Namespace: audit.SessionNS, Session: "fixture"}
	dir, err := audit.ArchiveDir(p, s, "2026-11-04")
	require.NoError(t, err)
	dup := `{"ts":"` + audit.FormatLineTS(1000) + `","session":"fixture","tool":"Grep","tool_input":{"pattern":"mail ` + withheldAddr + `"},"record":"full"}`
	clean := `{"ts":"` + audit.FormatLineTS(2000) + `","session":"fixture","tool":"Edit","tool_input":{"file_path":"b.go"},"record":"full"}`
	require.NoError(t, audit.WriteLocalAtomic(p, filepath.Join(dir, audit.SessionChunkFile(1000, 2000)), []byte(dup+"\n"+clean+"\n")))

	out := withheldCommit(t, root, "a.go")

	assert.Contains(t, out, "withheld 1 sealed audit row(s)")
	assert.Contains(t, out, audit.FormatLineTS(1000), "the withheld row is named by its timestamp")
}

// TestFullPublicationWithholdsANonObjectInput: a sealed row whose tool_input is
// not an object has no hash or preview to rebuild; it is withheld.
func TestFullPublicationWithholdsANonObjectInput(t *testing.T) {
	p, root := stateRepo(t)
	s := audit.Stream{Namespace: audit.SessionNS, Session: "fixture"}
	dir, err := audit.ArchiveDir(p, s, "2026-11-04")
	require.NoError(t, err)
	odd := `{"ts":"` + audit.FormatLineTS(1000) + `","session":"fixture","tool":"Bash","tool_input":"ls","record":"full"}`
	clean := `{"ts":"` + audit.FormatLineTS(2000) + `","session":"fixture","tool":"Edit","tool_input":{"file_path":"b.go"},"record":"full"}`
	require.NoError(t, audit.WriteLocalAtomic(p, filepath.Join(dir, audit.SessionChunkFile(1000, 2000)), []byte(odd+"\n"+clean+"\n")))

	out := withheldCommit(t, root, "a.go")

	assert.Contains(t, out, "withheld 1 sealed audit row(s)")
}

// TestFullPublicationWithRowsInAnotherArchiveDirectory: a session with several
// dated archive directories, where the dirty row exists only in the directory
// the seal did not select, must not fail the pending-line guard on it. The
// row is sealed already; the commit succeeds.
func TestFullPublicationWithRowsInAnotherArchiveDirectory(t *testing.T) {
	p, root := stateRepo(t)
	sessions := filepath.Join(audit.ArchiveRoot(p), "sessions")
	first := filepath.Join(sessions, "2026-11-04-fixture")
	second := filepath.Join(sessions, "2026-11-05-fixture")
	dirty := `{"ts":"` + audit.FormatLineTS(1000) + `","session":"fixture","tool":"Grep","tool_input":{"pattern":"mail ` + withheldAddr + `"},"record":"full"}`
	clean := `{"ts":"` + audit.FormatLineTS(2000) + `","session":"fixture","tool":"Edit","tool_input":{"file_path":"example.go"},"record":"full"}`
	require.NoError(t, audit.WriteLocalAtomic(p, filepath.Join(first, audit.SessionChunkFile(2000, 2000)), []byte(clean+"\n")))
	require.NoError(t, audit.WriteLocalAtomic(p, filepath.Join(second, audit.SessionChunkFile(1000, 1000)), []byte(dirty+"\n")))

	out := withheldCommit(t, root, "a.go")

	assert.NotContains(t, out, "no longer matches", "the commit must not be blocked by a migration error")
	requireNoAddressInGit(t, root)
	assert.True(t, strings.Contains(gitIn(t, root, "log", "-1", "--format=%s"), "fixture a.go"))
}
