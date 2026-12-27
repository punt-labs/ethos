package enable

import (
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const lastRow = "| A typo or a one-line fix | none: commit it without a pipeline |\n"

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
			want := "| Situation | Pipeline |\n|-----------|----------|\n" +
				"| A global situation | `alpha` |\n" +
				"| first line &lt;!-- second line | `folded` |\n" +
				"| a \\| b \\\\\\| c | `piped` |\n" +
				"| A repo situation | `zeta` |\n" +
				lastRow
			got := readFile(t, filepath.Join(root, guide))
			assert.Contains(t, got, want)
			assert.NotContains(t, got, "hidden global")
			assert.ElementsMatch(t, listedNames(t, bin, home, root), tableNames(got))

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

// The active bundle is a layer under repo and global. A template that cannot be
// read is reported and left out.
func TestPipelineRowsLayers(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	repo := filepath.Join(root, ".punt-labs", "ethos")
	writePipeline(t, repo, "corrupt", "when: [\n")
	writePipeline(t, filepath.Join(root, ".punt-labs", "ethos-bundles", "kit"), "bun", "when: A bundle situation\n")
	require.NoError(t, os.WriteFile(filepath.Join(root, ".punt-labs", "ethos-bundles", "kit", "bundle.yaml"), []byte("name: kit\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(root, ".punt-labs", "ethos.yaml"), []byte("active_bundle: kit\n"), 0o644))

	rows, warnings := pipelineRows(root)
	assert.Equal(t, "| A bundle situation | `bun` |\n", rows)
	require.Len(t, warnings, 1)
	assert.Contains(t, warnings[0], "leaving out corrupt")
}

func TestWithoutPipelineRows(t *testing.T) {
	filled := fillTable(Guide, "| A situation | `name` |\n")
	require.NotEqual(t, Guide, filled, "the embedded guide lost its table markers")
	assert.Equal(t, Guide, WithoutPipelineRows(filled))
	assert.Equal(t, Guide, WithoutPipelineRows(Guide))

	edited := []byte(strings.Replace(string(filled), "| A situation", "hand edit\n| A situation", 1))
	assert.Equal(t, edited, WithoutPipelineRows(edited), "a hand edit inside the section must stay visible")
	outside := append([]byte("x"), filled...)
	assert.NotEqual(t, Guide, WithoutPipelineRows(outside))
}
