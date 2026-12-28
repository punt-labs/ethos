package enable

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/punt-labs/ethos/v4/internal/audit"
	"github.com/punt-labs/ethos/v4/internal/bundle"
	"github.com/punt-labs/ethos/v4/internal/layout"
	"github.com/punt-labs/ethos/v4/internal/mission"
	"github.com/punt-labs/ethos/v4/internal/resolve"
	"github.com/punt-labs/ethos/v4/internal/seed/sidecar"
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
// bundle's, then those built into this binary. With machine set, the personal guide, it adds the global layer of
// this machine unless the repository resolves repo-only. Without it the home
// directory is never asked for: a project guide is tracked and must not differ
// between machines.
//
// The configuration, a layer or a template that cannot be read is an error
// naming it: a table built from what is left would drop rows. The exception is
// a configuration that cannot be read when no guide exists yet: there is no
// table to lose, and enable reports a bad configuration without stopping.
// warnings name what was left out.
func renderGuide(storeRoot string, machine, exists bool) (guide []byte, warnings []string, err error) {
	bundleRoot, global, warnings, err := tableSources(storeRoot, machine)
	if errors.Is(err, errRepoConfig) && !exists {
		return Guide, []string{"pipeline table: left empty: " + err.Error()}, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("pipeline table: %w", err)
	}
	guide, err = guideFrom(filepath.Join(storeRoot, ".punt-labs", "ethos"), bundleRoot, global)
	if err != nil {
		return nil, nil, err
	}
	return guide, warnings, nil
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

// ProjectGuideFrom is ProjectGuide for a caller that has already resolved the
// repository: repoEthosRoot is its .punt-labs/ethos directory and bundleRoot
// the directory of the active bundle it carries, or "" for none. It reads only
// the pipeline files under the two and the built-in ones.
func ProjectGuideFrom(repoEthosRoot, bundleRoot string) ([]byte, error) {
	return guideFrom(repoEthosRoot, bundleRoot, "")
}

// tableSources resolves what a table is built from besides the repository's own
// pipelines: the active bundle's directory and, for a personal guide, the
// global root. Either is "" when it is not listed.
func tableSources(storeRoot string, machine bool) (bundleRoot, global string, warnings []string, err error) {
	config := filepath.Join(storeRoot, ".punt-labs", "ethos.yaml")
	cfg, err := resolve.ConfigOf(storeRoot)
	if err != nil {
		return "", "", nil, fmt.Errorf("%w %s: %w", errRepoConfig, config, err)
	}
	mode, err := resolve.ResolutionFromConfig(cfg)
	if err != nil {
		return "", "", nil, fmt.Errorf("%w %s: %w", errRepoConfig, config, err)
	}
	if machine && mode != resolve.ResolutionRepoOnly {
		if global, err = layout.MachineRoot(); err != nil {
			return "", "", nil, fmt.Errorf("locating the global pipelines and bundles: %w", err)
		}
	}
	bundleRoot, _, err = bundle.ResolveRootFromConfig(storeRoot, global, cfg)
	if err == nil {
		return bundleRoot, global, nil, nil
	}
	// Without the global root, a bundle the repository does not carry is one it
	// cannot list. One it does carry and cannot read is still an error.
	if global == "" && errors.Is(err, bundle.ErrActiveNotFound) {
		carried := filepath.Join(storeRoot, ".punt-labs", "ethos-bundles", cfg.ActiveBundle)
		if _, statErr := os.Lstat(carried); errors.Is(statErr, fs.ErrNotExist) {
			return "", global, []string{fmt.Sprintf(
				"pipeline table: leaving out bundle %s: the repository does not carry it (no %s)", cfg.ActiveBundle, carried)}, nil
		}
		err = fmt.Errorf("%s is not a readable bundle directory: %w", carried, err)
	}
	return "", "", nil, fmt.Errorf("the active bundle named in %s: %w", config, err)
}

// guideFrom is Guide with one table row per pipeline under the three roots that
// has a when line, sorted by pipeline name. An empty root is skipped.
func guideFrom(repoEthosRoot, bundleRoot, global string) ([]byte, error) {
	rows, err := pipelineRows(repoEthosRoot, bundleRoot, global)
	if err != nil {
		return nil, fmt.Errorf("pipeline table: %w", err)
	}
	return fillTable(Guide, rows), nil
}

func pipelineRows(repo, bundleRoot, global string) (string, error) {
	rows, err := PipelineRows(repo, bundleRoot, global)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, r := range rows {
		fmt.Fprintf(&b, "| %s | `%s` |\n", cell(r.When), r.Pipeline)
	}
	return b.String(), nil
}

// PipelineRow pairs the situation a template states with the template's name.
type PipelineRow struct {
	When     string `json:"when"`
	Pipeline string `json:"pipeline"`
}

// PipelineRows returns one row per pipeline with a when line, sorted by name,
// from the repository's .punt-labs/ethos, the active bundle, the built-in
// templates and the global root. An empty root is skipped. A template that
// cannot be read, or whose name: differs from its file name, is an error.
func PipelineRows(repo, bundleRoot, global string) ([]PipelineRow, error) {
	store := mission.NewPipelineStoreWithBundle(repo, bundleRoot, global)

	names, err := store.List()
	if err != nil {
		return nil, err
	}
	slices.Sort(names)
	rows := []PipelineRow{}
	for _, name := range names {
		file := pipelineFile(name, repo, bundleRoot, global)
		p, err := store.Load(name)
		if err != nil {
			return nil, err
		}
		// start finds a template by its file name and list prints its
		// name: line, so the two must agree, with or without a row. Load
		// holds name: to a slug, which also keeps the row whole.
		if p.Name != name {
			return nil, fmt.Errorf("%s: name %q differs from the file name; make them match", file, p.Name)
		}
		if p.When == "" {
			continue
		}
		rows = append(rows, PipelineRow{When: p.When, Pipeline: name})
	}
	return rows, nil
}

// pipelineFile names what the store reads for name: the repository's file,
// else the bundle's, else the built-in template, else the machine's.
func pipelineFile(name, repo, bundleRoot, global string) string {
	in := func(root string) string {
		if root == "" {
			return ""
		}
		file := filepath.Join(root, "pipelines", name+".yaml")
		if _, err := os.Lstat(file); err != nil {
			return ""
		}
		return file
	}
	for _, root := range []string{repo, bundleRoot} {
		if file := in(root); file != "" {
			return file
		}
	}
	if _, err := fs.Stat(sidecar.Pipelines, "pipelines/"+name+".yaml"); err == nil {
		return "built-in template " + name + ".yaml"
	}
	if file := in(global); file != "" {
		return file
	}
	return name + ".yaml"
}

// cellEscaper keeps a when line inside its table cell and keeps it from
// opening an HTML comment that would swallow the rest of the guide.
var cellEscaper = strings.NewReplacer(`\`, `\\`, `|`, `\|`, "<!--", "&lt;!--")

func cell(s string) string {
	return cellEscaper.Replace(strings.Join(strings.Fields(s), " "))
}

// fillTable returns guide with rows as the template rows of its table, the
// section between the two marker lines. A guide without one of each, in order,
// is returned unchanged.
func fillTable(guide []byte, rows string) []byte {
	before, rest, found := bytes.Cut(guide, []byte(tableBegin))
	if !found {
		return guide
	}
	_, after, found := bytes.Cut(rest, []byte(tableEnd))
	if !found {
		return guide
	}
	return slices.Concat(before, []byte(tableBegin+tableHead+rows+tableTail+tableEnd), after)
}
