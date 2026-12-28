package hook

import (
	"fmt"
	"path/filepath"

	"github.com/punt-labs/ethos/v4/internal/bundle"
	"github.com/punt-labs/ethos/v4/internal/mission"
	"github.com/punt-labs/ethos/v4/internal/resolve"
)

// ArchetypeStore is the mission type store of the repository at storeRoot,
// which is "" outside one. Every mission store reads types through it, so a
// mission is read back under the type it was created with. The configuration
// is read on each lookup, so a long-running process follows it.
func ArchetypeStore(storeRoot, globalRoot string) *mission.ArchetypeStore {
	return archetypeStore(storeRoot, globalRoot, func() (*resolve.RepoConfig, error) {
		return resolve.ConfigOf(storeRoot)
	})
}

// archetypeStore takes the active bundle from the configuration config
// returns.
func archetypeStore(storeRoot, globalRoot string, config func() (*resolve.RepoConfig, error)) *mission.ArchetypeStore {
	if storeRoot == "" {
		return mission.NewArchetypeStore("", globalRoot)
	}
	ethosRoot := filepath.Join(storeRoot, ".punt-labs", "ethos")
	return mission.NewArchetypeStore(ethosRoot, globalRoot).WithBundleResolver(func() (string, error) {
		cfg, err := config()
		if err != nil {
			return "", fmt.Errorf("reading repository config: %w", err)
		}
		root, _, err := bundle.ResolveRootFromConfig(storeRoot, globalRoot, cfg)
		if err != nil {
			return "", fmt.Errorf("bundle resolution failed: %w", err)
		}
		return root, nil
	})
}
