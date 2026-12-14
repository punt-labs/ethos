package doctor

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/punt-labs/ethos/v4/internal/identity"
	"github.com/punt-labs/ethos/v4/internal/resolve"
	"github.com/punt-labs/ethos/v4/internal/testhelpers"
	"github.com/punt-labs/ethos/v4/internal/vendor"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// repoOnlySet builds a repo whose .punt-labs/ethos/ holds a complete,
// self-standing identity set and whose config selects repo-only.
func repoOnlySet(t *testing.T, resolution string) (repoRoot, ethosRoot string) {
	t.Helper()
	repoRoot = t.TempDir()
	ethosRoot = filepath.Join(repoRoot, ".punt-labs", "ethos")

	write := func(rel, body string) {
		p := filepath.Join(ethosRoot, rel)
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(body), 0o644))
	}
	write("identities/bwk.yaml",
		"name: Brian K\nhandle: bwk\nkind: agent\npersonality: kernighan\n")
	write("personalities/kernighan.md", "# Kernighan\n\nSimplicity.\n")
	write("roles/go-specialist.yaml", "name: go-specialist\nresponsibilities:\n  - Go\n")
	write("teams/engineering.yaml",
		"name: engineering\nmembers:\n  - identity: bwk\n    role: go-specialist\n")
	write("identities/bwk.ext/quarry.yaml", "memory_collection: bwk-mem\n")
	write(filepath.Join("..", "ethos.yaml"), "resolution: "+resolution+"\n")

	require.NoError(t, os.WriteFile(vendor.ManifestPath(ethosRoot), []byte(
		"version: 1\nseeds: [bwk]\nidentities:\n  - handle: bwk\n    ext:\n      - quarry.yaml\n"),
		0o644))
	return repoRoot, ethosRoot
}

// repoOnlyStore builds the store doctor would be handed for a repo whose
// identities live in .punt-labs/ethos/.
func repoOnlyStore(t *testing.T, repoRoot string) identity.IdentityStore {
	t.Helper()
	if repoRoot == "" {
		return identity.NewStore(t.TempDir())
	}
	return identity.NewLayeredStoreWithBundle(
		identity.NewStore(filepath.Join(repoRoot, ".punt-labs", "ethos")),
		nil, identity.NewStore(t.TempDir()), true)
}

func TestCheckRepoSetComplete(t *testing.T) {
	t.Run("complete set passes", func(t *testing.T) {
		repoRoot, _ := repoOnlySet(t, "repo-only")
		r := CheckRepoSetComplete(repoOnlyStore(t, repoRoot), repoRoot)
		assert.Equal(t, "PASS", r.Status, r.Detail)
		assert.Contains(t, r.Detail, "1 identities")
	})

	// Layered mode is not held to this bar: the global fallback is
	// expected to catch the tail, so an incomplete repo layer is normal.
	t.Run("layered is not applicable", func(t *testing.T) {
		repoRoot, ethosRoot := repoOnlySet(t, "layered")
		require.NoError(t, os.Remove(filepath.Join(ethosRoot, "personalities", "kernighan.md")))
		r := CheckRepoSetComplete(repoOnlyStore(t, repoRoot), repoRoot)
		assert.Equal(t, "PASS", r.Status)
		assert.Contains(t, r.Detail, "not applicable")
	})

	t.Run("missing attribute fails and names it", func(t *testing.T) {
		repoRoot, ethosRoot := repoOnlySet(t, "repo-only")
		require.NoError(t, os.Remove(filepath.Join(ethosRoot, "personalities", "kernighan.md")))

		r := CheckRepoSetComplete(repoOnlyStore(t, repoRoot), repoRoot)
		assert.Equal(t, "FAIL", r.Status)
		assert.Contains(t, r.Detail, "personalities/kernighan")
		// The remedy must be runnable: a bare `ethos vendor --apply` exits
		// "no identities selected", so it has to name seeds.
		assert.Contains(t, r.Detail, "ethos vendor bwk --apply")
	})

	// A set with nothing left to seed from still gets a command that runs.
	t.Run("repair command falls back to --all with no handles", func(t *testing.T) {
		assert.Equal(t, "ethos vendor --all --apply", repairCommand(&vendor.Report{}))
	})

	// The manifest is what makes an omitted extension detectable at all.
	t.Run("missing manifest-recorded extension fails", func(t *testing.T) {
		repoRoot, ethosRoot := repoOnlySet(t, "repo-only")
		require.NoError(t, os.Remove(filepath.Join(ethosRoot, "identities", "bwk.ext", "quarry.yaml")))

		r := CheckRepoSetComplete(repoOnlyStore(t, repoRoot), repoRoot)
		assert.Equal(t, "FAIL", r.Status)
		assert.Contains(t, r.Detail, "ext/bwk/quarry")
	})

	// A hand-authored set is legal, but the limit must be visible: a PASS
	// would imply a guarantee about extensions that doctor cannot make.
	t.Run("no manifest warns that ext is unverifiable", func(t *testing.T) {
		repoRoot, ethosRoot := repoOnlySet(t, "repo-only")
		require.NoError(t, os.Remove(vendor.ManifestPath(ethosRoot)))

		r := CheckRepoSetComplete(repoOnlyStore(t, repoRoot), repoRoot)
		assert.Equal(t, "WARN", r.Status)
		assert.Contains(t, r.Detail, "unverifiable")
	})

	t.Run("repo-only without a store fails", func(t *testing.T) {
		repoRoot, ethosRoot := repoOnlySet(t, "repo-only")
		require.NoError(t, os.RemoveAll(ethosRoot))

		r := CheckRepoSetComplete(repoOnlyStore(t, repoRoot), repoRoot)
		assert.Equal(t, "FAIL", r.Status)
	})

	t.Run("no repo passes", func(t *testing.T) {
		assert.Equal(t, "PASS", CheckRepoSetComplete(repoOnlyStore(t, ""), "").Status)
	})

	// repo-only is legal with identities supplied entirely by a
	// repo-local bundle and no .punt-labs/ethos/ directory at all.
	// Checking the conventional path alone failed a layout that resolves
	// perfectly at runtime (Bugbot, PR #410).
	t.Run("bundle-only layout is checked, not failed", func(t *testing.T) {
		repoRoot, ethosRoot := repoOnlySet(t, "repo-only")
		bundleRoot := filepath.Join(repoRoot, ".punt-labs", "ethos-bundles", "org")
		require.NoError(t, os.MkdirAll(filepath.Dir(bundleRoot), 0o755))
		require.NoError(t, os.Rename(ethosRoot, bundleRoot))
		// The config still has to live where LoadRepoConfig reads it.
		require.NoError(t, os.WriteFile(
			filepath.Join(repoRoot, ".punt-labs", "ethos.yaml"),
			[]byte("resolution: repo-only\n"), 0o644))

		store := identity.NewLayeredStoreWithBundle(
			nil, identity.NewStore(bundleRoot), identity.NewStore(t.TempDir()), true)

		r := CheckRepoSetComplete(store, repoRoot)
		assert.Equal(t, "PASS", r.Status, r.Detail)
		assert.Contains(t, r.Detail, "1 identities")
	})
}

// gitRepo initializes a real repo: the check asks git, so a fixture that
// fakes .gitignore parsing would not exercise what ships.
func gitRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, args := range [][]string{
		{"init", root},
		{"-C", root, "config", "user.email", "t@example.com"},
		{"-C", root, "config", "user.name", "Test"},
	} {
		cmd := testhelpers.GitCommand(args...)
		cmd.Env = append(cmd.Env, "HOME="+t.TempDir(), "GIT_CONFIG_GLOBAL=/dev/null")
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "git %v: %s", args, out)
	}
	return root
}

func writeLocalExt(t *testing.T, root string) string {
	t.Helper()
	rel := filepath.Join(".punt-labs", "ethos", "identities", "bwk.ext", "quarry.local.yaml")
	p := filepath.Join(root, rel)
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(t, os.WriteFile(p, []byte("api_token: s3cret\n"), 0o644))
	return rel
}

func TestCheckLocalExtNotTracked(t *testing.T) {
	t.Run("ignored and untracked passes", func(t *testing.T) {
		root := gitRepo(t)
		require.NoError(t, os.WriteFile(filepath.Join(root, ".gitignore"),
			[]byte(GitignoreRule+"\n"), 0o644))
		writeLocalExt(t, root)

		r := CheckLocalExtNotTracked(root)
		assert.Equal(t, "PASS", r.Status, r.Detail)
	})

	// Nothing is exposed yet, but the next `ext set --local` would be.
	t.Run("missing rule warns", func(t *testing.T) {
		root := gitRepo(t)
		markShared(t, root)
		writeLocalExt(t, root)

		r := CheckLocalExtNotTracked(root)
		assert.Equal(t, "WARN", r.Status)
		assert.Contains(t, r.Detail, GitignoreRule)
	})

	// The case the rule cannot fix: .gitignore does NOT untrack a file
	// already in the index, so adding the rule would leave the secret
	// committed and the repo looking clean.
	t.Run("already tracked fails with the untrack command", func(t *testing.T) {
		root := gitRepo(t)
		require.NoError(t, os.WriteFile(filepath.Join(root, ".gitignore"),
			[]byte(GitignoreRule+"\n"), 0o644))
		rel := writeLocalExt(t, root)

		add := testhelpers.GitCommand("-C", root, "add", "-f", rel)
		out, err := add.CombinedOutput()
		require.NoError(t, err, string(out))

		r := CheckLocalExtNotTracked(root)
		assert.Equal(t, "FAIL", r.Status)
		assert.Contains(t, r.Detail, "quarry.local.yaml")
		assert.NotContains(t, r.Detail, "git rm --cached")
	})

	t.Run("no repo passes", func(t *testing.T) {
		assert.Equal(t, "PASS", CheckLocalExtNotTracked("").Status)
	})

	// A git failure means the check did not run. PASS would report that
	// tracking was verified when nothing was — a false all-clear on
	// secret-bearing files (Copilot, PR #410).
	// A directory git cannot even enter. (A temp dir would not do: `git -C`
	// walks up, and TMPDIR here sits inside a real repo, so git would
	// happily answer about the enclosing checkout.)
	t.Run("unverifiable warns rather than passing", func(t *testing.T) {
		r := CheckLocalExtNotTracked(filepath.Join(t.TempDir(), "does-not-exist"))
		assert.Equal(t, "WARN", r.Status)
		assert.Contains(t, r.Detail, "could not verify")
	})

	// The detector scans the whole .punt-labs/ tree, not just ethos's. A
	// tracked vox or beadle secret is as committed as a tracked ethos one,
	// and the narrow scan walked past both.
	t.Run("tracked non-ethos secret fails", func(t *testing.T) {
		for _, rel := range []string{
			".punt-labs/vox/vox.local.md",
			".punt-labs/beadle/creds.local.json",
			".punt-labs/top.local.env",
		} {
			t.Run(rel, func(t *testing.T) {
				root := gitRepo(t)
				markShared(t, root)
				require.NoError(t, os.WriteFile(filepath.Join(root, ".gitignore"),
					[]byte(GitignoreRule+"\n"), 0o644))
				p := filepath.Join(root, filepath.FromSlash(rel))
				require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
				require.NoError(t, os.WriteFile(p, []byte("token: s3cret\n"), 0o644))

				add := testhelpers.GitCommand("-C", root, "add", "-f", rel)
				out, err := add.CombinedOutput()
				require.NoError(t, err, string(out))

				r := CheckLocalExtNotTracked(root)
				assert.Equal(t, "FAIL", r.Status, r.Detail)
				assert.Contains(t, r.Detail, rel)
			})
		}
	})

	// Coverage is enable's predicate now, so a rule that protects only part
	// of .punt-labs/ must not read as protection — doctor and the commands
	// that write the rule have to give the same answer.
	t.Run("partial rule warns", func(t *testing.T) {
		for _, rule := range []string{
			".punt-labs/ethos/**/*.local.yaml",
			".punt-labs/**/*.local.yaml",
			".punt-labs/ethos/**/*.local.*",
		} {
			t.Run(rule, func(t *testing.T) {
				root := gitRepo(t)
				markShared(t, root)
				require.NoError(t, os.WriteFile(filepath.Join(root, ".gitignore"),
					[]byte(rule+"\n"), 0o644))
				writeLocalExt(t, root)

				r := CheckLocalExtNotTracked(root)
				assert.Equal(t, "WARN", r.Status, r.Detail)
				assert.Contains(t, r.Detail, GitignoreRule)
			})
		}
	})
	// .git/info/exclude protects this clone and no other: accepted for a personal
	// checkout, refused where the committed marker decides enablement.
	t.Run("info/exclude counts for a personal checkout", func(t *testing.T) {
		root := gitRepo(t)
		require.NoError(t, os.WriteFile(filepath.Join(root, ".git", "info", "exclude"),
			[]byte(GitignoreRule+"\n"), 0o644))
		markPersonal(t, root)
		writeLocalExt(t, root)

		r := CheckLocalExtNotTracked(root)
		assert.Equal(t, "PASS", r.Status, r.Detail)
	})
	t.Run("an unreadable marker is not a pass", func(t *testing.T) {
		root := gitRepo(t)
		require.NoError(t, os.WriteFile(filepath.Join(root, ".git", "info", "exclude"),
			[]byte(GitignoreRule+"\n"), 0o644))
		writeLocalExt(t, root)
		// A directory where the marker file belongs cannot be read as a marker.
		require.NoError(t, os.MkdirAll(filepath.Join(root, filepath.FromSlash(resolve.LocalEnabledFile)), 0o755))
		_, enErr := resolve.EffectiveEnablement(root)
		require.Error(t, enErr)
		r := CheckLocalExtNotTracked(root)
		assert.Equal(t, "WARN", r.Status, r.Detail)
		assert.Contains(t, r.Detail, "could not verify")
	})
	t.Run("info/exclude does not count under the shared marker", func(t *testing.T) {
		root := gitRepo(t)
		require.NoError(t, os.WriteFile(filepath.Join(root, ".git", "info", "exclude"),
			[]byte(GitignoreRule+"\n"), 0o644))
		marker := filepath.Join(root, resolve.ProjectEnabledFile)
		require.NoError(t, os.MkdirAll(filepath.Dir(marker), 0o755))
		require.NoError(t, os.WriteFile(marker, nil, 0o644))
		writeLocalExt(t, root)

		r := CheckLocalExtNotTracked(root)
		assert.Equal(t, "WARN", r.Status, r.Detail)
	})
}

func TestCheckExtCredentialNames(t *testing.T) {
	newStore := func(t *testing.T) *identity.Store {
		t.Helper()
		s := identity.NewStore(t.TempDir())
		require.NoError(t, s.Save(&identity.Identity{Name: "Mal", Handle: "mal", Kind: "human"}))
		return s
	}

	t.Run("clean keys pass", func(t *testing.T) {
		s := newStore(t)
		require.NoError(t, s.ExtSet("mal", "quarry", "memory_collection", "mem"))
		require.NoError(t, s.ExtSet("mal", "beadle", "gpg_key_id", "ABC"))

		r := CheckExtCredentialNames(s)
		assert.Equal(t, "PASS", r.Status, r.Detail)
	})

	// Advisory, not fatal: doctor is a health check, and a repo whose
	// extensions predate the lint should be told, not stopped. Vendor is
	// where it blocks, because vendor is what writes into git.
	t.Run("credential-named keys warn", func(t *testing.T) {
		s := newStore(t)
		require.NoError(t, s.ExtSet("mal", "quarry", "api_token", "s3cret"))

		r := CheckExtCredentialNames(s)
		assert.Equal(t, "WARN", r.Status)
		assert.Contains(t, r.Detail, "mal quarry/api_token")
		assert.Contains(t, r.Detail, "tracked base identity")
	})

	// Following the check's own advice must clear it. Reading the merged
	// view would keep flagging the key after the user moved it to
	// .local — advice that can never be satisfied is noise.
	t.Run("moving the key to .local clears the warning", func(t *testing.T) {
		s := newStore(t)
		require.NoError(t, s.ExtSet("mal", "quarry", "api_token", "s3cret", identity.Local(true)))
		require.NoError(t, s.ExtSet("mal", "quarry", "memory_collection", "mem"))

		// The merged view still holds the credential-named key...
		merged, err := s.ExtGet("mal", "quarry", "")
		require.NoError(t, err)
		require.Contains(t, merged, "api_token")

		// ...but only the base file is git-bound, so the check is quiet.
		r := CheckExtCredentialNames(s)
		assert.Equal(t, "PASS", r.Status, r.Detail)
	})

	t.Run("nil store passes", func(t *testing.T) {
		assert.Equal(t, "PASS", CheckExtCredentialNames(nil).Status)
	})

	// A check that could not look is not a pass.
	t.Run("list error warns", func(t *testing.T) {
		r := CheckExtCredentialNames(failingStore{IdentityStore: newStore(t), listErr: errors.New("disk on fire")})
		assert.Equal(t, "WARN", r.Status, r.Detail)
		assert.Contains(t, r.Detail, "disk on fire")
	})

	t.Run("ext list error warns with the reason", func(t *testing.T) {
		r := CheckExtCredentialNames(failingStore{IdentityStore: newStore(t), extErr: errors.New("ext dir unreadable")})
		assert.Equal(t, "WARN", r.Status, r.Detail)
		assert.Contains(t, r.Detail, "mal")
		assert.Contains(t, r.Detail, "ext dir unreadable")
	})

	t.Run("unreadable extension file warns with the reason", func(t *testing.T) {
		s := newStore(t)
		require.NoError(t, s.ExtSet("mal", "quarry", "memory_collection", "mem"))
		require.NoError(t, os.WriteFile(filepath.Join(s.ExtDir("mal"), "quarry.yaml"), []byte("key: [unclosed\n"), 0o600))
		r := CheckExtCredentialNames(s)
		assert.Equal(t, "WARN", r.Status, r.Detail)
		assert.Contains(t, r.Detail, "quarry")
	})

	t.Run("a credential key and an unreadable file are both reported", func(t *testing.T) {
		s := newStore(t)
		require.NoError(t, s.Save(&identity.Identity{Name: "Zoe", Handle: "zoe", Kind: "human"}))
		require.NoError(t, s.ExtSet("mal", "quarry", "api_token", "s3cret"))
		require.NoError(t, s.ExtSet("zoe", "beadle", "gpg_key_id", "ABC"))
		require.NoError(t, os.WriteFile(filepath.Join(s.ExtDir("zoe"), "beadle.yaml"), []byte("key: [unclosed\n"), 0o600))
		r := CheckExtCredentialNames(s)
		assert.Equal(t, "WARN", r.Status, r.Detail)
		assert.Contains(t, r.Detail, "mal quarry/api_token")
		assert.Contains(t, r.Detail, "zoe")
	})
}

// failingStore fails List or ExtList with the given error.
type failingStore struct {
	identity.IdentityStore
	listErr, extErr error
}

func (f failingStore) List() (*identity.ListResult, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.IdentityStore.List()
}

func (f failingStore) ExtList(handle string) ([]string, error) {
	if f.extErr != nil {
		return nil, f.extErr
	}
	return f.IdentityStore.ExtList(handle)
}

// markShared writes the committed enabled marker, so the repository is on.
func markShared(t *testing.T, root string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(resolve.ProjectEnabledFile))
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(t, os.WriteFile(p, nil, 0o644))
}

func markPersonal(t *testing.T, root string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(resolve.LocalEnabledFile))
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(t, os.WriteFile(p, nil, 0o644))
}
