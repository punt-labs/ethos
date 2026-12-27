package enable

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/punt-labs/ethos/v4/internal/audit"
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

// errRepoConfig marks a table that failed on the repository's ethos.yaml.
var errRepoConfig = errors.New("reading the repository configuration")

// renderGuide returns Guide with its table filled from the when lines of the
// pipelines the repository at storeRoot carries: its own, then its active
// bundle's. With machine set, the personal guide, it adds the global layer of
// this machine unless the repository resolves repo-only; a project guide is
// tracked and must not differ between machines. Templates built into this
// binary are not listed, because instantiate cannot find them until
// `ethos seed` installs them.
//
// The configuration, a layer or a template that cannot be read is an error
// naming it: a table built from what is left would drop rows. The exception is
// a configuration that cannot be read when no guide exists yet: there is no
// table to lose, and enable reports a bad configuration without stopping.
// warnings name what was left out.
func renderGuide(storeRoot string, machine, exists bool) (guide []byte, warnings []string, err error) {
	rows, warnings, err := pipelineRows(storeRoot, machine)
	switch {
	case errors.Is(err, errRepoConfig) && !exists:
		return Guide, []string{"pipeline table: left empty: " + err.Error()}, nil
	case err != nil:
		return nil, nil, fmt.Errorf("pipeline table: %w", err)
	}
	return fillTable(Guide, rows), warnings, nil
}

// ProjectGuide returns the guide `enable --scope project --refresh` would
// write in the checkout at repoRoot. It fails when the configuration, a layer
// or a template cannot be read.
func ProjectGuide(repoRoot string) ([]byte, error) {
	storeRoot, err := audit.StoreRootOf(repoRoot)
	if err != nil {
		return nil, err
	}
	guide, _, err := renderGuide(storeRoot, false, true)
	return guide, err
}

// pipelineRows returns one table row per listed pipeline that has a when line,
// sorted by pipeline name.
func pipelineRows(storeRoot string, machine bool) (rows string, warnings []string, err error) {
	config := filepath.Join(storeRoot, ".punt-labs", "ethos.yaml")
	cfg, err := resolve.ConfigOf(storeRoot)
	if err != nil {
		return "", nil, fmt.Errorf("%w %s: %w", errRepoConfig, config, err)
	}
	mode, err := resolve.ResolutionFromConfig(cfg)
	if err != nil {
		return "", nil, fmt.Errorf("%w %s: %w", errRepoConfig, config, err)
	}
	machine = machine && mode != resolve.ResolutionRepoOnly
	home, err := layout.MachineRoot()
	if err != nil {
		return "", nil, fmt.Errorf("locating the global pipelines and bundles: %w", err)
	}
	bundleRoot, active, err := bundle.ResolveRootFromConfig(storeRoot, home, cfg)
	if err != nil {
		return "", nil, fmt.Errorf("the active bundle named in %s: %w", config, err)
	}
	var global string
	switch {
	case machine:
		global = home
	case active != nil && active.Source == bundle.SourceGlobal:
		warnings = append(warnings, fmt.Sprintf(
			"pipeline table: leaving out bundle %s: it is installed on this machine, not carried by the repository", active.Name))
		bundleRoot = ""
	}
	repo := filepath.Join(storeRoot, ".punt-labs", "ethos")
	store := mission.NewPipelineStoreWithBundle(repo, bundleRoot, global)

	names, err := store.List()
	if err != nil {
		return "", nil, err
	}
	slices.Sort(names)
	var b strings.Builder
	for _, name := range names {
		file := pipelineFile(name, repo, bundleRoot, global)
		p, err := store.Load(name)
		if err != nil {
			return "", nil, fmt.Errorf("%s: %w", file, err)
		}
		if p.When == "" {
			continue
		}
		// instantiate finds a template by its file name and list prints its
		// name: line, so a row is only right when the two agree. Load holds
		// name: to a slug, which also keeps the row whole.
		if p.Name != name {
			return "", nil, fmt.Errorf("%s: name %q differs from the file name; make them match", file, p.Name)
		}
		fmt.Fprintf(&b, "| %s | `%s` |\n", cell(p.When), name)
	}
	return b.String(), warnings, nil
}

// pipelineFile is the file the store reads for name: the first layer root that
// holds one.
func pipelineFile(name string, roots ...string) string {
	for _, root := range roots {
		if root == "" {
			continue
		}
		file := filepath.Join(root, "pipelines", name+".yaml")
		if _, err := os.Lstat(file); err == nil {
			return file
		}
	}
	return name + ".yaml"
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
