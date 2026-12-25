package main

import (
	"fmt"
	"os"

	"github.com/punt-labs/ethos/v4/internal/autorepair"
	"github.com/punt-labs/ethos/v4/internal/resolve"
)

// Clients such as Claude Code defer MCP tools to their names, so the server
// instructions are the only place an agent learns why to use these tools.
//
// While the checkout is off only enablement, enable, disable, status and
// doctor run: they are the tools store_guard.go's runsWhileOff exempts.
// session is unguarded against the store but still refuses while off.
const (
	serveInstructionsStale = " This reflects the state when the server started; call status for the current state."

	serveInstructionsOn = "Ethos records who did the work, under which mission, and why. " +
		"Use these tools instead of running the ethos command line. " +
		"Start delegated work from a pipeline: the pipeline tool lists templates (quick, standard, product, docs, coe, coverage, formal, full), shows their stages, and instantiates one mission per stage. " +
		"Use mission dispatch for a single mission, and mission show, list, result, reflect, advance and close to run it. " +
		"Before editing shared files, ask mission list and mission show which missions are open and which files their write sets claim. " +
		"identity, team, role and session say who is working in which role; talent, personality, writing_style and ext edit an identity's attributes; vendor copies a team's content into the repo; adr holds architecture decisions; doctor and status report health; enablement turns Ethos on or off in a checkout, and enable and disable are its older names." +
		serveInstructionsStale

	// Each off text names what turned ethos off (punt-kit TED-41).
	serveInstructionsOff = "Ethos is off in this checkout because it has no enablement marker, so its tools refuse repository work; only enablement, enable, disable, status and doctor run. " + // msgguard: allow the instructions address the agent, which can run it
		"Run ethos enable, or call the enablement tool, to turn it on." + // msgguard: allow the instructions address the agent, which can run it
		serveInstructionsStale // msgguard: allow the instructions address the agent, which can run it

	serveInstructionsOffDisabled = "Ethos is off in this checkout by a personal disable (" + resolve.LocalDisabledFile + "), so its tools refuse repository work; only enablement, enable, disable, status and doctor run. " + // msgguard: allow the instructions address the agent, which can run it
		"Run ethos enable, or call the enablement tool, to turn it back on." + // msgguard: allow the instructions address the agent, which can run it
		serveInstructionsStale // msgguard: allow the instructions address the agent, which can run it

	// A committed opt-out makes ethos enable refuse, so the agent must not try it.
	serveInstructionsOptOut = "Ethos is off in this repository by its committed opt-out (" + resolve.ProjectOptOutFile + "), so its tools refuse repository work; only enablement, enable, disable, status and doctor run. " + // msgguard: allow the instructions address the agent, which can run it
		"Only a person lifts the opt-out: do not run ethos enable, and do not call the enablement or enable tool to clear it." + // msgguard: allow the instructions address the agent, which can run it
		serveInstructionsStale // msgguard: allow the instructions address the agent, which can run it

	// The store guard refuses writes while the store cannot be used, and every
	// guarded method for a bundle or policy it cannot honour.
	serveInstructionsStoreProblem = "Ethos cannot use this repository's store, so its tools refuse repository writes, and reads may be refused or carry a note naming the problem. " +
		"Call doctor to see why." +
		serveInstructionsStale

	serveInstructionsUnreadable = "Ethos cannot read its enablement state in this checkout, so its tools refuse repository work. " +
		"Call doctor to see why." +
		serveInstructionsStale
)

// serveInstructionsTools are the MCP tools serveInstructionsOn covers. A test
// requires the list to equal the tools the server registers, and the text to
// name each one.
var serveInstructionsTools = []string{
	"pipeline", "mission", "identity", "team", "role", "session",
	"talent", "personality", "writing_style", "ext", "vendor", "adr",
	"doctor", "status", "enablement", "enable", "disable",
}

// serveInstructionTexts returns every text serveInstructionsFor can send.
func serveInstructionTexts() []string {
	return []string{
		serveInstructionsOn, serveInstructionsOff, serveInstructionsOffDisabled, // msgguard: allow the instructions address the agent, which can run it
		serveInstructionsOptOut, serveInstructionsStoreProblem, serveInstructionsUnreadable, // msgguard: allow the instructions address the agent, which can run it
	}
}

// serveInstructionsFor returns the instructions for a server started in
// checkout. They are the ON text exactly when the tool guard
// (internal/mcp/store_guard.go) would let a guarded tool run, which takes two
// checks: autorepair.RepairModeFor must not say off (it counts a markerless
// checkout with a legacy .gitignore block as on), and
// resolve.EffectiveEnablement must say enabled. Either failing to read is a
// refusal too. Outside a checkout the guard skips both and the tools run. The
// instructions are fixed at initialize, so they reflect the state when the
// server started. storeErr is the store location's error: when the checkout
// would otherwise be on, a store that cannot be used makes writes refuse, so
// the instructions say so instead.
func serveInstructionsFor(checkout string, storeErr error) string {
	text := enablementInstructions(checkout)
	if text == serveInstructionsOn && storeErr != nil {
		return serveInstructionsStoreProblem
	}
	return text
}

func enablementInstructions(checkout string) string {
	if checkout == "" {
		return serveInstructionsOn
	}
	mode, err := autorepair.RepairModeFor(checkout)
	if err != nil {
		return unreadableInstructions(checkout, err)
	}
	state, err := resolve.EffectiveEnablement(checkout)
	if err != nil {
		return unreadableInstructions(checkout, err)
	}
	switch {
	case state.DecidingFile == resolve.ProjectOptOutFile && !state.Enabled:
		return serveInstructionsOptOut // msgguard: allow the instructions address the agent, which can run it
	case state.DecidingFile == resolve.LocalDisabledFile && !state.Enabled:
		return serveInstructionsOffDisabled // msgguard: allow the instructions address the agent, which can run it
	case mode == autorepair.RepairOff || !state.Enabled:
		return serveInstructionsOff // msgguard: allow the instructions address the agent, which can run it
	}
	return serveInstructionsOn
}

func unreadableInstructions(checkout string, err error) string {
	fmt.Fprintf(os.Stderr, "ethos serve: reading enablement of %s for instructions: %v\n", checkout, err)
	return serveInstructionsUnreadable
}
