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

// docRow is one row of a markdown table in docs/storage-layout.md: every
// backticked span of its Destination cell, expanded, and its Sharing cell.
type docRow struct {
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
// prefixes dropped, "<x>" placeholders as "*", and braces expanded. Prose
// (a space) and elisions ("...") are not paths.
func docSpans(cell string) []string {
	var out []string
	for _, m := range backtick.FindAllStringSubmatch(cell, -1) {
		span := strings.TrimPrefix(strings.TrimPrefix(m[1], "C/"), "S/")
		if strings.Contains(span, " ") {
			continue
		}
		for _, s := range expandBraces(placeholder.ReplaceAllString(span, "*")) {
			if !strings.Contains(s, "...") {
				out = append(out, s)
			}
		}
	}
	return out
}

func storageLayoutRows(t *testing.T) []docRow {
	t.Helper()
	data, err := os.ReadFile("../../docs/storage-layout.md")
	require.NoError(t, err)
	var rows []docRow
	for _, line := range strings.Split(string(data), "\n") {
		cells := strings.Split(line, "|")
		// "| Data | Destination | Sharing |" has five parts around its pipes.
		if len(cells) != 5 {
			continue
		}
		if s := docSpans(cells[2]); len(s) > 0 {
			rows = append(rows, docRow{spans: s, sharing: strings.TrimSpace(cells[3])})
		}
	}
	return rows
}

// sharingClass is the class a Sharing cell states, or 0 when it states none.
func sharingClass(s string) layout.Class {
	switch {
	case strings.HasPrefix(s, "Source"), strings.HasPrefix(s, "Intended source"):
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

// covers reports whether the row documents pattern: it writes the pattern (with
// or without its .punt-labs/ethos or .punt-labs/local/ethos prefix), or names a
// directory of three or more segments holding it (".punt-labs/ethos/talents/"
// covers ".punt-labs/ethos/talents/*.md"). A short name such as CLAUDE.md or
// .gitignore is covered only by a row that spells it, never by prose elsewhere.
func (r docRow) covers(pattern string) bool {
	for _, s := range r.spans {
		if strings.HasSuffix(s, "/") {
			if strings.Count(s, "/") >= 3 && strings.HasPrefix(pattern, s) {
				return true
			}
			continue
		}
		for _, prefix := range []string{"", ".punt-labs/ethos/", ".punt-labs/local/ethos/"} {
			if prefix+s == pattern {
				return true
			}
		}
	}
	return false
}

// TestStorageLayoutDocMatchesTable keeps docs/storage-layout.md and
// layout.Table from drifting. Every tracked-class Table entry must be covered
// by a doc row, and no covering row may state a different class; every path a
// doc row gives a class must classify that way.
func TestStorageLayoutDocMatchesTable(t *testing.T) {
	rows := storageLayoutRows(t)
	require.NotEmpty(t, rows, "found no path rows in docs/storage-layout.md")

	var problems []string
	for _, e := range layout.Table {
		if e.Fallback || e.Temp || e.Class == layout.Never {
			continue
		}
		covered := false
		for _, r := range rows {
			if !r.covers(e.Pattern) {
				continue
			}
			covered = true
			if want := sharingClass(r.sharing); want != 0 && want != e.Class {
				problems = append(problems, "docs/storage-layout.md says "+e.Pattern+" is "+want.String()+
					" (row sharing "+r.sharing+"); layout.Table says "+e.Class.String())
			}
		}
		if !covered {
			problems = append(problems, "layout.Table entry not written in docs/storage-layout.md: "+e.Pattern)
		}
	}

	for _, r := range rows {
		want := sharingClass(r.sharing)
		if want == 0 {
			continue
		}
		for _, s := range r.spans {
			if strings.HasSuffix(s, "/") || !(strings.HasPrefix(s, ".punt-labs/") || strings.HasPrefix(s, ".claude/")) {
				continue
			}
			if got, _, ok := layout.Classify(concrete(s)); !ok || got != want {
				problems = append(problems, "docs/storage-layout.md says "+s+" is "+want.String()+"; layout.Table gives "+got.String())
			}
		}
	}
	sort.Strings(problems)
	require.Empty(t, problems, strings.Join(problems, "\n"))
}
