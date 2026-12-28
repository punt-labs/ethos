package mission

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// machineLayer returns globalRoot, or "" when the repository whose ethos
// directory is ethosRoot (<repo>/.punt-labs/ethos) resolves repo-only. A
// configuration that does not say, because it cannot be read or parsed or
// names an unknown resolution, returns "" and the reason: a repository that
// may be repo-only is never answered from the machine store.
//
// It reads the two files resolve reads, in resolve's order, and refuses what
// resolve refuses. This package cannot import resolve: resolve imports
// session, which imports mission.
func machineLayer(ethosRoot, globalRoot string) (string, error) {
	if ethosRoot == "" || globalRoot == "" {
		return globalRoot, nil
	}
	for _, path := range []string{
		filepath.Join(filepath.Dir(ethosRoot), "ethos.yaml"),
		filepath.Join(ethosRoot, "config.yaml"),
	} {
		data, err := os.ReadFile(path)
		if errors.Is(err, fs.ErrNotExist) {
			// A symlink to nothing is not an absent file.
			if li, lerr := os.Lstat(path); lerr != nil || li.Mode()&fs.ModeSymlink == 0 {
				continue
			}
			return "", fmt.Errorf("reading %s: it is a dangling symlink", path)
		}
		if err != nil {
			return "", fmt.Errorf("reading %s: %w", path, err)
		}
		var cfg struct {
			Resolution string `yaml:"resolution"`
		}
		if err := yaml.Unmarshal(data, &cfg); err != nil {
			return "", fmt.Errorf("parsing repo config %s: %w", path, err)
		}
		switch cfg.Resolution {
		case "", "layered":
			return globalRoot, nil
		case "repo-only":
			return "", nil
		}
		return "", fmt.Errorf("repo config %s: unknown resolution %q: must be %q or %q",
			path, cfg.Resolution, "layered", "repo-only")
	}
	return globalRoot, nil
}
