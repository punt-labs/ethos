package layout_test

import (
	"os"
	"regexp"
	"slices"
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

// docRow is one row of a markdown table in docs/storage-layout.md: its label,
// the backticked spans of its Destination cell (expanded), and its Sharing cell.
type docRow struct {
	label   string
	spans   []string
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

// docSpans returns the backticked spans of a cell with the C/ and S/ checkout
// prefixes dropped, "<x>" placeholders as "*", and braces expanded. Prose (a
// space) is not a path.
func docSpans(cell string) []string {
	var out []string
	for _, m := range backtick.FindAllStringSubmatch(cell, -1) {
		span := strings.TrimPrefix(strings.TrimPrefix(m[1], "C/"), "S/")
		if !strings.Contains(span, " ") {
			out = append(out, expandBraces(placeholder.ReplaceAllString(span, "*"))...)
		}
	}
	return out
}

func storageLayoutRows(t *testing.T) []docRow {
	t.Helper()
	data, err := os.ReadFile("../../docs/storage-layout.md")
	require.NoError(t, err)
	var rows []docRow
	in := false
	for _, line := range strings.Split(string(data), "\n") {
		cells := strings.Split(line, "|")
		// Only the storage table: from its header to the next blank line. Its rows
		// have five parts around their pipes.
		if strings.HasPrefix(line, "| Data | Destination | Sharing |") {
			in = true
		} else if strings.TrimSpace(line) == "" {
			in = false
		}
		if !in || len(cells) != 5 {
			continue
		}
		if s := docSpans(cells[2]); len(s) > 0 {
			rows = append(rows, docRow{label: strings.TrimSpace(cells[1]), spans: s, sharing: strings.TrimSpace(cells[3])})
		}
	}
	return rows
}

// sharingClasses are the classes a Sharing cell allows, or nil when the test
// cannot read a class from it. "Never published" allows Trace as well: a
// Trace-class file kept only in the local zone is never published either.
func sharingClasses(s string) []layout.Class {
	for _, p := range []struct {
		prefix  string
		classes []layout.Class
	}{
		{"Source", []layout.Class{layout.Source}},
		{"Intended source", []layout.Class{layout.Source}},
		{"Blame", []layout.Class{layout.Blame}},
		{"Shared workflow authority", []layout.Class{layout.Blame}},
		{"Committed snapshot", []layout.Class{layout.Blame}},
		{"Trace", []layout.Class{layout.Trace}},
		{"Local in both modes", []layout.Class{layout.Trace}},
		{"Local only", []layout.Class{layout.Never}},
		{"Local preparation", []layout.Class{layout.Never}},
		{"Local;", []layout.Class{layout.Never}},
		{"Never published", []layout.Class{layout.Never, layout.Trace}},
	} {
		if strings.HasPrefix(s, p.prefix) {
			return p.classes
		}
	}
	return nil
}

// unreadableRows are the rows whose Sharing cell states no class, with why. A
// new row of this kind fails the test until it is added here or given a class.
var unreadableRows = map[string]string{
	"Plain export":                         "export destinations, not table paths",
	"Full export additions":                "export destinations, not table paths",
	"Older layouts":                        "paths the upgrade converts or deletes",
	"Mission artifacts in the record tree": "agent-owned files",
	"New worker artifacts":                 "agent-owned files",
}

// noPathRows state a class but name no file the table can probe: directories,
// or paths derived at run time (hook files under core.hooksPath).
var noPathRows = map[string]bool{
	"Staging and quarantine":             true,
	"Other local state not listed above": true,
	"Git hook files":                     true,
}

// notTablePaths are spans under .punt-labs/ or .claude/ that are not
// layout.Table paths: a bare directory name, and a file another tool owns.
var notTablePaths = map[string]bool{
	".punt-labs/ethos/missions":   true, // the default export directory
	".claude/settings.local.json": true, // user-local grants, not an ethos storage path
}

// isTablePath reports whether a span names a file layout.Table classifies.
func isTablePath(s string) bool {
	if strings.HasSuffix(s, "/") || notTablePaths[s] {
		return false
	}
	switch s {
	case ".gitignore", ".gitmodules", "CLAUDE.md":
		return true
	}
	return strings.HasPrefix(s, ".punt-labs/") || strings.HasPrefix(s, ".claude/")
}

// concrete makes a documented pattern a path Classify can match: "*" stays a
// one-segment wildcard in Table, so a stand-in name takes its place.
func concrete(p string) string { return strings.ReplaceAll(p, "*", "x") }

// TestStorageLayoutDocMatchesTrackedClasses keeps docs/storage-layout.md and
// the Source, Blame and Trace entries of layout.Table from drifting:
//
//   - every row must state a class the test can read (or be listed in
//     unreadableRows);
//   - every path a row names must classify, in layout.Table, as the row says;
//   - every non-fallback Source, Blame or Trace entry must be written, as a whole
//     backticked pattern, in a row whose class allows it.
//
// Never, Fallback and Temp entries are checked only in the second direction:
// the doc names no pattern for most of them, and a row such as Locks is held to
// its class through the paths it does write.
func TestStorageLayoutDocMatchesTrackedClasses(t *testing.T) {
	rows := storageLayoutRows(t)
	require.NotEmpty(t, rows, "found no path rows in docs/storage-layout.md")

	var problems []string
	for _, r := range rows {
		classes := sharingClasses(r.sharing)
		if classes == nil {
			if _, ok := unreadableRows[r.label]; !ok {
				problems = append(problems, "row "+r.label+": Sharing cell "+r.sharing+" states no class the test can read")
			}
			continue
		}
		checked := 0
		for _, s := range r.spans {
			if !isTablePath(s) {
				continue
			}
			checked++
			if got, _, ok := layout.Classify(concrete(s)); !ok || !slices.Contains(classes, got) {
				problems = append(problems, "row "+r.label+": "+s+" is "+got.String()+" in layout.Table; the row says "+r.sharing)
			}
		}
		if checked == 0 && !noPathRows[r.label] {
			problems = append(problems, "row "+r.label+": names no path the test can classify")
		}
	}

	for _, e := range layout.Table {
		if e.Fallback || e.Temp || e.Class == layout.Never {
			continue
		}
		covered := false
		for _, r := range rows {
			if !slices.Contains(r.spans, e.Pattern) {
				continue
			}
			covered = true
			if classes := sharingClasses(r.sharing); classes != nil && !slices.Contains(classes, e.Class) {
				problems = append(problems, "row "+r.label+" writes "+e.Pattern+" as "+r.sharing+"; layout.Table says "+e.Class.String())
			}
		}
		if !covered {
			problems = append(problems, "layout.Table entry not written in docs/storage-layout.md: "+e.Pattern)
		}
	}
	sort.Strings(problems)
	require.Empty(t, problems, strings.Join(problems, "\n"))
}
