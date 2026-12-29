package vendor

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// SkipExt leaves extension files out entirely: none is copied, the manifest
// requires none, and a credential-named key in the source refuses nothing
// because no byte of that file is read into the set.
func TestSkipExt(t *testing.T) {
	const ext = "memory_collection: bwk-mem\napi_token: s3cret\n"
	for _, tc := range []struct {
		name  string
		skip  bool
		apply bool
	}{
		{"skip plan", true, false},
		{"skip apply", true, true},
		{"no skip plan", false, false},
		{"no skip apply", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.seedOrg(t)
			f.writeGlobal(t, "identities/bwk.ext/quarry.yaml", ext)

			p, err := f.run(t, Options{Handles: []string{"bwk"}, Apply: tc.apply, SkipExt: tc.skip})

			assert.NoDirExists(t, filepath.Join(f.repo, "identities", "bwk.ext"))
			if !tc.skip {
				require.Error(t, err)
				assert.Contains(t, err.Error(), "bwk quarry/api_token")
				return
			}
			require.NoError(t, err)
			assert.Zero(t, p.ExtFiles)
			assert.Empty(t, p.Warnings)
			if !tc.apply {
				return
			}
			assert.FileExists(t, filepath.Join(f.repo, "identities", "bwk.yaml"))
			m, err := LoadManifest(f.repo)
			require.NoError(t, err)
			require.NotNil(t, m)
			assert.Equal(t, map[string][]string{"bwk": nil, "claudia": nil}, m.RequiredExt())
		})
	}
}

// The manifest is backdated before the second run, so a rewrite is visible
// however quickly the two runs follow each other.
func TestKeepManifest(t *testing.T) {
	const stamp = "generated_at: 2001-02-03T04:05:06Z"
	for _, tc := range []struct {
		name    string
		keep    bool
		change  func(t *testing.T, f *fixture, manifest string)
		rewrite bool
	}{
		{name: "unchanged set is left alone", keep: true},
		{name: "unchanged set without the option", rewrite: true},
		{
			name: "changed set",
			keep: true,
			change: func(t *testing.T, f *fixture, _ string) {
				f.writeGlobal(t, "identities/bwk.ext/quarry.yaml", "memory_collection: bwk-mem\n")
			},
			rewrite: true,
		},
		{
			name: "absent manifest",
			keep: true,
			change: func(t *testing.T, _ *fixture, manifest string) {
				require.NoError(t, os.Remove(manifest))
			},
			rewrite: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.seedOrg(t)
			opts := Options{Handles: []string{"bwk"}, Apply: true, KeepManifest: tc.keep}
			_, err := f.run(t, opts)
			require.NoError(t, err)

			path := ManifestPath(f.repo)
			data, err := os.ReadFile(path)
			require.NoError(t, err)
			lines := strings.Split(string(data), "\n")
			for i, l := range lines {
				if strings.HasPrefix(l, "generated_at:") {
					lines[i] = stamp
				}
			}
			before := strings.Join(lines, "\n")
			require.Contains(t, before, stamp)
			require.NoError(t, os.WriteFile(path, []byte(before), 0o644))
			if tc.change != nil {
				tc.change(t, f, path)
			}

			_, err = f.run(t, opts)
			require.NoError(t, err)

			after, err := os.ReadFile(path)
			require.NoError(t, err)
			if !tc.rewrite {
				assert.Equal(t, before, string(after))
				return
			}
			assert.NotContains(t, string(after), stamp)
			m, err := LoadManifest(f.repo)
			require.NoError(t, err)
			require.NotNil(t, m)
			assert.Equal(t, []string{"bwk", "claudia"}, m.Handles())
		})
	}
}

// KeepManifest refuses a manifest it cannot read before it writes anything.
func TestKeepManifest_UnreadableManifestRefusesTheRun(t *testing.T) {
	for name, body := range map[string]string{
		"newer version":  "version: 99\n",
		"merge conflict": "<<<<<<< ours\nversion: 1\n=======\nversion: 1\n>>>>>>> theirs\n",
	} {
		for _, apply := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s apply=%t", name, apply), func(t *testing.T) {
				f := newFixture(t)
				f.seedOrg(t)
				path := ManifestPath(f.repo)
				require.NoError(t, os.MkdirAll(f.repo, 0o755))
				require.NoError(t, os.WriteFile(path, []byte(body), 0o644))

				_, err := f.run(t, Options{Handles: []string{"bwk"}, Apply: apply, KeepManifest: true})

				require.Error(t, err)
				assert.Contains(t, err.Error(), ManifestName)
				data, err := os.ReadFile(path)
				require.NoError(t, err)
				assert.Equal(t, body, string(data))
				assert.NoDirExists(t, filepath.Join(f.repo, "identities"))
			})
		}
	}
}

// KeepManifest only adds: an entry, ext list, slug or seed the manifest holds
// survives a run whose closure lacks it. An ext file the manifest already
// listed and the set does not hold does not fail a run that copies none.
func TestKeepManifest_RemovesNothing(t *testing.T) {
	f := newFixture(t)
	f.seedOrg(t)
	require.NoError(t, os.MkdirAll(f.repo, 0o755))
	require.NoError(t, writeManifest(f.repo, &Manifest{
		Version: ManifestVersion,
		Seeds:   []string{"zed"},
		Identities: []VendoredIdentity{
			{Handle: "bwk", Ext: []string{"quarry.yaml"}},
			{Handle: "zed", Ext: []string{"beadle.yaml"}},
		},
		Talents: []string{"sailing"},
	}))

	_, err := f.run(t, Options{Handles: []string{"bwk"}, Apply: true, KeepManifest: true, SkipExt: true})
	require.NoError(t, err)

	m, err := LoadManifest(f.repo)
	require.NoError(t, err)
	assert.Equal(t, []string{"bwk", "zed"}, m.Seeds)
	assert.Equal(t, map[string][]string{
		"bwk": {"quarry.yaml"}, "claudia": nil, "zed": {"beadle.yaml"},
	}, m.RequiredExt())
	assert.Contains(t, m.Talents, "sailing")
}

// CheckSources makes a plan fail on the file --apply would not find, and
// writes nothing either way. An identity named in Adding needs no source file.
func TestCheckSources(t *testing.T) {
	f := newFixture(t)
	f.seedOrg(t)
	_, err := f.run(t, Options{Handles: []string{"bwk"}, CheckSources: true})
	require.NoError(t, err)
	assert.NoDirExists(t, filepath.Join(f.repo, "identities"))

	m, err := filepath.Glob(filepath.Join(f.global, "talents", "*.md"))
	require.NoError(t, err)
	require.NotEmpty(t, m)
	require.NoError(t, os.Remove(m[0]))
	_, err = f.run(t, Options{Handles: []string{"bwk"}})
	require.NoError(t, err, "a plain plan does not look for sources")

	_, err = f.run(t, Options{Handles: []string{"bwk"}, CheckSources: true})
	require.Error(t, err)
	assert.Contains(t, err.Error(), filepath.Base(m[0]))
}
