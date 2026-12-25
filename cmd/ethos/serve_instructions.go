package main

import (
	"fmt"
	"os"

	"github.com/punt-labs/ethos/v4/internal/autorepair"
	"github.com/punt-labs/ethos/v4/internal/resolve"
)

// Clients such as Claude Code defer MCP tools to their names, so the server
// instructions are the only place an agent learns why to use these tools.
const (
	serveInstructionsOn = "Ethos records who did the work, under which mission, and why. " +
		"Use these tools instead of running the ethos command line. " +
		"Start delegated work from a pipeline: the pipeline tool lists templates (quick, standard, product, docs, coe, coverage, formal, full), shows their stages, and instantiates one mission per stage. " +
		"Use mission dispatch for a single mission, and mission show, list, result, reflect, advance and close to run it. " +
		"Before editing shared files, ask mission list and mission show which missions are open and which files their write sets claim. " +
		"identity, team, role and session say who is working in which role; adr holds architecture decisions; doctor and status report health."

	serveInstructionsOff = "Ethos is off in this checkout, so its tools skip repository work. " + // msgguard: allow the instructions address the agent, which can run it
		"Run ethos enable, or call the enablement tool, to turn it on." // msgguard: allow the instructions address the agent, which can run it

	// A committed opt-out makes ethos enable refuse, so the agent must not try it.
	serveInstructionsOptOut = "Ethos is off in this repository by its committed opt-out (" + resolve.ProjectOptOutFile + "), so its tools skip repository work. " + // msgguard: allow the instructions address the agent, which can run it
		"Only a person lifts the opt-out; do not run ethos enable." // msgguard: allow the instructions address the agent, which can run it
)

// serveInstructionsFor returns the instructions for a server started in
// checkout. It asks the question the tool guard asks per call (outside a
// checkout the tools run; inside one they run unless autorepair.RepairModeFor
// says off, which counts a markerless checkout with a legacy .gitignore block
// as on), once, because instructions are fixed at initialize. A marker that
// cannot be read is reported and treated as on: the tools then name the real
// error. The instructions reflect the state when the server started.
func serveInstructionsFor(checkout string) string {
	if checkout == "" {
		return serveInstructionsOn
	}
	mode, err := autorepair.RepairModeFor(checkout)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ethos serve: reading enablement of %s for instructions: %v\n", checkout, err)
		return serveInstructionsOn
	}
	if mode != autorepair.RepairOff {
		return serveInstructionsOn
	}
	// RepairModeFor just read this state, so the error cannot differ here.
	state, err := resolve.EffectiveEnablement(checkout)
	if err == nil && state.DecidingFile == resolve.ProjectOptOutFile {
		return serveInstructionsOptOut // msgguard: allow the instructions address the agent, which can run it
	}
	return serveInstructionsOff // msgguard: allow the instructions address the agent, which can run it
}
