package layout_test

import (
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/punt-labs/ethos/v4/internal/layout"
	"github.com/stretchr/testify/require"
)

var (
	backtick    = regexp.MustCompile("`([^`]+)`")
	placeholder = regexp.MustCompile(`<[^<>]+>`)
	braces      = regexp.MustCompile(`\{([^{}]*)\}`)
)

// docRow is one row of a markdown table in docs/storage-layout.md: the
// backticked path patterns of its Destination cell and its Sharing cell.
type docRow struct {
	paths   []string
	sharing string
}

// expandBraces turns "a/{b,c}/d" into "a/b/d", "a/c/d".
func expandBraces(s string) []string {
	m := braces.FindStringSubmatchIndex(s)
	if m == nil {
		return []string{s}
	}
	var out []string
	for _, alt := range strings.Split(s[m[2]:m[3]], ",") {
		out = append(out, expandBraces(s[:m[0]]+alt+s[m[1]:])...)
	}
	return out
}

// docPaths returns the file patterns a cell names: backticked spans that start
// at .punt-labs, with "<x>" placeholders as "*", braces expanded, and the
// C/ and S/ checkout prefixes dropped. Directories (trailing slash), prose
// ("...") and other files are not patterns.
func docPaths(cell string) []string {
	var out []string
	for _, m := range backtick.FindAllStringSubmatch(cell, -1) {
		span := strings.TrimPrefix(strings.TrimPrefix(m[1], "C/"), "S/")
		if !strings.HasPrefix(span, ".punt-labs/") || strings.HasSuffix(span, "/") ||
			strings.ContainsAny(span, " ") || strings.Contains(span, "...") {
			continue
		}
		span = placeholder.ReplaceAllString(span, "*")
		out = append(out, expandBraces(span)...)
	}
	return out
}

func readStorageLayout(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile("../../docs/storage-layout.md")
	require.NoError(t, err)
	return string(data)
}

// docDirs returns the directories the doc names in backticks, such as
// ".punt-labs/ethos/talents/", with braces and placeholders expanded.
func docDirs(text string) []string {
	var out []string
	for _, m := range backtick.FindAllStringSubmatch(text, -1) {
		span := strings.TrimPrefix(strings.TrimPrefix(m[1], "C/"), "S/")
		if strings.HasPrefix(span, ".punt-labs/") && strings.HasSuffix(span, "/") && !strings.Contains(span, " ") &&
			strings.Count(span, "/") >= 3 { // ".punt-labs/ethos/" alone would cover every entry
			out = append(out, expandBraces(placeholder.ReplaceAllString(span, "*"))...)
		}
	}
	return out
}

func storageLayoutRows(t *testing.T) []docRow {
	t.Helper()
	data := readStorageLayout(t)
	var rows []docRow
	for _, line := range strings.Split(data, "\n") {
		cells := strings.Split(line, "|")
		// "| Data | Destination | Sharing |" has five parts around its pipes.
		if len(cells) != 5 || !strings.Contains(cells[2], "`") {
			continue
		}
		if p := docPaths(cells[2]); len(p) > 0 {
			rows = append(rows, docRow{paths: p, sharing: strings.TrimSpace(cells[3])})
		}
	}
	return rows
}

// sharingClass is the class a Sharing cell states, or 0 when it states none.
func sharingClass(s string) layout.Class {
	switch {
	case strings.HasPrefix(s, "Source"):
		return layout.Source
	case strings.HasPrefix(s, "Blame"):
		return layout.Blame
	case strings.HasPrefix(s, "Trace"):
		return layout.Trace
	}
	return 0
}

// concrete makes a documented pattern a path Classify can match: "*" stays a
// one-segment wildcard in Table, so a stand-in name takes its place.
func concrete(p string) string { return strings.ReplaceAll(p, "*", "x") }

// TestStorageLayoutDocMatchesTable keeps docs/storage-layout.md and
// layout.Table from drifting: every path the doc gives a class must classify
// that way, and every tracked-class Table entry must be written in the doc.
func TestStorageLayoutDocMatchesTable(t *testing.T) {
	rows := storageLayoutRows(t)
	require.NotEmpty(t, rows, "found no path rows in docs/storage-layout.md")

	documented := map[string]bool{}
	for _, r := range rows {
		want := sharingClass(r.sharing)
		for _, p := range r.paths {
			documented[p] = true
			if want == 0 {
				continue
			}
			got, e, ok := layout.Classify(concrete(p))
			if !ok || got != want {
				t.Errorf("docs/storage-layout.md says %s is %s; layout.Table gives %s (entry %q, matched %v)",
					p, want, got, e.Pattern, ok)
			}
		}
	}

	text := placeholder.ReplaceAllString(readStorageLayout(t), "*")
	dirs := docDirs(readStorageLayout(t))
	var missing []string
	for _, e := range layout.Table {
		if e.Fallback || e.Temp || e.Class == layout.Never || documented[e.Pattern] {
			continue
		}
		if !coveredByDoc(e.Pattern, dirs, text) {
			missing = append(missing, e.Pattern)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Errorf("layout.Table entries not written in docs/storage-layout.md:\n%s", strings.Join(missing, "\n"))
	}
}

// coveredByDoc reports whether the doc documents pattern: it names a directory
// holding the pattern's files (".../talents/" covers ".../talents/*.md"), or it
// writes the pattern in prose, with or without its .punt-labs/ethos prefix.
func coveredByDoc(pattern string, dirs []string, text string) bool {
	for _, d := range dirs {
		if strings.HasPrefix(pattern, d) {
			return true
		}
	}
	for _, prefix := range []string{"", ".punt-labs/ethos/", ".punt-labs/local/ethos/"} {
		if strings.Contains(text, strings.TrimPrefix(pattern, prefix)) {
			return true
		}
	}
	return false
}
