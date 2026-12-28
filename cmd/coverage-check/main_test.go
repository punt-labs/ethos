package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const mod = "github.com/punt-labs/ethos/v4/"

func profile(entries ...[3]any) string {
	var b strings.Builder
	b.WriteString("mode: atomic\n")
	for i, e := range entries {
		count := 0
		if e[2].(bool) {
			count = 1
		}
		fmt.Fprintf(&b, "%s%s:%d.1,%d.20 %d %d\n", mod, e[0], i+1, i+1, e[1], count)
	}
	return b.String()
}

func compare(t *testing.T, head, base string, autorepairTests bool) (int, string) {
	t.Helper()
	root := moduleRoot(t)
	if autorepairTests {
		dir := filepath.Join(root, "internal/autorepair")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "x_test.go"), []byte("package autorepair\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return compareIn(t, root, head, base)
}

// moduleRoot returns a new directory holding this module's go.mod line.
func moduleRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "go.mod"), "module "+strings.TrimSuffix(mod, "/")+"\n")
	return root
}

// writeFile writes contents to file, creating its parent directories.
func writeFile(t *testing.T, file, contents string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
}

// compareIn runs a comparison of the two profiles with root as the head tree.
func compareIn(t *testing.T, root, head, base string) (int, string) {
	t.Helper()
	p, b := filepath.Join(root, "head.out"), filepath.Join(root, "base.out")
	for file, contents := range map[string]string{p: head, b: base} {
		if err := os.WriteFile(file, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	code := run([]string{"-profile", p, "-base-profile", b, "-root", root}, &out, &out)
	return code, out.String()
}

func TestToleranceIsPointOne(t *testing.T) {
	for _, tc := range []struct {
		name string
		base int
		fail bool
	}{{"inside", 991, false}, {"outside", 992, true}} {
		t.Run(tc.name, func(t *testing.T) {
			head := profile([3]any{"internal/a/a.go", 990, true}, [3]any{"internal/a/b.go", 10, false}, [3]any{"internal/b/a.go", 1000, true})
			base := profile([3]any{"internal/a/a.go", tc.base, true}, [3]any{"internal/a/b.go", 1000 - tc.base, false}, [3]any{"internal/b/a.go", 1000, false})
			if code, out := compare(t, head, base, false); (code != 0) != tc.fail {
				t.Fatalf("exit %d: %s", code, out)
			}
		})
	}
}

func TestFailsWhenOverallBelowMergeBase(t *testing.T) {
	head := profile([3]any{"internal/a/a.go", 10, true}, [3]any{"internal/b/b.go", 10, false})
	base := profile([3]any{"internal/a/a.go", 10, true})
	if code, out := compare(t, head, base, false); code == 0 || !strings.Contains(out, "overall: 50.0% is below merge base 100.0%") {
		t.Fatalf("want overall failure, got %d: %s", code, out)
	}
}

func TestAutorepairFloorOnlyWithTestFiles(t *testing.T) {
	prof := profile([3]any{"internal/autorepair/e.go", 10, true}, [3]any{"internal/autorepair/f.go", 10, false})
	if code, out := compare(t, prof, prof, false); code != 0 {
		t.Fatalf("floor applied without test files: %s", out)
	}
	if code, out := compare(t, prof, prof, true); code == 0 || !strings.Contains(out, "81.0") {
		t.Fatalf("want 81.0 floor failure, got %d: %s", code, out)
	}
}

func TestMissingPackageInProfileFails(t *testing.T) {
	head := profile([3]any{"internal/a/a.go", 10, true})
	base := profile([3]any{"internal/a/a.go", 10, true}, [3]any{"internal/gone/a.go", 10, true})
	root := moduleRoot(t)
	writeFile(t, filepath.Join(root, "internal/gone/a.go"), "package gone\n")
	code, out := compareIn(t, root, head, base)
	if code != 1 || !strings.Contains(out, "internal/gone: measured at merge base but absent") || strings.Contains(out, "cannot tell") {
		t.Fatalf("want missing-package failure, got %d: %s", code, out)
	}
}

// cannotTell is the failure for a package path that cannot be inspected.
const cannotTell = "internal/gone: measured at merge base but absent from head profile (cannot tell whether it was removed: "

func unreadableDir(t *testing.T, root string) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root reads a directory of any mode")
	}
	dir := filepath.Join(root, "internal/gone")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Error(err)
		}
	})
}

func danglingLink(t *testing.T, root string) {
	t.Helper()
	dir := filepath.Join(root, "internal")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "nowhere"), filepath.Join(dir, "gone")); err != nil {
		t.Fatal(err)
	}
}

// TestAbsentPackage covers a package measured at the merge base and missing from
// the head profile: the head tree decides whether it was removed.
func TestAbsentPackage(t *testing.T) {
	kept := [3]any{"internal/a/a.go", 10, true}
	head := profile(kept)
	base := profile(kept, [3]any{"internal/gone/a.go", 10, true})
	for _, tc := range []struct {
		name  string
		files []string // created under -root beside go.mod
		setup func(t *testing.T, root string)
		want  string
		fail  bool
	}{
		{name: "directory deleted", want: "removed"},
		{name: "only other files left", files: []string{"internal/gone/README.md"}, want: "removed"},
		{name: "only a subpackage left", files: []string{"internal/gone/sub/a.go"}, want: "removed"},
		{name: "source left", files: []string{"internal/gone/a.go"}, want: "internal/gone: measured at merge base but absent", fail: true},
		{name: "test file left", files: []string{"internal/gone/a_test.go"}, want: "internal/gone: measured at merge base but absent", fail: true},
		{name: "package path is a file", files: []string{"internal/gone"}, want: cannotTell, fail: true},
		{name: "directory without permission", setup: unreadableDir, want: cannotTell, fail: true},
		{name: "dangling symlink", setup: danglingLink, want: cannotTell, fail: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := moduleRoot(t)
			for _, name := range tc.files {
				file := filepath.Join(root, name)
				if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(file, nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if tc.setup != nil {
				tc.setup(t, root)
			}
			code, out := compareIn(t, root, head, base)
			if (code != 0) != tc.fail || !strings.Contains(out, tc.want) {
				t.Fatalf("exit %d, want %q; output:\n%s", code, tc.want, out)
			}
		})
	}
}

// The merge-base overall figure covers only the packages head still has, so a
// deletion neither lowers head nor hides a drop.
func TestOverallExcludesRemovedPackages(t *testing.T) {
	a := func(covered bool) [3]any { return [3]any{"internal/a/a.go", 10, covered} }
	for _, tc := range []struct {
		name, head, base string
		want             []string
		fail             bool
	}{
		{
			name: "deleting a well-covered package is no drop",
			head: profile(a(true), [3]any{"internal/a/b.go", 10, false}),
			base: profile(a(true), [3]any{"internal/a/b.go", 10, false}, [3]any{"internal/gone/a.go", 10, true}),
			want: []string{"100.0%  removed", "overall                                          50.0%      50.0%", "coverage-check: ok"},
		},
		{
			name: "deleting a poorly covered package hides no drop",
			head: profile([3]any{"internal/a/a.go", 100, true}, [3]any{"internal/n/n.go", 90, false}),
			base: profile([3]any{"internal/a/a.go", 100, true}, [3]any{"internal/gone/a.go", 100, false}),
			want: []string{"0.0%  removed", "FAIL overall: 52.6% is below merge base 100.0%"},
			fail: true,
		},
		{
			name: "no merge-base package left to compare overall",
			head: profile([3]any{"internal/n/n.go", 10, true}, [3]any{"internal/n/m.go", 10, false}),
			base: profile([3]any{"internal/gone/a.go", 10, true}, [3]any{"internal/gone/b.go", 10, false}),
			want: []string{"overall                                          50.0%          -", "coverage-check: ok"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, out := compare(t, tc.head, tc.base, false)
			if (code != 0) != tc.fail {
				t.Fatalf("exit %d; output:\n%s", code, out)
			}
			for _, want := range tc.want {
				if !strings.Contains(out, want) {
					t.Errorf("want %q; output:\n%s", want, out)
				}
			}
		})
	}
}

// A comparison that removes packages and adds packages may be a rename, so the
// new ones together must be covered as well as the removed ones were.
func TestRenameGuard(t *testing.T) {
	mission := [3]any{"internal/mission/a.go", 10, true}
	base := profile([3]any{"internal/oldpkg/a.go", 10, true}, [3]any{"internal/hook/a.go", 10, false}, mission)
	hook := [3]any{"internal/hook/a.go", 10, true}
	const guard = "FAIL new packages internal/renamedpkg"
	for _, tc := range []struct {
		name, head, base, want string
		fail                   bool
	}{
		{
			name: "rename that loses coverage",
			head: profile([3]any{"internal/renamedpkg/a.go", 10, false}, hook, mission),
			base: base,
			want: guard + ": 0.0% is below removed packages internal/oldpkg: 100.0% minus 0.1",
			fail: true,
		},
		{
			name: "rename that keeps coverage",
			head: profile([3]any{"internal/renamedpkg/a.go", 10, true}, hook, mission),
			base: base,
			want: "coverage-check: ok",
		},
		{
			name: "new packages count together",
			head: profile([3]any{"internal/x/a.go", 90, true}, [3]any{"internal/y/a.go", 10, false}, [3]any{"internal/hook/a.go", 10, false}),
			base: profile([3]any{"internal/oldpkg/a.go", 90, true}, [3]any{"internal/oldpkg/b.go", 10, false}, [3]any{"internal/hook/a.go", 10, false}),
			want: "coverage-check: ok",
		},
		{
			name: "pure deletion",
			head: profile(hook, mission),
			base: base,
			want: "coverage-check: ok",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, out := compare(t, tc.head, tc.base, false)
			if (code != 0) != tc.fail || !strings.Contains(out, tc.want) {
				t.Fatalf("exit %d, want %q; output:\n%s", code, tc.want, out)
			}
		})
	}
}

// A path outside the module is an error: after a major version bump every base
// package would otherwise read as removed.
func TestProfilePathOutsideModuleFails(t *testing.T) {
	good := profile([3]any{"internal/a/a.go", 10, true})
	bad := strings.Replace(good, "/v4/", "/v3/", 1)
	for _, tc := range []struct{ name, head, base, want string }{
		{"head", bad, good, "head profile"},
		{"merge base", good, bad, "base profile"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, out := compare(t, tc.head, tc.base, false)
			if code != 1 || !strings.Contains(out, tc.want) || !strings.Contains(out, "ethos/v3/internal/a/a.go is outside module") {
				t.Fatalf("exit %d, want %q; output:\n%s", code, tc.want, out)
			}
		})
	}
}

// -root must be this module's checkout: both modes read the tree there, and a
// wrong one would show packages as removed or autorepair as untested.
func TestRootMustBeThisModule(t *testing.T) {
	prof := profile([3]any{"internal/a/a.go", 10, true})
	for _, tc := range []struct{ name, gomod string }{
		{"no go.mod", ""},
		{"other module", "module example.com/other\n"},
		{"earlier major version", "module github.com/punt-labs/ethos/v3\n"},
		{"no module line", "go 1.26\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if tc.gomod != "" {
				writeFile(t, filepath.Join(root, "go.mod"), tc.gomod)
			}
			p := filepath.Join(root, "coverage.out")
			writeFile(t, p, prof)
			for _, args := range [][]string{
				{"-profile", p, "-base-profile", p, "-root", root},
				{"-profile", p, "-autorepair-floor-only", "-root", root},
			} {
				var out bytes.Buffer
				if code := run(args, &out, &out); code != 1 || !strings.Contains(out.String(), "-root "+root+":") {
					t.Fatalf("%v: exit %d; output:\n%s", args, code, &out)
				}
			}
		})
	}
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "go.mod"), "// c\nmodule \"github.com/punt-labs/ethos/v4\" // c\n")
	if code, out := compareIn(t, root, prof, prof); code != 0 {
		t.Fatalf("quoted module path with comments: exit %d: %s", code, out)
	}
}

func TestAutorepairFloorWithoutBase(t *testing.T) {
	root := moduleRoot(t)
	dir := filepath.Join(root, "internal/autorepair")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "x_test.go"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(root, "coverage.out")
	for _, tc := range []struct {
		name, contents, message string
		code                    int
	}{
		{"pass", profile([3]any{"internal/autorepair/a.go", 81, true}, [3]any{"internal/autorepair/b.go", 19, false}), "coverage-check: ok", 0},
		{"below floor", profile([3]any{"internal/autorepair/a.go", 80, true}, [3]any{"internal/autorepair/b.go", 20, false}), "80.0% is below the 81.0 floor", 1},
		{"missing package", profile([3]any{"cmd/ethos/a.go", 1, true}), "internal/autorepair: absent from head profile", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(p, []byte(tc.contents), 0o600); err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			if code := run([]string{"-profile", p, "-autorepair-floor-only", "-root", root}, &out, &out); code != tc.code || !strings.Contains(out.String(), tc.message) {
				t.Fatalf("want exit %d and %q, got %d: %s", tc.code, tc.message, code, &out)
			}
		})
	}
}

func TestReadProfileRejectsNegativeCounts(t *testing.T) {
	for _, line := range []string{"-5 1", "5 -1"} {
		prof := "mode: atomic\n" + mod + "internal/a/a.go:1.1,1.2 " + line + "\n"
		if code, out := compare(t, prof, prof, false); code == 0 || !strings.Contains(out, "malformed") {
			t.Errorf("line %q: want malformed rejection, got %d: %s", line, code, out)
		}
	}
}

func TestFloorAndBaseCompareThePrintedFigure(t *testing.T) {
	prof := profile([3]any{"internal/autorepair/e.go", 2024, true}, [3]any{"internal/autorepair/f.go", 476, false})
	if code, out := compare(t, prof, prof, true); code != 0 {
		t.Fatalf("80.96%%, displayed as 81.0%%, must satisfy the floor: %s", out)
	}
}

// A package of declarations only has no statements, and counts as covered.
func TestPackageWithoutStatements(t *testing.T) {
	prof := profile([3]any{"internal/a/a.go", 10, true}, [3]any{"internal/types/a.go", 0, false})
	if code, out := compare(t, prof, prof, false); code != 0 || !strings.Contains(out, "internal/types                                  100.0%") {
		t.Fatalf("exit %d: %s", code, out)
	}
}

func TestBadFlagsAreUsageErrors(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"-no-such-flag"}, "flag provided but not defined"},
		{[]string{"-autorepair-floor-only", "-base-profile", "b"}, "does not accept a base"},
		{[]string{"-autorepair-floor-only", "-merge"}, "does not accept a base"},
		{[]string{"-autorepair-floor-only", "extra"}, "does not accept a base"},
	} {
		var out bytes.Buffer
		if code := run(tc.args, &out, &out); code != 2 || !strings.Contains(out.String(), tc.want) {
			t.Errorf("%v: exit %d, want %q: %s", tc.args, code, tc.want, &out)
		}
	}
}
