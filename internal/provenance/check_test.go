package provenance

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const manifestFixture = Directory + "fixture.yaml"

// checkRepo returns a scratch repository holding one base commit, and that
// commit's identity.
func checkRepo(t *testing.T) (Repository, string) {
	t.Helper()
	r := Repository{Root: t.TempDir(), Env: []string{"HOME=" + t.TempDir(), "PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_SYSTEM=" + os.DevNull}}
	gitTest(t, r, "init", "-b", "main")
	gitTest(t, r, "config", "user.name", "Fixture")
	gitTest(t, r, "config", "user.email", "fixture@example.invalid")
	writeTest(t, r.Root, "main.go", []byte("package main\n"))
	writeTest(t, r.Root, Directory+"old.yaml", []byte("old: true\n"))
	commitCheck(t, r, "base")
	base := gitTest(t, r, "rev-parse", "HEAD")
	gitTest(t, r, "checkout", "-b", "feature")
	return r, base
}

func commitCheck(t *testing.T, r Repository, message string) {
	t.Helper()
	gitTest(t, r, "add", "-A")
	gitTest(t, r, "commit", "-m", message)
}

func TestCheckCodeChangeNeedsAddedManifest(t *testing.T) {
	tests := []struct {
		name      string
		write     []string
		passed    bool
		code      []string
		manifests []string
	}{
		{"code alone", []string{"main.go", "go.mod"}, false, []string{"go.mod", "main.go"}, []string{}},
		{"code with added manifest", []string{"main.go", manifestFixture}, true, []string{"main.go"}, []string{manifestFixture}},
		{"modified manifest does not count", []string{"main.go", Directory + "old.yaml"}, false, []string{"main.go"}, []string{}},
		{"exempt paths", []string{"README.md", "pkg/NOTES.md", "docs/a/b.tex", ".punt-labs/ethos.yaml"}, true, []string{}, []string{}},
		{"docs prefix is a directory, not a name", []string{"docsite/x.go", "a.md.go"}, false, []string{"a.md.go", "docsite/x.go"}, []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, base := checkRepo(t)
			for _, p := range tt.write {
				writeTest(t, r.Root, p, []byte("changed\n"))
			}
			commitCheck(t, r, "change")
			got, err := r.Check(context.Background(), base)
			require.NoError(t, err)
			assert.Equal(t, tt.passed, got.Passed)
			assert.Equal(t, tt.code, got.CodePaths)
			assert.Equal(t, tt.manifests, got.Manifests)
			assert.Empty(t, got.Exemptions)
		})
	}
}

func TestCheckCountsDeletedAndRenamedAwayCode(t *testing.T) {
	r, base := checkRepo(t)
	require.NoError(t, os.Rename(filepath.Join(r.Root, "main.go"), filepath.Join(r.Root, "main.md")))
	commitCheck(t, r, "rename code into an exempt name")
	got, err := r.Check(context.Background(), base)
	require.NoError(t, err)
	assert.False(t, got.Passed)
	assert.Equal(t, []string{"main.go"}, got.CodePaths)
}

func TestCheckExemptTrailer(t *testing.T) {
	tests := []struct {
		name, message string
		exemptions    []string
	}{
		{"trailer", "chore: bump\n\nEthos-Provenance-Exempt: dependency bump, no mission", []string{"dependency bump, no mission"}},
		{"folded trailer", "chore: bump\n\nEthos-Provenance-Exempt: dependency bump,\n no mission", []string{"dependency bump, no mission"}},
		{"prose mention", "chore: bump\n\nEthos-Provenance-Exempt: is a trailer.\n\nMore prose.", []string{}},
		{"empty reason", "chore: bump\n\nEthos-Provenance-Exempt:", []string{}},
		{"verify's trailer is not an opt-out", "chore: bump\n\nEthos-Provenance: whatever", []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, base := checkRepo(t)
			writeTest(t, r.Root, "main.go", []byte("changed\n"))
			commitCheck(t, r, tt.message)
			// The trailer counts on any commit in the range, not only the head.
			writeTest(t, r.Root, "other.go", []byte("changed\n"))
			commitCheck(t, r, "later commit")
			got, err := r.Check(context.Background(), base)
			require.NoError(t, err)
			assert.Equal(t, tt.exemptions, got.Exemptions)
			assert.Equal(t, len(tt.exemptions) > 0, got.Passed)
		})
	}
}

// The range is measured from the merge base: what the base branch gained
// after the fork neither needs nor supplies a manifest.
func TestCheckUsesMergeBase(t *testing.T) {
	r, _ := checkRepo(t)
	writeTest(t, r.Root, "main.go", []byte("changed\n"))
	commitCheck(t, r, "feature")
	gitTest(t, r, "checkout", "main")
	writeTest(t, r.Root, "upstream.go", []byte("package main\n"))
	writeTest(t, r.Root, manifestFixture, []byte("new: true\n"))
	commitCheck(t, r, "upstream\n\nEthos-Provenance-Exempt: upstream only")
	gitTest(t, r, "checkout", "feature")
	got, err := r.Check(context.Background(), "main")
	require.NoError(t, err)
	assert.False(t, got.Passed)
	assert.Equal(t, []string{"main.go"}, got.CodePaths)
	assert.Empty(t, got.Manifests)
	assert.Empty(t, got.Exemptions)
}

func TestCheckRefusesUnknownBase(t *testing.T) {
	r, _ := checkRepo(t)
	for _, base := range []string{"", "--all", "no-such-ref"} {
		_, err := r.Check(context.Background(), base)
		assert.Error(t, err, "base %q", base)
	}
}

// A base older than a main that HEAD merged would count main's own manifest
// and trailer for this change.
func TestCheckRefusesBaseOlderThanMergedHistory(t *testing.T) {
	r, base := checkRepo(t)
	gitTest(t, r, "checkout", "main")
	writeTest(t, r.Root, Directory+"other-pr.yaml", []byte("other: true\n"))
	commitCheck(t, r, "other change\n\nEthos-Provenance-Exempt: other PR's reason")
	gitTest(t, r, "checkout", "feature")
	writeTest(t, r.Root, "feature.go", []byte("package main\n"))
	commitCheck(t, r, "feature")

	got, err := r.Check(context.Background(), base)
	require.NoError(t, err)
	require.False(t, got.Passed, "before the merge")

	gitTest(t, r, "merge", "--no-edit", "main")
	got, err = r.Check(context.Background(), base)
	require.Error(t, err, "passed=%v exemptions=%v manifests=%v", got.Passed, got.Exemptions, got.Manifests)
	assert.Contains(t, err.Error(), "older than history merged into HEAD")
	assert.Contains(t, err.Error(), "current tip")
	assert.False(t, got.Passed)

	got, err = r.Check(context.Background(), "main")
	require.NoError(t, err)
	assert.False(t, got.Passed)
	assert.Equal(t, []string{"feature.go"}, got.CodePaths)
	assert.Empty(t, got.Manifests)
	assert.Empty(t, got.Exemptions)
}

// An added manifest does not count when the range deletes one: without rename
// detection a moved manifest is a deletion and an addition.
func TestCheckDeletedOrRenamedManifestDoesNotCount(t *testing.T) {
	old := Directory + "old.yaml"
	tests := []struct {
		name   string
		change func(t *testing.T, root string)
	}{
		{"deleted", func(t *testing.T, root string) {
			require.NoError(t, os.Remove(filepath.Join(root, old)))
		}},
		{"renamed", func(t *testing.T, root string) {
			require.NoError(t, os.Rename(filepath.Join(root, old), filepath.Join(root, manifestFixture)))
		}},
		{"deleted beside an added one", func(t *testing.T, root string) {
			require.NoError(t, os.Remove(filepath.Join(root, old)))
			writeTest(t, root, manifestFixture, []byte("unrelated: content\n"))
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, base := checkRepo(t)
			writeTest(t, r.Root, "main.go", []byte("changed\n"))
			tt.change(t, r.Root)
			commitCheck(t, r, "change")
			got, err := r.Check(context.Background(), base)
			require.NoError(t, err)
			assert.False(t, got.Passed, "manifests=%v", got.Manifests)
		})
	}
}

func TestCheckRefusesShallowRepository(t *testing.T) {
	r, _ := checkRepo(t)
	writeTest(t, r.Root, "main.go", []byte("changed\n"))
	commitCheck(t, r, "change")
	shallow := Repository{Root: filepath.Join(t.TempDir(), "shallow"), Env: r.Env}
	gitTest(t, r, "clone", "--depth=1", "file://"+r.Root, shallow.Root)
	_, err := shallow.Check(context.Background(), "HEAD")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "fetch-depth: 0")
}

func TestCheckClassifiesPaths(t *testing.T) {
	tests := []struct {
		path string
		code bool
	}{
		{"pkg/.punt-labs/x.go", true},
		{"pkg/docs/x.go", true},
		{"docs.go", true},
		{"README.MD", true},
		{".punt-labs/x.go", false},
		{"docs/x.go", false},
		{"pkg/README.md", false},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			r, base := checkRepo(t)
			writeTest(t, r.Root, tt.path, []byte("changed\n"))
			commitCheck(t, r, "change")
			got, err := r.Check(context.Background(), base)
			require.NoError(t, err)
			assert.Equal(t, !tt.code, got.Passed)
			want := []string{}
			if tt.code {
				want = []string{tt.path}
			}
			assert.Equal(t, want, got.CodePaths)
		})
	}
}

func TestCheckPlainCodeDeletionNeedsManifest(t *testing.T) {
	r, base := checkRepo(t)
	require.NoError(t, os.Remove(filepath.Join(r.Root, "main.go")))
	commitCheck(t, r, "delete code")
	got, err := r.Check(context.Background(), base)
	require.NoError(t, err)
	assert.False(t, got.Passed)
	assert.Equal(t, []string{"main.go"}, got.CodePaths)
}

func TestCheckCountsCommits(t *testing.T) {
	r, base := checkRepo(t)
	got, err := r.Check(context.Background(), base)
	require.NoError(t, err)
	assert.True(t, got.Passed)
	assert.Zero(t, got.Commits)
	writeTest(t, r.Root, "main.go", []byte("changed\n"))
	commitCheck(t, r, "change")
	got, err = r.Check(context.Background(), base)
	require.NoError(t, err)
	assert.Equal(t, 1, got.Commits)
}

func TestParseNameStatus(t *testing.T) {
	tests := []struct {
		name, out string
		want      []change
		wantErr   bool
	}{
		{"no changes", "", nil, false},
		{"two changes", "A\x00a.go\x00D\x00b c.go\x00", []change{{'A', "a.go"}, {'D', "b c.go"}}, false},
		{"empty status", "\x00a.go\x00", nil, true},
		{"multi-letter status", "R100\x00a.go\x00", nil, true},
		{"empty path", "A\x00\x00", nil, true},
		{"unpaired status", "A\x00a.go\x00D\x00", nil, true},
		{"unterminated", "A\x00a.go", nil, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseNameStatus([]byte(tt.out))
			assert.Equal(t, tt.wantErr, err != nil, "err=%v", err)
			assert.Equal(t, tt.want, got)
		})
	}
}
