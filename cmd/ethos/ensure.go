package main

import (
	"context"
	"fmt"
	"slices"
	"sync/atomic"

	"github.com/spf13/cobra"

	"github.com/punt-labs/ethos/v4/internal/autorepair"
	"github.com/punt-labs/ethos/v4/internal/diagnostic"
	"github.com/punt-labs/ethos/v4/internal/enable"
	"github.com/punt-labs/ethos/v4/internal/mcp"
	"github.com/punt-labs/ethos/v4/internal/mission"
	"github.com/punt-labs/ethos/v4/internal/resolve"
	"github.com/punt-labs/ethos/v4/internal/seed"
)

// ensureStorage is the repair gate. A variable so the tests can count calls.
var ensureStorage = autorepair.Ensure

// ensureStorageUnbounded is the gate `ethos doctor` uses: the same repair
// with no step or pass budget.
var ensureStorageUnbounded = autorepair.EnsureUnbounded

func init() {
	// Recorded in every stamp and log line. Set once, before any command or
	// tool call runs: the MCP server answers calls on several goroutines, and
	// a per-call write here raced with the engine's read.
	autorepair.BinaryVersion = resolveVersion()
}

// repairNotice holds the result a repair earned for "hook session-start",
// which prints JSON on stdout and whose stderr goes to an unread log: the line
// rides in the JSON instead (DES-084 Output).
var repairNotice atomic.Pointer[autorepair.Result]

// takeRepairNotice returns the held line and its item count once, "" and 0
// when there is none. The hook sums the count with its own cheap pass so the
// session hears one upgraded-storage line.
func takeRepairNotice() (string, int) {
	if p := repairNotice.Swap(nil); p != nil {
		return p.Line(), p.Items
	}
	return "", 0
}

// noEnsure are the commands, by top-level name, that never read storage.
// cobra's own completion requests are completion.
var noEnsure = []string{"version", "completion", "help", "uninstall", "status",
	cobra.ShellCompRequestCmd, cobra.ShellCompNoDescRequestCmd}

func exemptFromEnsure(cmd *cobra.Command) bool {
	if cmd.CommandPath() == "ethos hook subagent-stop" {
		return true
	}
	if isLiveApprovalCommand(cmd.CommandPath()) {
		return true
	}
	top := cmd
	for top.HasParent() && top.Parent().HasParent() {
		top = top.Parent()
	}
	return top.HasParent() && slices.Contains(noEnsure, top.Name())
}

// ensureForServe is the MCP repair gate: it runs Ensure for the store the
// tool call already located (one locate per call) and returns the line a
// repair earned.
func ensureForServe(ctx context.Context, loc mcp.StoreLocation) string {
	ctx, active := serveRepairContext(ctx, loc.Checkout)
	if !active {
		return ""
	}
	res, _ := ensureStorage(diagnostic.WithLogger(ctx, processLogger), locatedFrom(loc), defaultGlobalRoot())
	return res.Line()
}

func serveRepairContext(ctx context.Context, checkout string) (context.Context, bool) {
	if checkout == "" {
		return ctx, true
	}
	state, err := resolve.EffectiveEnablement(checkout)
	if err != nil || !state.Enabled {
		return ctx, false
	}
	if state.DecidingFile == resolve.LocalEnabledFile {
		ctx = autorepair.WithPersonalCheckout(ctx)
	}
	return ctx, true
}

// personalUnlessShared marks the checkout personal unless the repository has
// the shared marker: TED-8 says a repo that has not committed to ethos gets no
// tracked-file write from any command, and the local zone is excluded through
// .git/info/exclude instead. An unreadable marker counts as not shared.
func personalUnlessShared(ctx context.Context, r *repoRoots) context.Context {
	if r.CheckoutErr != nil || r.Checkout == "" {
		return ctx
	}
	state, err := resolve.EffectiveEnablement(r.Checkout)
	if err == nil && state.Enabled && state.DecidingFile == resolve.ProjectEnabledFile {
		return ctx
	}
	// A repo with no marker whose .gitignore still holds the old managed block
	// keeps the full conversion.
	if enable.HasLegacyGitignoreBlock(r.Checkout) {
		return ctx
	}
	return autorepair.WithPersonalCheckout(ctx)
}

// ensureForCommand runs the repair gate for cmd against r and returns the
// roots the command should use. A repair can change what locating finds (a
// renamed config), so a repaired store is located again. Every command prints
// the line to stderr (pre-commit must never print to stdout: it would block
// the commit); session start holds it for its JSON.
func ensureForCommand(cmd *cobra.Command, r *repoRoots) *repoRoots {
	if exemptFromEnsure(cmd) {
		return r
	}
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	if cmd == serveCmd {
		if r.CheckoutErr != nil {
			return r
		}
		var active bool
		ctx, active = serveRepairContext(ctx, r.Checkout)
		if !active {
			return r
		}
	}
	ctx = personalUnlessShared(ctx, r)
	ensure := ensureStorage
	if cmd.CommandPath() == "ethos doctor" {
		// doctor is the one command whose repair has no budget: it finishes
		// the conversion in one run (operator ruling 2026-11-11).
		ensure = ensureStorageUnbounded
	}
	res, _ := ensure(ctx, r.Located, defaultGlobalRoot())
	line := res.Line()
	if line == "" {
		return r
	}
	if cmd.CommandPath() == "ethos hook session-start" {
		repairNotice.Store(&res)
	} else {
		fmt.Fprintln(cmd.ErrOrStderr(), line)
	}
	fresh := locateRoots()
	fresh.Global = r.Global
	return fresh
}

// The archetypes ethos ships are the last layer of mission archetype
// resolution: a contract keeps the rules its type carried when created, on a
// host whose repository and global trees never seeded that archetype.
// Registered here because internal/seed and internal/mission each have tests
// that import the other, so neither may import the other in production.
func init() { mission.SetEmbeddedArchetypes(seed.Archetypes) }
