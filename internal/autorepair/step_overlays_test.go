package autorepair

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/punt-labs/ethos/v4/internal/identity"
	"github.com/punt-labs/ethos/v4/internal/layout"
	"github.com/punt-labs/ethos/v4/internal/resolve"
)

const overlayHandle = "tperson"

func overlayPaths(tr s81113Tree) (base, legacy, local string) {
	base = filepath.Join(tr.Repo, ".punt-labs", "ethos", "identities", overlayHandle+".yaml")
	legacy = filepath.Join(tr.Repo, ".punt-labs", "ethos", "identities", overlayHandle+".ext", "vox.local.yaml")
	local = filepath.Join(tr.Repo, ".punt-labs", "local", "ethos", "identities", overlayHandle+".ext", "vox.local.yaml")
	return base, legacy, local
}

// overlayCopy copies a fixture into a git repository whose local zone git
// already ignores. The step moves an overlay only once git ignores the local
// zone, which only a real repository can show; without this the tests pass
// only when the temporary directory happens to sit inside another
// repository's ignored tree. TestOverlaysStepWaitsForTheLocalZoneToBeIgnored
// covers a zone that is not yet ignored.
func overlayCopy(t *testing.T, fixture string) s81113Tree {
	t.Helper()
	tr := s81113Copy(t, fixture)
	gitIn(t, tr.Repo, "init", "-q", "-b", "main")
	exclude := filepath.Join(tr.Repo, ".git", "info", "exclude")
	require.NoError(t, os.MkdirAll(filepath.Dir(exclude), 0o755))
	require.NoError(t, os.WriteFile(exclude, []byte("/.punt-labs/local/\n"), 0o644))
	return tr
}

// overlayStore is the repository identity store as the current binary reads it.
func overlayStore(t *testing.T, env Env) *identity.Store {
	t.Helper()
	return identity.NewStore(env.Policy.RecordRoot(), identity.RepositoryPolicy(env.Policy))
}

// seedRepoOverlay puts a repository identity and its legacy overlay in the
// repository. The corpora v4.13.0, v4.17.0 and v4.20.4 hold no repository
// overlays, so the files are seeded from the values the same corpus release
// wrote to its global store; they are not captured from a real release.
func seedRepoOverlay(t *testing.T, tr s81113Tree) (base, legacy, local string) {
	t.Helper()
	base, legacy, local = overlayPaths(tr)
	gid := filepath.Join(tr.Home, "identities")
	s81113Write(t, base, string(s81113Read(t, filepath.Join(gid, overlayHandle+".yaml"))))
	s81113Write(t, legacy, string(s81113Read(t, filepath.Join(gid, overlayHandle+".ext", "vox.local.yaml"))))
	s81113Write(t, filepath.Join(filepath.Dir(legacy), "vox.yaml"), string(s81113Read(t, filepath.Join(gid, overlayHandle+".ext", "vox.yaml"))))
	return base, legacy, local
}

func TestOverlaysStepMovesLegacyOverlay(t *testing.T) {
	for _, fixture := range []string{"corpus/v4.13.0", "corpus/v4.17.0", "corpus/v4.20.4"} {
		t.Run(fixture, func(t *testing.T) {
			tr := overlayCopy(t, fixture)
			env := tr.Env(t)
			base, legacy, local := seedRepoOverlay(t, tr)
			want := s81113Read(t, legacy)
			baseBefore := s81113Read(t, base)
			ext := filepath.Join(filepath.Dir(legacy), "vox.yaml")
			extBefore := s81113Read(t, ext)

			out := s81113Run(t, "overlays", env)
			assert.Equal(t, 1, out.Items)
			assert.False(t, out.Deferred)
			assert.False(t, s81113Exists(legacy), "legacy overlay must be gone")
			assert.Equal(t, want, s81113Read(t, local), "overlay bytes move unchanged")
			assert.Equal(t, baseBefore, s81113Read(t, base), "base identity is byte-for-byte unchanged")
			assert.Equal(t, extBefore, s81113Read(t, ext), "base extension is untouched")

			got, err := overlayStore(t, env).ExtGet(overlayHandle, "vox", "")
			require.NoError(t, err)
			assert.Equal(t, "test-voice", got["voice"])
			assert.Equal(t, "y", got["notify"])

			require.NotEmpty(t, tr.Log.entries)
			for _, e := range tr.Log.entries {
				assert.Equal(t, "overlays", e.step)
				assert.NoError(t, e.err)
				for _, p := range e.paths {
					assert.NotContains(t, p, "test-voice")
				}
			}

			after := s81113Snapshot(t, tr)
			again := s81113Run(t, "overlays", env)
			assert.Equal(t, 0, again.Items, "second run changes nothing")
			assert.Equal(t, after, s81113Snapshot(t, tr), "second run leaves the tree identical")
		})
	}
}

func TestOverlaysStepBothLocationsKeepsNew(t *testing.T) {
	tr := overlayCopy(t, "damage/overlay-both-locations")
	env := tr.Env(t)
	base, legacy, local := overlayPaths(tr)
	require.True(t, s81113Exists(legacy), "fixture holds the legacy copy")
	require.True(t, s81113Exists(local), "fixture holds the new copy")
	newBytes := s81113Read(t, local)
	require.NotEqual(t, s81113Read(t, legacy), newBytes)
	baseBefore := s81113Read(t, base)

	out := s81113Run(t, "overlays", env)
	assert.Equal(t, 1, out.Items)
	assert.False(t, s81113Exists(legacy))
	assert.Equal(t, newBytes, s81113Read(t, local), "the new overlay is kept byte for byte")
	assert.Equal(t, baseBefore, s81113Read(t, base))

	got, err := overlayStore(t, env).ExtGet(overlayHandle, "vox", "voice")
	require.NoError(t, err)
	assert.Equal(t, "newer", got["voice"])

	for _, e := range tr.Log.entries {
		for _, p := range e.paths {
			assert.NotContains(t, p, "newer")
		}
	}
	after := s81113Snapshot(t, tr)
	again := s81113Run(t, "overlays", env)
	assert.Equal(t, 0, again.Items)
	assert.Equal(t, after, s81113Snapshot(t, tr), "second run leaves the tree identical")
}

func TestOverlaysStepUnreadableNewKeepsBothAndRecordsResidual(t *testing.T) {
	tr := overlayCopy(t, "damage/overlay-both-locations")
	env := tr.Env(t)
	_, legacy, local := overlayPaths(tr)
	s81113Write(t, local, "{{{ not yaml")
	legacyBytes := s81113Read(t, legacy)

	out := s81113Run(t, "overlays", env)
	assert.Equal(t, 0, out.Items)
	require.Len(t, out.Residuals, 1)
	assert.Equal(t, "overlays", out.Residuals[0].Step)
	assert.Equal(t, overlayHandle+"/vox", out.Residuals[0].ID)
	assert.Equal(t, legacyBytes, s81113Read(t, legacy), "the readable legacy copy survives")
	assert.Equal(t, "{{{ not yaml", string(s81113Read(t, local)))
}

func TestOverlaysStepSymlinkedLegacyIsResidual(t *testing.T) {
	tr := overlayCopy(t, "damage/overlay-both-locations")
	env := tr.Env(t)
	_, legacy, local := overlayPaths(tr)
	require.NoError(t, os.Remove(legacy))
	require.NoError(t, os.Remove(local))
	target := filepath.Join(filepath.Dir(tr.Repo), "elsewhere.yaml")
	s81113Write(t, target, "notify: y\n")
	require.NoError(t, os.Symlink(target, legacy))

	out := s81113Run(t, "overlays", env)
	assert.Equal(t, 0, out.Items)
	require.Len(t, out.Residuals, 1)
	assert.Contains(t, out.Residuals[0].Reason, ".punt-labs/ethos/identities/tperson.ext/vox.local.yaml")
	assertNoAbsolute(t, tr, out)
	_, err := os.Lstat(legacy)
	assert.NoError(t, err, "the symlink is left alone")
}

func TestOverlaysStepMovedOverlayIs0600(t *testing.T) {
	tr := overlayCopy(t, "damage/overlay-both-locations")
	env := tr.Env(t)
	_, legacy, local := overlayPaths(tr)
	require.NoError(t, os.Remove(local))
	require.NoError(t, os.Chmod(legacy, 0o644))

	s81113Run(t, "overlays", env)
	info, err := os.Stat(local)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
}

func TestOverlaysStepLeavesCurrentLayoutAlone(t *testing.T) {
	for _, fixture := range []string{"corpus/v4.17.0", "corpus/v4.22.1", "corpus/v3.11.0"} {
		t.Run(fixture, func(t *testing.T) {
			tr := overlayCopy(t, fixture)
			globalOverlay := filepath.Join(tr.Home, "identities", overlayHandle+".ext", "vox.local.yaml")
			var before []byte
			if s81113Exists(globalOverlay) {
				before = s81113Read(t, globalOverlay)
			}
			out := s81113Run(t, "overlays", tr.Env(t))
			assert.Equal(t, 0, out.Items)
			assert.False(t, out.Deferred)
			assert.Empty(t, tr.Log.entries)
			if before != nil {
				assert.Equal(t, before, s81113Read(t, globalOverlay), "global overlays are not relocated")
			}
		})
	}
}

func TestOverlaysStepSymlinkedIdentityDirIsResidualAndOthersProceed(t *testing.T) {
	tr := overlayCopy(t, "damage/overlay-both-locations")
	env := tr.Env(t)
	_, legacy, local := overlayPaths(tr)
	require.NoError(t, os.Remove(local))
	dir := filepath.Join(tr.Repo, ".punt-labs", "ethos", "identities")
	// A symlinked extension directory sorts before tperson.ext.
	target := filepath.Join(filepath.Dir(tr.Repo), "elsewhere")
	s81113Write(t, filepath.Join(target, "vox.local.yaml"), "notify: y\n")
	require.NoError(t, os.Symlink(target, filepath.Join(dir, "aperson.ext")))

	out, err := runOverlays(t.Context(), env)
	require.NoError(t, err, "a refused path is a residual, not an error")
	assert.Equal(t, 1, out.Items, "the other handle is still relocated")
	assert.False(t, s81113Exists(legacy))
	assert.NotEmpty(t, out.Residuals)
}

func TestOverlaysStepSymlinkedLocalOverlayIsResidual(t *testing.T) {
	tr := overlayCopy(t, "damage/overlay-both-locations")
	_, legacy, local := overlayPaths(tr)
	require.NoError(t, os.Remove(local))
	target := filepath.Join(filepath.Dir(tr.Repo), "elsewhere.yaml")
	s81113Write(t, target, "notify: y\n")
	require.NoError(t, os.Symlink(target, local))

	out, err := runOverlays(t.Context(), tr.Env(t))
	require.NoError(t, err)
	assert.Equal(t, 0, out.Items)
	require.Len(t, out.Residuals, 1)
	assert.True(t, s81113Exists(legacy), "the legacy copy is kept")
}

// The released corpora hold no repository overlay, so this fixture is a
// hand-made legacy-location overlay (damage/overlay-both-locations minus the
// new copy); the move is not captured from a real release.
func TestOverlaysStepHandMadeLegacyFixtureMoves(t *testing.T) {
	tr := overlayCopy(t, "damage/overlay-both-locations")
	_, legacy, local := overlayPaths(tr)
	require.NoError(t, os.Remove(local))
	out := s81113Run(t, "overlays", tr.Env(t))
	assert.Equal(t, 1, out.Items)
	assert.False(t, s81113Exists(legacy))
	assert.True(t, s81113Exists(local))
}

// Residuals land in the layout stamp: no absolute path may reach them.
func TestOverlaysStepResidualsCarryNoAbsolutePath(t *testing.T) {
	tr := overlayCopy(t, "damage/overlay-both-locations")
	_, legacy, local := overlayPaths(tr)
	require.NoError(t, os.Remove(local))
	extDir := filepath.Dir(legacy)
	outside := filepath.Join(filepath.Dir(tr.Repo), "outside-ext")
	s81113Write(t, filepath.Join(outside, "vox.local.yaml"), "token: old\n")
	require.NoError(t, os.RemoveAll(extDir))
	require.NoError(t, os.Symlink(outside, extDir))

	out := s81113Run(t, "overlays", tr.Env(t))
	require.NotEmpty(t, out.Residuals)
	assertNoAbsolute(t, tr, out)
}

// An empty new overlay parses but holds nothing: the legacy copy is the only
// one carrying the credential and must survive at the new path.
func TestOverlaysStepEmptyNewOverlayKeepsLegacyValues(t *testing.T) {
	const secret = "sk-LEGACYONLYabcdefghijkl"
	for _, body := range []string{"", "{}\n", "# nothing\n", "~\n"} {
		t.Run(body, func(t *testing.T) {
			tr := overlayCopy(t, "damage/overlay-both-locations")
			_, legacy, local := overlayPaths(tr)
			s81113Write(t, legacy, "api_key: "+secret+"\n")
			s81113Write(t, local, body)

			out := s81113Run(t, "overlays", tr.Env(t))
			assert.Equal(t, 1, out.Items)
			assert.False(t, s81113Exists(legacy))
			assert.Contains(t, string(s81113Read(t, local)), secret, "the legacy value survives at the new path")
			var replaced bool
			for _, e := range tr.Log.entries {
				replaced = replaced || e.action == "replace-empty"
				assert.NotContains(t, e.action+fmt.Sprint(e.paths)+fmt.Sprint(e.err), secret)
			}
			assert.True(t, replaced, "the replacement is logged")
			assert.Empty(t, out.Residuals)
		})
	}
}

// The new copy wins a conflict; every key only the old copy holds is merged
// into it, so no credential is lost. The log names each merged key, never its
// value.
func TestOverlaysStepPartialOverlapMergesLegacyOnlyKeys(t *testing.T) {
	tr := overlayCopy(t, "damage/overlay-both-locations")
	_, legacy, local := overlayPaths(tr)
	s81113Write(t, legacy, "api_key: sk-MERGEDVALUE1\ntoken: tok-MERGEDVALUE2\nvoice: kept-legacy\n")
	s81113Write(t, local, "voice: newer\n")

	s81113Run(t, "overlays", tr.Env(t))
	var merged map[string]string
	require.NoError(t, yaml.Unmarshal(s81113Read(t, local), &merged))
	assert.Equal(t, map[string]string{
		"api_key": "sk-MERGEDVALUE1",
		"token":   "tok-MERGEDVALUE2",
		"voice":   "newer",
	}, merged)
	assert.NoFileExists(t, legacy)
	var got []string
	for _, e := range tr.Log.entries {
		line := e.step + " " + e.action + " " + fmt.Sprint(e.paths) + " " + fmt.Sprint(e.err)
		assert.NotContains(t, line, "MERGEDVALUE")
		assert.NotContains(t, line, "kept-legacy")
		if e.action == "merge-legacy-key" {
			got = append(got, e.paths[0])
		}
	}
	assert.Equal(t, []string{overlayHandle + "/vox/api_key", overlayHandle + "/vox/token"}, got)
}

// readOnlyLocalDir makes the local overlay directory unwritable so the rename
// into it fails with EACCES, a transient condition.
func readOnlyLocalDir(t *testing.T, local string) {
	t.Helper()
	dir := filepath.Dir(local)
	require.NoError(t, os.Chmod(dir, 0o555))
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
}

func assertNoMoveLogged(t *testing.T, tr s81113Tree) {
	t.Helper()
	for _, e := range tr.Log.entries {
		if e.step == "overlays" && (e.action == "move" || e.action == "replace-empty") {
			assert.Error(t, e.err, "a %s logged without error claims a move that did not happen", e.action)
		}
	}
}

func TestOverlaysStepFailedRenameOverEmptyNewIsNotAMove(t *testing.T) {
	tr := overlayCopy(t, "damage/overlay-both-locations")
	_, legacy, local := overlayPaths(tr)
	s81113Write(t, legacy, "api_key: sk-RODIRabcdefghijkl\n")
	s81113Write(t, local, "")
	readOnlyLocalDir(t, local)
	o, err := runOverlays(context.Background(), tr.Env(t))
	assert.Error(t, err, "EACCES is transient: the engine must retry")
	assert.Equal(t, 0, o.Items)
	assert.Empty(t, o.Residuals)
	assert.Equal(t, "api_key: sk-RODIRabcdefghijkl\n", string(s81113Read(t, legacy)))
	for _, e := range tr.Log.entries {
		assert.NotEqual(t, "replace-empty", e.action)
		assert.NotEqual(t, "move", e.action)
	}
}

func TestOverlaysStepFailedRenamePlainMoveIsNotAMove(t *testing.T) {
	tr := overlayCopy(t, "damage/overlay-both-locations")
	_, legacy, local := overlayPaths(tr)
	before := s81113Read(t, legacy)
	require.NoError(t, os.Remove(local))
	readOnlyLocalDir(t, local)
	o, err := runOverlays(context.Background(), tr.Env(t))
	assert.Error(t, err, "EACCES is transient: the engine must retry")
	assert.Equal(t, 0, o.Items)
	assert.Empty(t, o.Residuals)
	assert.Equal(t, before, s81113Read(t, legacy))
	assertNoMoveLogged(t, tr)
}

// A legacy overlay holds credentials. Moving it into a local zone that git
// does not ignore would leave it one `git add -A` from a commit, so the move
// waits until the zone is proven ignored in this pass.
func TestOverlaysStepWaitsForTheLocalZoneToBeIgnored(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	repo := corpusRepo(t, "v4.20.4")
	write := func(rel, data string) string {
		p := filepath.Join(repo, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(data), 0o600))
		return p
	}
	write(".punt-labs/ethos/identities/dev.yaml", "name: Dev\nhandle: dev\nkind: human\n")
	legacy := write(".punt-labs/ethos/identities/dev.ext/vox.local.yaml", "voice: v\n")
	local := filepath.Join(repo, ".punt-labs", "local", "ethos", "identities", "dev.ext", "vox.local.yaml")
	// A nested .gitignore outranks .git/info/exclude, so this negation defeats
	// the personal exclude.
	write(".punt-labs/.gitignore", "!local/\n")
	env := untrackEnv(repo, &untrackLog{})
	env.Personal = true

	out, err := runOverlays(t.Context(), env)
	require.NoError(t, err)
	assert.Zero(t, out.Items, "nothing moved")
	assert.FileExists(t, legacy)
	assert.NoFileExists(t, local)
	require.NotEmpty(t, out.Residuals)
}

// The legacy overlay lives in the store S, and so does the index that tracks
// it. In a linked worktree the invoking checkout has an index of its own, so
// asking git there would miss a file only S's index tracks.
func TestOverlaysStepAsksTheStoreWhetherAnOverlayIsTracked(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	store := corpusRepo(t, "v4.20.4")
	checkout := filepath.Join(t.TempDir(), "linked")
	gitIn(t, store, "worktree", "add", "-q", "-b", "linked", checkout)
	write := func(rel, data string) string {
		p := filepath.Join(store, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(data), 0o600))
		return p
	}
	write(".punt-labs/ethos/identities/dev.yaml", "name: Dev\nhandle: dev\nkind: human\n")
	legacy := write(".punt-labs/ethos/identities/dev.ext/vox.local.yaml", "voice: v\n")
	gitIn(t, store, "add", "-f", "--", ".punt-labs/ethos/identities/dev.ext/vox.local.yaml") // S's index only
	p, err := layout.NewRepository(store, checkout, layout.RecordBlame)
	require.NoError(t, err)
	env := Env{Roots: resolve.Located{Store: store, Checkout: checkout}, Policy: p, Log: &untrackLog{}, Personal: true}

	out, err := runOverlays(t.Context(), env)
	require.NoError(t, err)
	assert.Zero(t, out.Items, "a tracked overlay is not moved")
	assert.FileExists(t, legacy)
}

// The destination in the local zone may be tracked too (an earlier release
// committed it). Writing it would change a tracked file, so the move waits:
// the source stays and the destination keeps its bytes.
func TestOverlaysStepLeavesATrackedDestinationAlone(t *testing.T) {
	for _, personal := range []bool{true, false} {
		t.Run(map[bool]string{true: "personal", false: "full"}[personal], func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			repo := corpusRepo(t, "v4.20.4")
			write := func(rel, data string) string {
				p := filepath.Join(repo, filepath.FromSlash(rel))
				require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
				require.NoError(t, os.WriteFile(p, []byte(data), 0o600))
				return p
			}
			write(".punt-labs/ethos/identities/dev.yaml", "name: Dev\nhandle: dev\nkind: human\n")
			legacy := write(".punt-labs/ethos/identities/dev.ext/vox.local.yaml", "voice: legacy\n")
			rel := ".punt-labs/local/ethos/identities/dev.ext/vox.local.yaml"
			dest := write(rel, "")
			gitIn(t, repo, "add", "-f", "--", rel)
			gitIn(t, repo, "-c", "commit.gpgsign=false", "commit", "-q", "-m", "tracked destination")
			env := untrackEnv(repo, &untrackLog{})
			env.Personal = personal

			out, err := runOverlays(t.Context(), env)
			require.NoError(t, err)
			assert.Zero(t, out.Items)
			assert.FileExists(t, legacy, "the source stays")
			got, rerr := os.ReadFile(dest)
			require.NoError(t, rerr)
			assert.Empty(t, got, "the tracked destination is not written")
			require.NotEmpty(t, out.Residuals)
		})
	}
}
