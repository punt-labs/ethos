// Command coverage-check compares Go statement coverage at head and its merge base.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

const (
	modulePrefix    = "github.com/punt-labs/ethos/v4/"
	tolerance       = 0.1
	autorepairPkg   = "internal/autorepair"
	autorepairFloor = 81.0
	epsilon         = 1e-9
)

type tally struct{ stmts, covered int }

func (t tally) pct() float64 {
	if t.stmts == 0 {
		return 100
	}
	return math.Round(1000*float64(t.covered)/float64(t.stmts)) / 10
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("coverage-check", flag.ContinueOnError)
	fs.SetOutput(stderr)
	profilePath := fs.String("profile", "coverage.out", "head Go statement coverage profile")
	basePath := fs.String("base-profile", "", "merge-base Go statement coverage profile")
	floorOnly := fs.Bool("autorepair-floor-only", false, "check only the independent autorepair statement coverage floor")
	merge := fs.Bool("merge", false, "write the statement coverage union of the given profiles to stdout")
	root := fs.String("root", ".", "head repository root (to detect removed packages and internal/autorepair test files)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *floorOnly && (*merge || *basePath != "" || fs.NArg() != 0) {
		fmt.Fprintln(stderr, "coverage-check: -autorepair-floor-only does not accept a base, merge mode, or positional arguments")
		return 2
	}
	if *merge {
		if err := mergeProfiles(stdout, fs.Args()); err != nil {
			fmt.Fprintf(stderr, "coverage-check: %v\n", err)
			return 1
		}
		return 0
	}
	if !*floorOnly && (*basePath == "" || fs.NArg() != 0) {
		fmt.Fprintln(stderr, "coverage-check: -base-profile is required and no positional arguments are allowed")
		return 2
	}
	if err := checkRoot(*root); err != nil {
		fmt.Fprintf(stderr, "coverage-check: -root %s: %v\n", *root, err)
		return 1
	}
	head, err := readProfile(*profilePath)
	if err != nil {
		fmt.Fprintf(stderr, "coverage-check: head profile: %v\n", err)
		return 1
	}
	pkgs, overall, err := head.tallies()
	if err != nil {
		fmt.Fprintf(stderr, "coverage-check: head profile: %v\n", err)
		return 1
	}
	autorepairHasTests := hasTestFiles(filepath.Join(*root, autorepairPkg))
	if *floorOnly {
		var failures []string
		if failure := autorepairFailure(pkgs, autorepairHasTests); failure != "" {
			failures = append(failures, failure)
		}
		return reportFailures(stdout, failures)
	}
	base, err := readProfile(*basePath)
	if err != nil {
		fmt.Fprintf(stderr, "coverage-check: base profile: %v\n", err)
		return 1
	}
	if head.mode != base.mode {
		fmt.Fprintf(stderr, "coverage-check: coverage modes differ: head %s, merge base %s\n", head.mode, base.mode)
		return 1
	}
	basePkgs, baseOverall, err := base.tallies()
	if err != nil {
		fmt.Fprintf(stderr, "coverage-check: base profile: %v\n", err)
		return 1
	}
	return check(stdout, figures{pkgs, overall}, figures{basePkgs, baseOverall}, *root, autorepairHasTests)
}

// checkRoot requires root to hold the go.mod of the module that modulePrefix
// names.
func checkRoot(root string) error {
	data, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		return err
	}
	want := strings.TrimSuffix(modulePrefix, "/")
	for line := range strings.Lines(string(data)) {
		f := strings.Fields(line)
		if len(f) < 2 || f[0] != "module" {
			continue
		}
		if got := strings.Trim(f[1], `"`); got != want {
			return fmt.Errorf("go.mod declares module %s, not %s", got, want)
		}
		return nil
	}
	return errors.New("go.mod has no module line")
}

// check compares head with its merge base and reports the failures. A package
// that only the merge base measured is a failure unless removed reports that
// the head tree at root no longer has it. A removed package is listed and left
// out of the merge base's overall figure, so the two overall figures compare
// the code that head has. When one comparison has both removed and new
// packages, the new ones together must be covered at least as well as the
// removed ones, within tolerance.
func check(out io.Writer, head, base figures, root string, autorepairHasTests bool) int {
	pkgs, overall := head.pkgs, head.overall
	basePkgs, baseOverall := base.pkgs, base.overall
	names := make([]string, 0, len(pkgs)+len(basePkgs))
	for p := range pkgs {
		names = append(names, p)
	}
	for p := range basePkgs {
		if _, ok := pkgs[p]; !ok {
			names = append(names, p)
		}
	}
	slices.Sort(names)
	var failures []string
	var gonePkgs, newPkgs []string
	var goneTotal, newTotal tally
	fmt.Fprintf(out, "%-45s %8s %10s\n", "statement coverage by package", "head", "merge base")
	for _, p := range names {
		cur, have := pkgs[p]
		want, measured := basePkgs[p]
		switch {
		case !have:
			gone, err := removed(root, p)
			mark := "MISSING"
			if gone {
				mark = "removed"
			}
			fmt.Fprintf(out, "%-45s %8s %9.1f%%  %s\n", p, "-", want.pct(), mark)
			if gone {
				baseOverall.stmts -= want.stmts
				baseOverall.covered -= want.covered
				gonePkgs = append(gonePkgs, p)
				goneTotal.stmts += want.stmts
				goneTotal.covered += want.covered
			} else {
				failure := fmt.Sprintf("%s: measured at merge base but absent from head profile", p)
				if err != nil {
					failure += fmt.Sprintf(" (cannot tell whether it was removed: %v)", err)
				}
				failures = append(failures, failure)
			}
		case !measured:
			fmt.Fprintf(out, "%-45s %7.1f%% %10s  new\n", p, cur.pct(), "-")
			newPkgs = append(newPkgs, p)
			newTotal.stmts += cur.stmts
			newTotal.covered += cur.covered
		default:
			fmt.Fprintf(out, "%-45s %7.1f%% %9.1f%%\n", p, cur.pct(), want.pct())
			if cur.pct() < want.pct()-tolerance-epsilon {
				failures = append(failures, fmt.Sprintf("%s: %.1f%% is below merge base %.1f%% minus %.1f", p, cur.pct(), want.pct(), tolerance))
			}
		}
	}
	// With every merge-base package removed there is no figure to compare.
	if baseOverall.stmts == 0 {
		fmt.Fprintf(out, "%-45s %7.1f%% %10s\n", "overall", overall.pct(), "-")
	} else {
		fmt.Fprintf(out, "%-45s %7.1f%% %9.1f%%\n", "overall", overall.pct(), baseOverall.pct())
		if overall.pct() < baseOverall.pct()-epsilon {
			failures = append(failures, fmt.Sprintf("overall: %.1f%% is below merge base %.1f%%", overall.pct(), baseOverall.pct()))
		}
	}
	// A rename looks like a removal plus a new package, which no per-package
	// rule compares.
	if len(gonePkgs) > 0 && len(newPkgs) > 0 && newTotal.pct() < goneTotal.pct()-tolerance-epsilon {
		failures = append(failures, fmt.Sprintf("new packages %s: %.1f%% is below removed packages %s: %.1f%% minus %.1f",
			strings.Join(newPkgs, ", "), newTotal.pct(), strings.Join(gonePkgs, ", "), goneTotal.pct(), tolerance))
	}
	if failure := autorepairFailure(pkgs, autorepairHasTests); failure != "" {
		failures = append(failures, failure)
	}
	return reportFailures(out, failures)
}

// removed reports whether the package in directory pkg, relative to root, is
// gone from that tree: the directory does not exist or holds no .go files.
// Subdirectories are other packages and do not count.
func removed(root, pkg string) (bool, error) {
	dir := filepath.Join(root, pkg)
	// Lstat, not ReadDir, decides absence: a dangling symlink is present.
	if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
		return true, nil
	} else if err != nil {
		return false, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false, err
	}
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".go") {
			return false, nil
		}
	}
	return true, nil
}

func autorepairFailure(pkgs map[string]tally, hasTests bool) string {
	if !hasTests {
		return ""
	}
	cur, ok := pkgs[autorepairPkg]
	if !ok {
		return autorepairPkg + ": absent from head profile"
	}
	if cur.pct() < autorepairFloor-epsilon {
		return fmt.Sprintf("%s: %.1f%% is below the %.1f floor", autorepairPkg, cur.pct(), autorepairFloor)
	}
	return ""
}

func reportFailures(out io.Writer, failures []string) int {
	for _, failure := range failures {
		fmt.Fprintf(out, "FAIL %s\n", failure)
	}
	if len(failures) > 0 {
		return 1
	}
	fmt.Fprintln(out, "coverage-check: ok")
	return 0
}

// figures is one profile's statement counts, by package and in total.
type figures struct {
	pkgs    map[string]tally
	overall tally
}

// tallies counts the statements of each package, named relative to the module
// root. A block outside modulePrefix is an error: the two profiles could not be
// matched by package.
func (p coverProfile) tallies() (map[string]tally, tally, error) {
	pkgs := map[string]tally{}
	var overall tally
	for key, b := range p.blocks {
		file := key[:strings.LastIndexByte(key, ':')]
		rel, ok := strings.CutPrefix(file, modulePrefix)
		if !ok {
			return nil, tally{}, fmt.Errorf("%s is outside module %s", file, strings.TrimSuffix(modulePrefix, "/"))
		}
		pkg := path.Dir(rel)
		t := pkgs[pkg]
		t.stmts += b.stmts
		overall.stmts += b.stmts
		if b.covered {
			t.covered += b.stmts
			overall.covered += b.stmts
		}
		pkgs[pkg] = t
	}
	return pkgs, overall, nil
}

func hasTestFiles(dir string) bool {
	m, _ := filepath.Glob(filepath.Join(dir, "*_test.go"))
	return len(m) > 0
}
