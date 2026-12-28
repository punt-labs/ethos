package mission

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// machineLayer returns globalRoot, or "" when the repository whose ethos
// directory is ethosRoot (<repo>/.punt-labs/ethos) resolves repo-only. A
// configuration that cannot be read or parsed also drops the machine layer: a
// repository that may be repo-only is never answered from it. The commands
// report that configuration when they load it.
//
// It reads the two files resolve reads, in resolve's order. This package
// cannot import resolve: resolve imports session, which imports mission.
func machineLayer(ethosRoot, globalRoot string) string {
	if ethosRoot == "" {
		return globalRoot
	}
	for _, path := range []string{
		filepath.Join(filepath.Dir(ethosRoot), "ethos.yaml"),
		filepath.Join(ethosRoot, "config.yaml"),
	} {
		data, err := os.ReadFile(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		var cfg struct {
			Resolution string `yaml:"resolution"`
		}
		if err != nil || yaml.Unmarshal(data, &cfg) != nil {
			return ""
		}
		if cfg.Resolution == "" || cfg.Resolution == "layered" {
			return globalRoot
		}
		return ""
	}
	return globalRoot
}
