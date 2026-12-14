package enable

import (
	"path"
	"regexp"
	"strings"
)

// zoneDir is the directory the local-zone rule ignores, relative to the root.
var zoneDir = strings.TrimSuffix(LocalIgnoreRule, "/")

// zoneRuleMatches parses one line of the ignore file in directory base (a path
// relative to the repository root, "." for the root) and reports whether it is
// a rule that applies to the local zone directory, and whether it is a
// negation. Comments, blank lines and patterns for other names do not apply.
// It reads gitignore syntax: `!` negates, a leading or inner `/` anchors the
// pattern to base, a trailing `/` matches directories only, and `*`, `?`,
// `[...]` and `**` are globs.
func zoneRuleMatches(base, line string) (negated, applies bool) {
	line = strings.TrimRight(line, "\r")
	if !strings.HasSuffix(line, `\ `) {
		line = strings.TrimRight(line, " ")
	}
	if line == "" || strings.HasPrefix(line, "#") {
		return false, false
	}
	if strings.HasPrefix(line, "!") {
		negated, line = true, line[1:]
	}
	line = strings.TrimSuffix(line, "/") // the zone is a directory
	if line == "" {
		return false, false
	}
	anchored := strings.Contains(line, "/")
	line = strings.TrimPrefix(line, "/")

	rel := zoneDir
	if base != "." {
		if !strings.HasPrefix(rel, base+"/") {
			return false, false
		}
		rel = strings.TrimPrefix(rel, base+"/")
	}
	if !anchored {
		rel = path.Base(rel)
	}
	re, err := regexp.Compile("^" + globRegexp(line) + "$")
	if err != nil || !re.MatchString(rel) {
		return false, false
	}
	return negated, true
}

// globRegexp turns a gitignore glob into a regular expression body.
func globRegexp(g string) string {
	var b strings.Builder
	for i := 0; i < len(g); i++ {
		switch c := g[i]; c {
		case '*':
			if strings.HasPrefix(g[i:], "**/") {
				b.WriteString("(?:.*/)?")
				i += 2
			} else if strings.HasPrefix(g[i:], "**") {
				b.WriteString(".*")
				i++
			} else {
				b.WriteString("[^/]*")
			}
		case '?':
			b.WriteString("[^/]")
		case '[':
			end := strings.IndexByte(g[i:], ']')
			if end < 2 {
				b.WriteString(`\[`)
				break
			}
			class := strings.Replace(g[i+1:i+end], "!", "^", 1)
			b.WriteString("[" + class + "]")
			i += end
		case '\\':
			if i+1 < len(g) {
				i++
				b.WriteString(regexp.QuoteMeta(string(g[i])))
			}
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	return b.String()
}
