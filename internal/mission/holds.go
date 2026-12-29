package mission

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
)

// HoldsContract reports whether the repository whose store root is storeRoot
// has a contract for missionID. A session's mission binding is not tied to a
// repository, so this is what says the bound mission belongs to one. An empty
// storeRoot, meaning no repository, holds none.
func HoldsContract(storeRoot, missionID string) (bool, error) {
	if storeRoot == "" {
		return false, nil
	}
	if err := checkMissionID(missionID); err != nil {
		return false, err
	}
	_, err := os.Stat(RepoStatePath(storeRoot, "missions", missionID, "contract.yaml"))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("looking for the contract of mission %q: %w", missionID, err)
	}
	return true, nil
}
