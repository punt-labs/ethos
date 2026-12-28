package seed

import (
	"github.com/punt-labs/ethos/v4/internal/seed/sidecar"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// oldImplementYAML returns the shipped implement.yaml with its
// require_delegated_worker line stripped — the exact shape GH #525 found on
// an upgrader's disk: an archetype deployed before v4.19.0 added the field,
// still sitting in the seeder's skip-if-exists category.
func oldImplementYAML(t *testing.T) (shipped, stale []byte) {
	t.Helper()
	shipped, err := fs.ReadFile(sidecar.Archetypes, "archetypes/implement.yaml")
	require.NoError(t, err)
	var kept []string
	for _, line := range strings.Split(string(shipped), "\n") {
		if strings.HasPrefix(line, "require_delegated_worker:") {
			continue
		}
		kept = append(kept, line)
	}
	return shipped, []byte(strings.Join(kept, "\n"))
}

// TestAdditiveMerge_StaleArchetypeRepaired pins GH #525's fix: a pre-v4.19.0
// implement.yaml, missing only the new require_delegated_worker field, is
// repaired by appending that field — the file's other lines are untouched,
// and the appended line is the shipped line verbatim.
func TestAdditiveMerge_StaleArchetypeRepaired(t *testing.T) {
	shipped, stale := oldImplementYAML(t)
	merged, reason, ok := additiveMerge(stale, shipped)
	require.True(t, ok)
	assert.Empty(t, reason, "a successful merge carries no decline reason")
	assert.Equal(t, string(stale)+"require_delegated_worker: true\n", string(merged))

	// The repair result parses back into the same values the shipped file
	// carries — order does not matter to a YAML consumer, only content.
	mergedMapping, ok := topLevelMapping(merged)
	require.True(t, ok)
	shippedMapping, ok := topLevelMapping(shipped)
	require.True(t, ok)
	var mergedVal, shippedVal map[string]any
	require.NoError(t, mergedMapping.Decode(&mergedVal))
	require.NoError(t, shippedMapping.Decode(&shippedVal))
	assert.Equal(t, shippedVal, mergedVal)
}

// TestAdditiveMerge_ConflictingValueStaysUnmerged proves a real user edit —
// not just a missing field — is never folded in silently: existing has the
// same fields but disagrees on one, so the shared key's value is a
// conflict, not an addition. The reason names the offending key, so a skip
// line built from it says more than "exists".
func TestAdditiveMerge_ConflictingValueStaysUnmerged(t *testing.T) {
	shipped, _ := oldImplementYAML(t)
	edited := strings.Replace(string(shipped),
		"allow_empty_write_set: false", "allow_empty_write_set: true", 1)
	_, reason, ok := additiveMerge([]byte(edited), shipped)
	assert.False(t, ok, "a conflicting shared value must not be merged")
	assert.Contains(t, reason, `"allow_empty_write_set"`)
}

// TestAdditiveMerge_UserAddedKeyStaysUnmerged proves a file with a key the
// seed content does not define — a genuine local addition — is left alone
// rather than treated as purely additive on the seed's side. The reason
// names the offending key.
func TestAdditiveMerge_UserAddedKeyStaysUnmerged(t *testing.T) {
	shipped, stale := oldImplementYAML(t)
	edited := string(stale) + "my_custom_field: true\n"
	_, reason, ok := additiveMerge([]byte(edited), shipped)
	assert.False(t, ok, "a key the seed does not define must not be merged")
	assert.Contains(t, reason, `"my_custom_field"`)
}

// TestAdditiveMerge_NonMappingContentStaysUnmerged covers the common case:
// most seeded content is Markdown (talents, personalities, writing styles),
// not a YAML mapping at all, and must fall through untouched. reason must
// be empty — this content was never a repair candidate, so decide's plain
// "skipped (exists)" applies with no "beyond additive repair" annotation
// (Bugbot finding on PR #526: annotating every ordinary Markdown skip with
// a YAML-shaped explanation is noise about a comparison that was never
// meaningful).
func TestAdditiveMerge_NonMappingContentStaysUnmerged(t *testing.T) {
	_, reason, ok := additiveMerge([]byte("# Talent\nold body\n"), []byte("# Talent\nnew body\n"))
	assert.False(t, ok)
	assert.Empty(t, reason)
}

// TestAdditiveMerge_FrontMatterMarkdownStaysUnmerged pins the critical fix:
// a seeded agent/skill .md with YAML front matter is two YAML documents
// ("---\n...\n---\n" then the body), and yaml.Unmarshal silently decodes
// only the first. Treating that first document as if it described the
// whole file let additiveMerge append the shipped file's ENTIRE remaining
// text — closing "---", heading, and body — onto a user's customized
// instructions, because keyBlocks' "end of file for the last key" is wrong
// once there is a second document. This is the exact shape a reviewer
// reproduced live (front-matter agent .md, one added front-matter key)
// before the one-document requirement in topLevelMapping closed it.
//
// reason must be empty: a front-matter file is, by the single-document
// gate, never a repair candidate at all — the SAME as any other Markdown
// file — so a user who customized one still gets a plain "skipped
// (exists)" with no annotation, not a "beyond additive repair" line that
// would misleadingly suggest additiveMerge evaluated and rejected their
// specific edit (Bugbot finding on PR #526).
func TestAdditiveMerge_FrontMatterMarkdownStaysUnmerged(t *testing.T) {
	existing := "---\nname: code-reviewer\ndescription: reviews code\ncolor: green\n---\n\n" +
		"# Code Reviewer\n\nMy locally customized instructions.\n"
	shipped := "---\nname: code-reviewer\ndescription: reviews code\ncolor: green\nmodel: opus\n---\n\n" +
		"# Code Reviewer\n\nBrand new shipped body.\n"

	merged, reason, ok := additiveMerge([]byte(existing), []byte(shipped))
	assert.False(t, ok, "front matter is not a single YAML document and must never be merged")
	assert.Nil(t, merged)
	assert.Empty(t, reason, "front matter was never a repair candidate, so no reason should surface")
}

// TestAdditiveMerge_TrailingDocumentSeparatorStaysUnmerged pins a boundary
// case of the single-document gate: a trailing "---" with nothing after it
// is still a second YAML document — an empty one — not "no more
// documents". yaml's Decoder succeeds on an empty document (it does not
// return io.EOF until the stream is truly exhausted), so this must decline
// the same as a real front-matter file, not slip through because the
// second document happens to be blank.
func TestAdditiveMerge_TrailingDocumentSeparatorStaysUnmerged(t *testing.T) {
	_, ok := topLevelMapping([]byte("name: x\n---\n"))
	assert.False(t, ok, "a trailing document separator is a second (empty) document, not end of stream")
}

// TestAdditiveMerge_MalformedTrailingContentStaysUnmerged pins the Copilot
// finding on PR #526: the second Decode call used to treat ANY non-nil
// error — not just true end-of-stream (io.EOF) — as "single document,
// proceed". Garbage following a stray "---" separator produces a parse
// error on that second Decode, not io.EOF, so this content is not cleanly
// one document and must decline the same as a genuine multi-document
// stream, not slip through because the malformed tail happened to error
// instead of parsing.
func TestAdditiveMerge_MalformedTrailingContentStaysUnmerged(t *testing.T) {
	_, ok := topLevelMapping([]byte("name: x\n---\n[not valid: yaml, here\n"))
	assert.False(t, ok, "malformed content after a document separator must not be read as a single valid document")
}

// TestAdditiveMerge_FlowMappingStaysUnmerged pins the second half of the
// critical fix: a flow-style mapping ("{name: x}") puts every key on the
// SAME line, so keyBlocks' line-range slicing cannot separate them —
// appending a "missing" key's block risks producing a result that silently
// drops or corrupts a key on re-decode instead of erroring loudly. The
// post-merge verification (re-decode and compare against the shipped
// content's own decoded value) is what actually catches this; the merge
// wrongly claims success upstream of that check, which is exactly why the
// check is independent of the line-range logic it's guarding.
func TestAdditiveMerge_FlowMappingStaysUnmerged(t *testing.T) {
	_, reason, ok := additiveMerge([]byte("{name: x}\n"), []byte("name: x\nextra: 1\n"))
	assert.False(t, ok, "a flow-style mapping must not be additively merged")
	assert.Contains(t, reason, "merge verification failed")
}

// TestAdditiveMerge_PostMergeVerificationCatchesBadMerge exercises the
// verification step directly and in isolation from any specific line-
// slicing bug: even a merge that reached the point of assembling result
// bytes is re-parsed and checked before being trusted, rather than trusted
// on the strength of the line-based append logic alone. This is the same
// input as the flow-mapping test above — with the stricter single-document
// gate (io.EOF-only), it is now the "merged result is not itself a valid
// single-document mapping" half of verification that catches it, not the
// DeepEqual-mismatch half, but it is still the verification step as a
// whole doing its job independent of the append logic it guards.
func TestAdditiveMerge_PostMergeVerificationCatchesBadMerge(t *testing.T) {
	_, reason, ok := additiveMerge([]byte("{name: x}\n"), []byte("name: x\nextra: 1\n"))
	require.False(t, ok)
	assert.Contains(t, reason, "merge verification failed")
}

// TestAdditiveMerge_NoMissingKeysStaysUnmerged covers content whose hash
// differs for a reason other than a missing top-level key (e.g. pure
// formatting) — additiveMerge has nothing additive to explain the diff, so
// it declines rather than guessing. The reason reads as benign, not as an
// unexplained problem: every key and value already agree, so the only
// possible cause is something non-semantic like this case's trailing
// whitespace — exactly the steady state a successful repair leaves behind
// on every later seed run.
func TestAdditiveMerge_NoMissingKeysStaysUnmerged(t *testing.T) {
	_, reason, ok := additiveMerge([]byte("name: x\n"), []byte("name: x  \n"))
	assert.False(t, ok)
	assert.Equal(t, "all shipped keys present; local formatting preserved", reason)
}

// TestPlace_UntrackedAdditiveDiffIsRepaired drives the fix end to end
// through place: an untracked, pre-v4.19.0 implement.yaml on disk gets
// repaired in place, reported under Result.RepairedFields (not Repaired,
// which stays reserved for the zero-byte case).
//
// The repair is deliberately NOT recorded in the manifest (2026-09-19
// operator ruling, GH #525) — see repairAdditive's doc comment for why:
// additiveMerge's own DeepEqual-based verification is blind to comments,
// key order, and formatting, so recording the write would make the very
// next seed run treat the repaired file as tracked-but-differing-from-cur
// and re-marshal it to the canonical shipped layout, discarding the exact
// formatting the additive merge just preserved. A second seed run must
// therefore leave the repaired file's bytes untouched: with every key now
// present, additiveMerge has nothing left to add, so it declines with a
// deliberately benign reason ("all shipped keys present; local formatting
// preserved" — distinct from every other decline reason, which names an
// actual problem) and the file is reported as an ordinary skip, not a
// repeat repair or a canonicalizing update.
func TestPlace_UntrackedAdditiveDiffIsRepaired(t *testing.T) {
	shipped, stale := oldImplementYAML(t)
	dest := t.TempDir()
	s := testSeeder(dest, "", false)
	path := filepath.Join(dest, "archetypes", "implement.yaml")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, stale, 0o644))

	s.place(scopeEthos, path, shipped, repairCandidate)
	require.Empty(t, s.r.Errors, "errors: %v", s.r.Errors)
	assert.Contains(t, s.r.RepairedFields, path)
	assert.Empty(t, s.r.Repaired, "an additive repair is not a zero-byte repair")
	assert.NotContains(t, s.r.Skipped, path)

	got, err := os.ReadFile(path)
	require.NoError(t, err)
	want := string(stale) + "require_delegated_worker: true\n"
	assert.Equal(t, want, string(got))

	key := s.key(scopeEthos, path)
	_, tracked := s.mf.Entries[key]
	assert.False(t, tracked, "a repair must not be recorded — see repairAdditive's doc comment")

	// A second seed run finds every key already present, declines the
	// repair as having nothing left to add, and leaves the file's bytes —
	// including its non-canonical key order — exactly as the repair left
	// them.
	s2 := testSeeder(dest, "", false)
	s2.mf = s.mf
	s2.place(scopeEthos, path, shipped, repairCandidate)
	require.Empty(t, s2.r.Errors, "errors: %v", s2.r.Errors)
	assert.Contains(t, s2.r.Skipped, path)
	assert.Contains(t, s2.r.SkipReasons[path], "all shipped keys present")
	assert.Empty(t, s2.r.RepairedFields, "nothing left to repair a second time")
	assert.Empty(t, s2.r.Updated, "a repaired file must not be silently canonicalized on the next run")
	got2, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, want, string(got2), "the repaired file's bytes must survive a second seed run untouched")
}

// TestPlace_AdditiveRepairPreservesFileMode pins the Copilot finding on PR
// #526: repairAdditive writes through atomicWrite, which chmods every new
// file to 0644 — fine for a fresh deploy, but wrong for a repair, since
// the destination already exists and the no-clobber path would otherwise
// never have touched it (or its permissions) at all. An operator's
// deliberately tightened 0600 archetype must not become group/other-
// readable merely because a shipped key was missing.
func TestPlace_AdditiveRepairPreservesFileMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX file mode bits are not meaningful on Windows")
	}
	shipped, stale := oldImplementYAML(t)
	dest := t.TempDir()
	s := testSeeder(dest, "", false)
	path := filepath.Join(dest, "archetypes", "implement.yaml")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, stale, 0o600))

	s.place(scopeEthos, path, shipped, repairCandidate)
	require.Empty(t, s.r.Errors, "errors: %v", s.r.Errors)
	require.Contains(t, s.r.RepairedFields, path)

	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm(),
		"an additive repair must preserve the destination's existing mode, not reset it to 0644")
}

// TestPlace_NonArchetypeCategoryNeverRepairs pins the Copilot finding that
// scoped the additive-repair path to archetypes only: decide is shared by
// every scopeEthos destination, so without a category gate, a user who
// deliberately deleted a shipped top-level key from an untracked role or
// pipeline would find it silently re-added forever. GH #525, the doctor
// guard, and the operator ruling are all archetype-specific — the code
// narrows to match. The content here is otherwise a textbook additive gap
// (same shape as TestAdditiveMerge_StaleArchetypeRepaired), proving the
// skip is caused by the category, not by additiveMerge declining on its
// own — that path is exercised separately by every TestAdditiveMerge_* test.
func TestPlace_NonArchetypeCategoryNeverRepairs(t *testing.T) {
	stale := "name: implementer\ndescription: writes code\n"
	shipped := "name: implementer\ndescription: writes code\nnew_field: true\n"
	dest := t.TempDir()
	s := testSeeder(dest, "", false)
	path := filepath.Join(dest, "roles", "implementer.yaml")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte(stale), 0o644))

	s.place(scopeEthos, path, []byte(shipped), notRepairCandidate)
	require.Empty(t, s.r.Errors, "errors: %v", s.r.Errors)
	assert.Contains(t, s.r.Skipped, path)
	assert.Empty(t, s.r.RepairedFields, "a role is not a repair candidate, regardless of content shape")
	_, hasReason := s.r.SkipReasons[path]
	assert.False(t, hasReason, "repairAdditive must never even be attempted outside the candidate category")

	got, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, stale, string(got), "a deliberately-missing key outside the archetype category must never be re-added")
}

// TestPlace_SymlinkDestNeverRepaired pins the Copilot finding that
// repairAdditive must Lstat, not Stat, before touching dest: os.Stat
// follows a symlink to its target, but atomicWriteMode's os.Rename
// operates on dest's own path — renaming a regular file over a symlink
// destroys the link itself, not the file it pointed to. A symlinked
// archetype must decline exactly like a never-was-a-candidate file (no
// SkipReasons entry), and the link must survive intact.
func TestPlace_SymlinkDestNeverRepaired(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks require elevated privileges on Windows by default")
	}
	shipped, stale := oldImplementYAML(t)
	dest := t.TempDir()
	s := testSeeder(dest, "", false)

	targetDir := filepath.Join(dest, "elsewhere")
	require.NoError(t, os.MkdirAll(targetDir, 0o700))
	target := filepath.Join(targetDir, "real-implement.yaml")
	require.NoError(t, os.WriteFile(target, stale, 0o644))

	archDir := filepath.Join(dest, "archetypes")
	require.NoError(t, os.MkdirAll(archDir, 0o700))
	link := filepath.Join(archDir, "implement.yaml")
	require.NoError(t, os.Symlink(target, link))

	s.place(scopeEthos, link, shipped, repairCandidate)
	require.Empty(t, s.r.Errors, "errors: %v", s.r.Errors)
	assert.Contains(t, s.r.Skipped, link)
	assert.Empty(t, s.r.RepairedFields, "a symlink must never be repaired")
	_, hasReason := s.r.SkipReasons[link]
	assert.False(t, hasReason, "a symlink is never a candidate, same as any other never-a-candidate case")

	info, err := os.Lstat(link)
	require.NoError(t, err)
	assert.True(t, info.Mode()&os.ModeSymlink != 0, "the symlink itself must survive — not be replaced by a regular file")

	got, err := os.ReadFile(target)
	require.NoError(t, err)
	assert.Equal(t, string(stale), string(got), "the symlink's target content must be untouched")
}

// TestPlace_UntrackedConflictingDiffStaysSkipped is the counterpart: a file
// with a genuine hand-edit — not just a missing field — keeps today's
// no-clobber skip and is never touched.
func TestPlace_UntrackedConflictingDiffStaysSkipped(t *testing.T) {
	shipped, _ := oldImplementYAML(t)
	edited := strings.Replace(string(shipped),
		"allow_empty_write_set: false", "allow_empty_write_set: true", 1)
	dest := t.TempDir()
	s := testSeeder(dest, "", false)
	path := filepath.Join(dest, "archetypes", "implement.yaml")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte(edited), 0o644))

	s.place(scopeEthos, path, shipped, repairCandidate)
	require.Empty(t, s.r.Errors, "errors: %v", s.r.Errors)
	assert.Contains(t, s.r.Skipped, path)
	assert.NotContains(t, s.r.Repaired, path)
	assert.NotContains(t, s.r.RepairedFields, path)
	assert.Contains(t, s.r.SkipReasons[path], `"allow_empty_write_set"`,
		"a skip additiveMerge actually evaluated must carry the reason it declined")

	got, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, edited, string(got), "a genuinely edited file must be left untouched")

	key := s.key(scopeEthos, path)
	_, ok := s.mf.Entries[key]
	assert.False(t, ok, "a skipped file must not enter the manifest")
}

// TestPlace_UntrackedNonCandidateStaysPlainSkip pins the Bugbot finding on
// PR #526: an ordinary Markdown file — never a repair candidate at all —
// must skip with NO SkipReasons entry, so cmd/ethos/seed.go prints the
// plain "skipped (exists)" line, not a "beyond additive repair: ..."
// annotation that would misleadingly imply additiveMerge evaluated and
// rejected this specific file. Covers both a plain talent-shaped .md and a
// front-matter agent-shaped .md — the latter a user genuinely customized,
// which the single-document gate also makes a never-candidate case.
func TestPlace_UntrackedNonCandidateStaysPlainSkip(t *testing.T) {
	cases := []struct {
		name     string
		existing string
		shipped  string
	}{
		{
			name:     "plain markdown",
			existing: "# Talent\nMy customized body.\n",
			shipped:  "# Talent\nNew shipped body.\n",
		},
		{
			name:     "front-matter markdown",
			existing: "---\nname: code-reviewer\ndescription: reviews code\n---\n\n# Code Reviewer\n\nMy customized instructions.\n",
			shipped:  "---\nname: code-reviewer\ndescription: reviews code\nmodel: opus\n---\n\n# Code Reviewer\n\nNew shipped body.\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dest := t.TempDir()
			s := testSeeder(dest, "", false)
			path := filepath.Join(dest, "agents", "code-reviewer.md")
			require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
			require.NoError(t, os.WriteFile(path, []byte(tc.existing), 0o644))

			s.place(scopeEthos, path, []byte(tc.shipped), repairCandidate)
			require.Empty(t, s.r.Errors, "errors: %v", s.r.Errors)
			assert.Contains(t, s.r.Skipped, path)
			_, hasReason := s.r.SkipReasons[path]
			assert.False(t, hasReason,
				"a never-was-a-candidate file must carry no SkipReasons entry, not even an empty one")

			got, err := os.ReadFile(path)
			require.NoError(t, err)
			assert.Equal(t, tc.existing, string(got), "a genuinely edited file must be left untouched")
		})
	}
}
