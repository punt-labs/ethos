package enable

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/punt-labs/ethos/v4/internal/bundle"
	"github.com/punt-labs/ethos/v4/internal/layout"
	"github.com/punt-labs/ethos/v4/internal/mission"
	"github.com/punt-labs/ethos/v4/internal/resolve"
	"github.com/punt-labs/ethos/v4/internal/seed"
	"gopkg.in/yaml.v3"
)

// The guide's generated section lies between these two lines. The embedded
// Guide holds it with no template rows.
const (
	tableBegin = "<!-- pipeline-table:begin -->\n"
	tableEnd   = "<!-- pipeline-table:end -->\n"

	tableHead = "| Situation | Pipeline |\n|-----------|----------|\n"
	tableTail = "| A typo or a one-line fix | none: commit it without a pipeline |\n"
)

// The seeded templates, and where they sit in that filesystem.
var seededPipelines fs.FS = seed.Pipelines

const embeddedPipelines = "sidecar/pipelines"

// renderGuide returns Guide with its table filled from the when lines of the
// pipelines the repository at storeRoot resolves: repo, then active bundle,
// then global, then the seeded templates in this binary. A layer or template
// that cannot be read is named in the warnings and left out; it never stops
// enable.
func renderGuide(storeRoot string) ([]byte, []string) {
	rows, warnings := pipelineRows(storeRoot)
	return fillTable(Guide, rows), warnings
}

// pipelineRows returns one table row per resolved pipeline that has a when
// line, sorted by pipeline name.
func pipelineRows(storeRoot string) (string, []string) {
	var warnings []string
	warn := func(format string, a ...any) {
		warnings = append(warnings, "pipeline table: "+fmt.Sprintf(format, a...))
	}
	global, err := layout.MachineRoot()
	if err != nil {
		warn("skipping global pipelines: %v", err)
		global = ""
	}
	var bundleRoot string
	cfg, err := resolve.ConfigOf(storeRoot)
	if err == nil {
		bundleRoot, _, err = bundle.ResolveRootFromConfig(storeRoot, global, cfg)
	}
	if err != nil {
		warn("skipping bundle pipelines: %v", err)
	}
	store := mission.NewPipelineStoreWithBundle(filepath.Join(storeRoot, ".punt-labs", "ethos"), bundleRoot, global)

	names, err := store.List()
	if err != nil {
		// With a layer unlisted, which template wins a name is unknown.
		warn("left empty: %v", err)
		return "", warnings
	}
	when := map[string]string{}
	for _, name := range names {
		p, err := store.Load(name)
		if err != nil {
			warn("leaving out %s: %v", name, err)
			when[name] = "" // a broken file still hides the seeded one
			continue
		}
		when[name] = p.When
	}
	if err := addEmbedded(when, seededPipelines); err != nil {
		warn("leaving out seeded pipelines: %v", err)
	}

	sorted := make([]string, 0, len(when))
	for name, w := range when {
		if w != "" {
			sorted = append(sorted, name)
		}
	}
	slices.Sort(sorted)
	var b strings.Builder
	for _, name := range sorted {
		fmt.Fprintf(&b, "| %s | `%s` |\n", cell(when[name]), name)
	}
	return b.String(), warnings
}

// addEmbedded adds the when line of every seeded template whose name no
// higher layer has taken.
func addEmbedded(when map[string]string, fsys fs.FS) error {
	files, err := fs.Glob(fsys, embeddedPipelines+"/*.yaml")
	if err != nil {
		return err
	}
	var errs []error
	for _, file := range files {
		name := strings.TrimSuffix(path.Base(file), ".yaml")
		if _, taken := when[name]; taken {
			continue
		}
		data, err := fs.ReadFile(fsys, file)
		var p mission.Pipeline
		if err == nil {
			err = yaml.Unmarshal(data, &p)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
			continue
		}
		when[name] = p.When
	}
	return errors.Join(errs...)
}

// cellEscaper keeps a when line inside its table cell and keeps it from
// opening an HTML comment that would swallow the rest of the guide.
var cellEscaper = strings.NewReplacer(`\`, `\\`, `|`, `\|`, "<!--", "&lt;!--")

func cell(s string) string {
	return cellEscaper.Replace(strings.Join(strings.Fields(s), " "))
}

// tableSection splits guide around its generated section. ok is false unless
// each marker line appears once, in order.
func tableSection(guide []byte) (before, section, after []byte, ok bool) {
	if bytes.Count(guide, []byte(tableBegin)) != 1 || bytes.Count(guide, []byte(tableEnd)) != 1 {
		return nil, nil, nil, false
	}
	i := bytes.Index(guide, []byte(tableBegin)) + len(tableBegin)
	j := bytes.Index(guide, []byte(tableEnd))
	if j < i {
		return nil, nil, nil, false
	}
	return guide[:i], guide[i:j], guide[j:], true
}

// fillTable returns guide with rows as the template rows of its table.
func fillTable(guide []byte, rows string) []byte {
	before, _, after, ok := tableSection(guide)
	if !ok {
		return guide
	}
	return slices.Concat(before, []byte(tableHead+rows+tableTail), after)
}

// WithoutPipelineRows returns a deposited guide with the template rows enable
// generated removed, so it can be compared byte for byte with Guide. A section
// holding anything but the table is returned unchanged, so the comparison
// sees a hand edit there.
func WithoutPipelineRows(deposited []byte) []byte {
	_, section, _, ok := tableSection(deposited)
	if !ok {
		return deposited
	}
	rows, ok := strings.CutPrefix(string(section), tableHead)
	if !ok {
		return deposited
	}
	rows, ok = strings.CutSuffix(rows, tableTail)
	if !ok {
		return deposited
	}
	for _, line := range strings.SplitAfter(rows, "\n") {
		if line != "" && !(strings.HasPrefix(line, "| ") && strings.HasSuffix(line, "` |\n")) {
			return deposited
		}
	}
	return fillTable(deposited, "")
}
