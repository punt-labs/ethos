package enable

import (
	"bytes"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/punt-labs/ethos/v4/internal/bundle"
	"github.com/punt-labs/ethos/v4/internal/layout"
	"github.com/punt-labs/ethos/v4/internal/mission"
	"github.com/punt-labs/ethos/v4/internal/resolve"
)

// The guide's generated section lies between these two lines. The embedded
// Guide holds it with no template rows.
const (
	tableBegin = "<!-- pipeline-table:begin -->\n"
	tableEnd   = "<!-- pipeline-table:end -->\n"

	tableHead = "| Situation | Pipeline |\n|-----------|----------|\n"
	tableTail = "| A typo or a one-line fix | none: commit it without a pipeline |\n"
)

// renderGuide returns Guide with its table filled from the when lines of the
// pipelines the repository at storeRoot carries: its own, then its active
// bundle's. With machine set, the personal guide, it adds the global layer of
// this machine unless the repository resolves repo-only; a project guide is
// tracked and must not differ between machines. Templates built into this
// binary are not listed, because instantiate cannot find them until
// `ethos seed` installs them. A layer or template that cannot be read is named
// in the warnings and left out; it never stops enable.
func renderGuide(storeRoot string, machine bool) ([]byte, []string) {
	rows, warnings := pipelineRows(storeRoot, machine)
	return fillTable(Guide, rows), warnings
}

// pipelineRows returns one table row per listed pipeline that has a when line,
// sorted by pipeline name.
func pipelineRows(storeRoot string, machine bool) (string, []string) {
	var warnings []string
	warn := func(format string, a ...any) {
		warnings = append(warnings, "pipeline table: "+fmt.Sprintf(format, a...))
	}
	var global, bundleRoot string
	cfg, err := resolve.ConfigOf(storeRoot)
	mode := ""
	if err == nil {
		mode, err = resolve.ResolutionFromConfig(cfg)
	}
	if err != nil {
		// An unknown policy may be repo-only.
		warn("skipping global pipelines: %v", err)
		machine = false
	}
	machine = machine && mode != resolve.ResolutionRepoOnly
	home, err := layout.MachineRoot()
	if err != nil {
		warn("skipping global pipelines and bundles: %v", err)
	}
	if machine {
		global = home
	}
	if cfg != nil {
		root, active, err := bundle.ResolveRootFromConfig(storeRoot, home, cfg)
		switch {
		case err != nil:
			warn("skipping bundle pipelines: %v", err)
		case !machine && active != nil && active.Source == bundle.SourceGlobal:
			warn("leaving out bundle %s: it is installed on this machine, not carried by the repository", active.Name)
		default:
			bundleRoot = root
		}
	}
	store := mission.NewPipelineStoreWithBundle(filepath.Join(storeRoot, ".punt-labs", "ethos"), bundleRoot, global)

	names, err := store.List()
	if err != nil {
		// With a layer unlisted, which template wins a name is unknown.
		warn("left empty: %v", err)
		return "", warnings
	}
	slices.Sort(names)
	var b strings.Builder
	for _, name := range names {
		p, err := store.Load(name)
		if err != nil {
			warn("leaving out %s: %v", name, err)
			continue
		}
		if p.When != "" {
			fmt.Fprintf(&b, "| %s | `%s` |\n", cell(p.When), name)
		}
	}
	return b.String(), warnings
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
