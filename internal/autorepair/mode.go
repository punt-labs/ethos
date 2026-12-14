package autorepair

import (
	"fmt"

	"github.com/punt-labs/ethos/v4/internal/enable"
	"github.com/punt-labs/ethos/v4/internal/resolve"
)

// RepairMode is how much of the repository pass a checkout gets.
type RepairMode int

const (
	// RepairOff: ethos is off, opted out, or its state cannot be read. No
	// repository write happens (TED-23, TED-37); the global pass still runs.
	RepairOff RepairMode = iota
	// RepairPersonal: only a personal marker. The local zone is excluded through
	// .git/info/exclude and no tracked file is written (TED-8).
	RepairPersonal
	// RepairFull: the shared marker decides, or a checkout with no marker still
	// holds the legacy .gitignore block and keeps its conversion.
	RepairFull
)

// RepairModeFor is the one decision about a checkout's repair: the command gate and
// doctor both ask it, so doctor never expects a stamp the next command will
// not write. An explicit off marker (opt-out or local disable) is RepairOff
// whatever the .gitignore holds. When the marker or the .gitignore cannot be
// read the mode is RepairOff and the error says which, for the caller to log.
func RepairModeFor(checkout string) (RepairMode, error) {
	state, err := resolve.EffectiveEnablement(checkout)
	if err != nil {
		return RepairOff, fmt.Errorf("the enablement marker cannot be read: %w", err)
	}
	switch {
	case state.Enabled && state.DecidingFile == resolve.ProjectEnabledFile:
		return RepairFull, nil
	case !state.Enabled && state.DecidingFile != "":
		return RepairOff, nil
	case state.Enabled:
		return RepairPersonal, nil
	}
	legacy, err := enable.HasLegacyGitignoreBlock(checkout)
	if err != nil {
		return RepairOff, fmt.Errorf(".gitignore cannot be read: %w", err)
	}
	if legacy {
		return RepairFull, nil
	}
	return RepairOff, nil
}
