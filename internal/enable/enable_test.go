package enable

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/punt-labs/ethos/v4/internal/claudemd"
	"github.com/punt-labs/ethos/v4/internal/testhelpers"
	"github.com/punt-labs/ethos/v4/plugin/hooks"
)

// TestMain isolates HOME so the claudemd per-user lock dir
// (~/.punt-labs/ethos/locks) lands in a temp dir, not the developer's real
// home, when a test enables/disables a repo.
func TestMain(m *testing.M) {
	testhelpers.MustIsolateGit() // no inherited GIT_DIR; temp dirs stop at the temp root
	home, err := os.MkdirTemp("", "enable-home-*")
	if err != nil {
		panic(err)
	}
	_ = os.Setenv("HOME", home)
	code := m.Run()
	_ = os.RemoveAll(home)
	os.Exit(code)
}

func gitRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir := physicalTempDir(t)
	gitRun(t, dir, "init", "-q")
	gitRun(t, dir, "config", "user.email", "test@example.com")
	gitRun(t, dir, "config", "user.name", "test")
	gitRun(t, dir, "config", "commit.gpgsign", "false")
	return dir
}

// Direct package APIs consume physical roots, like the production resolver.
// macOS temporary roots can otherwise retain /var or /tmp symlink ancestors.
func physicalTempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func gitRun(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := testhelpers.GitCommand(append([]string{"-C", dir}, args...)...)
	// Neutralize the session's env-injected git config (GIT_CONFIG_COUNT with
	// commit.gpgsign=true and a signing key) — it has the highest precedence
	// and would force gpg signing, which fails under the isolated test HOME.
	cmd.Env = append(cmd.Env,
		"GIT_CONFIG_COUNT=0",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_SYSTEM=/dev/null")
	var errb bytes.Buffer
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		t.Fatalf("git %s: %v: %s", strings.Join(args, " "), err, errb.String())
	}
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("reading %s: %v", p, err)
	}
	return string(data)
}

func TestEnableDepositsFourArtifacts(t *testing.T) {
	dir := gitRepo(t)
	if err := os.WriteFile(filepath.Join(dir, "CLAUDE.md"), []byte("# repo prose\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rep, err := Enable(dir)
	if err != nil {
		t.Fatalf("Enable: %v", err)
	}
	if !exists(filepath.Join(dir, guideRel)) {
		t.Error("guide not deposited")
	}
	if !exists(filepath.Join(dir, setupRel)) {
		t.Error("setup playbook not deposited")
	}
	if !exists(filepath.Join(dir, manifestRel)) {
		t.Error("manifest not deposited")
	}
	if !exists(filepath.Join(dir, markerRel)) {
		t.Error("marker not written")
	}
	claude := readFile(t, filepath.Join(dir, "CLAUDE.md"))
	if strings.Count(claude, CanonicalImport) != 1 {
		t.Errorf("import line count = %d, want 1", strings.Count(claude, CanonicalImport))
	}
	if !strings.HasPrefix(claude, "# repo prose\n") {
		t.Error("host prose not preserved")
	}
	pre := readFile(t, filepath.Join(dir, ".git", "hooks", "pre-commit"))
	if !strings.Contains(pre, "# --- BEGIN "+hooks.SealTag) {
		t.Error("seal section not chained")
	}
	cm := readFile(t, filepath.Join(dir, ".git", "hooks", "commit-msg"))
	if !strings.Contains(cm, "# --- BEGIN "+hooks.TrailerTag) {
		t.Error("trailer section not chained")
	}
	if rep.Hint == "" {
		t.Error("expected a setup hint when config is absent")
	}
}

func TestEnableLeavesNewMarkerAbsentWhenImportFails(t *testing.T) {
	dir := gitRepo(t)
	pre := filepath.Join(dir, ".git", "hooks", "pre-commit")
	const original = "#!/bin/sh\necho original\n"
	if err := os.WriteFile(pre, []byte(original), 0o700); err != nil {
		t.Fatal(err)
	}
	io := defaultGitignoreIO()
	rename := io.rename
	io.rename = func(src, dst string) error {
		if err := rename(src, dst); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dir, "CLAUDE.md"), []byte("```\n"), 0o644)
	}
	if _, err := enableTo(dir, dir, io); err == nil {
		t.Fatal("enable unexpectedly accepted an unclosed fence")
	}
	if exists(filepath.Join(dir, markerRel)) {
		t.Error("enable wrote a marker before completing the import")
	}
	for _, rel := range []string{guideRel, setupRel, manifestRel, ".gitignore", ".git/hooks/commit-msg", ".claude/settings.json"} {
		if exists(filepath.Join(dir, rel)) {
			t.Errorf("failed enable left %s behind", rel)
		}
	}
	if got := readFile(t, pre); got != original {
		t.Errorf("hook was not restored: %q", got)
	}
	info, err := os.Stat(pre)
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("hook mode was not restored: %v, %v", info, err)
	}
	if got := readFile(t, filepath.Join(dir, "CLAUDE.md")); got != "```\n" {
		t.Errorf("untouched import host changed: %q", got)
	}
}

func TestEnableRefusesProjectOptOutBeforeWriting(t *testing.T) {
	dir := gitRepo(t)
	optOut := filepath.Join(dir, ".punt-labs", "ethos", "opt-out")
	if err := os.MkdirAll(filepath.Dir(optOut), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(optOut, []byte("keep off\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Enable(dir); err == nil || !strings.Contains(err.Error(), ".punt-labs/ethos/opt-out") {
		t.Errorf("Enable error = %v, want refusal naming opt-out", err)
	}
	for _, path := range []string{guideRel, markerRel, "CLAUDE.md", ".gitignore", ".claude/settings.json", ".git/hooks/pre-commit"} {
		if exists(filepath.Join(dir, path)) {
			t.Errorf("refused enable wrote %s", path)
		}
	}
}

// TestEnableProducesGuideAndSetupContent pins DES-071 tier C: Enable deposits
// both embedded files verbatim, not just their presence.
func TestEnableProducesGuideAndSetupContent(t *testing.T) {
	dir := gitRepo(t)
	if _, err := Enable(dir); err != nil {
		t.Fatalf("Enable: %v", err)
	}
	if got := readFile(t, filepath.Join(dir, guideRel)); string(WithoutPipelineRows([]byte(got))) != string(Guide) {
		t.Error("deposited guide content does not match the embedded Guide")
	}
	if got := readFile(t, filepath.Join(dir, setupRel)); got != string(Setup) {
		t.Error("deposited setup content does not match the embedded Setup")
	}
}

func TestEnableDisableRoundTrip(t *testing.T) {
	dir := gitRepo(t)
	if err := os.WriteFile(filepath.Join(dir, "CLAUDE.md"), []byte("# repo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Enable(dir); err != nil {
		t.Fatalf("Enable: %v", err)
	}
	if _, err := Disable(dir, false); err != nil {
		t.Fatalf("Disable: %v", err)
	}
	if exists(filepath.Join(dir, markerRel)) {
		t.Error("marker not deleted on disable")
	}
	if got := readFile(t, filepath.Join(dir, "CLAUDE.md")); strings.Contains(got, CanonicalImport) {
		t.Error("import line not removed on disable")
	}
	if !exists(filepath.Join(dir, guideRel)) {
		t.Error("guide should stay dormant after disable")
	}
	if !exists(filepath.Join(dir, setupRel)) {
		t.Error("setup playbook should stay dormant after disable")
	}
	// Fresh install produced standalone marker forms; unchain removes them.
	if exists(filepath.Join(dir, ".git", "hooks", "pre-commit")) {
		t.Error("standalone pre-commit not removed on disable")
	}
	if exists(filepath.Join(dir, ".git", "hooks", "commit-msg")) {
		t.Error("standalone commit-msg not removed on disable")
	}
	// Re-enable restores all four.
	if _, err := Enable(dir); err != nil {
		t.Fatalf("re-Enable: %v", err)
	}
	if !exists(filepath.Join(dir, markerRel)) {
		t.Error("marker not restored on re-enable")
	}
	if got := readFile(t, filepath.Join(dir, "CLAUDE.md")); strings.Count(got, CanonicalImport) != 1 {
		t.Error("import line not restored on re-enable")
	}
}

func TestEnableIdempotent(t *testing.T) {
	dir := gitRepo(t)
	if _, err := Enable(dir); err != nil {
		t.Fatalf("Enable: %v", err)
	}
	if _, err := Enable(dir); err != nil {
		t.Fatalf("re-Enable: %v", err)
	}
	claude := readFile(t, filepath.Join(dir, "CLAUDE.md"))
	if strings.Count(claude, CanonicalImport) != 1 {
		t.Errorf("import line count = %d, want 1", strings.Count(claude, CanonicalImport))
	}
	pre := readFile(t, filepath.Join(dir, ".git", "hooks", "pre-commit"))
	if strings.Count(pre, "# --- BEGIN "+hooks.SealTag) != 1 {
		t.Errorf("seal BEGIN count = %d, want 1", strings.Count(pre, "# --- BEGIN "+hooks.SealTag))
	}
}

func TestEnablePreservesConfigZone(t *testing.T) {
	dir := gitRepo(t)
	zone := filepath.Join(dir, ".punt-labs", "ethos")
	fixtures := map[string]string{
		filepath.Join(zone, "identities", "mal.yaml"):                    "handle: mal\n",
		filepath.Join(zone, "teams", "crew.yaml"):                        "name: crew\n",
		filepath.Join(zone, "sessions", "2026-07-22-abc", "audit.jsonl"): "{\"ts\":\"1\"}\n",
	}
	for p, body := range fixtures {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Enable(dir); err != nil {
		t.Fatalf("Enable: %v", err)
	}
	for p, body := range fixtures {
		if got := readFile(t, p); got != body {
			t.Errorf("%s changed: got %q, want %q", p, got, body)
		}
	}
}

func TestEnableConvergesInterimRepo(t *testing.T) {
	dir := gitRepo(t)
	// A v4.1.1-interim repo: hooks chained, but no marker and no import.
	hooksDir := filepath.Join(dir, ".git", "hooks")
	if err := os.MkdirAll(hooksDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// A real interim section carried the whole pre-commit script, so its first
	// body line is the ident header — the fingerprint stripSection verifies.
	host := "#!/bin/sh\n" +
		"# --- BEGIN BEADS INTEGRATION ---\n" +
		"bd hooks run pre-commit || exit 1\n" +
		"# --- END BEADS INTEGRATION ---\n" +
		"# --- BEGIN " + hooks.SealTag + " ---\n" +
		"# " + hooks.SealIdent + "\n" +
		"ethos audit seal || exit 2\n" +
		"# --- END " + hooks.SealTag + " ---\n"
	if err := os.WriteFile(filepath.Join(hooksDir, "pre-commit"), []byte(host), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Enable(dir); err != nil {
		t.Fatalf("Enable: %v", err)
	}
	if !exists(filepath.Join(dir, markerRel)) {
		t.Error("marker not written on convergence")
	}
	pre := readFile(t, filepath.Join(hooksDir, "pre-commit"))
	if !strings.Contains(pre, "BEGIN BEADS INTEGRATION") {
		t.Error("beads host content lost on convergence")
	}
	if strings.Count(pre, "# --- BEGIN "+hooks.SealTag) != 1 {
		t.Errorf("seal BEGIN count = %d, want 1", strings.Count(pre, "# --- BEGIN "+hooks.SealTag))
	}
}

func TestEnableGitlinkGuard(t *testing.T) {
	dir := gitRepo(t)
	// Record .punt-labs/ethos as a gitlink (mode 160000) in the index.
	sha := "0000000000000000000000000000000000000001"
	cmd := testhelpers.GitCommand("-C", dir, "update-index", "--add", "--cacheinfo", "160000,"+sha+",.punt-labs/ethos")
	if err := cmd.Run(); err != nil {
		t.Skipf("cannot stage a gitlink in this git: %v", err)
	}
	if _, err := Enable(dir); err == nil {
		t.Fatal("expected gitlink guard to error")
	} else if !strings.Contains(err.Error(), "ethos-e29s") {
		t.Errorf("error = %q, want vendor-first remedy ethos-e29s", err)
	}
}

func TestMarkerLastOnDepositFailure(t *testing.T) {
	dir := gitRepo(t)
	// Seed a manifest that lists only the guide, then pre-create the manifest
	// path as an unlisted, existing file → collision on the next deposit.
	if err := os.MkdirAll(filepath.Join(dir, ".punt-labs", "ethos"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, manifestRel), []byte(guideRel+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// manifestRel now exists but is not in the previous manifest's set → the
	// deposit must collision-error before the marker is written.
	if _, err := Enable(dir); err == nil {
		t.Fatal("expected a collision error")
	}
	if exists(filepath.Join(dir, markerRel)) {
		t.Error("marker written despite a failed deposit (marker-last violated)")
	}
}

func TestDisableStrandsUnsealedLines(t *testing.T) {
	dir := gitRepo(t)
	if _, err := Enable(dir); err != nil {
		t.Fatalf("Enable: %v", err)
	}
	live := filepath.Join(dir, ".punt-labs", "local", "ethos", "sessions")
	if err := os.MkdirAll(live, 0o755); err != nil {
		t.Fatal(err)
	}
	liveFile := filepath.Join(live, "2026-07-22-sid.audit.jsonl")
	body := "{\"ts\":\"2026-07-22T00:00:01.000000001Z\",\"seq\":1}\n" +
		"{\"ts\":\"2026-07-22T00:00:02.000000002Z\",\"seq\":2}\n"
	if err := os.WriteFile(liveFile, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	rep, err := Disable(dir, false)
	if err != nil {
		t.Fatalf("Disable: %v", err)
	}
	if got := readFile(t, liveFile); got != body {
		t.Error("local-zone lines not preserved on disable")
	}
	found := false
	for _, s := range rep.Steps {
		if s.Step == "audit" && s.Status == "info" {
			found = true
		}
	}
	if !found {
		t.Error("no informational unsealed-lines notice")
	}
}

func TestDisablePreservesLiveAuditWhenArchiveCannotBeRead(t *testing.T) {
	dir := gitRepo(t)
	if _, err := Enable(dir); err != nil {
		t.Fatal(err)
	}
	live := filepath.Join(dir, ".punt-labs/local/ethos/sessions")
	if err := os.MkdirAll(live, 0o755); err != nil {
		t.Fatal(err)
	}
	// An invalid archive does not justify dropping the live event count.
	archive := filepath.Join(dir, ".punt-labs/ethos/sessions")
	if err := os.WriteFile(archive, []byte("not a directory"), 0o644); err != nil {
		t.Fatal(err)
	}
	body := "{\"ts\":\"2026-07-22T00:00:01.000000001Z\",\"seq\":1}\n\n"
	log := filepath.Join(live, "2026-07-22-sid.audit.jsonl")
	if err := os.WriteFile(log, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	rep, err := DisableTo(dir, dir, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, log); got != body {
		t.Errorf("project opt-out changed the live audit: %q", got)
	}
	for _, step := range rep.Steps {
		if step.Step == "audit" && strings.Contains(step.Detail, "1 unsealed audit lines") {
			return
		}
	}
	t.Fatalf("project opt-out did not count the stranded live event: %+v", rep.Steps)
}

func TestDisableRefusesEnabledSiblingWorktree(t *testing.T) {
	dir := gitRepo(t)
	// A commit is needed before adding a worktree.
	if err := os.WriteFile(filepath.Join(dir, "f"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, dir, "add", "f")
	gitRun(t, dir, "commit", "-q", "-m", "init")
	wt := filepath.Join(physicalTempDir(t), "wt")
	gitRun(t, dir, "worktree", "add", "-q", wt)
	if _, err := Enable(dir); err != nil {
		t.Fatalf("Enable main: %v", err)
	}
	if _, err := Enable(wt); err != nil {
		t.Fatalf("Enable worktree: %v", err)
	}
	// Disabling the main checkout must refuse — the sibling is still enabled.
	if _, err := Disable(dir, false); err == nil {
		t.Fatal("expected disable to refuse with an enabled sibling worktree")
	}
	// --force overrides.
	if _, err := Disable(dir, true); err != nil {
		t.Fatalf("Disable --force: %v", err)
	}
}

func TestDisablePreservesHooksForPersonallyEnabledSibling(t *testing.T) {
	dir := gitRepo(t)
	gitRun(t, dir, "commit", "-q", "--allow-empty", "-m", "init")
	wt := filepath.Join(physicalTempDir(t), "wt")
	gitRun(t, dir, "worktree", "add", "-q", wt)
	if _, err := Enable(dir); err != nil {
		t.Fatal(err)
	}
	ignores := ".punt-labs/local/\nCLAUDE.local.md\n.claude/settings.local.json\n"
	if err := os.WriteFile(filepath.Join(wt, ".gitignore"), []byte(ignores), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := EnableLocal(wt, false); err != nil {
		t.Fatal(err)
	}
	if _, err := Disable(dir, false); err == nil || !strings.Contains(err.Error(), wt) {
		t.Fatalf("disable got %v; want refusal naming enabled sibling %s", err, wt)
	}
}

func TestDisableOptOutRollsBackIntegrationOnMarkerFailure(t *testing.T) {
	dir := gitRepo(t)
	if _, err := Enable(dir); err != nil {
		t.Fatal(err)
	}
	before := make(map[string]string)
	for _, path := range []string{"CLAUDE.md", ".claude/settings.json", markerRel, ".git/hooks/pre-commit", ".git/hooks/commit-msg"} {
		before[path] = readFile(t, filepath.Join(dir, path))
	}
	if err := os.Mkdir(filepath.Join(dir, ".punt-labs/ethos/opt-out"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := DisableTo(dir, dir, false, true); err == nil {
		t.Fatal("expected malformed opt-out to fail")
	}
	for path, want := range before {
		if got := readFile(t, filepath.Join(dir, path)); got != want {
			t.Errorf("%s changed after failed opt-out", path)
		}
	}
}

func TestDisableOptOutRestoresHookAndMarkerOnUnchainFailure(t *testing.T) {
	dir := gitRepo(t)
	hooksDir := filepath.Join(dir, ".git", "hooks")
	first, second := filepath.Join(hooksDir, "pre-commit"), filepath.Join(hooksDir, "commit-msg")
	if _, err := Enable(dir); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(hooksDir, "user-pre-commit")
	original := readFile(t, first)
	if err := os.Rename(first, target); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Base(target), first); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(second, []byte("#!/bin/sh\ncat <<'END'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := DisableTo(dir, dir, false, true); err == nil || !strings.Contains(err.Error(), "here-document") {
		t.Fatalf("got %v, want refusal on malformed commit-msg", err)
	}
	if _, err := os.Stat(filepath.Join(dir, markerRel)); err != nil {
		t.Errorf("project marker was not restored: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".punt-labs/ethos/opt-out")); !os.IsNotExist(err) {
		t.Errorf("failed disable left opt-out behind: %v", err)
	}
	if got := readFile(t, target); got != original {
		t.Error("pre-commit target was not restored")
	}
	if got, err := os.Readlink(first); err != nil || got != filepath.Base(target) {
		t.Errorf("pre-commit symlink changed: %q, %v", got, err)
	}
}

func TestProjectRefreshRestoresGuideLinkAndAgentOnFailure(t *testing.T) {
	dir := gitRepo(t)
	if _, err := Enable(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := DisableTo(dir, dir, false, true); err != nil {
		t.Fatal(err)
	}
	guide := filepath.Join(dir, guideRel)
	target := filepath.Join(dir, "custom-guide.md")
	if err := os.Rename(guide, target); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, guide); err != nil {
		t.Fatal(err)
	}
	agent := filepath.Join(dir, ".claude", "agents", "worker.md")
	failure := errors.New("refresh failed")
	_, err := EnableTo(dir, dir, Options{
		Refresh: true, ClearOptOut: true,
		BeforeMarker: func(_ *Report, files *AgentFiles) error {
			if exists(filepath.Join(dir, markerRel)) {
				t.Error("enablement marker was written before agent refresh")
			}
			if err := files.Snapshot(agent); err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Dir(agent), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(agent, []byte("new agent"), 0o644); err != nil {
				return err
			}
			files.Wrote(agent, []byte("new agent"), 0o644)
			return failure
		},
	})
	if !errors.Is(err, failure) {
		t.Fatalf("got %v, want refresh failure", err)
	}
	if got, err := os.Readlink(guide); err != nil || got != target {
		t.Errorf("guide symlink was not restored: %q, %v", got, err)
	}
	if exists(agent) || exists(filepath.Join(dir, markerRel)) || !exists(filepath.Join(dir, ".punt-labs/ethos/opt-out")) {
		t.Error("failed refresh did not preserve the opted-out checkout")
	}
}

func TestProjectEnableRollsBackDepositsOnInvalidHook(t *testing.T) {
	dir := gitRepo(t)
	hook := filepath.Join(dir, ".git", "hooks", "commit-msg")
	if err := os.Mkdir(hook, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Enable(dir); err == nil || !strings.Contains(err.Error(), hook) {
		t.Fatalf("got %v, want invalid hook error", err)
	}
	for _, path := range []string{guideRel, setupRel, manifestRel, markerRel} {
		if exists(filepath.Join(dir, path)) {
			t.Errorf("failed enable left behind %s", path)
		}
	}
}

func TestDisableRefusesWhenWorktreeProbeFails(t *testing.T) {
	// A directory that is not a git repo (TestMain fences ancestor discovery)
	// makes git fail; disable must refuse (fail closed), not silently degrade
	// to --force behavior (S3). The hooks lookup fails first, so the refusal
	// names the unverified hooks directory.
	nonRepo := physicalTempDir(t)

	if _, err := Disable(nonRepo, false); err == nil {
		t.Fatal("expected disable to refuse when the worktree probe fails")
	} else if !strings.Contains(err.Error(), "not verified") {
		t.Errorf("error = %q, want a fail-closed refusal naming the unverified hooks directory", err)
	}
	// --force still overrides the probe failure.
	if _, err := Disable(nonRepo, true); err != nil {
		t.Fatalf("Disable --force over a probe failure: %v", err)
	}
}

func TestEnableDisableLeavesNoWorkTreeLitter(t *testing.T) {
	dir := gitRepo(t)
	if err := os.WriteFile(filepath.Join(dir, "CLAUDE.md"), []byte("# host\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Enable(dir); err != nil {
		t.Fatalf("Enable: %v", err)
	}
	if _, err := Disable(dir, false); err != nil {
		t.Fatalf("Disable: %v", err)
	}
	// Repository locks are retained in their canonical ignored zones. The
	// shared Claude settings lock is tool-agnostic and intentionally persists.
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Name() == ".git" && d.IsDir() {
			return filepath.SkipDir
		}
		if path == filepath.Join(dir, ".punt-labs", "local") {
			return filepath.SkipDir
		}
		if lockLitter(t, dir, path, d.Name()) {
			t.Errorf("work-tree litter: %s", path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk: %v", err)
	}
}

func TestDisableReportsMarkerAlreadyWhenAbsent(t *testing.T) {
	dir := gitRepo(t)
	rep, err := Disable(dir, false)
	if err != nil {
		t.Fatalf("Disable: %v", err)
	}
	// A never-enabled repo has no marker; the step must say "already", not
	// tell a --json consumer a deletion happened (S5).
	for _, s := range rep.Steps {
		if s.Step == "marker" {
			if s.Status != "already" {
				t.Errorf("marker step status = %q, want already", s.Status)
			}
		}
	}
}

func TestEnableWarnsOnUnreadableConfig(t *testing.T) {
	dir := gitRepo(t)
	// A malformed config must not read as absent and draw the setup hint (S7).
	if err := os.MkdirAll(filepath.Join(dir, ".punt-labs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".punt-labs", "ethos.yaml"), []byte("agent: [unclosed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rep, err := Enable(dir)
	if err != nil {
		t.Fatalf("Enable: %v", err)
	}
	if rep.Hint != "" {
		t.Errorf("hint = %q, want none for a malformed config", rep.Hint)
	}
	found := false
	for _, w := range rep.Warnings {
		if strings.Contains(w, "unreadable") {
			found = true
		}
	}
	if !found {
		t.Errorf("expected an 'unreadable' config warning, got %v", rep.Warnings)
	}
}

// TestMarkerGateRuntime exercises the embedded pre-commit gate: it seals only
// when the marker is present and preserves the host's fall-through status when
// dormant.
func TestMarkerGateRuntime(t *testing.T) {
	dir := gitRepo(t)
	// A host that fails by fall-through, so we can prove the gate preserves it.
	hooksDir := filepath.Join(dir, ".git", "hooks")
	if err := os.MkdirAll(hooksDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hooksDir, "pre-commit"), []byte("#!/bin/sh\nfalse\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Enable(dir); err != nil {
		t.Fatalf("Enable: %v", err)
	}

	bin := filepath.Join(t.TempDir(), "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	callLog := filepath.Join(t.TempDir(), "calls")
	stub := "#!/bin/sh\necho called >> \"" + callLog + "\"\nexit 0\n"
	if err := os.WriteFile(filepath.Join(bin, "ethos"), []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}
	runPre := func() int {
		cmd := exec.Command("sh", filepath.Join(hooksDir, "pre-commit"))
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"))
		if err := cmd.Run(); err != nil {
			if ee, ok := err.(*exec.ExitError); ok {
				return ee.ExitCode()
			}
			t.Fatalf("run pre-commit: %v", err)
		}
		return 0
	}

	// Marker present: the gate passes and the seal is invoked.
	_ = runPre()
	if !exists(callLog) {
		t.Error("marker present but ethos audit seal was not invoked")
	}

	// Marker absent: the gate exits at the marker check with the host's
	// fall-through status (1 from false) and never calls ethos.
	if err := os.Remove(callLog); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, markerRel)); err != nil {
		t.Fatal(err)
	}
	code := runPre()
	if exists(callLog) {
		t.Error("marker absent but ethos was still invoked")
	}
	if code != 1 {
		t.Errorf("dormant gate exit = %d, want 1 (host fall-through preserved)", code)
	}
}

// TestConfigStatus_ReadsStoreRoot pins the #370 reader-side fix: configStatus
// checks "has setup been run?" against the shared store (where setup writes
// .punt-labs/ethos.yaml), not the checkout — so from a worktree it does not
// spuriously hint "run setup" when the config lives in the main store.
func TestConfigStatus_ReadsStoreRoot(t *testing.T) {
	// Config present in the store → no hint.
	store := t.TempDir()
	if err := os.MkdirAll(filepath.Join(store, ".punt-labs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(store, ".punt-labs", "ethos.yaml"), []byte("agent: claude\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if hint, warn := configStatus(store); hint != "" || warn != "" {
		t.Errorf("config present in store: want no hint/warning, got hint=%q warn=%q", hint, warn)
	}

	// Empty store root (no repo / refused override) → no hint, no relative read.
	if hint, warn := configStatus(""); hint != "" || warn != "" {
		t.Errorf("empty store root: want no hint/warning, got hint=%q warn=%q", hint, warn)
	}

	// Store with no config and no identities → the setup hint.
	empty := t.TempDir()
	if hint, _ := configStatus(empty); !strings.Contains(hint, "ethos setup") {
		t.Errorf("no config: want run-setup hint, got %q", hint)
	}
}

// TestEnableRefusesSubdirectoryOfAnotherRepo: a root with no .git of its own
// must not get a hooks directory git never runs.
func TestEnableRefusesSubdirectoryOfAnotherRepo(t *testing.T) {
	parent := gitRepo(t)
	sub := filepath.Join(parent, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := Enable(sub)
	if err == nil {
		t.Fatal("Enable on a subdirectory of another repo succeeded")
	}
	if !strings.Contains(err.Error(), sub) || !strings.Contains(err.Error(), "work tree") {
		t.Errorf("error = %q, want it to name %s and git's work tree", err, sub)
	}
	if _, statErr := os.Stat(filepath.Join(sub, ".git")); statErr == nil {
		t.Error("Enable created a fake .git in the subdirectory")
	}
	if _, statErr := os.Stat(filepath.Join(sub, markerRel)); statErr == nil {
		t.Error("Enable wrote the marker before refusing")
	}
}

// TestEnableRefusesStaleLinkedWorktree: a .git file whose gitdir target was
// deleted must not pass for a repository; hooks written under a made-up gitdir
// are never run by git.
func TestEnableRefusesStaleLinkedWorktree(t *testing.T) {
	dir := gitRepo(t)
	if err := os.WriteFile(filepath.Join(dir, "f"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, dir, "add", "f")
	gitRun(t, dir, "commit", "-q", "-m", "init")
	wt := filepath.Join(physicalTempDir(t), "wt")
	gitRun(t, dir, "worktree", "add", "-q", wt)
	gitdir := filepath.Join(dir, ".git", "worktrees", "wt")
	if err := os.RemoveAll(gitdir); err != nil {
		t.Fatal(err)
	}

	_, err := Enable(wt)
	if err == nil {
		t.Fatal("Enable in a stale linked worktree succeeded")
	}
	if !strings.Contains(err.Error(), gitdir) {
		t.Errorf("error = %q, want it to name the missing gitdir %s", err, gitdir)
	}
	if exists(gitdir) {
		t.Error("Enable recreated the deleted gitdir")
	}
	if exists(filepath.Join(wt, markerRel)) {
		t.Error("Enable wrote the marker before refusing")
	}
}

// TestEnableRequiresVerifiedHooksDir: with git unavailable core.hooksPath
// cannot be read, so the hooks enable would write into .git/hooks may never
// run. Enable refuses before writing anything.
func TestEnableRequiresVerifiedHooksDir(t *testing.T) {
	dir := gitRepo(t)
	gitRun(t, dir, "config", "core.hooksPath", ".githooks")
	t.Setenv("PATH", t.TempDir()) // no git

	_, err := Enable(dir)
	if err == nil {
		t.Fatal("Enable with an unverified hooks directory succeeded")
	}
	if !strings.Contains(err.Error(), "cannot install hooks") || !strings.Contains(err.Error(), "git not found on PATH") || strings.Contains(err.Error(), "install git") {
		t.Errorf("error = %q, want it to say hooks cannot be installed and why, with no instruction", err)
	}
	if exists(filepath.Join(dir, ".git", "hooks", "pre-commit")) {
		t.Error("Enable wrote a hook into .git/hooks")
	}
	if exists(filepath.Join(dir, markerRel)) {
		t.Error("Enable wrote the marker before refusing")
	}
}

// TestHooksRefusalAdviceFollowsCause: a root git reports as part of another
// repository is refused with the advice for that cause, never "install git"
// (git is installed), by both enable and disable.
func TestHooksRefusalAdviceFollowsCause(t *testing.T) {
	parent := gitRepo(t)
	sub := filepath.Join(parent, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Enable(sub); err != nil {
		t.Run("enable", func(t *testing.T) { checkMismatchAdvice(t, err) })
	} else {
		t.Fatal("Enable in a subdirectory of another repository succeeded")
	}
	if _, err := Disable(sub, false); err != nil {
		t.Run("disable", func(t *testing.T) { checkMismatchAdvice(t, err) })
	} else {
		t.Fatal("Disable in a subdirectory of another repository succeeded")
	}
}

func checkMismatchAdvice(t *testing.T, err error) {
	t.Helper()
	if strings.Contains(err.Error(), "install git") {
		t.Errorf("error = %q, git is installed", err)
	}
	if !strings.Contains(err.Error(), "not the repository root") || strings.Contains(err.Error(), "ETHOS_REPO_ROOT") || strings.Contains(err.Error(), "subdirectory of another") {
		t.Errorf("error = %q, want the work-tree finding, no advice", err)
	}
}

// TestDisableRefusesDegradedLookup: with git unavailable core.hooksPath cannot
// be read, so disable must not strip .git/hooks while the real hooks directory
// keeps its sections. Without --force it refuses and names the remedy.
func TestDisableRefusesDegradedLookup(t *testing.T) {
	dir := gitRepo(t)
	if _, err := Enable(dir); err != nil {
		t.Fatalf("Enable: %v", err)
	}
	gitRun(t, dir, "config", "core.hooksPath", ".githooks")
	t.Setenv("PATH", t.TempDir()) // no git

	hook := filepath.Join(dir, ".git", "hooks", "pre-commit")
	before := readFile(t, hook)
	_, err := Disable(dir, false)
	if err == nil {
		t.Fatal("Disable with an unverified hooks directory succeeded")
	}
	for _, want := range []string{"not verified", "git not found on PATH", "--force"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error = %q, want it to contain %q", err, want)
		}
	}
	if got := readFile(t, hook); got != before {
		t.Error("Disable stripped .git/hooks/pre-commit despite refusing")
	}
	if !exists(filepath.Join(dir, markerRel)) {
		t.Error("Disable deleted the marker before refusing")
	}
}

// TestDisableForceOnDegradedLookup: --force removes the import and marker,
// leaves every hook file alone, and records that the hooks were skipped. It
// does so whether or not the guessed hooks directory exists.
func TestDisableForceOnDegradedLookup(t *testing.T) {
	for _, guessExists := range []bool{true, false} {
		name := "guessed dir missing"
		if guessExists {
			name = "guessed dir present"
		}
		t.Run(name, func(t *testing.T) {
			dir := gitRepo(t)
			if _, err := Enable(dir); err != nil {
				t.Fatalf("Enable: %v", err)
			}
			gitRun(t, dir, "config", "core.hooksPath", ".githooks")
			hook := filepath.Join(dir, ".git", "hooks", "pre-commit")
			if !guessExists {
				if err := os.RemoveAll(filepath.Join(dir, ".git", "hooks")); err != nil {
					t.Fatal(err)
				}
			}
			before := ""
			if guessExists {
				before = readFile(t, hook)
			}
			t.Setenv("PATH", t.TempDir()) // no git

			rep, err := Disable(dir, true)
			if err != nil {
				t.Fatalf("Disable(force): %v", err)
			}
			if exists(filepath.Join(dir, markerRel)) {
				t.Error("marker still present")
			}
			if guessExists {
				if got := readFile(t, hook); got != before {
					t.Error("Disable changed .git/hooks/pre-commit")
				}
			} else if exists(hook) {
				t.Error("Disable created the guessed hooks directory")
			}
			var found bool
			for _, s := range rep.Steps {
				if s.Step == "hook:*" {
					found = true
					if s.Status != "skipped" || !strings.Contains(s.Detail, "hooks directory not verified") ||
						!strings.Contains(s.Detail, "core.hooksPath") {
						t.Errorf("hook step = %+v", s)
					}
				}
			}
			if !found {
				t.Errorf("no hook:* step in %+v", rep.Steps)
			}
		})
	}
}

// TestEnableRefusesAnOpenFenceBeforeChangingAnything: Claude Code runs an
// unclosed CLAUDE.md fence to EOF, so an appended import would never load.
// Enable must refuse before the marker, the guide, or any permission rule.
func TestEnableRefusesAnOpenFenceBeforeChangingAnything(t *testing.T) {
	repo := gitRepo(t)
	host := filepath.Join(repo, "CLAUDE.md")
	body := "# Project\n\n```text\nnever closed\n"
	if err := os.WriteFile(host, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := Enable(repo)
	if !errors.Is(err, claudemd.ErrUnclosedFence) {
		t.Fatalf("Enable: err = %v, want claudemd.ErrUnclosedFence", err)
	}
	for _, rel := range []string{markerRel, ".claude/settings.json", guideRel} {
		if _, statErr := os.Stat(filepath.Join(repo, rel)); statErr == nil {
			t.Errorf("Enable wrote %s before refusing", rel)
		}
	}
	if got, _ := os.ReadFile(host); string(got) != body {
		t.Errorf("CLAUDE.md changed: got %q, want %q", got, body)
	}
}

// TED-9: a second enable changes nothing and says so. Every hook and vendored
// file keeps its mtime, and the report says "already" for each.
func TestSecondEnableChangesNothingAndSaysSo(t *testing.T) {
	dir := gitRepo(t)
	if _, err := Enable(dir); err != nil {
		t.Fatalf("Enable: %v", err)
	}
	past := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	files := []string{
		".git/hooks/pre-commit", ".git/hooks/commit-msg",
		guideRel, setupRel, manifestRel,
	}
	for _, rel := range files {
		if err := os.Chtimes(filepath.Join(dir, rel), past, past); err != nil {
			t.Fatal(err)
		}
	}
	rep, err := Enable(dir)
	if err != nil {
		t.Fatalf("re-Enable: %v", err)
	}
	for _, rel := range files {
		fi, err := os.Stat(filepath.Join(dir, rel))
		if err != nil {
			t.Fatal(err)
		}
		if !fi.ModTime().Equal(past) {
			t.Errorf("%s was rewritten: mtime %v, want %v", rel, fi.ModTime(), past)
		}
	}
	got := map[string]string{}
	for _, s := range rep.Steps {
		got[s.Step] = s.Status
	}
	for _, step := range []string{"vendored", "hook:pre-commit", "hook:commit-msg"} {
		if got[step] != "already" {
			t.Errorf("step %s = %q, want already", step, got[step])
		}
	}
}
