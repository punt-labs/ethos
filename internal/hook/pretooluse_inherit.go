package hook

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/punt-labs/ethos/v4/internal/mission"
)

// tryTierBByInheritance attempts to inherit a parent contract for an
// Agent spawn that has PARENT_DELEGATION_ID set but no MISSION_ID.
// DES-054 v5 §"PreToolUse-on-Agent" dispatch rule (a): if any
// ancestor's contract carries a Delegations[] entry whose
// SpawnPattern matches childAgentType AND InheritsContract is true,
// the child runs as Tier B under that ancestor's missionID.
//
// Returns (missionID, true) on a hit and ("", false) otherwise. The
// resolver is NON-BLOCKING by design: every error path (parent
// record not on disk, malformed regex, walk overflow, contract
// load failure) writes a stderr warning and returns false so the
// caller falls through to Tier A. djb's "no silent admit under a
// malformed env" rule is satisfied because the warning is operator-
// visible and the spawn proceeds without an inherited contract.
//
// repoRoot is the mission store's repo (tierBStoreRoot) — the inheritance
// walk reads delegation records and contracts from the store, so it must
// resolve the main work tree in a linked worktree (CR#1). parentDelegation
// is the value of PARENT_DELEGATION_ID. childAgentType is the
// CLAUDE_AGENT_TYPE for the spawn being dispatched.
func tryTierBByInheritance(roots tierBRoots, parentDelegation, childAgentType string) (string, bool) {
	repoRoot := roots.store
	if parentDelegation == "" || childAgentType == "" {
		return "", false
	}

	parent, missionID, ok := loadParentDelegation(repoRoot, parentDelegation)
	if !ok {
		return "", false
	}

	limit, err := roots.maxDelegationDepth()
	if err != nil {
		fmt.Fprintf(os.Stderr,
			"ethos: pre-tool-use: inheritance: resolving max_delegation_depth: %v; falling through to Tier A\n",
			err)
		return "", false
	}

	store, err := tierBMissionStore(roots)
	if err != nil {
		fmt.Fprintf(os.Stderr,
			"ethos: pre-tool-use: inheritance: resolving mission store: %v; falling through to Tier A\n",
			err)
		return "", false
	}

	return walkInheritanceChain(repoRoot, store, parent, missionID, childAgentType, limit)
}

// walkInheritanceChain walks the parent_delegation chain starting at
// parent (already loaded; missionID known) and returns the first
// ancestor missionID whose contract has a Delegations[] entry that
// matches childAgentType with InheritsContract=true. The walk is
// bounded by limit; an overflow surfaces as a stderr warning and a
// Tier A fall-through.
//
// Ancestor records are loaded from <repo>/.punt-labs/ethos/missions/<m>/
// delegations/<d>/record.yaml. The walker keeps a `seen` set as a
// cheap cycle guard so a corrupt record that points back at itself
// does not spin (the depth limit would catch it eventually, but a
// cycle is a corruption and should not be silently absorbed).
func walkInheritanceChain(
	repoRoot string,
	store *mission.Store,
	parent *mission.Delegation,
	missionID, childAgentType string,
	limit int,
) (string, bool) {
	cur := parent
	curMission := missionID
	depth := 0
	seen := map[string]struct{}{cur.ID: {}}

	for cur != nil {
		if depth >= limit {
			fmt.Fprintf(os.Stderr,
				"ethos: pre-tool-use: inheritance: chain exceeds max_delegation_depth %d at %q; falling through to Tier A\n",
				limit, cur.ID)
			return "", false
		}
		if matched, mID, ok := matchAncestorContract(store, cur, curMission, childAgentType); ok {
			return mID, matched
		}
		if cur.ParentDelegation == "" {
			return "", false
		}
		if _, dup := seen[cur.ParentDelegation]; dup {
			fmt.Fprintf(os.Stderr,
				"ethos: pre-tool-use: inheritance: cycle at %q; falling through to Tier A\n",
				cur.ParentDelegation)
			return "", false
		}
		seen[cur.ParentDelegation] = struct{}{}
		nextParent, nextMission, ok := loadParentDelegation(repoRoot, cur.ParentDelegation)
		if !ok {
			return "", false
		}
		cur = nextParent
		curMission = nextMission
		depth++
	}
	return "", false
}

// matchAncestorContract loads ancestor's contract by missionID and
// asks MatchSpawnPattern for each Delegations[] entry. The first
// entry whose pattern matches childAgentType AND has
// InheritsContract=true wins. Returns (true, missionID, true) on a
// hit, (false, "", false) on no match, and (false, "", false) on a
// non-fatal error (with a stderr warning).
func matchAncestorContract(
	store *mission.Store,
	ancestor *mission.Delegation,
	missionID, childAgentType string,
) (bool, string, bool) {
	if missionID == "" {
		return false, "", false
	}
	c, err := store.Load(missionID)
	if err != nil {
		// Returning (false, "", false) tells walkInheritanceChain to
		// keep walking the parent chain — a higher ancestor may still
		// carry a matching template. The stderr line names "skipping
		// ancestor" (not "falling through to Tier A") because the
		// walker has not given up yet (Bugbot MED on PR #328: prior
		// message implied an immediate Tier A bail that wasn't
		// happening).
		fmt.Fprintf(os.Stderr,
			"ethos: pre-tool-use: inheritance: loading contract %q for ancestor %q: %v; skipping this ancestor\n",
			missionID, ancestor.ID, err)
		return false, "", false
	}
	// Filter to entries that explicitly opt into inheritance, then
	// delegate the pattern matching to MatchTemplate. The helper
	// already handles bad-regex tolerance + the agentType-empty
	// guard; consolidating here removes the duplicate loop in this
	// file (Bugbot LOW on PR #328: MatchTemplate had no production
	// callers — it does now).
	inheriting := make([]mission.DelegationTemplate, 0, len(c.Delegations))
	for _, t := range c.Delegations {
		if t.InheritsContract {
			inheriting = append(inheriting, t)
		}
	}
	if _, ok := mission.MatchTemplate(inheriting, childAgentType); ok {
		return true, missionID, true
	}
	return false, "", false
}

// findDelegationByID is the neutral cross-mission lookup that both the
// inheritance resolver (loadParentDelegation) and the depth gate
// (delegationLoader in pretooluse_dispatch.go) share. Scans
// <repo>/.punt-labs/ethos/missions/*/delegations/<id>/record.yaml and returns the
// first match (filesystem-ordered). No side effects — callers add their
// own stderr lines and decide what to do with the error.
//
// Return shapes:
//   - (d, missionID, nil) on a hit.
//   - (nil, "", err wrapping fs.ErrNotExist) when the missions dir is
//     absent or no record.yaml matches in any tree. Callers that need
//     to distinguish "no tree" from "tree-but-no-match" can read the
//     wrapped error.
//   - (nil, "", err) on a real I/O fault (EACCES, EIO, malformed
//     YAML) — never wraps fs.ErrNotExist in this case.
//
// First record.yaml wins. Filesystem-order-dependent on a delegation-id
// collision across missions (Bugbot MED on PR #328). In practice
// delegation IDs are date-keyed + counter-allocated and globally unique
// within a repo, so the collision case is "stale data from a botched
// migration." Follow-up hardening (scan all, fail-closed on multiplicity)
// tracked as a separate bead.
func findDelegationByID(repoRoot, delegationID string) (*mission.Delegation, string, error) {
	// The ID comes from PARENT_DELEGATION_ID or a record's parent_delegation
	// field; refuse one that is not a well-formed delegation ID rather than
	// reducing it, so ".." never names a mission directory's own record.yaml.
	if !mission.IsDelegationID(delegationID) {
		return nil, "", fmt.Errorf("invalid parent delegation id %q", delegationID)
	}
	missionsDir := filepath.Join(repoRoot, ".punt-labs", "ethos", "missions")
	entries, err := os.ReadDir(missionsDir)
	if err != nil {
		// errors.Is over os.IsNotExist so wrapped sentinels in any
		// future middleware still match. The doc comment promises
		// callers can errors.Is-test the returned error to distinguish
		// "no tree" from a real I/O fault; that contract depends on the
		// predicate here using the same unwrap semantics.
		if errors.Is(err, fs.ErrNotExist) {
			return nil, "", fmt.Errorf("missions dir %q not present: %w", missionsDir, fs.ErrNotExist)
		}
		return nil, "", fmt.Errorf("reading missions dir %q: %w", missionsDir, err)
	}
	target := delegationID
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		recordPath := filepath.Join(
			missionsDir, e.Name(), "delegations", target, "record.yaml",
		)
		if _, statErr := os.Stat(recordPath); statErr != nil {
			// fs.ErrNotExist is the expected "this isn't the right
			// mission tree" case — silent skip. Anything else
			// (EACCES, EIO) is a real fault that must surface.
			if errors.Is(statErr, fs.ErrNotExist) {
				continue
			}
			return nil, "", fmt.Errorf("stat %s: %w", recordPath, statErr)
		}
		d, err := mission.LoadDelegation(recordPath)
		if err != nil {
			return nil, "", fmt.Errorf("loading parent delegation %q: %w", recordPath, err)
		}
		return d, e.Name(), nil
	}
	return nil, "", fmt.Errorf("parent delegation %q not found under %q: %w",
		delegationID, missionsDir, fs.ErrNotExist)
}

// loadParentDelegation finds and loads a delegation record by ID for
// the inheritance walk. PARENT_DELEGATION_ID alone does not encode
// which mission the parent belongs to, so the resolver scans
// <repo>/.punt-labs/ethos/missions/*/delegations/<id>/record.yaml for the
// matching record (via findDelegationByID). Returns (record, missionID,
// true) on a hit, (nil, "", false) otherwise. Every miss writes a
// stderr line so operators tracing a missing inheritance walk see the
// same signal across all not-found shapes (Bugbot MED on PR #328:
// previously the "missions dir absent" path was silent).
func loadParentDelegation(repoRoot, delegationID string) (*mission.Delegation, string, bool) {
	d, mID, err := findDelegationByID(repoRoot, delegationID)
	if err == nil {
		return d, mID, true
	}
	fmt.Fprintf(os.Stderr,
		"ethos: pre-tool-use: inheritance: %v; falling through to Tier A\n", err)
	return nil, "", false
}

// pretooluseInheritReader is the package-private interface
// dispatchAgent uses to consult the inheritance resolver. Kept as a
// var so tests can stub it without rewriting environment lookups.
var pretooluseInheritReader = tryTierBByInheritance

// dispatchTierBOrTierA is the routing decision when MISSION_ID is
// unset. If PARENT_DELEGATION_ID is present the resolver tries
// inheritance; on a hit the spawn becomes Tier B with the inherited
// missionID, otherwise it falls through to Tier A.
func dispatchTierBOrTierA(w io.Writer, roots tierBRoots, sessionID string, toolInput map[string]any) error {
	parentDelegation := os.Getenv("PARENT_DELEGATION_ID")
	if parentDelegation == "" {
		return dispatchTierA(w, sessionID)
	}
	childAgentType := spawnAgentType(toolInput)
	if missionID, ok := pretooluseInheritReader(roots, parentDelegation, childAgentType); ok {
		// Inherited from a parent delegation's SpawnPattern match, not
		// from the active-mission sidecar — DES-076's consume callback
		// is not applicable here, and BoundViaInherited (round 2) names
		// this admission path for the disclaim eligibility check.
		return dispatchTierB(w, roots, sessionID, missionID, toolInput, mission.BoundViaInherited, nil)
	}
	return dispatchTierA(w, sessionID)
}
