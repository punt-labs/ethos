package mission

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// layers locates the directories a type or template store reads outside the
// binary. The bundle and the machine layer are decided on each call, so a
// long-running process follows the repository's configuration.
type layers struct {
	sub        string // "archetypes" or "pipelines"
	repoRoot   string // <repo>/.punt-labs/ethos, may be empty
	bundleRoot string // active bundle root, may be empty
	globalRoot string // machine ethos root, may be empty
	// resolveBundle, when set, names the bundle root and bundleRoot is not
	// used.
	resolveBundle func() (string, error)
}

func (l layers) under(root string) string {
	if root == "" {
		return ""
	}
	return filepath.Join(root, l.sub)
}

// repoDir is the repository's directory, or "".
func (l layers) repoDir() string { return l.under(l.repoRoot) }

// bundleDir is the active bundle's directory, or "".
func (l layers) bundleDir() (string, error) {
	if l.resolveBundle == nil {
		return l.under(l.bundleRoot), nil
	}
	root, err := l.resolveBundle()
	if err != nil {
		return "", err
	}
	return l.under(root), nil
}

// machineDir is the machine store's directory, or "" when there is none or
// the repository is repo-only.
func (l layers) machineDir() (string, error) {
	root, err := machineLayer(l.repoRoot, l.globalRoot)
	if err != nil {
		return "", err
	}
	return l.under(root), nil
}

// readLayerFile reads a type or template file. It reports fs.ErrNotExist only
// for a file that is not there: a link to nothing is an error, so no lower
// layer answers for it.
func readLayerFile(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		if derr := dangling(path); derr != nil {
			return nil, derr
		}
	}
	return data, err
}

// dangling reports path, or the directory holding it, being a symlink to
// nothing.
func dangling(path string) error {
	for _, p := range []string{path, filepath.Dir(path)} {
		li, err := os.Lstat(p)
		if err != nil || li.Mode()&fs.ModeSymlink == 0 {
			continue
		}
		if _, err := os.Stat(p); err != nil {
			return fmt.Errorf("%s is a dangling symlink", p)
		}
	}
	return nil
}

// yamlNames lists dir's name.yaml files by name. refused holds one error for
// each YAML file the store will not read, a .yml file or a name checkFileName
// rejects, so none is left out without a word. Directories and other files
// are not templates. A directory that is absent holds nothing; err reports
// one that cannot be listed. kind ("pipeline", "archetype") shapes the text.
func yamlNames(kind, dir string) (names []string, refused []error, err error) {
	if dir == "" {
		return nil, nil, nil
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("reading %ss directory %q: %w", kind, dir, err)
	}
	for _, e := range entries {
		file := filepath.Join(dir, e.Name())
		name, isYAML := strings.CutSuffix(e.Name(), ".yaml")
		if !isYAML {
			var isYml bool
			if name, isYml = strings.CutSuffix(e.Name(), ".yml"); !isYml {
				continue
			}
		}
		if e.IsDir() {
			continue
		}
		rule := checkFileName(kind, name)
		if isYAML && rule == nil {
			names = append(names, name)
			continue
		}
		if info, err := os.Stat(file); err != nil || !info.Mode().IsRegular() {
			continue
		}
		if rule != nil {
			refused = append(refused, fmt.Errorf("%s: %w", file, rule))
			continue
		}
		refused = append(refused, ymlError(file))
	}
	return names, refused, nil
}

// ymlError tells the author of a .yml file what to call it.
func ymlError(file string) error {
	return fmt.Errorf("%s: rename it to %s.yaml: only .yaml files are read",
		file, strings.TrimSuffix(filepath.Base(file), ".yml"))
}

// ymlInstead is the error for dir holding name.yml where name.yaml was looked
// for, so no lower layer answers for it, or nil when there is no such file.
func ymlInstead(dir, name string) error {
	file := filepath.Join(dir, name+".yml")
	info, err := os.Stat(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("looking for %s: %w", file, err)
	}
	if !info.Mode().IsRegular() {
		return nil
	}
	return ymlError(file)
}

// builtinNames are the names of the .yaml files fsys holds in dir.
func builtinNames(fsys fs.ReadDirFS, dir string) ([]string, error) {
	entries, err := fsys.ReadDir(path.Clean(dir))
	if err != nil {
		return nil, fmt.Errorf("listing built-in %s: %w", dir, err)
	}
	var names []string
	for _, e := range entries {
		if name, ok := strings.CutSuffix(e.Name(), ".yaml"); ok {
			names = append(names, name)
		}
	}
	return names, nil
}

// shippedAs returns the name in shipped that name spells in any letter case.
func shippedAs(name string, shipped []string) (string, bool) {
	for _, s := range shipped {
		if strings.EqualFold(s, name) {
			return s, true
		}
	}
	return "", false
}

// fromMachine asks load, the machine layer, for name. A name the binary ships
// is refused first, in any letter case: a filesystem that ignores case would
// open the machine's copy of it.
func fromMachine[T any](kind, name string, shipped []string, notFound error, load func(string) (T, error)) (T, error) {
	if real, ok := shippedAs(name, shipped); ok {
		var zero T
		return zero, fmt.Errorf("%s %q: the built-in %s is named %q: %w", kind, name, kind, real, notFound)
	}
	return load(name)
}
