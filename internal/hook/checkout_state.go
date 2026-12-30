package hook

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/punt-labs/ethos/v4/internal/checkset"
	"github.com/punt-labs/ethos/v4/internal/diagnostic"
	"github.com/punt-labs/ethos/v4/internal/gitenv"
	"github.com/punt-labs/ethos/v4/internal/layout"
	"github.com/punt-labs/ethos/v4/internal/mission"
	"github.com/punt-labs/ethos/v4/internal/resolve"
	"github.com/punt-labs/ethos/v4/internal/session"
)

// mutatingTools are the file-writing tools whose audited use by an agent
// rules out a read-only handoff, even when the checkout looks unchanged.
var mutatingTools = map[string]bool{"Write": true, "Edit": true, "MultiEdit": true, "NotebookEdit": true}

// handoffStateLimit bounds recording every worktree's state at a subagent's
// start and again at its stop. Past it, the gate runs.
var handoffStateLimit = 5 * time.Second

// stopAgent is the agent name that selects check policy for a subagent.
func stopAgent(input map[string]any) string {
	agent, _ := input["agent_type"].(string)
	if handle, _ := input["agent_handle"].(string); handle != "" {
		agent = handle
	}
	return agent
}

// subagentStartState fingerprints the session checkout and handoff policy
// for a starting subagent whose policy has handoff checks. Any failure
// is reported on stderr and returns "", which makes the matching stop say it
// cannot compare and run its handoff checks.
func subagentStartState(input map[string]any) string {
	checkout, err := hookCheckout(context.Background())
	var state string
	if err == nil {
		state, err = handoffState(checkout, stopAgent(input))
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "ethos: subagent-start: handoff state not recorded: %s\n", editRedact(err.Error()))
		return ""
	}
	return state
}

// handoffRecord is the repository as a subagent found it at its start.
type handoffRecord struct {
	// Policy hashes the agent's handoff checks and their ignored inputs.
	Policy string `json:"policy"`
	// Refs maps each branch, and the stash, to its commit.
	Refs  map[string]string       `json:"refs"`
	Trees map[string]worktreeSeen `json:"trees"`
	// Failed says why a worktree could not be fingerprinted.
	Failed map[string]string `json:"failed,omitempty"`
	// Owed marks a record kept for a blocked stop that had no start record:
	// the session checkout is still to be answered for.
	Owed bool `json:"owed,omitempty"`
}

// worktreeSeen is one worktree's commit and uncommitted files.
type worktreeSeen struct {
	// Head is empty when the worktree has no commit yet.
	Head string `json:"head,omitempty"`
	// Dirty digests each changed, untracked or status-hidden path.
	Dirty map[string]string `json:"dirty,omitempty"`
}

// ownRecords are what ethos writes while a read-only agent reports: they are
// not that agent's changes.
var ownRecords = []string{":(top,exclude).punt-labs/ethos/missions", ":(top,exclude).punt-labs/ethos/missions.jsonl"}

// policyHash identifies an agent's handoff checks and their ignored inputs.
func policyHash(ctx context.Context, checkout string, checks []checkset.Check) (string, error) {
	var inputs []string
	for _, check := range checks {
		if check.InvalidSnapshotSidecar {
			return "", errors.New("cannot fingerprint a rejected snapshot sidecar")
		}
		if check.Snapshot != nil {
			inputs = append(inputs, check.Snapshot.Inputs...)
		}
	}
	policy, err := json.Marshal(checks)
	if err != nil {
		return "", err
	}
	if len(inputs) != 0 {
		proof, err := digestGateInputs(ctx, checkout, "", inputs)
		if err != nil {
			return "", err
		}
		policy = append(append(policy, 0), proof...)
	}
	sum := sha256.Sum256(policy)
	return hex.EncodeToString(sum[:]), nil
}

// handoffState encodes the agent's resolved handoff checks and the state of
// every worktree, so a stop can tell whether either changed. With no handoff
// checks in any worktree it returns "": there is nothing to skip.
// A sidecar's runtime and system inputs are not recorded: an agent that
// changed nothing skips its checks even if those changed meanwhile.
func handoffState(checkout, agent string) (string, error) {
	record, err := recordHandoffState(checkout, agent)
	if err != nil || record == nil {
		return "", err
	}
	data, err := json.Marshal(record)
	return string(data), err
}

func recordHandoffState(checkout, agent string) (*handoffRecord, error) {
	checks, _, err := configuredStageChecks(checkout, agent, "handoff")
	if err != nil {
		return nil, err
	}
	if len(checks) == 0 && !handoffPolicySelected(checkout, agent) {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), handoffStateLimit)
	defer cancel()
	policy, err := policyHash(ctx, checkout, checks)
	if err != nil {
		return nil, err
	}
	record := &handoffRecord{Policy: policy, Refs: map[string]string{}, Trees: map[string]worktreeSeen{}}
	budget := func() *gateHashBudget {
		return &gateHashBudget{ctx: ctx, remaining: gateBytes, exclude: ownRecords}
	}
	refs, err := fingerprintGit(checkout, budget(), "for-each-ref", "--format=%(refname) %(objectname)", "refs/heads", "refs/stash")
	if err != nil {
		return nil, fmt.Errorf("git for-each-ref: %w", err)
	}
	for _, line := range strings.Split(string(refs), "\n") {
		if name, oid, ok := strings.Cut(line, " "); ok {
			record.Refs[name] = oid
		}
	}
	list, err := fingerprintGit(checkout, budget(), "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return nil, fmt.Errorf("git worktree list: %w", err)
	}
	// Each worktree is a run of NUL-terminated lines ended by an empty one.
	for _, block := range strings.Split(string(list), "\x00\x00") {
		var root, head string
		skip := false
		for _, field := range strings.Split(block, "\x00") {
			key, value, _ := strings.Cut(field, " ")
			switch key {
			case "worktree":
				root = value
			case "HEAD":
				if strings.Trim(value, "0") != "" {
					head = value
				}
			case "bare", "prunable":
				skip = true
			}
		}
		if root == "" || skip {
			continue
		}
		// A locked worktree whose directory is gone is not "prunable".
		if _, err := os.Stat(root); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		files := budget()
		files.paths = map[string]string{}
		if _, err := checkoutStateBudgeted(root, files); err != nil {
			if record.Failed == nil {
				record.Failed = map[string]string{}
			}
			record.Failed[root] = err.Error()
			continue
		}
		record.Trees[root] = worktreeSeen{Head: head, Dirty: files.paths}
	}
	return record, nil
}

// handoffAgentFile is the machine-local path, without extension, that holds
// what handoff keeps about one session's agent between its stops.
func handoffAgentFile(checkout, sessionID, agentID string) (layout.Policy, string, error) {
	var loc layout.Policy
	store, err := resolve.StoreOf(checkout)
	if err != nil {
		return loc, "", err
	}
	if store == "" {
		return loc, "", errors.New("no canonical store")
	}
	if loc, err = (resolve.Located{Checkout: checkout, Store: store}).Layout(); err != nil {
		return loc, "", err
	}
	name := sha256.Sum256([]byte(sessionID + "\x00" + agentID))
	return loc, filepath.Join(loc.LocalRoot(), "handoff-said", hex.EncodeToString(name[:])), nil
}

// handoffBaseline is what a later stop compares with: a stop removes the
// agent's roster entry, and a resumed agent stops again without a start.
type handoffBaseline struct {
	State  string `json:"state"`
	Joined string `json:"joined"`
	// Seen digests each path the agent wrote with Write or Edit, as its
	// delivered stops found it. Another agent's stop leaves such a path to
	// this one only while it still has that content.
	Seen map[string]string `json:"seen,omitempty"`
}

// readBaseline returns the record the agent's earlier stop left, or an empty
// one.
func readBaseline(ctx context.Context, checkout, sessionID, agentID string) handoffBaseline {
	_, path, err := handoffAgentFile(checkout, sessionID, agentID)
	var data []byte
	if err == nil {
		data, err = os.ReadFile(path + ".json")
	}
	var saved handoffBaseline
	if err == nil {
		err = json.Unmarshal(data, &saved)
	}
	if err == nil {
		return saved
	}
	if !errors.Is(err, fs.ErrNotExist) {
		diagnostic.FromContext(ctx).Info("handoff baseline not read", "cause", editRedact(err.Error()))
	}
	return handoffBaseline{}
}

// maxSeenFile bounds the files a stop digests for Seen.
const maxSeenFile = 16 << 20

// contentDigest identifies what is at path now. It returns "" when that
// cannot be told, which matches no record.
func contentDigest(path string) string {
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "gone"
	case err != nil:
		return ""
	case info.Mode()&fs.ModeSymlink != 0:
		target, err := os.Readlink(path)
		if err != nil {
			return ""
		}
		return "link:" + target
	case !info.Mode().IsRegular() || info.Size() > maxSeenFile:
		return ""
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return info.Mode().String() + ":" + hex.EncodeToString(sum[:])
}

// saveBaseline records what the next stop compares with. On failure the
// previous record, or none, remains, and either one runs the gate more often.
func saveBaseline(ctx context.Context, checkout, sessionID, agentID string, saved handoffBaseline) {
	if saved.State == "" {
		return
	}
	loc, path, err := handoffAgentFile(checkout, sessionID, agentID)
	if err == nil {
		err = layout.EnsureLocalDir(loc, filepath.Dir(path))
	}
	var data []byte
	if err == nil {
		data, err = json.Marshal(saved)
	}
	if err == nil {
		err = os.WriteFile(path+".json", data, 0o600)
	}
	if err == nil {
		pruneHandoffSaid(ctx, filepath.Dir(path))
	}
	if err != nil {
		diagnostic.FromContext(ctx).Info("handoff baseline not recorded", "cause", editRedact(err.Error()))
	}
}

// handoffSaidAge is how long a session agent's handoff record is kept.
const handoffSaidAge = 7 * 24 * time.Hour

// pruneHandoffSaid deletes the records in dir that are past their age. A
// record it cannot delete stays for a later write; losing one only repeats a
// message or runs a gate.
func pruneHandoffSaid(ctx context.Context, dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		diagnostic.FromContext(ctx).Info("handoff records not pruned", "error_type", diagnostic.ErrorType(err))
		return
	}
	for _, entry := range entries {
		info, err := entry.Info()
		if err == nil && time.Since(info.ModTime()) < handoffSaidAge {
			continue
		}
		if err == nil {
			err = os.Remove(filepath.Join(dir, entry.Name()))
		}
		// Another stop may have deleted it first.
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			diagnostic.FromContext(ctx).Info("handoff record not pruned", "error_type", diagnostic.ErrorType(err))
		}
	}
}

// startedParticipant returns the stopping agent's roster entry, or an
// empty one when it cannot be read.
func startedParticipant(ctx context.Context, ss *session.Store, sessionID, agentID string) session.Participant {
	roster, err := ss.Load(sessionID)
	if err != nil {
		diagnostic.FromContext(ctx).Info("handoff start record not read", "cause", editRedact(err.Error()))
		return session.Participant{}
	}
	if p := roster.FindParticipant(agentID); p != nil {
		return *p
	}
	return session.Participant{}
}

// handoffChanges is what differs between a subagent's start and its stop.
type handoffChanges struct {
	// ReadOnly means the agent provably changed nothing.
	ReadOnly bool
	// Trees maps each changed worktree to its changed paths.
	Trees map[string][]string
	// Now is the state this stop saw, or "" when it could not be recorded.
	Now string
	// Owed stands in for a missing start record when the stop is blocked:
	// it is Now with the session checkout still to be answered for.
	Owed string
	// Unavailable is why the comparison with the start could not be made.
	Unavailable string
	// Unheld names the branches whose new commits no worktree holds.
	Unheld []string
	// Deleted holds the changed paths that are gone, as absolute paths.
	Deleted map[string]bool
	// Wrote digests each path the agent's own audited calls wrote.
	Wrote map[string]string
}

// stopChanges compares the repository with the agent's start record. A path
// changed when its uncommitted state differs or a commit brought it. A path
// another agent wrote with Write or Edit meanwhile is left to that agent when
// covered says that agent's gate has the path's present content, unless this
// agent wrote it too or a commit no worktree holds changed it. The
// stop is read-only when nothing else changed, no audited Write/Edit call is
// its own or unattributed since it joined, and the handoff policy is the
// same. When the comparison cannot be made, Unavailable says why and the gate
// runs; the state seen now is still returned, so a later stop can compare
// with it.
// After an earlier stop, resumed limits the agent's audited calls to those
// made since that stop.
func stopChanges(ctx context.Context, checkout, agent, sessionID string, start session.Participant, resumed bool, covered func(agentID, path string) bool) handoffChanges {
	var changes handoffChanges
	logger := diagnostic.FromContext(ctx)
	unavailable := func(reason string, err error) handoffChanges {
		changes.Unavailable = reason
		if err != nil {
			changes.Unavailable += ": " + err.Error()
		}
		logger.Info("handoff read-only check unavailable", "reason", reason, "cause", editRedact(changes.Unavailable))
		return changes
	}
	now, err := recordHandoffState(checkout, agent)
	if err != nil {
		return unavailable("cannot record the repository", err)
	}
	if now == nil {
		return changes
	}
	var before handoffRecord
	err = nil
	if start.CheckoutState != "" {
		err = json.Unmarshal([]byte(start.CheckoutState), &before)
	}
	unusable := start.CheckoutState == "" || err != nil
	// A worktree that cannot be read now keeps what was last seen of it.
	for root := range now.Failed {
		if old, ok := before.Trees[root]; ok && !unusable {
			now.Trees[root] = old
		}
	}
	data, merr := json.Marshal(now)
	if merr != nil {
		return unavailable("cannot record the repository", merr)
	}
	changes.Now = string(data)
	if unusable {
		owed := *now
		owed.Owed = true
		if data, merr := json.Marshal(owed); merr == nil {
			changes.Owed = string(data)
		}
		if err != nil {
			return unavailable("damaged start record", err)
		}
		return unavailable("no start record", nil)
	}
	failed := maps.Clone(before.Failed)
	if failed == nil {
		failed = map[string]string{}
	}
	maps.Copy(failed, now.Failed)
	if len(failed) != 0 {
		root := slices.Min(slices.Collect(maps.Keys(failed)))
		changes.Unavailable = fmt.Sprintf("cannot read %d worktree(s), first %s: %s", len(failed), root, failed[root])
		logger.Info("handoff read-only check unavailable", "reason", "worktree", "cause", editRedact(changes.Unavailable))
	}
	var unheld []string
	if changes.Trees, err = changedPaths(before, *now); err == nil {
		changes.Unheld, unheld, err = unheldCommits(checkout, before, *now)
	}
	if err != nil {
		return unavailable("cannot compare the repository", err)
	}
	joined, err := time.Parse(time.RFC3339Nano, start.Joined)
	if err != nil {
		return unavailable("unreadable join time", err)
	}
	entries, err := sessionAuditEntries(checkout, sessionID)
	if err != nil {
		return unavailable("cannot read the audit log", err)
	}
	wrote := false
	own := map[string]bool{}
	peers := map[string][]string{}
	undated := map[string]bool{}
	for _, entry := range entries {
		if !mutatingTools[entry.Tool] {
			continue
		}
		ts, err := time.Parse(time.RFC3339Nano, entry.Ts)
		mine := entry.AgentID == start.AgentID
		switch {
		case mine && (!resumed || err != nil || !ts.Before(joined)):
			wrote = true
			if path := auditedPath(checkout, entry); path != "" {
				own[path] = true
			}
		case mine:
		case entry.AgentID == "":
			wrote = wrote || err != nil || !ts.Before(joined)
		case err != nil:
			undated[auditedPath(checkout, entry)] = true
		// Roster times have one-second precision, so a call in the second
		// this agent started counts as before it.
		case ts.Truncate(time.Second).After(joined):
			if path := auditedPath(checkout, entry); path != "" {
				peers[path] = append(peers[path], entry.AgentID)
			}
		}
	}
	changes.Wrote = map[string]string{}
	for path := range own {
		changes.Wrote[path] = contentDigest(path)
	}
	left := func(path string) bool {
		return !own[path] && !undated[path] &&
			slices.ContainsFunc(peers[path], func(id string) bool { return covered(id, path) })
	}
	for root, paths := range changes.Trees {
		paths = slices.DeleteFunc(paths, func(path string) bool { return left(filepath.Join(root, path)) })
		if len(paths) == 0 {
			delete(changes.Trees, root)
			continue
		}
		changes.Trees[root] = paths
	}
	// These are relative to commits, not to files in the session checkout,
	// so no agent's Write or Edit stands for them.
	if len(unheld) != 0 {
		paths := append(changes.Trees[checkout], unheld...)
		slices.Sort(paths)
		changes.Trees[checkout] = slices.Compact(paths)
	}
	changes.Deleted = map[string]bool{}
	for root, paths := range changes.Trees {
		for _, path := range paths {
			path = filepath.Join(root, path)
			if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
				changes.Deleted[path] = true
			}
		}
	}
	// A blocked stop that had no start record still owes the gate a run, and
	// the record kept for it may show no change since. Listing the checkout,
	// with no paths, keeps this stop from counting as read-only.
	if _, listed := changes.Trees[checkout]; before.Owed && !listed {
		changes.Trees[checkout] = nil
	}
	changes.ReadOnly = !wrote && changes.Unavailable == "" && len(changes.Trees) == 0 && now.Policy == before.Policy
	return changes
}

// peerCovers reports whether another agent's own gate has path as it is now.
// That agent must run the same handoff policy as this one, and either still be
// running or have recorded this content at its last delivered stop. A policy
// that cannot be told covers no path.
func peerCovers(ctx context.Context, ss *session.Store, checkout, sessionID, agent string) func(string, string) bool {
	logger := diagnostic.FromContext(ctx)
	policies := map[string]string{}
	// policyOf is "" when the agent has no checks here or they cannot be read.
	policyOf := func(agent string) string {
		if policy, ok := policies[agent]; ok {
			return policy
		}
		bounded, cancel := context.WithTimeout(ctx, handoffStateLimit)
		defer cancel()
		policy := ""
		checks, _, err := configuredStageChecks(checkout, agent, "handoff")
		if err == nil && len(checks) != 0 {
			policy, err = policyHash(bounded, checkout, checks)
		}
		if err != nil {
			logger.Info("handoff peer policy not read", "cause", editRedact(err.Error()))
		}
		policies[agent] = policy
		return policy
	}
	return func(peer, path string) bool {
		mine := policyOf(agent)
		if mine == "" {
			return false
		}
		roster, err := ss.Load(sessionID)
		if err != nil {
			logger.Info("handoff roster not read", "cause", editRedact(err.Error()))
		} else if p := roster.FindParticipant(peer); p != nil {
			return policyOf(p.AgentType) == mine
		}
		saved := readBaseline(ctx, checkout, sessionID, peer)
		if seen := saved.Seen[path]; seen == "" || seen != contentDigest(path) {
			return false
		}
		var record handoffRecord
		if err := json.Unmarshal([]byte(saved.State), &record); err != nil {
			logger.Info("handoff peer record not read", "cause", editRedact(err.Error()))
			return false
		}
		return record.Policy == mine
	}
}

// auditedPath is the physical path an audited call wrote, or "" when the
// entry does not say.
func auditedPath(checkout string, entry auditEntry) string {
	file, _ := entry.ToolInput["file_path"].(string)
	if file == "" || file == redactedPath {
		return ""
	}
	file, err := mission.ExpandPath(file, checkout)
	if err != nil {
		return ""
	}
	_, physical, err := postEditRoot(checkout, file)
	if err != nil {
		return ""
	}
	return physical
}

// changedPaths lists, for each worktree now present, the paths whose
// uncommitted state differs from before and those its commits changed. A
// worktree that appears or vanishes clean, at a commit already on a branch,
// holds no change.
func changedPaths(before, now handoffRecord) (map[string][]string, error) {
	known := knownCommits(before)
	trees := map[string][]string{}
	for root, seen := range now.Trees {
		old, had := before.Trees[root]
		var paths []string
		for path, digest := range seen.Dirty {
			if old.Dirty[path] != digest {
				paths = append(paths, path)
			}
		}
		for path := range old.Dirty {
			if _, dirty := seen.Dirty[path]; !dirty {
				paths = append(paths, path)
			}
		}
		if had && old.Head != seen.Head && old.Head != "" && seen.Head != "" {
			out, err := gitenv.Output(root, "git", "diff", "--name-only", "-z", "--no-renames", old.Head, seen.Head)
			if err != nil {
				return nil, fmt.Errorf("worktree %s: git diff %s %s: %w", root, old.Head, seen.Head, err)
			}
			paths = append(paths, nulFields(out)...)
		}
		if seen.Head != "" && !known[seen.Head] {
			committed, err := newCommitPaths(root, []string{seen.Head}, slices.Collect(maps.Keys(known)))
			if err != nil {
				return nil, fmt.Errorf("worktree %s: %w", root, err)
			}
			paths = append(paths, committed...)
		}
		if len(paths) != 0 {
			slices.Sort(paths)
			trees[root] = slices.Compact(paths)
		}
	}
	return trees, nil
}

// knownCommits is every commit a record names.
func knownCommits(record handoffRecord) map[string]bool {
	known := map[string]bool{}
	for _, oid := range record.Refs {
		known[oid] = true
	}
	for _, seen := range record.Trees {
		if seen.Head != "" {
			known[seen.Head] = true
		}
	}
	return known
}

// unheldCommits reports the branches and stash that gained commits no worktree holds,
// such as those made before switching back or removing a worktree, and the
// paths the commits changed.
func unheldCommits(checkout string, before, now handoffRecord) (branches, paths []string, err error) {
	known := knownCommits(before)
	others := slices.Collect(maps.Keys(known))
	for _, seen := range now.Trees {
		if seen.Head != "" {
			others = append(others, seen.Head)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(now.Refs)) {
		if known[now.Refs[name]] {
			continue
		}
		committed, err := newCommitPaths(checkout, []string{now.Refs[name]}, others)
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", name, err)
		}
		if len(committed) != 0 {
			branches = append(branches, strings.TrimPrefix(name, "refs/heads/"))
			paths = append(paths, committed...)
		}
	}
	return branches, paths, nil
}

// newCommitPaths lists the paths changed by commits reachable from tips and
// from none of known.
func newCommitPaths(root string, tips, known []string) ([]string, error) {
	args := []string{"log", "--format=", "--name-only", "-z", "--no-renames", "--diff-merges=first-parent", "--ignore-missing"}
	args = append(append(append(args, tips...), "--not"), known...)
	out, err := gitenv.Output(root, "git", args...)
	if err != nil {
		return nil, fmt.Errorf("git log: %w", err)
	}
	return nulFields(out), nil
}

// nulFields splits git's NUL-terminated output, dropping the newlines it puts
// between commits.
func nulFields(out []byte) []string {
	var fields []string
	for _, field := range strings.Split(string(out), "\x00") {
		if field = strings.TrimLeft(field, "\n"); field != "" {
			fields = append(fields, field)
		}
	}
	return fields
}

// addChangedTrees adds each worktree's changed paths to files, and drops an
// unchanged session checkout that is listed only by default.
func addChangedTrees(files map[string][]string, checkout string, trees map[string][]string) {
	if len(trees) == 0 {
		return
	}
	if _, changed := trees[checkout]; !changed && len(files[checkout]) == 0 {
		delete(files, checkout)
	}
	for root, paths := range trees {
		paths = append(files[root], paths...)
		slices.Sort(paths)
		files[root] = slices.Compact(paths)
	}
}

func sessionAuditEntries(checkout, sessionID string) ([]auditEntry, error) {
	store, err := resolve.StoreOf(checkout)
	if err != nil {
		return nil, err
	}
	cfg, err := resolve.ConfigOf(store)
	if err != nil {
		return nil, err
	}
	policy, err := (resolve.Located{Store: store, Checkout: checkout, Config: cfg}).Layout()
	if err != nil {
		return nil, err
	}
	return readSessionAuditWithPolicy(policy, sessionID)
}

// checkoutState hashes HEAD, the index entries that differ from HEAD and
// the content of every changed, untracked or status-hidden, non-ignored
// worktree path.
// Ethos's own machine-local session and audit files are excluded: hooks
// write them on every tool call, read-only ones included.
func checkoutState(checkout string) (string, error) {
	return checkoutStateBudgeted(checkout, nil)
}

type gateHashBudget struct {
	ctx       context.Context
	dst       io.Writer
	remaining int64
	// exclude adds pathspecs to the fingerprint's own exclusions.
	exclude []string
	// paths, when not nil, receives a digest of each path status reports.
	paths map[string]string
}

func (b *gateHashBudget) Write(p []byte) (int, error) {
	if err := b.ctx.Err(); err != nil {
		return 0, err
	}
	if int64(len(p)) > b.remaining {
		b.remaining = -1
		return 0, errors.New("handoff fingerprint exceeds byte budget")
	}
	n, err := b.dst.Write(p)
	b.remaining -= int64(n)
	return n, err
}

func checkoutStateWithBudget(ctx context.Context, checkout string) (string, error) {
	return checkoutStateBudgeted(checkout, &gateHashBudget{ctx: ctx, remaining: gateBytes})
}

func fingerprintGit(checkout string, budget *gateHashBudget, args ...string) ([]byte, error) {
	if budget == nil {
		return gitenv.Output(checkout, "git", args...)
	}
	deadline, ok := budget.ctx.Deadline()
	if !ok || budget.ctx.Err() != nil || !time.Now().Before(deadline) {
		return nil, context.DeadlineExceeded
	}
	var out bytes.Buffer
	bounded := &gateHashBudget{ctx: budget.ctx, dst: &out, remaining: min(budget.remaining, 8<<20)}
	_, err := gitenv.Run(gitenv.Spec{Git: "git", Dir: checkout, Args: args, Env: gitenv.Parsed(), Stdout: bounded, Limit: time.Until(deadline)})
	budget.remaining -= int64(out.Len())
	if bounded.remaining < 0 {
		return nil, errors.New("git fingerprint output exceeds byte budget")
	}
	return out.Bytes(), err
}

func checkoutStateBudgeted(checkout string, budget *gateHashBudget) (string, error) {
	specs := []string{"--", ":(top)", ":(top,exclude).punt-labs/local", ":(top,exclude).punt-labs/ethos/sessions"}
	if budget != nil {
		specs = append(specs, budget.exclude...)
	}
	out, err := fingerprintGit(checkout, budget, append([]string{"--no-optional-locks", "status", "--porcelain=v2", "-z", "--branch", "--no-ahead-behind", "--untracked-files=all", "--ignore-submodules=none"}, specs...)...)
	if err != nil {
		return "", fmt.Errorf("git status: %w", err)
	}
	h := sha256.New()
	var writer io.Writer = h
	if budget != nil {
		old := budget.dst
		budget.dst = h
		defer func() { budget.dst = old }()
		writer = budget
	}
	// A nested repository is fingerprinted as one path of this one.
	var paths map[string]string
	if budget != nil {
		paths, budget.paths = budget.paths, nil
		defer func() { budget.paths = paths }()
	}
	fmt.Fprintf(writer, "%s\x00", checkout)
	records := strings.Split(string(out), "\x00")
	for i := 0; i < len(records); i++ {
		record := records[i]
		if record == "" || strings.HasPrefix(record, "# ") && !strings.HasPrefix(record, "# branch.oid ") {
			continue
		}
		fmt.Fprintf(writer, "%s\x00", record)
		var path string
		switch record[0] {
		case '#':
			continue
		case '1':
			path = statusPath(record, 9)
		case '2':
			path = statusPath(record, 10)
			i++ // the original path of a rename or copy follows
			if i == len(records) || records[i] == "" {
				return "", fmt.Errorf("git status: rename without source %q", record)
			}
			fmt.Fprintf(writer, "%s\x00", records[i])
			if paths != nil {
				paths[records[i]] = "renamed"
			}
		case 'u':
			path = statusPath(record, 11)
		case '?':
			path = statusPath(record, 2)
		default:
			return "", fmt.Errorf("git status: unexpected record %q", record)
		}
		if path == "" {
			return "", fmt.Errorf("git status: malformed record %q", record)
		}
		if err := hashListed(writer, paths, record, checkout, path, budget); err != nil {
			return "", err
		}
	}
	if err := hashHiddenPaths(writer, checkout, budget, paths); err != nil {
		return "", err
	}
	if budget != nil && (budget.remaining < 0 || budget.ctx.Err() != nil) {
		return "", errors.New("handoff fingerprint exceeded its budget")
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil)), nil
}

// hashHiddenPaths hashes tracked files marked assume-unchanged or
// skip-worktree, whose edits git status does not report.
func hashHiddenPaths(h io.Writer, checkout string, budget *gateHashBudget, paths map[string]string) error {
	out, err := fingerprintGit(checkout, budget, "--no-optional-locks", "ls-files", "-v", "-z",
		"--", ":(top)", ":(top,exclude).punt-labs/local", ":(top,exclude).punt-labs/ethos/sessions")
	if err != nil {
		return fmt.Errorf("git ls-files: %w", err)
	}
	for _, record := range strings.Split(string(out), "\x00") {
		if len(record) < 3 {
			continue
		}
		tag := record[0]
		if tag != 'S' && (tag < 'a' || tag > 'z') {
			continue
		}
		path := record[2:]
		listed := fmt.Sprintf("hidden %c %s", tag, path)
		fmt.Fprintf(h, "%s\x00", listed)
		if err := hashListed(h, paths, listed, checkout, path, budget); err != nil {
			return err
		}
	}
	return nil
}

// hashListed hashes the content of a path git listed into h and, when paths
// is not nil, records the path's own digest of listing and content.
func hashListed(h io.Writer, paths map[string]string, listing, checkout, path string, budget *gateHashBudget) error {
	full := filepath.Join(checkout, filepath.FromSlash(path))
	if paths == nil {
		return hashWorktreePath(h, full, budget)
	}
	one := sha256.New()
	fmt.Fprintf(one, "%s\x00", listing)
	if err := hashWorktreePath(io.MultiWriter(h, one), full, budget); err != nil {
		return err
	}
	paths[path] = hex.EncodeToString(one.Sum(nil))
	return nil
}

func statusPath(record string, fields int) string {
	parts := strings.SplitN(record, " ", fields)
	if len(parts) != fields {
		return ""
	}
	return parts[fields-1]
}

func hashWorktreePath(h io.Writer, path string, budget *gateHashBudget) error {
	if budget != nil && budget.ctx.Err() != nil {
		return budget.ctx.Err()
	}
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		_, err = io.WriteString(h, "absent\x00")
		return err
	}
	if err != nil {
		return err
	}
	switch {
	case info.Mode()&fs.ModeSymlink != 0:
		target, err := os.Readlink(path)
		if err != nil {
			return err
		}
		fmt.Fprintf(h, "link %s\x00", target)
		return nil
	case info.Mode().IsRegular():
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		fmt.Fprintf(h, "file %o %d\x00", info.Mode().Perm(), info.Size())
		_, err = io.Copy(h, f)
		return errors.Join(err, f.Close())
	case info.IsDir():
		// A nested repository or submodule: its own state covers edits
		// that leave the parent's status record unchanged.
		if _, err := os.Lstat(filepath.Join(path, ".git")); err != nil {
			fmt.Fprintf(h, "dir\x00")
			return nil
		}
		state, err := checkoutStateBudgeted(path, budget)
		if err != nil {
			return err
		}
		fmt.Fprintf(h, "repo %s\x00", state)
		return nil
	default:
		fmt.Fprintf(h, "other %s\x00", info.Mode().Type())
		return nil
	}
}
