package main

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/punt-labs/ethos/v4/internal/diagnostic"
	"github.com/punt-labs/ethos/v4/internal/hook"
	"github.com/punt-labs/ethos/v4/internal/resolve"
	"github.com/spf13/cobra"
)

// storeUse says how a command depends on the repository store, and so
// whether it runs when the store cannot be located.
type storeUse int

const (
	// storeRefuses: the command reads or writes the repository store (an
	// identity, persona or author resolves through it too), so it refuses
	// rather than fall back to the global store. The zero value: a command
	// missing from storeUses refuses.
	storeRefuses storeUse = iota
	// storeGlobalOnly: the command touches only global stores under
	// ~/.punt-labs/ethos (sessions, adrs), or no store at all, so an
	// unlocated repository store cannot misdirect it.
	storeGlobalOnly
	// storeHandlesError: the command reports on or repairs the store
	// (doctor, enable, disable, audit), or locates it and refuses for itself
	// (setup, seed, serve, every hook).
	storeHandlesError
)

// storeUses classifies every command by path. A test walks the command tree
// and requires each command here, and each entry to be a command, so a new
// command cannot run unclassified.
//
// The session commands below are global-only: they read and write rosters and
// pointers in ~/.punt-labs/ethos/sessions and resolve the session from the
// environment, never an identity (session join and session leave included —
// runSessionJoin and runSessionLeave use only sessionStore and
// resolveSessionContext). session iam (runIam) likewise only joins the
// persona to the roster: the persona is recorded as given, never looked up
// or validated against the identity store. session start refuses: its
// --persona and its default root resolve through the identity store. ADR
// commands require the complete repo-first view and refuse an unusable
// repository, including reads.
//
// The attribute creates (talent, personality, writing-style), role create and
// team create are store-refusing although they write the global layer: Save and
// Delete always target it (internal/attribute/layered.go,
// internal/role/layered.go, internal/team/layered.go; the repo layer only under
// resolution: repo-only), but they read every layer to validate and to refuse a
// duplicate, so a repository store that cannot be read would let them run on a
// partial view. identity create writes the repository store when there is one
// (internal/identity/layered.go Save). TestCreatesWriteWhereTheLayersSay pins
// where each writes.
var storeUses = map[string]storeUse{
	// Command groups print help.
	"ethos": storeGlobalOnly, "ethos adr": storeGlobalOnly, "ethos audit": storeGlobalOnly,
	"ethos ext": storeGlobalOnly, "ethos find": storeGlobalOnly, "ethos mission": storeGlobalOnly,
	"ethos personality": storeGlobalOnly, "ethos pipeline": storeGlobalOnly,
	"ethos role": storeGlobalOnly, "ethos talent": storeGlobalOnly, "ethos team": storeGlobalOnly,
	"ethos writing-style": storeGlobalOnly,
	"ethos provenance":    storeGlobalOnly,
	"ethos checks":        storeGlobalOnly, "ethos checks schema": storeGlobalOnly,
	"ethos handoff": storeGlobalOnly, "ethos handoff fetch-runtime": storeRefuses,
	"ethos handoff refresh-data": storeRefuses,
	"ethos handoff approve-live": storeRefuses, "ethos handoff revoke-live": storeHandlesError,

	"ethos version": storeGlobalOnly, "ethos completion": storeGlobalOnly,
	"ethos uninstall": storeGlobalOnly, "ethos identity schema": storeGlobalOnly,
	"ethos role schema": storeGlobalOnly, "ethos team schema": storeGlobalOnly,

	"ethos session": storeGlobalOnly, "ethos session show": storeGlobalOnly,
	"ethos session list": storeGlobalOnly,
	"ethos session end":  storeGlobalOnly, "ethos session join": storeGlobalOnly,
	"ethos session leave": storeGlobalOnly, "ethos session iam": storeGlobalOnly,

	"ethos doctor": storeHandlesError, "ethos enable": storeHandlesError, // msgguard: allow command-name key of the store-policy table, never printed
	"ethos disable": storeHandlesError, "ethos setup": storeHandlesError, "ethos status": storeHandlesError,
	"ethos seed": storeHandlesError, "ethos serve": storeHandlesError, // msgguard: allow command-name key of the store-policy table, never printed
	"ethos audit seal": storeHandlesError, "ethos audit show": storeHandlesError,
	"ethos hook": storeHandlesError, "ethos hook audit-log": storeHandlesError,
	"ethos hook commit-trailers": storeHandlesError, "ethos hook format-output": storeHandlesError,
	"ethos hook pre-compact": storeHandlesError, "ethos hook pre-tool-use": storeHandlesError,
	"ethos hook session-end": storeHandlesError, "ethos hook session-start": storeHandlesError,
	"ethos hook subagent-start": storeHandlesError, "ethos hook subagent-stop": storeHandlesError,
	"ethos hook commit-message": storeRefuses,
	// The shim subcommands report store failures themselves: pre-commit as
	// audit seal does (exit 2), commit-msg when it has a trailer to write.
	"ethos hook pre-commit": storeHandlesError, "ethos hook commit-msg": storeHandlesError,
	"ethos hook post-edit":      storeHandlesError,
	"ethos hook stdin-watchdog": storeGlobalOnly,
	// The usage counter reads the payload and records a name; it opens no store.
	"ethos hook feature-use": storeGlobalOnly,

	"ethos adr create": storeRefuses, "ethos export": storeRefuses,
	"ethos adr list": storeRefuses, "ethos adr show": storeRefuses,
	"ethos adr settle": storeRefuses,
	"ethos ext delete": storeRefuses, "ethos ext get": storeRefuses,
	"ethos ext list": storeRefuses, "ethos ext set": storeRefuses, "ethos find missions": storeRefuses,
	"ethos identity": storeRefuses, "ethos identity create": storeRefuses,
	"ethos identity get": storeRefuses, "ethos identity list": storeRefuses,
	"ethos identity show": storeRefuses, "ethos identity whoami": storeRefuses,
	"ethos import":          storeRefuses,
	"ethos mission abandon": storeRefuses, "ethos mission advance": storeRefuses,
	"ethos mission claim": storeRefuses, "ethos mission close": storeRefuses,
	"ethos mission correct": storeRefuses, "ethos mission create": storeRefuses,
	"ethos mission dispatch": storeRefuses, "ethos mission export": storeRefuses,
	"ethos mission lint": storeRefuses, "ethos mission list": storeRefuses,
	"ethos mission log":     storeRefuses,
	"ethos mission reflect": storeRefuses,
	"ethos pipeline list":   storeRefuses, "ethos pipeline pick": storeRefuses,
	"ethos pipeline show": storeRefuses, "ethos pipeline start": storeRefuses,
	"ethos pipeline next":       storeRefuses,
	"ethos pipeline status":     storeRefuses,
	"ethos mission publish":     storeRefuses,
	"ethos mission reflections": storeRefuses, "ethos mission release": storeRefuses,
	"ethos mission result": storeRefuses, "ethos mission results": storeRefuses,
	"ethos mission scaffold": storeRefuses, "ethos mission scaffold contract": storeRefuses,
	"ethos mission scaffold result": storeRefuses,
	"ethos mission show":            storeRefuses,
	"ethos personality create":      storeRefuses, "ethos personality delete": storeRefuses,
	"ethos personality list": storeRefuses, "ethos personality set": storeRefuses,
	"ethos personality show":   storeRefuses,
	"ethos provenance message": storeRefuses, "ethos provenance verify": storeRefuses,
	"ethos provenance verify-index": storeRefuses, "ethos provenance check": storeRefuses,
	"ethos role create": storeRefuses, "ethos role delete": storeRefuses,
	"ethos role list": storeRefuses, "ethos role show": storeRefuses,
	"ethos session start": storeRefuses,
	"ethos talent add":    storeRefuses, "ethos talent create": storeRefuses,
	"ethos talent delete": storeRefuses, "ethos talent list": storeRefuses,
	"ethos talent remove": storeRefuses, "ethos talent show": storeRefuses,
	"ethos team activate": storeRefuses, "ethos team active": storeRefuses,
	"ethos team add-bundle": storeRefuses, "ethos team add-collab": storeRefuses,
	"ethos team add-member": storeRefuses, "ethos team available": storeRefuses,
	"ethos team create": storeRefuses, "ethos team deactivate": storeRefuses,
	"ethos team delete": storeRefuses, "ethos team for-repo": storeRefuses,
	"ethos team list": storeRefuses, "ethos team remove-member": storeRefuses,
	"ethos team show": storeRefuses, "ethos vendor": storeRefuses,
	"ethos whoami": storeRefuses, "ethos writing-style create": storeRefuses,
	"ethos writing-style delete": storeRefuses, "ethos writing-style list": storeRefuses,
	"ethos writing-style set": storeRefuses, "ethos writing-style show": storeRefuses,
}

// cobraCommands are the commands cobra adds only when the root executes, so
// the command tree a test walks does not hold them. None touches a store.
var cobraCommands = []string{"ethos help", "ethos __complete", "ethos __completeNoDesc"}

func exemptFromStoreRefusal(cmd *cobra.Command) bool {
	path := cmd.CommandPath()
	if slices.Contains(cobraCommands, path) {
		return true
	}
	if path == "ethos team add-bundle" && usesGlobalOnly(cmd) {
		return true
	}
	return storeUses[path] != storeRefuses
}

// usesGlobalOnly reports whether cmd was given --global: it installs into the
// global store and never reads the repository store, so a broken checkout is no
// reason to refuse it.
func usesGlobalOnly(cmd *cobra.Command) bool {
	g, err := cmd.Flags().GetBool("global")
	return err == nil && g
}

// establishRoots is the root PersistentPreRunE. It locates the repository once
// and stores the answer for everything the command builds (cmdRoots). A command
// that reads or writes the repository store is refused, exit 2, when the store
// or its .punt-labs/ethos cannot be located or read for any reason but "not in
// a repository" — an unreadable .git, a refused ETHOS_REPO_ROOT, a dangling
// store symlink. Falling back to the global store there would write to the
// wrong tree and exit 0. Every other class runs on the global stores when a
// lookup failed: that is the class's explicit choice (repoRoots.Global).
func establishRoots(cmd *cobra.Command, _ []string) error {
	path := cmd.CommandPath()
	switch path {
	case "ethos hook pre-commit":
		if hook.Killed() {
			return nil
		}
	case "ethos hook subagent-stop", "ethos hook post-edit":
		if hook.Killed() {
			hook.RecordDisabledHookProject(cmd.Context())
			return nil
		}
	}
	// These hooks read no Ethos storage.
	if path == "ethos hook post-edit" || path == "ethos hook stdin-watchdog" {
		return nil
	}
	global := exemptFromStoreRefusal(cmd)
	r := locateRoots()
	r.Global = global
	var scope string
	isEnable := cmd == enableCmd
	if isEnable || cmd == disableCmd {
		var err error
		scope, err = enableScope(cmd)
		if err != nil {
			return err
		}
	}
	if isEnable && r.Checkout != "" {
		clearOptOut, err := projectEnableFlag(cmd, scope, "clear-opt-out")
		if err != nil {
			return err
		}
		optedOut, err := resolve.ProjectOptedOut(r.Checkout)
		if err != nil {
			return err
		}
		if optedOut && !clearOptOut {
			return fmt.Errorf("ethos is opted out by %s", resolve.ProjectOptOutFile)
		}
	}
	// Repair before anything reads storage, so a refusal below is judged on the
	// converted layout (DES-084 Wiring).
	repair := scope == ""
	if cmd == auditSealCmd && (auditSealDryRun || explicitlyDormantSeal(r.Checkout)) {
		repair = false
	}
	if repair {
		r = ensureForCommand(cmd, r)
	}
	if ctx := cmd.Context(); ctx != nil && (r.Store != "" || r.Checkout != "" || r.err() == nil) {
		diagnostic.SetHookProject(ctx, r.Store, r.Checkout)
	}
	if !r.Global {
		if err := r.Err(); err != nil {
			name := strings.TrimPrefix(cmd.CommandPath(), cmd.Root().Name()+" ")
			fmt.Fprintf(cmd.ErrOrStderr(), "ethos: %s: %v; refusing to use the global store instead\n", name, err)
			return failClosed{}
		}
		// A bundle or policy that cannot be honoured refuses a store command too
		// (exit 1, as such a misconfiguration always has): it would otherwise
		// answer from a layer the repository did not choose.
		if issue := r.configIssue(); issue != nil && !repairsConfig[cmd.CommandPath()] {
			name := strings.TrimPrefix(cmd.CommandPath(), cmd.Root().Name()+" ")
			what, _, _ := resolve.Describe(issue)
			return fmt.Errorf("%s: %s (%v); refusing to answer without it", name, what, issue)
		}
	} else if err := r.err(); err != nil {
		noteRootFailure(err)
	}
	cmdRoots.Store(r)
	return nil
}

// repairsConfig are the store commands whose job includes repairing a bundle or
// policy that cannot be honoured: they run despite it. deactivate clears the
// active bundle, activate names another, add-bundle installs the missing one.
var repairsConfig = map[string]bool{
	"ethos team deactivate": true, "ethos team activate": true, "ethos team add-bundle": true,
}

func firstError(errs ...error) error {
	for _, e := range errs {
		if e != nil {
			return e
		}
	}
	return nil
}

// rootNotices holds the failures noteRootFailure has already printed.
var rootNotices sync.Map

// noteRootFailure says once per cause that a command whose class runs on the
// global stores could not locate the repository.
func noteRootFailure(err error) {
	if _, dup := rootNotices.LoadOrStore(err.Error(), true); !dup {
		fmt.Fprintf(os.Stderr, "ethos: %v; this command runs on the global stores only\n", err)
	}
}
