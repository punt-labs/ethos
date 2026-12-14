package mission

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// This file redacts a record by patching the bytes of the values that
// changed, so every other byte of the file survives: quotes, comments, key
// order, spacing, escapes. The re-encoding redactors (redactYAMLDoc,
// redactJSONLines) stay for the callers that write a canonical form.
//
// A patch is only used when it can be proven. Each changed scalar is located
// by its source position, and the patched file is parsed again and compared
// with the redacted tree. What the scalar patch cannot reach (anchors and
// aliases, multi-line scalars, explicit tags, a comment whose text is not
// unique) is redacted on its own source lines under the same comparison.
// What neither reaches is refused, and the file is left as it was: the upgrade
// never re-encodes.

// edit replaces data[start:end] with text.
type edit struct {
	start, end int
	text       string
}

// applyEdits applies non-overlapping edits to data.
func applyEdits(data []byte, es []edit) ([]byte, bool) {
	sort.Slice(es, func(i, j int) bool { return es[i].start < es[j].start })
	var b bytes.Buffer
	last := 0
	for _, e := range es {
		if e.start < last || e.end < e.start || e.end > len(data) {
			return nil, false
		}
		b.Write(data[last:e.start])
		b.WriteString(e.text)
		last = e.end
	}
	b.Write(data[last:])
	return b.Bytes(), true
}

// unit is one source character of a scalar and the bytes it decodes to: an
// escape sequence such as \n or ” is one unit, as is a plain character.
type unit struct{ s0, s1, d0, d1 int }

// splice returns the source range and replacement text that turn the decoded
// value old into nw, touching only the units that differ. enc writes decoded
// text as source text.
func splice(units []unit, start int, old, nw string, enc func(string) string) (edit, bool) {
	a := 0
	for a < len(old) && a < len(nw) && old[a] == nw[a] {
		a++
	}
	suf := 0
	for suf < len(old)-a && suf < len(nw)-a && old[len(old)-1-suf] == nw[len(nw)-1-suf] {
		suf++
	}
	bo, bn := len(old)-suf, len(nw)-suf
	// Boundaries: every unit start, then the end of the last unit.
	ad, as, bd, bs := -1, 0, -1, 0
	bounds := make([][2]int, 0, len(units)+1)
	for _, u := range units {
		bounds = append(bounds, [2]int{u.d0, u.s0})
	}
	if n := len(units); n > 0 {
		bounds = append(bounds, [2]int{units[n-1].d1, units[n-1].s1})
	} else {
		bounds = append(bounds, [2]int{0, start})
	}
	for _, b := range bounds {
		if b[0] <= a {
			ad, as = b[0], b[1]
		}
		if bd < 0 && b[0] >= bo {
			bd, bs = b[0], b[1]
		}
	}
	if ad < 0 || bd < 0 || ad > a || bd < bo {
		return edit{}, false
	}
	ne := bn + (bd - bo)
	if ne < ad || ne > len(nw) {
		return edit{}, false
	}
	return edit{start: as, end: bs, text: enc(nw[ad:ne])}, true
}

// scanUnits reads the quoted scalar that opens at data[start] and returns its
// units and the offset just after its closing quote. decode turns the source
// of one escape into the text it stands for.
func scanUnits(data []byte, start int, quote byte, decode func(string) (string, bool)) ([]unit, int, bool) {
	var us []unit
	d := 0
	i := start + 1
	for i < len(data) {
		c := data[i]
		switch {
		case c == quote && quote == '\'' && i+1 < len(data) && data[i+1] == '\'':
			us = append(us, unit{i, i + 2, d, d + 1})
			i, d = i+2, d+1
		case c == quote:
			return us, i + 1, true
		case c == '\n' || c == '\r':
			return nil, 0, false
		case c == '\\' && quote == '"':
			n := escapeLen(data[i:])
			if n == 0 {
				return nil, 0, false
			}
			txt, ok := decode(string(data[i : i+n]))
			if !ok {
				return nil, 0, false
			}
			us = append(us, unit{i, i + n, d, d + len(txt)})
			i, d = i+n, d+len(txt)
		default:
			_, w := utf8.DecodeRune(data[i:])
			us = append(us, unit{i, i + w, d, d + w})
			i, d = i+w, d+w
		}
	}
	return nil, 0, false
}

// escapeLen is the length of the escape sequence at b[0] == '\\', or 0 when
// it is not one a patch can read: a line continuation, or a truncated one.
func escapeLen(b []byte) int {
	if len(b) < 2 {
		return 0
	}
	switch b[1] {
	case 'x':
		return needLen(b, 4)
	case 'u':
		n := needLen(b, 6)
		// A surrogate pair is one character of two escapes.
		if n == 6 && b[2]|0x20 == 'd' && strings.ContainsRune("89abAB", rune(b[3])) {
			if m := needLen(b[6:], 6); m == 6 && b[6] == '\\' && b[7] == 'u' {
				return 12
			}
		}
		return n
	case 'U':
		return needLen(b, 10)
	case '\n', '\r':
		return 0
	}
	return 2
}

func needLen(b []byte, n int) int {
	if len(b) < n {
		return 0
	}
	return n
}

func decodeJSONEscape(src string) (string, bool) {
	var s string
	if err := json.Unmarshal([]byte(`"`+src+`"`), &s); err != nil {
		return "", false
	}
	return s, !strings.ContainsRune(s, utf8.RuneError)
}

func decodeYAMLEscape(src string) (string, bool) {
	var s string
	if err := yaml.Unmarshal([]byte(`"`+src+`"`), &s); err != nil {
		return "", false
	}
	return s, !strings.ContainsRune(s, utf8.RuneError)
}

// encDouble writes s as the inside of a double-quoted string, which JSON and
// YAML read alike.
func encDouble(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '"' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\t':
			b.WriteString(`\t`)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, `\u%04x`, r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// yamlPatcher collects the edits that turn a document into its redacted self.
type yamlPatcher struct {
	data  []byte
	lines []int // byte offset of the start of each line
	edits []edit
}

func newYAMLPatcher(data []byte) (*yamlPatcher, bool) {
	if bytes.HasPrefix(data, []byte("\xef\xbb\xbf")) {
		return nil, false
	}
	p := &yamlPatcher{data: data, lines: []int{0}}
	for i, c := range data {
		switch {
		case c == '\r' && (i+1 >= len(data) || data[i+1] != '\n'):
			return nil, false
		case c == '\n':
			p.lines = append(p.lines, i+1)
		}
	}
	return p, true
}

// offset is the byte offset where node n starts in the source.
func (p *yamlPatcher) offset(n *yaml.Node) (int, bool) {
	if n.Line < 1 || n.Line > len(p.lines) || n.Column < 1 {
		return 0, false
	}
	off := p.lines[n.Line-1]
	for i := 1; i < n.Column; i++ {
		if off >= len(p.data) || p.data[off] == '\n' {
			return 0, false
		}
		_, w := utf8.DecodeRune(p.data[off:])
		off += w
	}
	return off, true
}

// walk records the edits that turn orig into red, trees of the same shape.
func (p *yamlPatcher) walk(orig, red *yaml.Node) bool {
	if orig.Kind != red.Kind || len(orig.Content) != len(red.Content) {
		return false
	}
	for _, c := range [][2]string{
		{orig.HeadComment, red.HeadComment},
		{orig.LineComment, red.LineComment},
		{orig.FootComment, red.FootComment},
	} {
		if c[0] != c[1] && !p.comment(c[0], c[1]) {
			return false
		}
	}
	if orig.Kind == yaml.ScalarNode && orig.Value != red.Value && !p.scalar(orig, red.Value) {
		return false
	}
	for i := range orig.Content {
		if !p.walk(orig.Content[i], red.Content[i]) {
			return false
		}
	}
	return true
}

// comment patches each changed line of a comment. A line is located by its
// text, which must occur once in the file.
func (p *yamlPatcher) comment(old, nw string) bool {
	ol, nl := strings.Split(old, "\n"), strings.Split(nw, "\n")
	if len(ol) != len(nl) {
		return false
	}
	for i := range ol {
		if ol[i] == nl[i] {
			continue
		}
		if ol[i] == "" || bytes.Count(p.data, []byte(ol[i])) != 1 {
			return false
		}
		at := bytes.Index(p.data, []byte(ol[i]))
		p.edits = append(p.edits, edit{at, at + len(ol[i]), nl[i]})
	}
	return true
}

// scalar patches the source of scalar n, whose value becomes nw.
func (p *yamlPatcher) scalar(n *yaml.Node, nw string) bool {
	if n.Style&yaml.TaggedStyle != 0 {
		return false
	}
	start, ok := p.offset(n)
	if !ok {
		return false
	}
	if n.Style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0 {
		return p.block(n, start, nw)
	}
	var units []unit
	var end int
	var enc func(string) string
	bodyStart := start + 1
	switch {
	case n.Style&yaml.DoubleQuotedStyle != 0:
		if start >= len(p.data) || p.data[start] != '"' {
			return false
		}
		units, _, ok = scanUnits(p.data, start, '"', decodeYAMLEscape)
		enc = encDouble
	case n.Style&yaml.SingleQuotedStyle != 0:
		if start >= len(p.data) || p.data[start] != '\'' {
			return false
		}
		units, _, ok = scanUnits(p.data, start, '\'', nil)
		enc = func(s string) string { return strings.ReplaceAll(s, "'", "''") }
	default:
		if strings.Contains(n.Value, "\n") || !bytes.HasPrefix(p.data[start:], []byte(n.Value)) {
			return false
		}
		bodyStart = start
		d := 0
		for d < len(n.Value) {
			_, w := utf8.DecodeRuneInString(n.Value[d:])
			units = append(units, unit{start + d, start + d + w, d, d + w})
			d += w
		}
		end = start + len(n.Value)
		enc = func(s string) string { return s }
		if emitted, safe := plainText(nw); !safe {
			// The new value cannot be written plain ([redacted-secret] is a
			// flow sequence there): the scalar's own bytes become its quoted
			// form, and nothing outside it changes.
			if emitted == "" {
				return false
			}
			p.edits = append(p.edits, edit{start, end, emitted})
			return true
		}
	}
	if !ok {
		return false
	}
	// A wrong reading of the source shows when the patched file is parsed
	// and compared with the redacted tree.
	e, ok := splice(units, bodyStart, n.Value, nw, enc)
	if !ok {
		return false
	}
	p.edits = append(p.edits, e)
	return true
}

// plainText reports whether v is written plain by the YAML emitter, and the
// emitter's text for it when it is not.
func plainText(v string) (string, bool) {
	b, err := yaml.Marshal(&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: v})
	if err != nil {
		return "", false
	}
	s := strings.TrimSuffix(string(b), "\n")
	if strings.Contains(s, "\n") {
		return "", false
	}
	return s, s == v
}

// block patches a literal or folded block scalar line by line. It applies
// when each line of the value is one line of the source body, which the check
// below proves; a folded scalar whose lines were joined does not qualify.
func (p *yamlPatcher) block(n *yaml.Node, start int, nw string) bool {
	hdrEnd := bytes.IndexByte(p.data[start:], '\n')
	if hdrEnd < 0 {
		return false
	}
	indicator := string(p.data[start : start+hdrEnd])
	if i := strings.IndexAny(indicator, " #"); i >= 0 {
		indicator = indicator[:i]
	}
	if strings.ContainsAny(indicator, "123456789") {
		return false // an explicit indentation indicator
	}
	chomp := byte('c')
	if i := strings.IndexAny(indicator, "+-"); i >= 0 {
		chomp = indicator[i]
	}
	// Body lines: from the line after the header to the first non-blank line
	// indented less than the first body line.
	pos := start + hdrEnd + 1
	type bl struct{ s, e int }
	var body []bl
	indent := -1
	for pos <= len(p.data) {
		e := bytes.IndexByte(p.data[pos:], '\n')
		last := e < 0
		if last {
			e = len(p.data) - pos
		}
		line := p.data[pos : pos+e]
		if len(bytes.TrimSpace(line)) > 0 {
			ind := len(line) - len(bytes.TrimLeft(line, " "))
			if indent < 0 {
				indent = ind
			}
			if ind < indent {
				break
			}
		}
		body = append(body, bl{pos, pos + e})
		if last {
			break
		}
		pos += e + 1
	}
	if indent < 0 {
		return false
	}
	trail := 0
	for len(body) > 0 && len(bytes.TrimSpace(p.data[body[len(body)-1].s:body[len(body)-1].e])) == 0 {
		body = body[:len(body)-1]
		trail++
	}
	lines := make([]string, len(body))
	for i, b := range body {
		l := string(p.data[b.s:b.e])
		if len(strings.TrimSpace(l)) == 0 {
			l = ""
		} else {
			l = l[indent:]
		}
		lines[i] = l
	}
	want := strings.Join(lines, "\n")
	switch chomp {
	case 'c':
		want += "\n"
	case '+':
		want += strings.Repeat("\n", 1+trail)
	}
	if want != n.Value {
		return false
	}
	ol, nl := strings.Split(n.Value, "\n"), strings.Split(nw, "\n")
	a := 0
	for a < len(ol) && a < len(nl) && ol[a] == nl[a] {
		a++
	}
	suf := 0
	for suf < len(ol)-a && suf < len(nl)-a && ol[len(ol)-1-suf] == nl[len(nl)-1-suf] {
		suf++
	}
	if len(ol)-suf > len(body) {
		return false // the change reaches the line break at the end
	}
	var text strings.Builder
	pad := strings.Repeat(" ", indent)
	for i, l := range nl[a : len(nl)-suf] {
		if i > 0 {
			text.WriteByte('\n')
		}
		if l != "" {
			text.WriteString(pad)
		}
		text.WriteString(l)
	}
	if a == len(ol)-suf { // lines only added
		if a >= len(body) {
			return false
		}
		p.edits = append(p.edits, edit{body[a].s, body[a].s, text.String() + "\n"})
		return true
	}
	end := body[len(ol)-suf-1].e
	if len(nl)-suf == a { // lines only removed
		s := body[a].s
		if end < len(p.data) {
			end++
		}
		p.edits = append(p.edits, edit{s, end, ""})
		return true
	}
	p.edits = append(p.edits, edit{body[a].s, end, text.String()})
	return true
}

// sameTree reports whether two parsed documents hold the same values: kind,
// resolved tag, value and comments at every node.
func sameTree(a, b *yaml.Node) bool {
	if a.Kind != b.Kind || a.Value != b.Value || a.Tag != b.Tag || len(a.Content) != len(b.Content) ||
		a.HeadComment != b.HeadComment || a.LineComment != b.LineComment || a.FootComment != b.FootComment {
		return false
	}
	for i := range a.Content {
		if !sameTree(a.Content[i], b.Content[i]) {
			return false
		}
	}
	return true
}

// hasAnchors reports whether n holds an anchor or an alias.
func hasAnchors(n *yaml.Node) bool {
	if n.Anchor != "" || n.Kind == yaml.AliasNode {
		return true
	}
	for _, c := range n.Content {
		if hasAnchors(c) {
			return true
		}
	}
	return false
}

// parseOneYAML decodes the one document in data.
func parseOneYAML(data []byte) (yaml.Node, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil {
		return doc, fmt.Errorf("parsing yaml: %w", safeErr(err))
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		if err != nil {
			return doc, fmt.Errorf("parsing yaml: %w", safeErr(err))
		}
		return doc, fmt.Errorf("parsing yaml: multiple documents (only one is supported)")
	}
	return doc, nil
}

// patchYAMLDoc is redactYAMLDoc that changes only the bytes it redacts, and
// never re-encodes. It tries, in order: a patch of each changed scalar at its
// source position; the content pass over the source lines of the file. A
// result is accepted only when it parses to the redacted tree. Text the tree
// does not hold (a comment it did not attach, a directive, a document marker)
// is redacted line by line and must then be stable under the pass. When no
// result qualifies the record is refused, and the caller leaves it as it was.
func patchYAMLDoc(f, pp func(string) string, typ reflect.Type, data []byte) ([]byte, bool, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return data, false, nil
	}
	doc, err := parseOneYAML(data)
	if err != nil {
		return nil, false, err
	}
	// The expected result: the document with aliases expanded, redacted.
	anchored := anchorRedacted(&doc, f)
	red := cloneYAMLNode(&doc)
	budget := maxYAMLNodes
	if err := expandAliases(&red, &budget); err != nil {
		return nil, false, err
	}
	typ = recordType(typ, &doc)
	w := yamlRedactor{f: f, p: pp, changed: anchored}
	w.walk(&red, typ, modeContent, "")
	if w.leak != "" {
		return nil, false, fmt.Errorf("redacting yaml: field %s %s; remove or rephrase it", safeField(w.leak), w.rule)
	}
	out := data
	if w.changed {
		var ok bool
		if !hasAnchors(&doc) {
			out, ok = patchedBytes(data, &doc, &red)
		}
		if !ok {
			out, ok = redactedLines(f, data, &red)
		}
		if !ok {
			return nil, false, errors.New("redacting yaml: the record cannot be redacted in place without rewriting other bytes (an anchor, a multi-line value or a tag); it is left as it was")
		}
	}
	strays, ok := redactStray(f, out)
	if !ok {
		return nil, false, errors.New("redacting yaml: text outside the record's values (a comment, directive or document marker) still holds a credential after redaction; it is left as it was")
	}
	if !bytes.Equal(strays, out) {
		if !parsesTo(strays, &red) {
			return nil, false, errors.New("redacting yaml: redacting a comment, directive or document marker changed the record's values; it is left as it was")
		}
		out = strays
	}
	if bytes.Equal(out, data) {
		return data, false, nil
	}
	if err := checkPathFieldsDoc(pp, typ, data, out); err != nil {
		return nil, false, err
	}
	return out, true, nil
}

// parsesTo reports whether data is one YAML document that, with its aliases
// expanded, holds the values of want.
func parsesTo(data []byte, want *yaml.Node) bool {
	got, err := parseOneYAML(data)
	if err != nil {
		return false
	}
	budget := maxYAMLNodes
	if expandAliases(&got, &budget) != nil {
		return false
	}
	return sameTree(&got, want)
}

var anchorToken = regexp.MustCompile(`([&*])\[redacted-secret\]`)

// redactedLines applies f to each line of data and returns the result when it
// parses to want. A value the line pass handles differently from the field
// walk (a kept field, a path field, a secret that spans lines) fails the
// comparison, and the caller refuses the record.
func redactedLines(f func(string) string, data []byte, want *yaml.Node) ([]byte, bool) {
	lines := strings.Split(string(data), "\n")
	for i, l := range lines {
		lines[i] = f(l)
	}
	// A name after & or * cannot hold brackets; a redacted anchor or alias
	// name is written without them, the same at every use.
	out := anchorToken.ReplaceAll([]byte(strings.Join(lines, "\n")), []byte("${1}redacted-secret"))
	if !parsesTo(out, want) {
		return nil, false
	}
	return out, true
}

// redactStray applies f to the lines of data that the parsed tree does not
// hold: comment, directive and document-marker lines, and the comment that
// trails a line. It reports false when a line is not stable under f after it.
func redactStray(f func(string) string, data []byte) ([]byte, bool) {
	lines := strings.Split(string(data), "\n")
	for i, l := range lines {
		t := strings.TrimSpace(l)
		head, tail := "", l
		if !strings.HasPrefix(t, "#") && !strings.HasPrefix(t, "%") && !strings.HasPrefix(t, "---") && !strings.HasPrefix(t, "...") {
			k := strings.Index(l, " #")
			if k < 0 {
				continue
			}
			head, tail = l[:k], l[k:]
		}
		nt := f(tail)
		if nt != tail {
			lines[i] = head + nt
			if f(nt) != nt {
				return nil, false
			}
		}
	}
	return []byte(strings.Join(lines, "\n")), true
}

func patchedBytes(data []byte, doc, red *yaml.Node) ([]byte, bool) {
	p, ok := newYAMLPatcher(data)
	if !ok || !p.walk(doc, red) {
		return nil, false
	}
	out, ok := applyEdits(data, p.edits)
	if !ok {
		return nil, false
	}
	got, err := parseOneYAML(out)
	if err != nil || !sameTree(&got, red) {
		return nil, false
	}
	return out, true
}

// patchJSONLines is redactJSONLines that changes only the bytes of the string
// literals it redacts. A line that cannot be patched provably is re-encoded.
func patchJSONLines(f, p func(string) string, typ reflect.Type, data []byte) ([]byte, bool, error) {
	lines := bytes.Split(data, []byte("\n"))
	changed := false
	for i, line := range lines {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		dec := json.NewDecoder(bytes.NewReader(line))
		dec.UseNumber()
		v, err := readOrdered(dec)
		if err != nil {
			return nil, false, fmt.Errorf("line %d: parsing json: %w", i+1, safeErr(err))
		}
		if _, err := dec.Token(); err != io.EOF {
			return nil, false, fmt.Errorf("line %d: parsing json: trailing content", i+1)
		}
		st := &jsonState{}
		red, c := redactOrdered(f, p, v, "", typ, modeContent, "", st)
		if st.leak != "" {
			return nil, false, fmt.Errorf("line %d: redacting json: field %s %s; remove or rephrase it", i+1, safeField(st.leak), st.rule)
		}
		if !c {
			continue
		}
		if out, ok := patchJSONLine(line, v, red); ok {
			lines[i], changed = out, true
			continue
		}
		// No exact patch: the content pass over the line's own bytes, accepted
		// only when it parses to the redacted value. The line is never
		// re-encoded.
		cand := []byte(f(string(line)))
		var want, got bytes.Buffer
		cd := json.NewDecoder(bytes.NewReader(cand))
		cd.UseNumber()
		cv, err := readOrdered(cd)
		if err != nil || writeOrdered(&want, red) != nil || writeOrdered(&got, cv) != nil || !bytes.Equal(want.Bytes(), got.Bytes()) {
			return nil, false, fmt.Errorf("line %d: redacting json: the line cannot be redacted in place without rewriting other bytes; it is left as it was", i+1)
		}
		lines[i], changed = cand, true
	}
	if !changed {
		return data, false, nil
	}
	return bytes.Join(lines, []byte("\n")), true, nil
}

// jsonStrings lists the strings of v, keys included, in document order.
func jsonStrings(v *ojson, out []string) []string {
	switch v.kind {
	case 's':
		out = append(out, v.str)
	case 'o', 'a':
		for i, c := range v.vals {
			if v.kind == 'o' {
				out = append(out, v.keys[i])
			}
			out = jsonStrings(c, out)
		}
	}
	return out
}

// patchJSONLine rewrites the string literals of line whose value differs
// between orig and red, which must have the same shape.
func patchJSONLine(line []byte, orig, red *ojson) ([]byte, bool) {
	old, nw := jsonStrings(orig, nil), jsonStrings(red, nil)
	if len(old) != len(nw) {
		return nil, false
	}
	var es []edit
	k := 0
	for i := 0; i < len(line); i++ {
		if line[i] != '"' {
			continue
		}
		units, end, ok := scanUnits(line, i, '"', decodeJSONEscape)
		if !ok || k >= len(old) {
			return nil, false
		}
		if old[k] != nw[k] {
			e, ok := splice(units, i+1, old[k], nw[k], encDouble)
			if !ok {
				return nil, false
			}
			es = append(es, e)
		}
		k++
		i = end - 1
	}
	if k != len(old) {
		return nil, false
	}
	out, ok := applyEdits(line, es)
	if !ok {
		return nil, false
	}
	dec := json.NewDecoder(bytes.NewReader(out))
	dec.UseNumber()
	v, err := readOrdered(dec)
	if err != nil || !reflect.DeepEqual(jsonStrings(v, nil), nw) {
		return nil, false
	}
	return out, true
}
