package autorepair

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/resolve"
)

// legacyOverlay is the untracked, ignored overlay the fixture holds so the move
// runs; the move is the one local-zone change a personal pass may make.
const legacyOverlay = ".punt-labs/ethos/identities/dev2.ext/vox.local.yaml"

// treeState hashes everything a personal pass must not change. The rule is
// exact: a personal pass may change only paths that are untracked and ignored,
// plus .git/info/exclude (and the sibling lock beside it, TED-15). So every tracked file keeps its bytes and mode, and
// everything in .git except info/exclude is unchanged. Untracked files under
// the local zone are ethos's own and skipped, as is the overlay being moved.
func treeState(t *testing.T, root string) map[string]string {
	t.Helper()
	tracked := map[string]bool{}
	for _, p := range strings.Split(gitIn(t, root, "ls-files", "-z"), "\x00") {
		tracked[p] = true
	}
	state := map[string]string{}
	require.NoError(t, filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		require.NoError(t, err)
		rel = filepath.ToSlash(rel)
		switch {
		case rel == ".git/info/exclude" || rel == ".git/info/.exclude.punt-import.lock" || rel == legacyOverlay:
			return nil
		case strings.HasPrefix(rel, ".punt-labs/local/ethos") && !tracked[rel]:
			return nil
		case d.IsDir():
			return nil
		}
		info, err := d.Info()
		require.NoError(t, err)
		if d.Type()&fs.ModeSymlink != 0 {
			target, err := os.Readlink(p)
			require.NoError(t, err)
			state[rel] = "link:" + target
			return nil
		}
		data, err := os.ReadFile(p)
		require.NoError(t, err)
		sum := sha256.Sum256(data)
		state[rel] = hex.EncodeToString(sum[:]) + " " + info.Mode().String()
		return nil
	}))
	return state
}

// personalFixture is a repository that has everything a repair step might
// rewrite: the v4.20.4 corpus (tracked locks, logs, prompts), a legacy config,
// and a tracked file another tool owns under the local zone.
func personalFixture(t *testing.T) (resolve.Located, string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	repo := corpusRepo(t, "v4.20.4")
	for rel, body := range map[string]string{
		".punt-labs/ethos/config.yaml":                             "active_bundle: x\n",
		".punt-labs/local/vox/creds.json":                          "{}\n",
		".punt-labs/ethos/identities/dev.ext/vox.local.yaml":       "voice: tracked\n",
		".punt-labs/local/ethos/state.txt":                         "runtime\n",
		".punt-labs/local/ethos/layout-personal.yaml":              "committed\n",
		".punt-labs/local/ethos/identities/dev.ext/vox.local.yaml": "voice: tracked dest\n",
	} {
		p := filepath.Join(repo, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(body), 0o644))
		gitIn(t, repo, "add", "-f", "--", rel)
	}
	gitIn(t, repo, "-c", "commit.gpgsign=false", "commit", "-q", "-m", "fixture")
	untracked := filepath.Join(repo, filepath.FromSlash(legacyOverlay))
	require.NoError(t, os.MkdirAll(filepath.Dir(untracked), 0o755))
	require.NoError(t, os.WriteFile(untracked, []byte("voice: legacy\n"), 0o600))
	return resolve.Located{Store: repo, Checkout: repo}, filepath.Join(t.TempDir(), "global")
}

// In a personal checkout, and where repair is unsupported, no step writes the
// shared tree, the index or the hooks. Each step runs alone, then the whole
// pass runs.
func TestPersonalModeWritesOnlyMachineLocalStorage(t *testing.T) {
	names := append([]string{"*"}, StepOrder...)
	for _, mode := range []string{"personal", "unsupported"} {
		for _, name := range names {
			t.Run(mode+"/"+name, func(t *testing.T) {
				roots, global := personalFixture(t)
				before := treeState(t, roots.Checkout)
				index := gitIn(t, roots.Checkout, "ls-files", "-s")

				ctx := WithPersonalCheckout(t.Context())
				o := defaultOptions()
				o.applyPersonal(ctx)
				if name != "*" {
					o.order = []string{name}
				}
				if mode == "unsupported" {
					// Production reaches only Ensure here; every step name runs
					// the same entry, and nothing is written.
					repairSupported = false
					t.Cleanup(func() { repairSupported = supported })
					_, err := EnsureUnbounded(ctx, roots, global)
					require.NoError(t, err)
				} else {
					res, err := ensure(ctx, roots, global, o)
					_, err = o.withGuard(ctx, roots, global, res, err)
					require.NoError(t, err)
				}

				if mode == "personal" && name == "*" {
					assert.NoFileExists(t, filepath.Join(roots.Checkout, filepath.FromSlash(legacyOverlay)), "the untracked overlay was moved")
					assert.FileExists(t, filepath.Join(roots.Checkout, ".punt-labs/local/ethos/identities/dev2.ext/vox.local.yaml"))
				}
				assert.Equal(t, index, gitIn(t, roots.Checkout, "ls-files", "-s"), "the index is untouched")
				assert.Empty(t, gitIn(t, roots.Checkout, "diff", "--cached", "--name-only"))
				assert.Equal(t, before, treeState(t, roots.Checkout), "no file outside .punt-labs/local/ethos/ changed")
			})
		}
	}
}
