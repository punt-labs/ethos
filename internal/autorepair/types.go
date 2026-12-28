package autorepair

import (
	"fmt"
	"path/filepath"

	"github.com/punt-labs/ethos/v4/internal/bundle"
	"github.com/punt-labs/ethos/v4/internal/mission"
	"github.com/punt-labs/ethos/v4/internal/resolve"
)

// missionTypes is the mission type store of the repository at storeRoot, so
// a step reads a mission under the type it was created with. It repeats
// hook.ArchetypeStore because hook imports this package.
func missionTypes(storeRoot, globalRoot string) *mission.ArchetypeStore {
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
