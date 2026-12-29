package vendor

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// linkOutside puts a link at rel under root to a new file, holding body, in
// another directory, and returns that file.
func linkOutside(t *testing.T, root, rel, body string) string {
	t.Helper()
	outside := filepath.Join(t.TempDir(), "outside")
	require.NoError(t, os.WriteFile(outside, []byte(body), 0o644))
	link := filepath.Join(root, filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(link), 0o755))
	require.NoError(t, os.Symlink(outside, link))
	return outside
}

func assertFileHolds(t *testing.T, path, body string) {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, body, string(data), path)
}

// A link where the run writes a file is never written through: the plan leaves
// its target alone, and the apply replaces the link with a file.
func TestRun_DoesNotWriteThroughALinkAtADestination(t *testing.T) {
	for _, tc := range []struct{ name, rel, body string }{
		{"attribute", "personalities/kernighan.md", "mine\n"},
		{"extension file", "identities/bwk.ext/vox.yaml", "voice: mine\n"},
		{"manifest", ManifestName, "version: 1\n"},
	} {
		for _, keep := range []bool{true, false} {
			for _, apply := range []bool{false, true} {
				name := tc.name
				if keep {
					name += " keep-manifest"
				}
				if apply {
					name += " apply"
				}
				t.Run(name, func(t *testing.T) {
					f := newFixture(t)
					f.seedOrg(t)
					f.writeGlobal(t, "identities/bwk.ext/vox.yaml", "voice: fin\n")
					// A destination that is also a source refuses a linked
					// extension file before any write, so this one is not.
					dest := f.repo
					if tc.name == "extension file" {
						dest = t.TempDir()
					}
					outside := linkOutside(t, dest, tc.rel, tc.body)

					_, err := f.run(t, Options{Handles: []string{"bwk"}, Dest: dest, KeepManifest: keep, Apply: apply})
					require.NoError(t, err)

					assertFileHolds(t, outside, tc.body)
					info, err := os.Lstat(filepath.Join(dest, filepath.FromSlash(tc.rel)))
					require.NoError(t, err)
					assert.Equal(t, apply, info.Mode().IsRegular(), "mode %s", info.Mode())
				})
			}
		}
	}
}

// A linked directory holds files the run would replace in place, so the run
// refuses it before the first write.
func TestRun_RefusesALinkedDestinationDirectory(t *testing.T) {
	for _, tc := range []struct{ name, link, file string }{
		{"attribute directory", "personalities", "kernighan.md"},
		{"identity directory", "identities", "bwk.yaml"},
		{"extension directory", "identities/bwk.ext", "vox.yaml"},
	} {
		for _, keep := range []bool{true, false} {
			for _, apply := range []bool{false, true} {
				name := tc.name
				if keep {
					name += " keep-manifest"
				}
				if apply {
					name += " apply"
				}
				t.Run(name, func(t *testing.T) {
					f := newFixture(t)
					f.seedOrg(t)
					f.writeGlobal(t, "identities/bwk.ext/vox.yaml", "voice: fin\n")
					outside := t.TempDir()
					target := filepath.Join(outside, tc.file)
					require.NoError(t, os.WriteFile(target, []byte("name: mine\n"), 0o644))
					link := filepath.Join(f.repo, filepath.FromSlash(tc.link))
					require.NoError(t, os.MkdirAll(filepath.Dir(link), 0o755))
					require.NoError(t, os.Symlink(outside, link))

					// CheckSources makes the plain plan look at its files.
					_, err := f.run(t, Options{
						Handles: []string{"bwk"}, KeepManifest: keep, Apply: apply, CheckSources: true,
					})
					require.ErrorContains(t, err, link)
					require.ErrorContains(t, err, "symlink")

					assertFileHolds(t, target, "name: mine\n")
					entries, err := os.ReadDir(outside)
					require.NoError(t, err)
					assert.Len(t, entries, 1)
					assert.NoFileExists(t, filepath.Join(f.repo, "teams", "engineering.yaml"))
				})
			}
		}
	}
}

// A linked directory the run writes nothing into is still judged.
func TestKeepManifest_PlansOverALinkedDirectory(t *testing.T) {
	f := newFixture(t)
	f.seedOrg(t)
	require.NoError(t, os.MkdirAll(filepath.Join(f.repo, "identities"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(f.repo, "identities", "zed.yaml"),
		[]byte("name: Zed\nhandle: zed\nkind: agent\n"), 0o644))
	outside := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(outside, "a.yaml"), []byte("k: v\n"), 0o644))
	require.NoError(t, os.Symlink(outside, filepath.Join(f.repo, "identities", "zed.ext")))
	require.NoError(t, os.WriteFile(ManifestPath(f.repo),
		[]byte("version: 1\nidentities:\n  - handle: zed\n    ext: [a.yaml, b.yaml]\n"), 0o644))

	p, err := f.run(t, Options{Handles: []string{"bwk"}, KeepManifest: true})
	require.NoError(t, err)

	assert.Equal(t, []string{
		".vendor.yaml names extension file identities/zed.ext/b.yaml, which the repository lacks",
	}, p.Gaps)
	assertFileHolds(t, filepath.Join(outside, "a.yaml"), "k: v\n")
}

// A destination the run cannot write as planned is an error naming it.
func TestRun_NamesADestinationItCannotUse(t *testing.T) {
	for _, tc := range []struct {
		name, path string
		keep       bool
		arrange    func(t *testing.T, path string)
	}{
		{"file where a directory belongs", "personalities", false, func(t *testing.T, path string) {
			require.NoError(t, os.WriteFile(path, []byte("mine\n"), 0o644))
		}},
		{"directory where a file belongs", "personalities/kernighan.md", false, func(t *testing.T, path string) {
			require.NoError(t, os.MkdirAll(path, 0o755))
		}},
		{"link that leads to itself", "talents/loop.md", true, func(t *testing.T, path string) {
			require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
			require.NoError(t, os.Symlink(path, path))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.seedOrg(t)
			dest := t.TempDir()
			path := filepath.Join(dest, filepath.FromSlash(tc.path))
			tc.arrange(t, path)

			_, err := f.run(t, Options{Handles: []string{"bwk"}, Dest: dest, KeepManifest: tc.keep, Apply: true})

			require.ErrorContains(t, err, filepath.Base(path))
		})
	}
}
