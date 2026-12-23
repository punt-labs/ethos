package mission

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/punt-labs/ethos/v4/internal/layout"
	"gopkg.in/yaml.v3"
)

// Tier values for a Delegation. DES-054 v5: tier-A is ungoverned
// (bare Agent spawn, audit only); tier-B is contract-governed.
const (
	TierA = "A"
	TierB = "B"
)

// Delegation verdict values. Tier A delegations close only with the
// "aborted" verdict (or stay "open" forever — they have no evaluator);
// Tier B delegations close with one of pass/fail/error/aborted.
//
// Distinct from Result.Verdict (in result.go): a Result is the
// worker's structured handoff for a mission round and reuses
// VerdictPass/VerdictFail/VerdictEscalate. A Delegation is a single
// Agent spawn and uses its own enum because Tier A delegations have
// no evaluator and therefore no pass/fail path. The DelegationVerdict
// prefix keeps the two enums distinct at every call site.
const (
	DelegationVerdictOpen    = "open"
	DelegationVerdictPass    = "pass"
	DelegationVerdictFail    = "fail"
	DelegationVerdictError   = "error"
	DelegationVerdictAborted = "aborted"
)

// BoundVia records how a Tier B delegation came to be attributed to
// its mission — a fact Tier alone cannot recover, since explicit
// MISSION_ID env, parent-delegation inheritance, and active-mission
// sidecar consumption (DES-076) all produce Tier: B. It is a closed
// set, set by dispatchTierB (internal/hook/pretooluse_dispatch.go) at
// the call site that already knows which of the three admission paths
// produced the spawn.
//
// The empty string is the zero value for every delegation written
// before this field existed (2026-09-08) and for any future Tier B
// write path that forgets to set it. DisclaimDelegationRecord treats
// "" identically to every other non-eligible value — NEVER as evidence
// a delegation may be disclaimed. That is the safe direction: an
// un-disclaimable delegation still blocks Abandon, at worst costing an
// operator an unnecessary `mission close`; the reverse (unknown
// treated as disclaimable) would let an ordinary pre-existing
// delegation retire itself with no operator attestation at all.
const (
	BoundViaMissionIDEnv    = "mission_id_env"
	BoundViaInherited       = "inherited"
	BoundViaSidecarClaim    = "active_mission_sidecar_claim"
	BoundViaSidecarDispatch = "active_mission_sidecar_dispatch"
)

// MaxDelegationDepthDefault is the depth ceiling applied when
// `.punt-labs/ethos.yaml` does not set `max_delegation_depth`.
// DES-054 v5: every Agent spawn walks the parent_delegation chain
// and refuses when adding one more level would exceed this limit.
// 16 leaves room for orchestrator → worker → reviewer → fixer →
// follow-up chains without running into a runaway recursive spawn
// pattern.
const MaxDelegationDepthDefault = 16

// DelegationTemplate is the per-spawn entry on a Tier B contract.
// When a parent delegation's contract carries a DelegationTemplate
// whose SpawnPattern matches the agent_type of a new Agent call,
// the new spawn inherits the parent contract (Tier B by inheritance)
// per DES-054 v5 §"PreToolUse-on-Agent" dispatch rule (a).
//
// SpawnPattern is a regular expression anchored at both ends.
// Empty pattern never matches. Patterns are user-authored.
// Admission-time validation (Contract.Validate compiling the regex
// up front) is a phase 3 deliverable; today MatchSpawnPattern
// compiles at match time and a malformed pattern surfaces as a
// stderr warning + no-match. An unparseable regex therefore falls
// through to MISSION_ID-explicit dispatch or Tier A rather than
// silently matching every spawn.
type DelegationTemplate struct {
	Role             string   `yaml:"role" json:"role" redact:"path"`
	SpawnPattern     string   `yaml:"spawn_pattern" json:"spawn_pattern" redact:"path"`
	InheritsContract bool     `yaml:"inherits_contract,omitempty" json:"inherits_contract,omitempty"`
	ExtractInto      []string `yaml:"extract_into,omitempty" json:"extract_into,omitempty" redact:"path"`
}

// Delegation is the on-disk record for one Agent spawn. Tier B
// delegations live at
// `<repo>/.punt-labs/ethos/missions/<mission-id>/delegations/<NN>/record.yaml`;
// Tier A delegations live at
// `<repo>/.punt-labs/ethos/sessions/<YYYY-MM-DD>-<session-id>/adhoc/<NNN>/record.yaml`.
// One Delegation per spawn — the unit of operator intent. tool calls
// produced inside the spawn join the session audit log under this
// delegation_id.
//
// The record skeleton is written at PreToolUse-on-Agent time, before
// the worker process starts. Verdict and ClosedAt are set later by
// either the SubagentStop hook (Tier B success → pass), an explicit
// `ethos mission` close, or the depth/hash-gate refusal path which
// sets verdict=aborted before the worker ever runs.
type Delegation struct {
	ID               string `yaml:"id" json:"id" redact:"keep"`
	Tier             string `yaml:"tier" json:"tier" redact:"keep"`
	Mission          string `yaml:"mission,omitempty" json:"mission,omitempty" redact:"keep"`
	ContractID       string `yaml:"contract_id,omitempty" json:"contract_id,omitempty" redact:"keep"`
	ParentDelegation string `yaml:"parent_delegation,omitempty" json:"parent_delegation,omitempty" redact:"keep"`
	ParentSession    string `yaml:"parent_session,omitempty" json:"parent_session,omitempty"`
	Session          string `yaml:"session,omitempty" json:"session,omitempty"`
	AgentType        string `yaml:"agent_type" json:"agent_type"`
	SpawnPattern     string `yaml:"spawn_pattern,omitempty" json:"spawn_pattern,omitempty"`
	CreatedAt        string `yaml:"created_at" json:"created_at" redact:"keep"`
	ClosedAt         string `yaml:"closed_at,omitempty" json:"closed_at,omitempty" redact:"keep"`
	Verdict          string `yaml:"verdict" json:"verdict" redact:"keep"`
	PromptHash       string `yaml:"prompt_hash,omitempty" json:"prompt_hash,omitempty" redact:"keep"`
	Reason           string `yaml:"reason,omitempty" json:"reason,omitempty"`

	// BoundVia, DisclaimedAt, and DisclaimedReason are DES-076 round 2
	// additions — see the BoundVia doc comment above. All three are
	// omitempty and absent from every delegation record written before
	// this change; a decode of an old record leaves them at their zero
	// value, which DisclaimDelegationRecord and countBlockingDelegations
	// (store.go) both treat as "not disclaimed, not disclaimable."
	BoundVia         string `yaml:"bound_via,omitempty" json:"bound_via,omitempty" redact:"keep"`
	DisclaimedAt     string `yaml:"disclaimed_at,omitempty" json:"disclaimed_at,omitempty" redact:"keep"`
	DisclaimedReason string `yaml:"disclaimed_reason,omitempty" json:"disclaimed_reason,omitempty"`
}

// MatchSpawnPattern reports whether agentType matches pattern. The
// pattern is anchored at both ends — a pattern of "bw." matches
// only the three-character strings beginning with "bw", never a
// substring of a longer agent_type. Empty pattern never matches and
// returns (false, nil); a malformed regex returns (false, err) so
// the caller can log or surface it. Successful compile + match
// returns (matched, nil).
//
// Used by the PreToolUse-on-Agent inheritance dispatch path: the
// hook iterates Contract.Delegations and asks MatchSpawnPattern for
// each entry's SpawnPattern. The first true wins.
func MatchSpawnPattern(pattern, agentType string) (bool, error) {
	if pattern == "" {
		return false, nil
	}
	re, err := regexp.Compile("^(?:" + pattern + ")$")
	if err != nil {
		return false, fmt.Errorf("compiling spawn_pattern %q: %w", pattern, err)
	}
	return re.MatchString(agentType), nil
}

// MatchTemplate scans templates for the first entry whose
// SpawnPattern matches agentType. Returns the template plus true on
// hit, nil + false otherwise. An empty agentType, an empty pattern,
// or a malformed pattern is treated as no-match for that entry; a
// malformed pattern also surfaces a stderr warning so the operator
// sees the bad regex.
//
// The walker continues past a malformed entry rather than failing
// the whole match. Admission-time pattern validation runs in
// Contract.Validate (phase 3e), so contracts written through the
// normal mission create path cannot carry malformed patterns by
// the time the runtime walker sees them. The runtime tolerance
// here covers the edge case of a contract loaded from disk that
// predates the validation rule, plus a defense-in-depth backstop
// against on-disk corruption.
func MatchTemplate(templates []DelegationTemplate, agentType string) (*DelegationTemplate, bool) {
	if agentType == "" {
		return nil, false
	}
	for i := range templates {
		t := &templates[i]
		matched, err := MatchSpawnPattern(t.SpawnPattern, agentType)
		if err != nil {
			fmt.Fprintf(os.Stderr,
				"ethos: delegation: bad spawn_pattern %q in role %q: %v\n",
				t.SpawnPattern, t.Role, err)
			continue
		}
		if matched {
			return t, true
		}
	}
	return nil, false
}

// DelegationLockPath returns the canonical local per-delegation lock for
// repository stores. Standalone stores keep the global lock. Linked checkouts
// use the same canonical policy and therefore the same inode.
//
// The ID cannot make the path escape: filepath.Base leaves one component, and
// either the policy hashes it into a fixed lock name or ".lock" is appended, so
// ".." becomes the ordinary file "...lock" in the same directory.
func (s *Store) DelegationLockPath(delegationID string) string {
	if s.twoTreeStorage && s.policyErr == nil {
		path, err := s.policy.LockPath("delegation", filepath.Base(delegationID))
		if err == nil {
			return path
		}
	}
	return filepath.Join(s.root, "delegations", filepath.Base(delegationID)+".lock")
}

// AcquireDelegationLock uses the same canonical repository-local inode for
// writers and publication snapshots. Standalone stores keep their global lock.
func (s *Store) AcquireDelegationLock(delegationID string) (func(), error) {
	if s.policyErr != nil {
		return nil, s.policyErr
	}
	if strings.TrimSpace(delegationID) == "" {
		return nil, fmt.Errorf("delegationID is required for delegation lock")
	}
	path := s.DelegationLockPath(delegationID)
	if s.twoTreeStorage {
		if err := layout.EnsureLocalDir(s.policy, filepath.Dir(path)); err != nil {
			return nil, err
		}
	} else if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	return acquireDelegationLockPath(path)
}

// AcquireDelegationLock opens (and creates if needed) the per-
// delegation lock file at `<globalRoot>/delegations/<id>.lock` and
// acquires an exclusive lock on it (flock on Unix, LockFileEx on
// Windows — see flock_unix.go/flock_windows.go). The returned release
// closure unlocks and closes exactly once; subsequent calls are no-ops.
//
// This is the standalone/global compatibility API. Repository writers must use
// (*Store).AcquireDelegationLock, which resolves shared local storage through
// the request's canonical roots rather than through the caller's HOME.
//
// Acquisition failures surface with both the lock path and the
// underlying syscall so an operator can locate the contended file.
// On a lock error the file descriptor is closed before return — no
// leaked fd on the error path.
//
// Concurrency: blocks until the lock is available. Callers that
// must not block should run AcquireDelegationLock in a goroutine
// against their own timeout; the helper does not expose a non-
// blocking mode because every caller in DES-054 v5 wants the
// blocking semantics.
func AcquireDelegationLock(globalRoot, delegationID string) (func(), error) {
	if strings.TrimSpace(globalRoot) == "" {
		return nil, fmt.Errorf("globalRoot is required for delegation lock")
	}
	if strings.TrimSpace(delegationID) == "" {
		return nil, fmt.Errorf("delegationID is required for delegation lock")
	}
	dir := filepath.Join(globalRoot, "delegations")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("creating delegation lock directory %s: %w", dir, err)
	}
	lockPath := filepath.Join(dir, filepath.Base(delegationID)+".lock")
	return acquireDelegationLockPath(lockPath)
}

func acquireDelegationLockPath(lockPath string) (func(), error) {
	if err := rejectSymlink(lockPath); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("opening delegation lock %s: %w", lockPath, err)
	}
	if err := flock(f, lockExclusive); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("acquiring exclusive delegation lock %s: %w", lockPath, err)
	}
	released := false
	release := func() {
		if released {
			return
		}
		released = true
		_ = funlock(f)
		_ = f.Close()
	}
	return release, nil
}

// MissionLockPath returns the per-mission flock path. Same location
// as the internal lockPath but exported so the PreToolUse-on-Agent
// hook can acquire a shared (read) lock without going through any
// other Store method that would take exclusive.
func (s *Store) MissionLockPath(missionID string) string {
	return s.lockPath(missionID)
}

// DelegationSkeleton is the caller-supplied payload for
// WriteDelegationSkeleton. The fields shadow the Delegation type but
// carry only what the PreToolUse-on-Agent dispatch path knows at
// skeleton-write time: parent delegation, agent type, prompt hash,
// session ids, tier, and (optionally) a prompt body to stash next to
// record.yaml. verdict and opened_at are stamped by the writer.
//
// Yaml tags are present so the type can be round-tripped through
// fixtures and golden files; the writer marshals into the on-disk
// Delegation shape, not this struct, so the field names on disk match
// the Delegation type that LoadDelegation expects.
type DelegationSkeleton struct {
	Tier             string `yaml:"tier" json:"tier"`
	ParentDelegation string `yaml:"parent_delegation,omitempty" json:"parent_delegation,omitempty"`
	ParentSession    string `yaml:"parent_session,omitempty" json:"parent_session,omitempty"`
	Session          string `yaml:"session,omitempty" json:"session,omitempty"`
	AgentType        string `yaml:"agent_type" json:"agent_type"`
	SpawnPattern     string `yaml:"spawn_pattern,omitempty" json:"spawn_pattern,omitempty"`
	PromptHash       string `yaml:"prompt_hash,omitempty" json:"prompt_hash,omitempty"`
	Prompt           []byte `yaml:"-" json:"-"`
	// BoundVia is DES-076 round 2's provenance tag — one of the
	// BoundVia* constants above. The caller (dispatchTierB) always
	// knows which admission path produced this spawn; an empty value
	// here is only correct for a caller that predates this field.
	BoundVia string `yaml:"bound_via,omitempty" json:"bound_via,omitempty"`
}

// DelegationDir returns the on-disk per-delegation directory under a
// mission. An ID that is not one plain path component (empty, ".", "..",
// a separator or NUL) cannot name a directory, so it is replaced by
// invalidSegment: the result always stays under
// <repo>/.punt-labs/ethos/missions/<mission-id>/delegations/. The writers
// refuse such an ID with an error before they call this.
//
// The full delegation ID is the directory leaf.
// The DES-054 v5 design diagram uses <NN> for compactness, but using
// the trailing numeric segment alone collides across day boundaries:
// a mission spanning two days would produce d-2026-05-22-001 AND
// d-2026-05-23-001 (the counter resets per date namespace) which
// both share the leaf "001" → directory collision (Bugbot HIGH on
// PR #327). The full ID is unambiguous and still nests cleanly.
func DelegationDir(repoRoot, missionID, delegationID string) string {
	return RepoStatePath(
		repoRoot, "missions",
		leafSegment(missionID), "delegations",
		leafSegment(delegationID),
	)
}

// DelegationArtifactsDir is deliberately outside the Git record tree. Workers
// may write arbitrary artifacts here; Ethos never publishes them automatically.
func DelegationArtifactsDir(repoRoot, missionID, delegationID string) string {
	return filepath.Join(repoRoot, ".punt-labs", "local", "ethos", "artifacts", "missions", leafSegment(missionID), "delegations", leafSegment(delegationID))
}

func delegationPromptPath(p layout.Policy, missionID, delegationID string) string {
	return filepath.Join(p.LocalRoot(), "trace", "missions", leafSegment(missionID), "delegations", leafSegment(delegationID), "prompt.md")
}

// WriteDelegationSkeleton writes a freshly-constructed Delegation
// record to
// <repoRoot>/.punt-labs/ethos/missions/<missionID>/delegations/<delegationID>/
// record.yaml, plus an optional prompt.md sibling. The caller must
// already hold AcquireDelegationLock for the delegation ID, and
// should hold the mission shared lock from AcquireMissionLock so
// concurrent Tier B spawns do not race on the missions directory
// creation.
//
// Atomic via temp+rename in the same directory — a partial write
// leaves no record.yaml on disk. The parent directory is created
// with 0o700. opened_at is stamped at write time; the caller does
// not need to populate it.
//
// Path redaction (ethos-ersr, ethos-n4np): the mission tree is
// git-tracked and routinely pushed to a public repo, so the prompt
// body and every operator-supplied record field are rewritten through
// PathRedactor before they touch disk — the same $HOME -> ~ and
// <repoRoot> -> <repo> rules the audit lines use. Redaction happens
// here rather than at the call site so a future caller cannot write an
// unredacted prompt by forgetting a step. Resolving $HOME is a
// precondition, not a best effort: a home directory ethos cannot name
// is a home directory it cannot redact, and writing the prompt anyway
// would leak the operator's username. The error surfaces to the
// PreToolUse dispatch, which refuses the spawn — fail closed.
//
// Returns the absolute path of the written record so the caller can
// stash it for the depth/hash-gate refusal cleanup paths.
func WriteDelegationSkeleton(repoRoot, missionID, delegationID string, payload DelegationSkeleton) (string, error) {
	if strings.TrimSpace(repoRoot) == "" {
		return "", fmt.Errorf("repoRoot is required for delegation skeleton")
	}
	p, err := layout.NewRepository(repoRoot, repoRoot, layout.RecordBlame)
	if err != nil {
		return "", err
	}
	return WriteDelegationSkeletonWithPolicy(p, missionID, delegationID, payload)
}

// DelegationReservedError reports a failed skeleton write whose immutable prompt
// evidence or record may already exist. The caller must not recycle the identity.
// Reservation does not mean the delegation was admitted or its record installed.
type DelegationReservedError struct {
	Err error
}

func (e *DelegationReservedError) Error() string {
	return "delegation identity reserved: " + e.Err.Error()
}

func (e *DelegationReservedError) Unwrap() error { return e.Err }

// WriteDelegationSkeletonWithPolicy retains prompt detail at the canonical
// store and uses its local zone for all staging. The policy is the caller's
// already-validated request snapshot. A DelegationReservedError forbids identity
// reuse even when no record.yaml was installed.
func WriteDelegationSkeletonWithPolicy(p layout.Policy, missionID, delegationID string, payload DelegationSkeleton) (_ string, retErr error) {
	reserved := false
	defer func() {
		if retErr != nil && reserved {
			retErr = &DelegationReservedError{Err: retErr}
		}
	}()
	repoRoot := filepath.Dir(filepath.Dir(p.RecordRoot()))
	if p.RecordRoot() == "" {
		return "", fmt.Errorf("repoRoot is required for delegation skeleton")
	}
	if strings.TrimSpace(missionID) == "" {
		return "", fmt.Errorf("missionID is required for delegation skeleton")
	}
	if strings.TrimSpace(delegationID) == "" {
		return "", fmt.Errorf("delegationID is required for delegation skeleton")
	}
	if err := checkLeaf("mission id", missionID); err != nil {
		return "", fmt.Errorf("delegation skeleton: %w", err)
	}
	if err := checkLeaf("delegation id", delegationID); err != nil {
		return "", fmt.Errorf("delegation skeleton: %w", err)
	}
	redact, err := NewPathRedactor(repoRoot)
	if err != nil {
		return "", fmt.Errorf("delegation skeleton: %w", err)
	}
	// A prompt that is not valid UTF-8 would be stored as U+FFFD by the
	// encoder: refused, as a record is.
	if !utf8.Valid(payload.Prompt) {
		return "", fmt.Errorf("delegation skeleton: the prompt is not valid UTF-8; remove or rephrase it")
	}
	body := redact.Body(payload.Prompt)
	if len(payload.Prompt) > 0 {
		body, err = guardWrite(delegationPromptPath(p, missionID, delegationID), body)
		if err != nil {
			return "", err
		}
		// Explicit caller hashes retain their existing meaning. New hook-created
		// prompts still record expected presence when the caller has no hash.
		if payload.PromptHash == "" {
			payload.PromptHash = promptDigest(body)
		}
	}
	now := time.Now().UTC().Format(time.RFC3339)
	// Every string field is redacted except the generated IDs, hashes,
	// enums and timestamps tagged redact:"keep" on Delegation. Redacting
	// the struct rather than the marshaled YAML avoids a value that
	// reduces to exactly "~" round-tripping back as a null.
	d := Delegation{
		ID:               filepath.Base(delegationID),
		Tier:             payload.Tier,
		Mission:          filepath.Base(missionID),
		ParentDelegation: payload.ParentDelegation,
		ParentSession:    payload.ParentSession,
		Session:          payload.Session,
		AgentType:        payload.AgentType,
		SpawnPattern:     payload.SpawnPattern,
		PromptHash:       payload.PromptHash,
		CreatedAt:        now,
		Verdict:          DelegationVerdictOpen,
		BoundVia:         payload.BoundVia,
	}
	// Both files are built, and either may refuse, before anything is written.
	data, sayRecord, err := RedactedYAMLNotify(repoRoot, d)
	if err != nil {
		return "", fmt.Errorf("delegation skeleton: %w", err)
	}
	dir := DelegationDir(repoRoot, missionID, delegationID)
	if err := validateRepositoryRecordPath(repoRoot, filepath.Join(dir, "record.yaml")); err != nil {
		return "", fmt.Errorf("delegation skeleton: %w", err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", ioErr("creating delegation directory", dir, err)
	}
	// Order: prompt.md FIRST, then record.yaml. A half-built skeleton
	// (writer crash between the two writes) must have no record.yaml on
	// disk — readers branch on record.yaml's presence, so its absence
	// signals "skeleton not yet committed" and avoids a torn read.
	if len(payload.Prompt) > 0 {
		// Retention can leave only consent, or return an error after installing
		// it. Even an unreadable existing artifact cannot prove this ID unused.
		reserved = true
		if err := retainDelegationPrompt(p, filepath.Base(missionID), filepath.Base(delegationID), body); err != nil {
			return "", fmt.Errorf("writing delegation prompt: %w", err)
		}
		if !bytes.Equal(body, payload.Prompt) {
			announceRewritten("a delegation prompt.md", redactNoRename).Say()
		}
	}
	recordPath := filepath.Join(dir, "record.yaml")
	data, err = guardWrite(recordPath, data)
	if err != nil {
		return "", err
	}
	reserved = true
	if w, err := localReplace(p, recordPath, data); err != nil {
		return "", fmt.Errorf("writing delegation record: %w", err)
	} else if w.DurabilityError != nil {
		fmt.Fprintf(os.Stderr, "ethos: delegation: record installed; durability unconfirmed: %v\n", w.DurabilityError)
	}
	sayRecord.Say()
	return recordPath, nil
}

// writeAtomicFile writes data to destPath atomically via os.CreateTemp
// in dir, Chmod(0o600), Sync, Close, Rename. Sync errors propagate so
// a failed fsync surfaces — djb evaluator gate: a half-written file
// is unacceptable. The temp file is removed on every error path.
//
// pattern is the os.CreateTemp pattern (e.g. layout.TmpPattern("record",
// ".yaml"), "record-*.yaml.ethos-tmp"); the random component avoids a
// predictable name that a second writer could trample.
func writeAtomicFile(dir, pattern, destPath string, data []byte) error {
	return writeAtomicFileWithOutcome(dir, pattern, destPath, data, nil)
}

func writeAtomicFileWithOutcome(dir, pattern, destPath string, data []byte, out *MutationOutcome) error {
	return writeAtomicFileWithWarning(dir, pattern, destPath, data, out, "delegation: update installed")
}

// writeAtomicFileWithWarning lets each caller name its operation and target.
// Only post-install durability failures warn; pre-install failures remain errors.
func writeAtomicFileWithWarning(dir, pattern, destPath string, data []byte, out *MutationOutcome, installedContext string) error {
	var gErr error
	if data, gErr = guardWrite(destPath, data); gErr != nil {
		return gErr
	}
	w, err := installAtomicFile(dir, pattern, destPath, data)
	if err == nil && w.DurabilityError != nil {
		out.warn(fmt.Sprintf("%s; durability unconfirmed: %v", installedContext, w.DurabilityError))
	}
	return err
}

// restoreAtomicFile writes data to destPath atomically, as writeAtomicFile
// does, without the sink guard. It puts back bytes that were already on disk:
// a rollback is not a new tracked write, and must not be refused because the
// old bytes name a home.
func restoreAtomicFile(dir, pattern, destPath string, data []byte) error {
	w, err := installAtomicFile(dir, pattern, destPath, data)
	if err != nil {
		return err
	}
	if w.DurabilityError != nil {
		return fmt.Errorf("restoring %s: durability unconfirmed: %w", destPath, w.DurabilityError)
	}
	return nil
}

// installAtomicFile reports installation separately from durability. Forward
// mutations warn after installation; rollback must return a durability failure
// rather than claim that the old state was durably restored. It has no guard:
// forward callers guard first, whereas restore must preserve exact saved bytes.
func installAtomicFile(dir, pattern, destPath string, data []byte) (installedWrite, error) {
	// Delegation updates and their byte-preserving rollbacks share this sink.
	// Their record-shaped path identifies S without consulting mutable config.
	missionDir := filepath.Dir(filepath.Dir(filepath.Dir(dir)))
	recordRoot := filepath.Dir(missionDir)
	if filepath.Base(dir) != "." && filepath.Base(filepath.Dir(dir)) == "delegations" && filepath.Base(missionDir) == "missions" && filepath.Base(recordRoot) == "ethos" && filepath.Base(filepath.Dir(recordRoot)) == ".punt-labs" {
		root := filepath.Dir(filepath.Dir(recordRoot))
		p, err := layout.NewRepository(root, root, layout.RecordBlame)
		if err != nil {
			return installedWrite{}, err
		}
		return localReplace(p, destPath, data)
	}
	tmp, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return installedWrite{}, ioErr("creating temp file in", dir, err)
	}
	tmpPath := tmp.Name()
	if n, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return installedWrite{}, ioErr("writing", tmpPath, err)
	} else if n < len(data) {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return installedWrite{}, fmt.Errorf("short write to %s: %d of %d bytes", filepath.Base(tmpPath), n, len(data))
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return installedWrite{}, ioErr("chmod", tmpPath, err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return installedWrite{}, ioErr("syncing", tmpPath, err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return installedWrite{}, ioErr("closing", tmpPath, err)
	}
	if err := os.Rename(tmpPath, destPath); err != nil {
		_ = os.Remove(tmpPath)
		return installedWrite{}, ioErr("renaming the temp file to", destPath, err)
	}
	return installedWrite{DurabilityError: syncDir(filepath.Dir(destPath))}, nil
}

// AcquireMissionLock opens (and creates if needed) the per-mission
// lock file at <repoRoot>/.punt-labs/ethos/missions/<missionID>/.lock and
// acquires a SHARED lock on it. The returned release closure unlocks
// and closes exactly once; subsequent calls are no-ops.
//
// The shared lock complements AcquireDelegationLock (exclusive) so
// two Tier B spawns under one mission can both hold the mission lock
// concurrently while their per-delegation exclusive locks do not
// contend. A separate writer that needs the mission tree quiescent —
// for example a hypothetical mission close that wants no in-flight
// skeletons — can take an exclusive lock on the same file and will
// wait for every shared holder to release.
//
// Acquisition order when nested with other locks:
//
//	global → repo → per-mission(shared) → per-delegation(exclusive)
//
// Release reverse via defer LIFO.
//
// Acquisition failures surface with both the lock path and the
// underlying syscall so an operator can locate the contended file.
// On a lock error the file descriptor is closed before return — no
// leaked fd on the error path.
func AcquireMissionLock(repoRoot, missionID string) (func(), error) {
	return acquireMissionLock(repoRoot, missionID, lockShared, "shared")
}

// AcquireMissionLockExclusive opens the same per-mission lock file as
// AcquireMissionLock but acquires it exclusively. This is the caller
// AcquireMissionLock's own doc comment anticipated: "a separate writer
// that needs the mission tree quiescent — for example a hypothetical
// mission close that wants no in-flight skeletons — can take an
// exclusive lock on the same file and will wait for every shared
// holder to release."
//
// Store.Close uses this around closeDelegationSkeletons so a
// concurrent dispatchTierB (a shared AcquireMissionLock holder)
// finishes its WriteDelegationSkeleton call — and is caught by its
// own status re-check if the mission has just closed — before the
// sweep enumerates delegations/ (docs/design-delegation-lifecycle.md
// facet 1).
func AcquireMissionLockExclusive(repoRoot, missionID string) (func(), error) {
	return acquireMissionLock(repoRoot, missionID, lockExclusive, "exclusive")
}

// acquireMissionLock is the shared implementation behind
// AcquireMissionLock and AcquireMissionLockExclusive: same lock file,
// same directory creation, same idempotent release — only the lock
// mode differs. label names the mode in error messages so a failure
// reads "acquiring shared mission lock" or "acquiring exclusive
// mission lock" rather than an ambiguous generic message.
func acquireMissionLock(repoRoot, missionID string, mode int, label string) (func(), error) {
	if strings.TrimSpace(repoRoot) == "" {
		return nil, fmt.Errorf("repoRoot is required for mission lock")
	}
	if strings.TrimSpace(missionID) == "" {
		return nil, fmt.Errorf("missionID is required for mission lock")
	}
	p, err := layout.NewRepository(repoRoot, repoRoot, layout.RecordBlame)
	if err != nil {
		return nil, err
	}
	if err := checkLeaf("mission id", missionID); err != nil {
		return nil, fmt.Errorf("mission lock: %w", err)
	}
	lockPath, err := p.LockPath("mission-delegations", missionID)
	if err != nil {
		return nil, err
	}
	dir := filepath.Dir(lockPath)
	if err := layout.EnsureLocalDir(p, dir); err != nil {
		return nil, fmt.Errorf("creating mission lock directory %s: %w", dir, err)
	}
	if err := rejectSymlink(lockPath); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("opening mission lock %s: %w", lockPath, err)
	}
	if err := flock(f, mode); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("acquiring %s mission lock %s: %w", label, lockPath, err)
	}
	released := false
	release := func() {
		if released {
			return
		}
		released = true
		// A long-lived MCP-server process holds this lock across a
		// request; a leaked flock or fd here hangs every subsequent
		// AcquireMissionLock/AcquireMissionLockExclusive on this
		// mission until the process restarts. Log rather than swallow
		// so an operator can correlate a hang with its cause.
		if err := funlock(f); err != nil {
			fmt.Fprintf(os.Stderr, "ethos: releasing %s mission lock %s: %v\n", label, lockPath, err)
		}
		if err := f.Close(); err != nil {
			fmt.Fprintf(os.Stderr, "ethos: closing %s mission lock %s: %v\n", label, lockPath, err)
		}
	}
	return release, nil
}

// LoadDelegation reads a delegation record from disk. Returns
// (nil, fs.ErrNotExist) for a missing file so the caller can branch
// on errors.Is. Symlink rejection guards against the same local-
// attacker vector that rejectSymlink covers for contract files.
func LoadDelegation(recordPath string) (*Delegation, error) {
	if strings.TrimSpace(recordPath) == "" {
		return nil, fmt.Errorf("recordPath is required")
	}
	validatedPath, err := validateRepositoryDelegationPath(recordPath)
	if err != nil {
		return nil, err
	}
	recordPath = validatedPath
	if err := rejectSymlink(recordPath); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(recordPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fs.ErrNotExist
		}
		return nil, fmt.Errorf("reading delegation record %s: %w", recordPath, err)
	}
	var d Delegation
	if err := yaml.Unmarshal(data, &d); err != nil {
		return nil, fmt.Errorf("decoding delegation record %s: %w", recordPath, err)
	}
	return &d, nil
}

// CloseDelegation rewrites a delegation record with the given
// verdict and closed_at=<now>. Used by:
//
//   - PreToolUse-on-Agent's max_delegation_depth refusal path (verdict=aborted).
//   - SubagentStart's hash-gate refusal cleanup (verdict=aborted).
//   - SubagentStop's normal-close path (verdict=pass for Tier B success).
//
// The caller must hold AcquireDelegationLock for d.ID. Idempotent
// against itself: a second close on an already-closed delegation
// overwrites the verdict and ClosedAt — the caller is responsible
// for not re-closing legitimately-pass'd records (the refusal paths
// only fire on records that were just written and never advanced).
//
// Atomic via os.CreateTemp + Chmod(0o600) + Sync + Close + Rename in
// the record's own directory. A predictable temp name is avoided
// so a second writer cannot trample the first. djb evaluator gate:
// a half-written close is unacceptable — the on-disk record either
// keeps its prior contents or carries the new verdict in full.
func CloseDelegation(recordPath, verdict, reason string) error {
	switch verdict {
	case DelegationVerdictPass,
		DelegationVerdictFail,
		DelegationVerdictError,
		DelegationVerdictAborted:
	default:
		return fmt.Errorf(
			"close delegation: invalid verdict %q (must be one of pass|fail|error|aborted)",
			verdict,
		)
	}
	d, err := LoadDelegation(recordPath)
	if err != nil {
		return fmt.Errorf("close delegation: loading record: %w", err)
	}
	d.Verdict = verdict
	d.ClosedAt = time.Now().UTC().Format(time.RFC3339)
	if reason != "" {
		d.Reason = reason
	}
	data, say, err := RedactedYAMLNotify(repoRootOfRecord(recordPath), *d)
	if err != nil {
		return fmt.Errorf("close delegation: %w", err)
	}
	if err := writeAtomicFile(filepath.Dir(recordPath), layout.TmpPattern("record", ".yaml"), recordPath, data); err != nil {
		return fmt.Errorf("close delegation: %w", err)
	}
	say.Say()
	return nil
}

// repoRootOfRecord recovers the checkout root from a record path of the
// form <root>/.punt-labs/ethos/..., so a free-text field gets the <repo>
// token as well as the home substitution. A path without that segment
// yields "": <repo> is portability polish, not the username leak
// (NewPathRedactor doc). So does a record under the global ~/.punt-labs
// tree, whose "root" is the home directory: it is no repo, and tagging it
// <repo> would shadow the ~ substitution.
func repoRootOfRecord(recordPath string) string {
	marker := string(filepath.Separator) + ".punt-labs" + string(filepath.Separator)
	i := strings.Index(recordPath, marker)
	if i <= 0 {
		return ""
	}
	root := recordPath[:i]
	if home, err := os.UserHomeDir(); err == nil && filepath.Clean(home) == filepath.Clean(root) {
		return ""
	}
	return root
}

// CloseDelegationSkeleton rewrites a Tier B delegation record's
// verdict and closed_at fields and writes it back atomically via
// temp+rename in the same directory. Used by the refusal paths that
// run AFTER WriteDelegationSkeleton has put a record on disk but
// BEFORE the worker spawn proceeds:
//
//   - PreToolUse-on-Agent: max_delegation_depth exceeded (verdict=aborted).
//   - SubagentStart: hash-gate refusal for a Tier B verifier (verdict=aborted).
//
// verdict must be one of DelegationVerdict{Pass,Fail,Error,Aborted};
// DelegationVerdictOpen is rejected because closing to "open" is not
// a state transition. closedAt is the timestamp to stamp; pass time.
// Now().UTC().Format(time.RFC3339) at the call site so the timestamp
// reflects the refusal moment, not the load moment.
//
// Atomicity: the rewrite goes through os.CreateTemp in the record's
// own directory and os.Rename. djb evaluates this as security — a
// half-written close is unacceptable. The temp file is removed on
// any failure path before return; the on-disk record either keeps
// its prior contents or has the new verdict in full, never partial.
//
// Returns fs.ErrNotExist when the record does not exist on disk so
// the caller can branch on errors.Is for the "skeleton was never
// written" case (the refusal fired before the skeleton write, which
// is an order-of-operations bug in the caller — surface it loudly).
func CloseDelegationSkeleton(repoRoot, missionID, delegationID, verdict, closedAt string) error {
	return closeDelegationSkeletonWithOutcome(repoRoot, missionID, delegationID, verdict, closedAt, nil)
}

// closeDelegationSkeletonWithOutcome forwards installed-write diagnostics to
// the caller's operation. A nil outcome preserves legacy stderr reporting.
// The caller holds the same delegation lock as CloseDelegationSkeleton callers.
func closeDelegationSkeletonWithOutcome(repoRoot, missionID, delegationID, verdict, closedAt string, out *MutationOutcome) error {
	if strings.TrimSpace(repoRoot) == "" {
		return fmt.Errorf("repoRoot is required for close delegation skeleton")
	}
	if strings.TrimSpace(missionID) == "" {
		return fmt.Errorf("missionID is required for close delegation skeleton")
	}
	if strings.TrimSpace(delegationID) == "" {
		return fmt.Errorf("delegationID is required for close delegation skeleton")
	}
	if err := checkLeaf("mission id", missionID); err != nil {
		return fmt.Errorf("close delegation skeleton: %w", err)
	}
	if err := checkLeaf("delegation id", delegationID); err != nil {
		return fmt.Errorf("close delegation skeleton: %w", err)
	}
	switch verdict {
	case DelegationVerdictPass,
		DelegationVerdictFail,
		DelegationVerdictError,
		DelegationVerdictAborted:
	default:
		return fmt.Errorf(
			"close delegation skeleton: invalid verdict %q (must be one of pass|fail|error|aborted)",
			verdict,
		)
	}
	if strings.TrimSpace(closedAt) == "" {
		return fmt.Errorf("closedAt is required for close delegation skeleton")
	}
	dir := DelegationDir(repoRoot, missionID, delegationID)
	recordPath := filepath.Join(dir, "record.yaml")
	if err := validateRepositoryRecordPath(repoRoot, recordPath); err != nil {
		return fmt.Errorf("close delegation skeleton: %w", err)
	}
	d, err := LoadDelegation(recordPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("close delegation skeleton: %s: %w", recordPath, fs.ErrNotExist)
		}
		return fmt.Errorf("close delegation skeleton: loading %s: %w", recordPath, err)
	}
	d.Verdict = verdict
	d.ClosedAt = closedAt
	data, say, err := RedactedYAMLNotify(repoRoot, *d)
	if err != nil {
		return fmt.Errorf("close delegation skeleton: %w", err)
	}
	if err := writeAtomicFileWithOutcome(dir, layout.TmpPattern("record", ".yaml"), recordPath, data, out); err != nil {
		return fmt.Errorf("close delegation skeleton: %w", err)
	}
	say.Say()
	return nil
}

// DisclaimDelegationRecord marks the delegation at
// <repoRoot>/.../missions/<missionID>/delegations/<delegationID>/record.yaml
// as disclaimed: an operator's explicit, evidence-checked assertion
// that this ONE delegation was a dispatch-sidecar capture, not real
// work, and should no longer block `mission abandon`'s delegation gate
// (DES-076 round 2; see DESIGN.md for the full decision and its
// security review).
//
// The caller must hold the same repo-tier exclusive per-mission lock
// Store.Abandon's own gate-1-and-commit sequence holds
// (withAbandonDelegationLock) — this function does no locking of its
// own, matching CloseDelegationSkeleton's contract.
//
// Mechanically gated, never inferred by heuristic:
//
//   - BoundVia must be exactly BoundViaSidecarDispatch. Every other
//     value — including the empty string, a delegation written before
//     this field existed or by any future path that forgets to set it
//     — refuses. Unknown provenance is never treated as evidence of a
//     capture: that direction fails safe (see the BoundVia doc comment).
//   - Verdict must not be DelegationVerdictOpen: a delegation still in
//     flight names a spawn that may still be doing real work, and
//     disclaiming it before it closes could retire a mission out from
//     under a running worker.
//   - Must not already be disclaimed: the first disclaim's reason and
//     timestamp are immutable audit history, not something a second
//     call can silently overwrite.
//
// reason is required and is redacted through redact before it lands on
// disk, matching every other operator-supplied free-text field this
// package persists (WriteDelegationSkeleton's prompt body, Abandon's
// reason).
func DisclaimDelegationRecord(repoRoot, missionID, delegationID string, redact PathRedactor, reason, disclaimedAt string) (*Delegation, Announcement, error) {
	if strings.TrimSpace(repoRoot) == "" {
		return nil, nil, fmt.Errorf("disclaim: repoRoot is required")
	}
	if strings.TrimSpace(missionID) == "" {
		return nil, nil, fmt.Errorf("disclaim: missionID is required")
	}
	if strings.TrimSpace(delegationID) == "" {
		return nil, nil, fmt.Errorf("disclaim: delegationID is required")
	}
	if err := checkLeaf("mission id", missionID); err != nil {
		return nil, nil, fmt.Errorf("disclaim: %w", err)
	}
	if err := checkLeaf("delegation id", delegationID); err != nil {
		return nil, nil, fmt.Errorf("disclaim: %w", err)
	}
	if strings.TrimSpace(reason) == "" {
		return nil, nil, fmt.Errorf("disclaim: reason is required")
	}
	if containsControlChar(reason) {
		return nil, nil, fmt.Errorf("disclaim: reason contains control character")
	}
	if strings.TrimSpace(disclaimedAt) == "" {
		return nil, nil, fmt.Errorf("disclaim: disclaimedAt is required")
	}
	dir := DelegationDir(repoRoot, missionID, delegationID)
	recordPath := filepath.Join(dir, "record.yaml")
	if err := validateRepositoryRecordPath(repoRoot, recordPath); err != nil {
		return nil, nil, fmt.Errorf("disclaim: %w", err)
	}
	d, err := LoadDelegation(recordPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil, fmt.Errorf(
				"disclaim: delegation %q not found under mission %q", delegationID, missionID,
			)
		}
		return nil, nil, fmt.Errorf("disclaim: loading %s: %w", recordPath, err)
	}
	if d.BoundVia != BoundViaSidecarDispatch {
		reported := d.BoundVia
		if reported == "" {
			reported = "unknown (a pre-existing record, or written before provenance tracking)"
		}
		return nil, nil, fmt.Errorf(
			"disclaim: delegation %q was bound via %s, not an active-mission-sidecar dispatch "+
				"capture; only that provenance is disclaimable",
			delegationID, reported,
		)
	}
	if d.Verdict == DelegationVerdictOpen {
		return nil, nil, fmt.Errorf(
			"disclaim: delegation %q is still open (no verdict recorded yet); wait for its spawn "+
				"to finish before disclaiming it, in case it is doing real work",
			delegationID,
		)
	}
	if d.DisclaimedAt != "" {
		return nil, nil, fmt.Errorf(
			"disclaim: delegation %q was already disclaimed at %s: %q",
			delegationID, d.DisclaimedAt, d.DisclaimedReason,
		)
	}
	d.DisclaimedAt = disclaimedAt
	// The record pass redacts the reason and announces the rewrite; the
	// returned record carries the redacted text, as it always has.
	d.DisclaimedReason = reason
	data, say, err := RedactedYAMLNotify(repoRoot, *d)
	if err != nil {
		return nil, nil, fmt.Errorf("disclaim: %w", err)
	}
	if err := writeAtomicFile(dir, layout.TmpPattern("record", ".yaml"), recordPath, data); err != nil {
		return nil, nil, fmt.Errorf("disclaim: %w", err)
	}
	d.DisclaimedReason = redact.Content(reason)
	return d, say, nil
}

// DelegationDepth walks the parent_delegation chain starting from
// d's parent and returns the chain length. A delegation with no
// parent has depth 0 (it is the root of its chain).
//
// The walker reads from disk; loader is the caller-supplied function
// that maps a delegation ID to a *Delegation. Decoupling from the
// store keeps depth computation testable without staging a Store.
//
// max is the configured ceiling from the call site (typically the
// value returned by resolve.ResolveMaxDelegationDepth). The walker
// uses max+1 as a cycle-detection backstop: a chain longer than
// max+1 is treated as a runaway recursive spawn pattern and surfaces
// as an error rather than spinning. Hard-coding the cap to
// MaxDelegationDepthDefault would shadow a configured limit higher
// than the default — a repo with max_delegation_depth: 32 must be
// able to walk 32 ancestors without the walker tripping at 17.
// A non-positive max collapses to MaxDelegationDepthDefault+1 so a
// caller that forgets to thread the config through still gets a
// safe backstop.
//
// Returns an error if any ancestor cannot be loaded — the walker
// fails closed because a missing ancestor could be a deleted record
// that should still count against the depth budget, and silently
// treating it as zero would let runaway spawn patterns pass.
//
// A malformed parent_delegation that points back at itself is a
// corruption, not a normal state, and surfaces as a cycle error
// before the depth backstop fires.
func DelegationDepth(d *Delegation, loader func(id string) (*Delegation, error), max int) (int, error) {
	if d == nil {
		return 0, fmt.Errorf("delegation is nil")
	}
	if loader == nil {
		return 0, fmt.Errorf("loader is required")
	}
	backstop := max + 1
	if max <= 0 {
		backstop = MaxDelegationDepthDefault + 1
	}
	depth := 0
	currentID := d.ParentDelegation
	seen := make(map[string]struct{})
	for currentID != "" {
		if _, dup := seen[currentID]; dup {
			return 0, fmt.Errorf("delegation chain cycle at %q", currentID)
		}
		seen[currentID] = struct{}{}
		if depth >= backstop {
			return 0, fmt.Errorf(
				"delegation chain exceeds %d ancestors (current: %q); "+
					"a runaway recursive spawn pattern is likely",
				backstop, currentID,
			)
		}
		parent, err := loader(currentID)
		if err != nil {
			return 0, fmt.Errorf("walking parent_delegation %q: %w", currentID, err)
		}
		if parent == nil {
			return 0, fmt.Errorf("parent delegation %q not found", currentID)
		}
		depth++
		currentID = parent.ParentDelegation
	}
	return depth, nil
}
