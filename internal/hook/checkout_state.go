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

	"github.com/punt-labs/ethos/v4/internal/diagnostic"
	"github.com/punt-labs/ethos/v4/internal/gitenv"
	"github.com/punt-labs/ethos/v4/internal/layout"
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
	// Refs hashes the branches, which outlive a removed worktree.
	Refs  string                  `json:"refs"`
	Trees map[string]worktreeSeen `json:"trees"`
	// Failed says why a worktree could not be fingerprinted.
	Failed map[string]string `json:"failed,omitempty"`
}

// worktreeSeen is one worktree's content fingerprint and commit.
type worktreeSeen struct {
	State string `json:"state"`
	Head  string `json:"head,omitempty"`
}

// ownRecords are what ethos writes while a read-only agent reports: they are
// not that agent's changes.
var ownRecords = []string{":(top,exclude).punt-labs/ethos/missions", ":(top,exclude).punt-labs/ethos/missions.jsonl"}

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
	var inputs []string
	for _, check := range checks {
		if check.InvalidSnapshotSidecar {
			return nil, errors.New("cannot fingerprint a rejected snapshot sidecar")
		}
		if check.Snapshot != nil {
			inputs = append(inputs, check.Snapshot.Inputs...)
		}
	}
	policy, err := json.Marshal(checks)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), handoffStateLimit)
	defer cancel()
	if len(inputs) != 0 {
		proof, err := digestGateInputs(ctx, checkout, "", inputs)
		if err != nil {
			return nil, err
		}
		policy = append(append(policy, 0), proof...)
	}
	sum := sha256.Sum256(policy)
	record := &handoffRecord{Policy: hex.EncodeToString(sum[:]), Trees: map[string]worktreeSeen{}}
	budget := func() *gateHashBudget {
		return &gateHashBudget{ctx: ctx, remaining: gateBytes, exclude: ownRecords}
	}
	refs, err := fingerprintGit(checkout, budget(), "for-each-ref", "--format=%(refname) %(objectname)", "refs/heads")
	if err != nil {
		return nil, fmt.Errorf("git for-each-ref: %w", err)
	}
	refSum := sha256.Sum256(refs)
	record.Refs = hex.EncodeToString(refSum[:])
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
				head = value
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
		state, err := checkoutStateBudgeted(root, budget())
		if err != nil {
			if record.Failed == nil {
				record.Failed = map[string]string{}
			}
			record.Failed[root] = err.Error()
			continue
		}
		record.Trees[root] = worktreeSeen{State: state, Head: head}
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
}

// priorBaseline returns the record an earlier stop left, or a participant
// with no state, which runs the gate.
func priorBaseline(ctx context.Context, checkout, sessionID, agentID string) session.Participant {
	p := session.Participant{AgentID: agentID}
	_, path, err := handoffAgentFile(checkout, sessionID, agentID)
	var data []byte
	if err == nil {
		data, err = os.ReadFile(path + ".json")
	}
	var saved handoffBaseline
	if err == nil {
		err = json.Unmarshal(data, &saved)
	}
	switch {
	case err == nil:
		p.CheckoutState, p.Joined = saved.State, saved.Joined
	case !errors.Is(err, fs.ErrNotExist):
		diagnostic.FromContext(ctx).Info("handoff baseline not read", "cause", editRedact(err.Error()))
	}
	return p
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
		diagnostic.FromContext(ctx).Info("handoff baseline not recorded", "error_type", diagnostic.ErrorType(err))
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
	// Trees maps each changed worktree to the commit its work started from.
	Trees map[string]string
	// Now is the state this stop saw, or "" when it could not be recorded.
	Now string
	// Owed stands in for a missing start record when the stop is blocked:
	// it is Now with the session checkout still unseen.
	Owed string
	// Unavailable is why the comparison with the start could not be made.
	Unavailable string
}

// stopChanges compares the repository with the agent's start record. The
// stop is read-only when no audited Write/Edit call is its own or
// unattributed since it joined, and no worktree, branch or handoff policy
// changed. Bash edits change a worktree's fingerprint. Changes made by others
// meanwhile are reported too. When the comparison cannot be made, Unavailable
// says why and the gate runs; the state seen now is still returned, so a
// later stop can compare with it.
// After an earlier stop, resumed limits the agent's audited calls to those
// made since that stop.
func stopChanges(ctx context.Context, checkout, agent, sessionID string, start session.Participant, resumed bool) handoffChanges {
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
		owed.Trees = maps.Clone(now.Trees)
		owed.Trees[checkout] = worktreeSeen{Head: now.Trees[checkout].Head}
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
	changes.Trees = map[string]string{}
	for root, seen := range now.Trees {
		old, known := before.Trees[root]
		if known && old.State == seen.State {
			continue
		}
		if !known {
			// A new worktree's work is measured from where the session started.
			old = before.Trees[checkout]
		}
		changes.Trees[root] = old.Head
	}
	joined, err := time.Parse(time.RFC3339Nano, start.Joined)
	if err != nil {
		return unavailable("unreadable join time", err)
	}
	entries, err := sessionAuditEntries(checkout, sessionID)
	if err != nil {
		return unavailable("cannot read the audit log", err)
	}
	for _, entry := range entries {
		if !mutatingTools[entry.Tool] {
			continue
		}
		if entry.AgentID == start.AgentID && !resumed {
			return changes
		}
		if entry.AgentID != "" && entry.AgentID != start.AgentID {
			continue
		}
		ts, err := time.Parse(time.RFC3339Nano, entry.Ts)
		if err != nil || !ts.Before(joined) {
			return changes
		}
	}
	changes.ReadOnly = changes.Unavailable == "" && len(changes.Trees) == 0 && len(now.Trees) == len(before.Trees) &&
		now.Policy == before.Policy && now.Refs == before.Refs
	return changes
}

// addChangedTrees adds to files each worktree that changed, with its dirty
// and newly committed paths, and drops an unchanged session checkout that is
// listed only by default. The main checkout's dirty files are often others'
// work, so only its commits are added.
func addChangedTrees(files map[string][]string, checkout string, trees map[string]string) error {
	if len(trees) == 0 {
		return nil
	}
	store, err := resolve.StoreOf(checkout)
	if err != nil {
		return err
	}
	if _, changed := trees[checkout]; !changed && len(files[checkout]) == 0 {
		delete(files, checkout)
	}
	for root, base := range trees {
		paths := files[root]
		if root != store {
			dirty, err := stageFiles(root, "handoff")
			if err != nil {
				return fmt.Errorf("worktree %s: %w", root, err)
			}
			paths = append(paths, dirty...)
		}
		if base != "" {
			committed, err := committedPaths(root, base, "HEAD")
			if err != nil {
				return fmt.Errorf("worktree %s: %w", root, err)
			}
			paths = append(paths, committed...)
		}
		slices.Sort(paths)
		files[root] = slices.Compact(paths)
	}
	return nil
}

// committedPaths lists what tip's history changed since it left base. With
// no common commit, such as an orphan branch or an all-zero base, it lists
// everything tip holds; an unborn tip holds nothing.
func committedPaths(root, base, tip string) ([]string, error) {
	if _, err := gitenv.Output(root, "git", "rev-parse", "--verify", "-q", tip+"^{commit}"); err != nil {
		return nil, nil
	}
	from, err := gitenv.Output(root, "git", "merge-base", base, tip)
	if err != nil {
		from, err = gitenv.Output(root, "git", "hash-object", "-t", "tree", "--stdin")
		if err != nil {
			return nil, fmt.Errorf("git hash-object: %w", err)
		}
	}
	since := strings.TrimSpace(string(from))
	out, err := gitenv.Output(root, "git", "diff", "--name-only", "-z", "--diff-filter=ACMR", since, tip)
	if err != nil {
		return nil, fmt.Errorf("git diff %s %s: %w", since, tip, err)
	}
	return nulFields(out), nil
}

// nulFields splits git's NUL-terminated output.
func nulFields(out []byte) []string {
	return strings.FieldsFunc(string(out), func(r rune) bool { return r == 0 })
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
		if err := hashWorktreePath(writer, filepath.Join(checkout, filepath.FromSlash(path)), budget); err != nil {
			return "", err
		}
	}
	if err := hashHiddenPaths(writer, checkout, budget); err != nil {
		return "", err
	}
	if budget != nil && (budget.remaining < 0 || budget.ctx.Err() != nil) {
		return "", errors.New("handoff fingerprint exceeded its budget")
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil)), nil
}

// hashHiddenPaths hashes tracked files marked assume-unchanged or
// skip-worktree, whose edits git status does not report.
func hashHiddenPaths(h io.Writer, checkout string, budget *gateHashBudget) error {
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
		fmt.Fprintf(h, "hidden %c %s\x00", tag, path)
		if err := hashWorktreePath(h, filepath.Join(checkout, filepath.FromSlash(path)), budget); err != nil {
			return err
		}
	}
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
