//go:build !windows

package diagnostic

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// UnderTestEnv marks a process that belongs to a test run. A Go test binary
// that links this package sets it on itself, so children it starts with the
// inherited environment carry it; make's test targets and the storage
// acceptance runner export it for the rest. It is a backstop, not the rule:
// a test gives every ethos process a temporary home, because an ethos binary
// found on PATH that predates the marker ignores it.
const UnderTestEnv = "ETHOS_UNDER_TEST"

func init() {
	if testing.Testing() {
		_ = os.Setenv(UnderTestEnv, "1")
		ceilTempDir()
	}
}

// ceilTempDir makes the temp dir a GIT_CEILING_DIRECTORIES entry, so git and
// ethos's own repository walk stop there. A test's temp dir is then never part
// of an enclosing checkout, even when TMPDIR is inside one (the repo's .envrc
// puts it in .tmp/), and a test that runs ethos in a temp dir cannot change the
// real checkout (PL-2233). Entries already set are kept; a test that sets its
// own ceiling overrides this one.
func ceilTempDir() {
	tmp := resolved(os.TempDir())
	ceilings := os.Getenv("GIT_CEILING_DIRECTORIES")
	for _, c := range filepath.SplitList(ceilings) {
		if c != "" && resolved(c) == tmp {
			return
		}
	}
	if ceilings != "" {
		tmp = ceilings + string(os.PathListSeparator) + tmp
	}
	_ = os.Setenv("GIT_CEILING_DIRECTORIES", tmp)
}

// underTest reports whether this process belongs to a test run.
func underTest() bool { return markedTest(testing.Testing(), os.Getenv(UnderTestEnv)) }

// markedTest decides from whether this is a test binary and the marker's
// value. Only "1" counts, so a stray ETHOS_UNDER_TEST=0 in a real session does
// not silence that session's logs.
func markedTest(testBinary bool, marker string) bool { return testBinary || marker == "1" }

// homeWritable reports whether diagnostics may write their log and usage
// records under $HOME. Outside a test run they always may. In a test run they
// may only when HOME is inside the temporary directory: any other home stands
// for the developer's real one, whose logs and usage records a test must never
// add to.
func homeWritable() bool {
	if !underTest() {
		return true
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return false
	}
	return inside(home, os.TempDir())
}

// inside reports whether path is dir or lies below it, after resolving links
// so a symlinked temp directory (macOS /var -> /private/var) still matches.
func inside(path, dir string) bool {
	path, dir = resolved(path), resolved(dir)
	rel, err := filepath.Rel(dir, path)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func resolved(p string) string {
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return real
	}
	return filepath.Clean(p)
}
