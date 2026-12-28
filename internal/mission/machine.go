package mission

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// machineLayer returns globalRoot, or "" when the repository whose ethos
// directory is ethosRoot (<repo>/.punt-labs/ethos) resolves repo-only. It
// returns "" and the reason when the configuration does not say: the file
// cannot be read, is a dangling symlink, is not a YAML mapping, holds a value
// resolve.ConfigOf rejects for any of its fields, or names a resolution other
// than layered or repo-only. A repository that may be repo-only is never
// answered from the machine store.
//
// It reads the two files resolve reads, in resolve's order. This package
// cannot import resolve, which imports session, which imports mission;
// TestMachineLayerAgreesWithResolve holds the two together.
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
		cfg, err := parseResolution(data)
		if err != nil {
			return "", fmt.Errorf("parsing repo config %s: %w", path, err)
		}
		switch cfg {
		case "", "layered":
			return globalRoot, nil
		case "repo-only":
			return "", nil
		}
		return "", fmt.Errorf("repo config %s: unknown resolution %q: must be %q or %q",
			path, cfg, "layered", "repo-only")
	}
	return globalRoot, nil
}

// parseResolution returns the resolution the config data names, after holding
// every field to the type resolve.RepoConfig gives it.
func parseResolution(data []byte) (string, error) {
	var cfg struct {
		Agent              string    `yaml:"agent"`
		Team               string    `yaml:"team"`
		ActiveBundle       string    `yaml:"active_bundle"`
		Checks             string    `yaml:"checks"`
		Resolution         string    `yaml:"resolution"`
		Record             yaml.Node `yaml:"record"`
		MaxDelegationDepth int       `yaml:"max_delegation_depth"`
		Tracker            yaml.Node `yaml:"tracker"`
	}
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return "", err
	}
	if v, ok := stringValue(&cfg.Record); !ok || v != "" && v != "blame" && v != "full" {
		return "", errors.New(`record: must be "blame" or "full"`)
	}
	// The line breaks are those of resolve.TrackerPattern.
	if v, ok := stringValue(&cfg.Tracker); !ok || strings.ContainsAny(v, "\n\v\f\r\u0085\u2028\u2029") {
		return "", errors.New("tracker: must be a single line of text")
	}
	return cfg.Resolution, nil
}

// stringValue is the text of a field that is absent or a string.
func stringValue(n *yaml.Node) (string, bool) {
	for n.Kind == yaml.AliasNode {
		n = n.Alias
	}
	if n.Kind == 0 {
		return "", true
	}
	return n.Value, n.Kind == yaml.ScalarNode && n.ShortTag() == "!!str"
}
