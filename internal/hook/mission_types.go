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
// mission is read back under the type it was created with. The active bundle
// is resolved on each lookup, so a long-running process follows the config.
func ArchetypeStore(storeRoot, globalRoot string) *mission.ArchetypeStore {
	if storeRoot == "" {
		return mission.NewArchetypeStore("", globalRoot)
	}
	ethosRoot := filepath.Join(storeRoot, ".punt-labs", "ethos")
	return mission.NewArchetypeStore(ethosRoot, globalRoot).WithBundleResolver(func() (string, error) {
		cfg, err := resolve.ConfigOf(storeRoot)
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
