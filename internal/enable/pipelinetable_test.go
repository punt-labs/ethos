package enable

import (
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/punt-labs/ethos/v4/internal/seed/sidecar"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const lastRow = "| A typo or a one-line fix | none: commit it without a pipeline |\n"

// builtinGuide is the guide of a repository that carries no template: its
// table rows are the built-in ones.
func builtinGuide(t *testing.T) []byte {
	t.Helper()
	guide, err := guideFrom("", "", "")
	require.NoError(t, err)
	return guide
}

// withoutBuiltins drops the built-in templates' rows from a guide or a table,
// leaving the rows the layers under test added.
func withoutBuiltins(t *testing.T, table string) string {
	t.Helper()
	rows, err := pipelineRows("", "", "")
	require.NoError(t, err)
	for _, row := range strings.SplitAfter(rows, "\n") {
		if row != "" {
			table = strings.Replace(table, row, "", 1)
		}
	}
	return table
}

// Every shipped template has a row with no template installed anywhere.
func TestPipelineTableListsTheBuiltins(t *testing.T) {
	entries, err := sidecar.Pipelines.ReadDir("pipelines")
	require.NoError(t, err)
	var shipped []string
	for _, e := range entries {
		shipped = append(shipped, strings.TrimSuffix(e.Name(), ".yaml"))
	}
	require.NotEmpty(t, shipped)
	assert.ElementsMatch(t, shipped, tableNames(string(builtinGuide(t))))
}

// builtEthos builds the CLI once per test into a temporary directory.
func builtEthos(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "ethos")
	out, err := exec.Command("go", "build", "-o", bin, "../../cmd/ethos").CombinedOutput()
	require.NoError(t, err, "%s", out)
	return bin
}

func runEthos(t *testing.T, bin, home, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "HOME="+home, "USERPROFILE="+home, "ETHOS_REPO_ROOT=")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	require.NoError(t, err, "ethos %s: %s%s", strings.Join(args, " "), out, stderr.String())
	return string(out)
}

// listedNames is the templates `pipeline list` shows with a when line.
func listedNames(t *testing.T, bin, home, dir string) []string {
	t.Helper()
	var entries []struct{ Name, When string }
	require.NoError(t, json.Unmarshal([]byte(runEthos(t, bin, home, dir, "mission", "pipeline", "list", "--json")), &entries))
	var names []string
	for _, e := range entries {
		if e.When != "" {
			names = append(names, e.Name)
		}
	}
	return names
}

// tableNames is the templates a deposited guide's table names.
func tableNames(guide string) []string {
	var names []string
	for _, m := range regexp.MustCompile("(?m)\\| `([a-z0-9-]+)` \\|$").FindAllStringSubmatch(guide, -1) {
		names = append(names, m[1])
	}
	return names
}

func writePipeline(t *testing.T, root, name, extra string) {
	t.Helper()
	dir := filepath.Join(root, "pipelines")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	body := "name: " + name + "\ndescription: fixture\n" + extra + "stages:\n  - name: one\n    archetype: implement\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, name+".yaml"), []byte(body), 0o644))
}

// tree returns every regular file under root, outside .git, by content.
func tree(t *testing.T, root string) map[string]string {
	t.Helper()
	files := map[string]string{}
	require.NoError(t, filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == ".git" {
			return filepath.SkipDir
		}
		if d.Type().IsRegular() {
			files[path] = readFile(t, path)
		}
		return nil
	}))
	return files
}

// Through the built binary: enable deposits one row per resolved template that
// has a when line, sorted by name, in both scopes; a second enable changes no
// file; disable and re-enable keep the table.
func TestEnableDepositsPipelineTable(t *testing.T) {
	bin := builtEthos(t)
	for scope, guide := range map[string]string{"project": guideRel, "local": localGuide} {
		t.Run(scope, func(t *testing.T) {
			home, root := t.TempDir(), gitRepo(t)
			repo := filepath.Join(root, ".punt-labs", "ethos")
			global := filepath.Join(home, ".punt-labs", "ethos")
			writePipeline(t, repo, "zeta", "when: A repo situation\n")
			writePipeline(t, repo, "quiet", "")
			writePipeline(t, repo, "shadow", "")
			writePipeline(t, global, "shadow", "when: A hidden global situation\n")
			writePipeline(t, global, "alpha", "when: A global situation\n")
			writePipeline(t, repo, "piped", "when: a | b \\| c\n")
			writePipeline(t, repo, "folded", "when: |\n  first line\n  <!-- second line\n")

			runEthos(t, bin, home, root, "enable", "--scope", scope)
			// Only the personal guide lists what this machine has installed.
			listed := listedNames(t, bin, home, root)
			machineRow := ""
			if scope == "local" {
				machineRow = "| A global situation | `alpha` |\n"
			} else {
				listed = slices.DeleteFunc(listed, func(n string) bool { return n == "alpha" })
			}
			want := "| Situation | Pipeline |\n|-----------|----------|\n" +
				machineRow +
				"| first line &lt;!-- second line | `folded` |\n" +
				"| a \\| b \\\\\\| c | `piped` |\n" +
				"| A repo situation | `zeta` |\n" +
				lastRow
			got := readFile(t, filepath.Join(root, guide))
			assert.Contains(t, withoutBuiltins(t, got), want)
			assert.NotContains(t, got, "hidden global")
			assert.ElementsMatch(t, listed, tableNames(got))

			before := tree(t, root)
			runEthos(t, bin, home, root, "enable", "--scope", scope)
			assert.Equal(t, before, tree(t, root), "second enable changed a file")
			runEthos(t, bin, home, root, "enable", "--scope", scope, "--refresh")
			assert.Equal(t, got, readFile(t, filepath.Join(root, guide)), "refresh is not stable")

			runEthos(t, bin, home, root, "disable", "--scope", scope)
			runEthos(t, bin, home, root, "enable", "--scope", scope)
			assert.Equal(t, got, readFile(t, filepath.Join(root, guide)))

			writePipeline(t, repo, "later", "when: Added after enable\n")
			runEthos(t, bin, home, root, "enable", "--scope", scope, "--refresh")
			assert.Contains(t, readFile(t, filepath.Join(root, guide)), "| Added after enable | `later` |\n")
		})
	}
}

// The active bundle is a layer under repo and global.
func TestPipelineRowsLayers(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	writePipeline(t, filepath.Join(root, ".punt-labs", "ethos"), "bare", "")
	writePipeline(t, filepath.Join(root, ".punt-labs", "ethos-bundles", "kit"), "bun", "when: A bundle situation\n")
	require.NoError(t, os.WriteFile(filepath.Join(root, ".punt-labs", "ethos-bundles", "kit", "bundle.yaml"), []byte("name: kit\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(root, ".punt-labs", "ethos.yaml"), []byte("active_bundle: kit\n"), 0o644))

	bundleRoot, global, warnings, err := tableSources(root, true)
	require.NoError(t, err)
	rows, err := pipelineRows(filepath.Join(root, ".punt-labs", "ethos"), bundleRoot, global)
	require.NoError(t, err)
	assert.Equal(t, "| A bundle situation | `bun` |\n", withoutBuiltins(t, rows))
	assert.Empty(t, warnings)
}

func TestGuideHoldsTableMarkers(t *testing.T) {
	require.NotEqual(t, Guide, fillTable(Guide, "| A situation | `name` |\n"), "the embedded guide lost its table markers")
}

// A project guide is tracked, so what one machine has installed must not reach
// it: two homes with different global templates and bundles deposit the same
// bytes.
func TestProjectTableIsTheSameForEveryHome(t *testing.T) {
	bin := builtEthos(t)
	deposit := func(global, config string) string {
		home, root := t.TempDir(), gitRepo(t)
		writePipeline(t, filepath.Join(root, ".punt-labs", "ethos"), "mine", "when: A repo situation\n")
		if config != "" {
			require.NoError(t, os.WriteFile(filepath.Join(root, ".punt-labs", "ethos.yaml"), []byte(config), 0o644))
		}
		ethos := filepath.Join(home, ".punt-labs", "ethos")
		writePipeline(t, ethos, global, "when: Installed on one machine\n")
		writePipeline(t, filepath.Join(ethos, "bundles", "kit"), global+"-kit", "when: In one machine's bundle\n")
		runEthos(t, bin, home, root, "enable", "--scope", "project")
		return readFile(t, filepath.Join(root, guideRel))
	}
	for name, config := range map[string]string{"global layer": "", "global bundle": "active_bundle: kit\n"} {
		t.Run(name, func(t *testing.T) {
			first := deposit("alpha", config)
			assert.Equal(t, first, deposit("beta", config))
			assert.Equal(t, []string{"mine"}, tableNames(withoutBuiltins(t, first)))
		})
	}
}

// resolution: repo-only keeps the machine's templates out of a personal guide
// too; without it the personal guide lists them.
func TestLocalTableFollowsResolution(t *testing.T) {
	bin := builtEthos(t)
	for config, want := range map[string][]string{
		"":                        {"installed", "mine"},
		"resolution: repo-only\n": {"mine"},
	} {
		t.Run("config="+strings.TrimSpace(config), func(t *testing.T) {
			home, root := t.TempDir(), gitRepo(t)
			writePipeline(t, filepath.Join(root, ".punt-labs", "ethos"), "mine", "when: A repo situation\n")
			require.NoError(t, os.WriteFile(filepath.Join(root, ".punt-labs", "ethos.yaml"), []byte(config), 0o644))
			writePipeline(t, filepath.Join(home, ".punt-labs", "ethos"), "installed", "when: Installed here\n")
			runEthos(t, bin, home, root, "enable")
			assert.Equal(t, want, tableNames(withoutBuiltins(t, readFile(t, filepath.Join(root, localGuide)))))
		})
	}
}

// ethosResult is runEthos for a command that may fail.
func ethosResult(t *testing.T, bin, home, dir string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "HOME="+home, "USERPROFILE="+home, "ETHOS_REPO_ROOT=")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// A template, pipelines directory or bundle that cannot be read, or a row that
// could not name its template, fails a refresh and leaves the guide as it was.
// A plain enable keeps the guide and says nothing about its table.
func TestUnreadableSourceKeepsTheTable(t *testing.T) {
	bin := builtEthos(t)
	write := func(t *testing.T, path, body string) {
		require.NoError(t, os.WriteFile(path, []byte(body), 0o644))
	}
	stages := "stages:\n  - name: one\n    archetype: implement\n"
	for name, breakIt := range map[string]func(t *testing.T, root string) (path string){
		"unreadable directory": func(t *testing.T, root string) string {
			dir := filepath.Join(root, ".punt-labs", "ethos", "pipelines")
			require.NoError(t, os.Chmod(dir, 0))
			t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
			return dir
		},
		"broken template": func(t *testing.T, root string) string {
			path := filepath.Join(root, ".punt-labs", "ethos", "pipelines", "mine.yaml")
			write(t, path, "when: [\n")
			return path
		},
		"broken config": func(t *testing.T, root string) string {
			path := filepath.Join(root, ".punt-labs", "ethos.yaml")
			write(t, path, "agent: [unclosed\n")
			return path
		},
		"missing bundle": func(t *testing.T, root string) string {
			path := filepath.Join(root, ".punt-labs", "ethos.yaml")
			write(t, path, "active_bundle: gone\n")
			return path
		},
		"broken bundle": func(t *testing.T, root string) string {
			dir := filepath.Join(root, ".punt-labs", "ethos-bundles", "bad")
			require.NoError(t, os.MkdirAll(dir, 0o755))
			write(t, filepath.Join(dir, "bundle.yaml"), "name: [\n")
			write(t, filepath.Join(root, ".punt-labs", "ethos.yaml"), "active_bundle: bad\n")
			return filepath.Join(dir, "bundle.yaml")
		},
		"name differs from file": func(t *testing.T, root string) string {
			path := filepath.Join(root, ".punt-labs", "ethos", "pipelines", "outer.yaml")
			write(t, path, "name: inner\nwhen: Renamed\n"+stages)
			return path
		},
		"file name breaks a row": func(t *testing.T, root string) string {
			path := filepath.Join(root, ".punt-labs", "ethos", "pipelines", "x`y|z.yaml")
			write(t, path, "name: fine\nwhen: Odd\n"+stages)
			return path
		},
	} {
		for scope, guide := range map[string]string{"project": guideRel, "local": localGuide} {
			// A project guide does not look outside the repository, so it
			// cannot tell a missing bundle from one installed elsewhere.
			if name == "missing bundle" && scope == "project" {
				continue
			}
			t.Run(name+"/"+scope, func(t *testing.T) {
				home, root := t.TempDir(), gitRepo(t)
				writePipeline(t, filepath.Join(root, ".punt-labs", "ethos"), "mine", "when: A repo situation\n")
				runEthos(t, bin, home, root, "enable", "--scope", scope)
				good := readFile(t, filepath.Join(root, guide))
				path := breakIt(t, root)

				out, err := ethosResult(t, bin, home, root, "enable", "--scope", scope, "--refresh")
				assert.Error(t, err, out)
				assert.Contains(t, out, path)
				assert.Equal(t, good, readFile(t, filepath.Join(root, guide)))

				out, err = ethosResult(t, bin, home, root, "enable", "--scope", scope)
				assert.NoError(t, err, out)
				assert.NotContains(t, out, "pipeline table")
				assert.Equal(t, good, readFile(t, filepath.Join(root, guide)))
			})
		}
	}
}

// The advice for when no row fits follows the table.
func TestGuideSaysWhatToDoWhenNoRowFits(t *testing.T) {
	_, after, found := strings.Cut(string(Guide), tableEnd)
	require.True(t, found)
	after, _, _ = strings.Cut(after, "To start a run:")
	after = strings.Join(strings.Fields(after), " ")
	assert.Contains(t, after, "If no row fits")
	assert.Contains(t, after, "`pipeline` tool's list")
	assert.Contains(t, after, "single `mission` dispatch")
}

// A linked worktree's table lists what list and instantiate read there: the
// main checkout's templates, not the branch's own.
func TestLinkedWorktreeTableReadsTheMainCheckout(t *testing.T) {
	bin := builtEthos(t)
	// Each scope gets its own repository and worktree: enabling one scope
	// changes what enabling the other writes, so a shared checkout made the
	// result depend on the order of the two.
	for _, tc := range []struct{ scope, guide string }{
		{"local", localGuide},
		{"project", guideRel},
	} {
		t.Run(tc.scope, func(t *testing.T) {
			home, root := t.TempDir(), gitRepo(t)
			writePipeline(t, filepath.Join(root, ".punt-labs", "ethos"), "main-only", "when: In the main checkout\n")
			wt := filepath.Join(t.TempDir(), "wt")
			for _, args := range [][]string{
				{"-c", "user.email=t@example.com", "-c", "user.name=t", "commit", "-q", "--allow-empty", "-m", "init"},
				{"worktree", "add", "-q", wt},
			} {
				out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput()
				require.NoError(t, err, "%s", out)
			}
			writePipeline(t, filepath.Join(wt, ".punt-labs", "ethos"), "branch-only", "when: Only on this branch\n")
			runEthos(t, bin, home, wt, "enable", "--scope", tc.scope)
			assert.Equal(t, []string{"main-only"}, tableNames(withoutBuiltins(t, readFile(t, filepath.Join(wt, tc.guide)))))
			listed := listedNames(t, bin, home, wt)
			assert.Contains(t, listed, "main-only")
			assert.NotContains(t, listed, "branch-only")
		})
	}
}

// ProjectGuide is the bytes `enable --scope project --refresh` writes, so a
// comparison with it catches a stale or hand-written row.
func TestProjectGuideIsWhatRefreshWrites(t *testing.T) {
	bin := builtEthos(t)
	home, root := t.TempDir(), gitRepo(t)
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("ETHOS_REPO_ROOT", "")
	writePipeline(t, filepath.Join(root, ".punt-labs", "ethos"), "mine", "when: A repo situation\n")
	writePipeline(t, filepath.Join(home, ".punt-labs", "ethos"), "installed", "when: Installed here\n")
	runEthos(t, bin, home, root, "enable", "--scope", "project", "--refresh")

	want, err := ProjectGuide(root)
	require.NoError(t, err)
	assert.Equal(t, string(want), readFile(t, filepath.Join(root, guideRel)))
	assert.Equal(t, []string{"mine"}, tableNames(withoutBuiltins(t, string(want))))

	writePipeline(t, filepath.Join(root, ".punt-labs", "ethos"), "added", "when: Added since\n")
	stale, err := ProjectGuide(root)
	require.NoError(t, err)
	assert.NotEqual(t, string(want), string(stale))

	require.NoError(t, os.WriteFile(filepath.Join(root, ".punt-labs", "ethos.yaml"), []byte("agent: [unclosed\n"), 0o644))
	_, err = ProjectGuide(root)
	assert.ErrorContains(t, err, "ethos.yaml")
}

// A project guide is rendered from the repository alone: it never asks for the
// home directory, and a bundle the repository does not carry is left out.
func TestProjectGuideNeedsNoHome(t *testing.T) {
	root := gitRepo(t)
	writePipeline(t, filepath.Join(root, ".punt-labs", "ethos"), "mine", "when: A repo situation\n")
	require.NoError(t, os.WriteFile(filepath.Join(root, ".punt-labs", "ethos.yaml"), []byte("active_bundle: elsewhere\n"), 0o644))
	for _, home := range []string{"", "relative"} {
		t.Run("HOME="+home, func(t *testing.T) {
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			got, err := ProjectGuide(root)
			require.NoError(t, err)
			assert.Equal(t, []string{"mine"}, tableNames(withoutBuiltins(t, string(got))))
			from, err := ProjectGuideFrom(filepath.Join(root, ".punt-labs", "ethos"), "")
			require.NoError(t, err)
			assert.Equal(t, string(got), string(from))
		})
	}
}
