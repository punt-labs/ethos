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

// treeState hashes every file a personal checkout must not write: the whole
// work tree outside .punt-labs/local/ethos/, plus the index and the hooks. The
// clone's .git/info/exclude is the one other file a personal pass may write.
func treeState(t *testing.T, root string) map[string]string {
	t.Helper()
	state := map[string]string{}
	require.NoError(t, filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		require.NoError(t, err)
		rel = filepath.ToSlash(rel)
		switch {
		case rel == ".git" || strings.HasPrefix(rel, ".git/") && !(rel == ".git/index" || rel == ".git/hooks" || strings.HasPrefix(rel, ".git/hooks/")):
			if d.IsDir() && rel == ".git" {
				return nil
			}
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		case strings.HasPrefix(rel, ".punt-labs/local/ethos"):
			if d.IsDir() {
				return nil
			}
			return nil
		case d.IsDir():
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			target, err := os.Readlink(p)
			require.NoError(t, err)
			state[rel] = "link:" + target
			return nil
		}
		data, err := os.ReadFile(p)
		require.NoError(t, err)
		sum := sha256.Sum256(data)
		state[rel] = hex.EncodeToString(sum[:])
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
		".punt-labs/ethos/config.yaml":                       "active_bundle: x\n",
		".punt-labs/local/vox/creds.json":                    "{}\n",
		".punt-labs/ethos/identities/dev.ext/vox.local.yaml": "voice: tracked\n",
		".punt-labs/local/ethos/state.txt":                   "runtime\n",
	} {
		p := filepath.Join(repo, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(body), 0o644))
		gitIn(t, repo, "add", "-f", "--", rel)
	}
	gitIn(t, repo, "-c", "commit.gpgsign=false", "commit", "-q", "-m", "fixture")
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
					repairSupported = false
					t.Cleanup(func() { repairSupported = supported })
					if name == "*" {
						_, err := EnsureUnbounded(ctx, roots, global)
						require.NoError(t, err)
					}
				}
				if !(mode == "unsupported" && name == "*") {
					res, err := ensure(ctx, roots, global, o)
					res, err = o.withGuard(ctx, roots, global, res, err)
					require.NoError(t, err)
				}

				assert.Equal(t, index, gitIn(t, roots.Checkout, "ls-files", "-s"), "the index is untouched")
				assert.Empty(t, gitIn(t, roots.Checkout, "diff", "--cached", "--name-only"))
				assert.Equal(t, before, treeState(t, roots.Checkout), "no file outside .punt-labs/local/ethos/ changed")
			})
		}
	}
}
