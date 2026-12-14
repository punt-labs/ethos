package mission

import (
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// This file is the coverage invariant for ethos-3e3f.
//
// The in-scope writer set is the mission-record, audit and publication writers:
//
//   - missions/<id>/: contract, results, reflections, delegation
//     prompt.md and record.yaml, event-log chunks (internal/mission);
//   - .punt-labs/ethos/missions.jsonl (internal/mission);
//   - the sealed and live audit files and quarantine markers
//     (internal/hook, internal/audit);
//   - repository ADRs (internal/adr) and selected publication records,
//     summaries and manifests (internal/provenance);
//   - `ethos mission export` output, including --full (cmd/ethos).
//
// Out of scope, by operator ruling: the identity graph (identities,
// personalities, writing styles, talents, roles, teams, agents),
// generated .claude/agents/*.md, .punt-labs/ethos.yaml and the vendor
// manifests. They carry identity data on purpose; an identity's email is
// its beadle binding and must not be redacted. Those packages are listed
// in outOfScopePackages with that reason, so a package that gains a
// writer without being classified as in or out of scope still fails.
//
// How it works. redact_scan_test.go type-checks every package of the module
// (go/packages, once for each of linux, darwin and windows) and identifies a
// function, method, variable or file by its go/types object, never by the
// spelling of a name. A function is a writer if it refers to an os function or
// *os.Root or *os.File method that creates or changes a file (called, or held
// as a value and called later), writes through a value whose type is *os.File
// or *bufio.Writer, uses io.Copy, io.CopyN, io.CopyBuffer, io.WriteString,
// fmt.Fprint* or an io.WriterTo's WriteTo into one, or calls a registered sink.
// A function reached through a variable (wf := os.WriteFile; wf(...)) is the
// function assigned to the variable. An unregistered writer must call a
// redaction choke point, and the data of each write (os.WriteFile's second
// argument, the argument of a file Write, the receiver of a WriteTo, the index
// recorded for a sink) must be made only of choke-point output and literals.
// A choke point is a types.Func named by package directory and receiver type
// (chokePoints), so a method of the same name on another type or in another
// package does not count.
//
// Data flow joins as redacted, neutral (a literal) or raw: one raw operand of a
// concatenation, a call (its arguments and its receiver), an append or a
// composite makes the whole raw; a call of a function literal is as redacted as
// every value the literal returns. A local variable is as redacted as its last
// assignment in a block that encloses the read, joined with every later
// assignment that does not, and with those that follow the read inside a loop;
// an element store, a field store and a method call on a local value add to it
// (x[i] = e, x.f = e, buf.Write(e)). A struct that carries file contents
// (payloadStructs: mission.TrackedFile) is redacted by its content field alone,
// and every construction of one must be fed by a choke point wherever it
// happens. A function registered exempt or guardOnly that takes file contents
// as a parameter must say, in its reason, "payload from" where they come from.
//
// What it does not prove, exactly:
//
//   - Reflection, unsafe, cgo and assembly: a write through reflect.Value
//     calls, an unsafe.Pointer cast of a file, a cgo call or an assembly
//     function is not seen. The scan loads with CGO_ENABLED=0.
//   - Subprocesses: os/exec, a shell, git or an editor writing a file is not
//     seen; neither is a plugin or a hook script (shell is not Go).
//   - Writers that are not a file type: a write through an io.Writer whose
//     dynamic type is a file, but which is only ever typed io.Writer or
//     io.WriteCloser and never assigned a file visibly (a parameter, a field
//     of interface type, a channel); a json.Encoder, yaml.Encoder or
//     csv.Writer over a file; a net or syscall write (syscall.Write,
//     unix.Pwrite); mmap; a file reopened through /proc/self/fd.
//   - Data that does not flow through a variable: bytes stored in a field of a
//     struct other than a payload struct and read back through another path
//     (s.buf = Prose(x) in one function, os.WriteFile(p, s.buf) in another is
//     raw: it fails, it is not unsound); a channel; a closure called through a
//     field or a parameter; bytes passed through a map or slice element read
//     back by index; a package-level variable.
//   - Aliasing: two names for one slice (b2 := b; b2[0] = x after the
//     redaction) and a callee that mutates its argument in place.
//   - Control flow: the last-assignment rule follows source order and block
//     nesting, not feasibility; a goto, a labelled continue or a defer that
//     reassigns after the write is judged by source order.
//   - Function values from parameters, fields, maps or channels: a call
//     through one is an unknown call, as redacted as its arguments and its
//     receiver. It is not a write.
//   - Functions registered exempt, guardOnly or downstream skip the per-write
//     check on a reason; each reason is an assertion, and the byte tests are the
//     proof: store_redact_test.go, migrate_redact_test.go,
//     scrub_redact_test.go, correction_redact_test.go, cmd/ethos/redact_test.go,
//     cmd/ethos/mission_export_full_redact_test.go and quarantine_test.go.
//
// This test makes "a new writer was added and nobody routed it through the
// redactor" a build failure instead of a review hope; it does not replace them.

type writerClass int

const (
	// classCheckpoint: the function must call every identifier in calls.
	// It need not itself be a writer: it is a link in the chain from a
	// choke point to the redactor, asserted so a choke point cannot be
	// hollowed out while the writers that call it keep passing.
	classCheckpoint writerClass = iota
	// classSink: writes bytes its caller hands it. Every caller is
	// discovered as a writer and must be registered.
	classSink
	// classDownstream: receives content already redacted by the function
	// named in via, which must be its only caller and must itself be
	// registered classCheckpoint.
	classDownstream
	// classExempt: writes nothing that reaches a tracked mission or
	// audit record. reason says why.
	classExempt
	// classGuardOnly: hands bytes to a sink, and the scan does not prove they
	// are redacted, because they are an existing record re-encoded, are guarded
	// by a leak check, are local retention, or are redacted by a path the scan
	// cannot follow (a field assignment, a callback). The function must call
	// every identifier in calls; reason says why and names the byte test that
	// proves it. These entries are the checker's declared blind spots.
	classGuardOnly
)

type writerEntry struct {
	class  writerClass
	calls  []string
	via    string
	reason string
	// Payload-sink identity is independent of implementation classification:
	// checkpoints may also write a payload argument supplied by their callers.
	// dataArg is that argument's index; a variadic parameter takes every
	// argument from it on. A classSink without one fails.
	dataArg    int
	hasDataArg bool
}

func checkpoint(calls ...string) writerEntry {
	return writerEntry{class: classCheckpoint, calls: calls}
}
func payloadCheckpoint(dataArg int, calls ...string) writerEntry {
	return writerEntry{class: classCheckpoint, calls: calls, dataArg: dataArg, hasDataArg: true}
}
func sink(dataArg int, reason string) writerEntry {
	return writerEntry{class: classSink, reason: reason, dataArg: dataArg, hasDataArg: true}
}
func downstream(via, reason string) writerEntry {
	return writerEntry{class: classDownstream, via: via, reason: reason}
}
func exempt(reason string) writerEntry { return writerEntry{class: classExempt, reason: reason} }
func guardOnly(reason string, calls ...string) writerEntry {
	return writerEntry{class: classGuardOnly, calls: calls, reason: reason}
}

const (
	reasonLock     = "lock file; carries no content"
	reasonCounter  = "ID counter in the global untracked tree; a number, no free text"
	reasonGlobal   = "global untracked tree (~/.punt-labs/ethos); never committed"
	reasonRollback = "rollback rewrite of bytes read back from the same file, which were redacted when first written"
)

// writerRegistry is keyed "<dir>.<Func>" or "<dir>.<Type>.<Method>", dir
// being slash-separated and relative to the repository root.
var writerRegistry = map[string]writerEntry{
	"internal/hook.copyGateInput":              exempt("copies declared input bytes to the sandbox's private tmpfs solely for verification and execution; never publishes a record"),
	"internal/hook.materializeGateSymlink":     exempt("recreates declared symlinks inside the private sandbox snapshot; never publishes a record"),
	"internal/hook.cloneDarwinGateInput":       exempt("copies declared inputs inside the private sandbox snapshot; never publishes a record"),
	"internal/hook.pinHandoffStripe":           exempt("opens or creates an empty machine-local lock file for flock; writes no payload"),
	"internal/hook.probeDarwinHandoff":         exempt("writes fixed self-test fixture bytes in a private temporary directory; no record content"),
	"internal/hook.writeDarwinHandoffProfile":  exempt("writes a private per-run sandbox policy consumed as executable configuration, not as a persisted record"),
	"internal/hook.writeGateResult":            guardOnly("writes the JSON handoff result to a local staging file after LeakRule rejects a Failure that holds a credential, a home path or an address; the record is machine-local and never tracked", "LeakRule"),
	"internal/hook.copyHandoffScratchSeed":     exempt("copies a declared seed tree through os.Root into the private sandbox scratch directory; no record is authored or published"),
	"internal/hook.copyHandoffScratchSeedFile": exempt("copies one seed file through os.Root into the private sandbox scratch directory; the bytes are the user's checkout files, and redacting them would alter the sandbox inputs; no record is published"),
	"internal/hook.executeHandoffSnapshot":     exempt("materializes the verification snapshot inside the private sandbox; no record is authored or published"),
	"internal/hook.extractHandoffRuntime":      exempt("extracts a digest-pinned runtime archive into a private staging tree; redacting it would alter the runtime"),
	"internal/hook.writeRuntimeMember":         exempt("writes one member of a digest-pinned runtime archive into a private staging tree; payload from the archive stream the digest verified"),
	"internal/hook.writeHandoffDataFile":       exempt("writes one member of digest-checked public data into the private data mount; payload from the verified archive stream"),
	"internal/hook.runHandoffSandbox":          exempt("writes status lines to the inherited status pipe, fd 3, which is not a file; the one line that carries error text passes it through redact.Prose"),
	"internal/hook.appendEnvDefault":           exempt("appends one fixed export line to Claude Code's session-local environment file when it lacks that key; payload from the constant gitOptionalLocksExport its caller passes, and the file is never a repository record"),
	"internal/hook.writeAgentFileWithRename":   exempt("stages a generated .claude/agents definition; payload from identity content, which is operator-authored and out of scope (identity graph)"),
	"internal/hook.handoffSystemMemo.save":     guardOnly("saves a machine-local sandbox memo of file paths and stat identities, leak-checked with LeakRule; it is no record", "LeakRule"),
	"internal/hook.handoffRenames":             exempt("copies Git index bytes to a private temporary candidate; no record payload is authored or published, and redacting binary index bytes would corrupt them"),
	"internal/layout.CreateLocalTemp":          exempt("creates an empty 0600 staging file beneath the canonical local root; takes no payload and writes no content; record-writing callers retain their redaction and final-guard obligations"),
	"internal/hook.openEnvFile":                exempt("opens Claude Code's session-local CLAUDE_ENV_FILE solely to append the static export GIT_OPTIONAL_LOCKS=0 line; never publishes a repository record"),
	// This callback-based installer preserves a user-authored Git message, not
	// a captured mission/audit record. Pin its local staging boundary; the real
	// installed-hook tests cover the callback rename and message bytes.
	"internal/hook.installCommitMessage":         payloadCheckpoint(2, "CreateLocalTemp"),
	"internal/hook.handoffGitView.materialize":   exempt("writes an exact Git view, including binary pack bytes, into private sandbox staging; it does not author a record"),
	"internal/hook.handoffRuntime.extractLocked": exempt("extracts digest-pinned runtime bytes into a private sandbox tree; redacting them would alter the runtime"),
	"internal/hook.handoffRuntime.install":       exempt("installs the exact digest-pinned runtime archive in the machine-local store; it does not author a record"),
	"internal/hook.handoffData.install":          exempt("installs exact public HTTPS data with freshness and digest metadata in local storage; redacting the payload would alter the mounted data"),
	"internal/hook.liveApprovalPolicy.Approve":   exempt("stores a machine-local authorization with a Git directory identity, checkset slug, revision and grant ID; writes no policy content"),
	"internal/hook.darwinLiveEvents.barrier":     exempt("writes an empty private FSEvents marker before removing its temporary directory; writes no record"),
	"internal/hook.mountHandoffProcAndDev":       exempt("creates empty mount targets for device files inside the private sandbox"),
	"internal/hook.mountHandoffSystem":           exempt("writes synthetic passwd and group files and creates empty bind targets inside the private sandbox; it does not write records"),
	"internal/hook.writeHandoffLoopbackHosts":    exempt("writes constant resolver files inside the private sandbox; it does not write records"),
	// internal/autorepair: the repair log (machine-local, global root).
	"internal/autorepair.FileLog.Logf": checkpoint("Prose"),
	// internal/mission: records.

	"internal/mission.migrateOneMissionLockedQ": exempt(
		"renames the staging directory whose files copyRedacted wrote through the redactor"),

	"internal/mission.writeContractBytes":            payloadCheckpoint(1, "writeContractBytesWithOutcome"),
	"internal/mission.writeContractFile":             payloadCheckpoint(1, "guardWrite", "writeContractBytes"),
	"internal/mission.writeContractBytesWithOutcome": sink(1, "installs payload argument 1; writeContractFile and writeBytesWithOutcome guard it first"),
	"internal/mission.restoreAtomicFile":             payloadCheckpoint(3, "installAtomicFile"),
	"internal/mission.installAtomicFile":             sink(3, "installs payload argument 3 via localReplace argument 2 or the legacy staging writer; writeAtomicFileWithWarning guards forward bytes and restoreAtomicFile restores saved destination bytes"),
	"internal/mission.writeAtomicFile":               payloadCheckpoint(3, "writeAtomicFileWithOutcome"),
	"internal/mission.writeAtomicFileWithOutcome":    payloadCheckpoint(3, "writeAtomicFileWithWarning"),
	"internal/mission.writeAtomicFileWithWarning":    payloadCheckpoint(3, "guardWrite", "installAtomicFile"),
	// Restoring saved bytes has its own entry point, installSavedBytes, which
	// restoreBytes alone calls. The rollback byte tests remain the dataflow
	// evidence; restore is not a redactor.
	"internal/mission.Store.installSavedBytes":                 payloadCheckpoint(1, "persistenceCheckpoint", "installBytes"),
	"internal/mission.Store.restoreBytes":                      guardOnly("payload from the destination's own previous content, read back before the failed write: "+reasonRollback, "installSavedBytes"),
	"internal/mission.Store.installBytes":                      sink(1, "stages and renames payload argument 1; writeBytesWithOutcome guards it, installSavedBytes restores saved bytes"),
	"internal/mission.Store.AppendReflection":                  guardOnly(reasonRollback+": restoreAtomicFile gets the bytes read from the destination before the failed event; the forward write is writeReflectionsLockedNote's", "writeReflectionsLockedNote", "restoreAtomicFile"),
	"internal/mission.Store.DisclaimDelegation":                guardOnly(reasonRollback+": restoreAtomicFile gets the bytes read from the destination before the failed event; the forward write is DisclaimDelegationRecord's", "DisclaimDelegationRecord", "restoreAtomicFile"),
	"internal/mission.Store.initializeCorrections":             guardOnly("writes a corrections document with no entries: a version, the mission ID and an empty list; it holds no free text"),
	"internal/mission.scrubWrite":                              sink(3, "write step of scrubFile; installScrubbed passes it the bytes scrubContent returned"),
	"internal/mission.installScrubbed":                         sink(2, "hands the scrubbed bytes to scrubWrite; scrubFileOutcome is its caller"),
	"internal/mission.scrubFileOutcome":                        guardOnly("rewrites a record with scrubContent's output: the record redacted by r.Content and redactYAMLDoc, or with only the credential patched; guardWrite checks the result", "guardWrite", "scrubInstall", "installScrubbed"),
	"internal/mission.renameFile":                              exempt("function-valued os.Rename: moves an already staged file; adds no bytes"),
	"internal/mission.scrubInstall":                            sink(2, "installs bytes the scrub has already patched and guarded; callers are the scrub rewrite steps"),
	"internal/mission.finishTrackedTemp":                       exempt("payload from the TrackedFile its callers stage: writeTrackedFiles guards every Data with guardWrite before staging and restoreTrackedWith stages the destination's saved bytes; this writes it to a staging file"),
	"internal/audit.installLocalFile":                          exempt("function-valued os.Link: links an already staged file into place; adds no bytes"),
	"internal/audit.writeFile":                                 sink(1, "function-valued file write used by appendAtFloor and WriteLocalAtomic; its callers pass bytes they were handed, and those callers are checked"),
	"internal/hook.applyCommitMessage":                         exempt("rewrites the commit message file the operator is writing; payload from that file's own text plus trailer IDs validated against commitMissionID and commitDelegationID; not a mission or audit record"),
	"internal/hook.ApplyCommitMessage":                         exempt("passes os.Rename to the commit-message installer; the bytes are the operator's message plus trailer IDs validated against commitMissionID and commitDelegationID"),
	"internal/hook.withheldCursor.save":                        exempt("writes only a JSON list of int64 timestamps of withheld rows to the machine-local cursors directory; no audit payload"),
	"internal/hook.ensureNewlineBoundary":                      exempt("writes the single byte \\n to terminate a torn audit tail; no payload"),
	"internal/hook.writeAgentFileWithPolicy":                   exempt("payload from the generated .claude/agents definition built from identity content, which is operator-authored and out of scope (identity graph)"),
	"internal/mission.Store.appendTraceLine":                   sink(0, "appends the line prepareTraceSummary built; callers pass its output"),
	"internal/mission.writeSyncedFile":                         sink(1, "fsynced file write; callers redact"),
	"internal/mission.writeTrackedTemp":                        sink(0, "TrackedFile payload; writeTrackedFiles guards new bytes before invoking this staging callback; restoreTrackedWith stages only the saved destination bytes"),
	"internal/mission.localReplace":                            sink(2, "policy-local staging then rename; data is argument 2, not the policy or destination; forward callers guard bytes, rollback callers restore saved destination bytes"),
	"internal/mission.installPromptArtifact":                   sink(2, "immutable prompt/consent installation; retainDelegationPrompt receives the guarded prompt from WriteDelegationSkeletonWithPolicy and guards consent bytes; publishPromptLocked guards and compares the captured payload before installation"),
	"internal/mission.retainDelegationPrompt":                  payloadCheckpoint(3, "guardWrite", "installPromptArtifact"),
	"internal/mission.publishPromptLocked":                     guardOnly("installs the captured prompt payload after guardWrite and a byte-equality check against the retained copy; the prompt reaches it from retainDelegationPrompt's caller", "guardWrite", "installPromptArtifact"),
	"internal/mission.Store.writeBytes":                        payloadCheckpoint(1, "writeBytesWithOutcome"),
	"internal/mission.Store.writeBytesWithOutcome":             payloadCheckpoint(1, "guardWrite", "installBytes"),
	"internal/mission.Store.writeContractNote":                 checkpoint("writeContractNoteWithOutcome"),
	"internal/mission.Store.writeContractNoteWithOutcome":      checkpoint("writeContractNoteAt"),
	"internal/mission.Store.writeContractNoteAt":               checkpoint("RedactedYAMLNotify", "writeBytesWithOutcome"),
	"internal/mission.Store.writeResultsLockedNote":            checkpoint("writeResultsLockedNoteWithOutcome"),
	"internal/mission.Store.writeResultsLockedNoteWithOutcome": checkpoint("RedactedYAMLNotify", "guardWrite", "writeBytesWithOutcome"),
	"internal/mission.Store.persistIntent":                     guardOnly("writes the local reflection-intent receipt; ApplyReflection redacts the reflection with RedactRecordNotify before building it, and guardWrite leak-checks the bytes; the receipt is in the untracked local zone", "guardWrite", "localReplace"),
	"internal/mission.Store.persistCorrectionIntent":           guardOnly("writes the local correction-intent receipt; guardWrite leak-checks the marshaled bytes; the receipt is in the untracked local zone", "guardWrite", "localReplace"),
	"internal/mission.Store.ApplyReflection":                   checkpoint("RedactRecordNotify", "guardWrite", "localReplace"),
	"internal/mission.Store.finishReflection":                  guardOnly("installs the local reflection envelope from the intent persistIntent wrote, whose reflection ApplyReflection redacted; guardWrite leak-checks the bytes; the envelope is in the untracked local zone", "guardWrite", "localReplace"),
	"internal/mission.Store.appendRepositoryEvent":             guardOnly("appends an event to the mission stream's local live file with guardWrite's leak check; the live file is untracked, and sealPolicyStream guards its lines again before a chunk is published", "guardWrite", "AppendMonotonic"),
	"internal/mission.Store.deliverOperation":                  guardOnly("appends an event to the mission stream's local live file with guardWrite's leak check; the live file is untracked, and sealPolicyStream guards its lines again before a chunk is published", "guardWrite", "AppendMonotonic"),
	"internal/mission.WriteTrackedFiles":                       payloadCheckpoint(0, "writeTrackedFiles"),
	"internal/mission.Store.WriteExportFiles":                  payloadCheckpoint(0, "writeTrackedFiles", "finishTrackedTemp"),
	"internal/mission.writeTrackedFiles":                       payloadCheckpoint(1, "guardWrite", "stage", "restoreTrackedWith"),
	"internal/mission.restoreTrackedWith":                      guardOnly("payload from the destination's own previous content, which writeTrackedFiles read with os.ReadFile before the swap; it puts those bytes back unchanged through stage", "stage"),
	"cmd/ethos.writeExport":                                    payloadCheckpoint(2, "write"),

	"internal/mission.AcquireDelegationLock":            checkpoint("acquireDelegationLockPath"),
	"internal/mission.acquireDelegationLockPath":        exempt(reasonLock),
	"internal/mission.AcquireDispatchPendingLock":       exempt(reasonLock),
	"internal/mission.Store.withCreateLock":             exempt(reasonLock),
	"internal/mission.Store.withLock":                   checkpoint("withMissionLock"),
	"internal/mission.Store.withMissionLock":            checkpoint("withMissionLockWithOutcome"),
	"internal/mission.Store.withLockWithOutcome":        checkpoint("withMissionLockWithOutcome"),
	"internal/mission.Store.withMissionLockWithOutcome": checkpoint("withAuthorityLock"),
	"internal/mission.Store.withAuthorityLock":          checkpoint("withStateFileLock"),
	"internal/mission.Store.withStateFileLock":          exempt(reasonLock),
	"internal/mission.confirmStreamDurability":          exempt("opens existing stream files with O_RDWR solely to Sync and Close; does not create, truncate or write payload bytes"),
	"internal/mission.withTraceLock":                    exempt(reasonLock),
	"internal/mission.acquireMissionLock":               exempt(reasonLock),
	"internal/mission.newReleaseFunc":                   exempt(reasonLock),
	"internal/mission.withFileLockTry":                  exempt(reasonLock),
	"internal/autorepair.runBeadAlias":                  guardOnly("re-encodes an existing contract with only the inputs.bead key renamed; ReplaceRecordFile guards the bytes with guardWrite, and no value is added that a redactor would need to see", "ReplaceRecordFile"),
	"internal/mission.ReplaceRecordFile":                sink(1, "guards payload argument 1 with guardWrite, then installs it through localReplace; used by DES-084 repair steps that rewrite a contract's bytes"),
	"internal/mission.allocateCounter":                  exempt(reasonCounter),
	"internal/mission.writeCounterAtomic":               exempt(reasonCounter),
	"internal/mission.writeSidecarFile":                 exempt("active-mission and delegation-binding sidecars; payload from validated mission, delegation and session IDs and a worker handle its callers format, in the " + reasonGlobal),

	// internal/hook: audit lines.
	// Choke points: each must still do what the writers that call it rely on.
	"internal/mission.RedactedYAML":              checkpoint("RedactedYAMLNotify"),
	"internal/mission.RedactedYAMLNotify":        checkpoint("RedactRecordNotify"),
	"internal/mission.RedactRecord":              checkpoint("RedactRecordNotify"),
	"internal/mission.RedactRecordNotify":        checkpoint("NewPathRedactor", "RecordPathsStatus"),
	"internal/mission.Store.prepareTraceSummary": checkpoint("RedactRecordNotify"),
	"internal/mission.redactYAMLDoc":             checkpoint(),
	"internal/mission.redactJSONLines":           checkpoint("redactOrdered"),

	"internal/hook.buildAuditEntry":                 checkpoint("buildAuditEntryNote"),
	"internal/hook.buildAuditEntryNote":             checkpoint("redactToolInputQuiet"),
	"internal/lineguard.RedactToolInput":            checkpoint("RedactToolInputQuiet"),
	"internal/lineguard.RedactToolInputQuiet":       checkpoint("NewPathRedactor", "RedactToolInputWith"),
	"internal/lineguard.RedactToolInputWith":        checkpoint("RedactSensitiveContent"),
	"internal/lineguard.RedactSensitiveContent":     checkpoint("SweepSecrets"),
	"internal/lineguard.SweepSecrets":               checkpoint("SecretsValue"),
	"internal/hook.HandleAuditLog":                  checkpoint("HandleAuditLogWithContext"),
	"internal/hook.HandleAuditLogWithContext":       checkpoint("HandleAuditLogWithPolicyContext", "handleAuditLog"),
	"internal/hook.HandleAuditLogWithPolicy":        checkpoint("HandleAuditLogWithPolicyContext"),
	"internal/hook.HandleAuditLogWithPolicyContext": checkpoint("handleAuditLog"),
	"internal/hook.handleAuditLog":                  checkpoint("buildAuditEntryNote"),
	"internal/hook.appendLiveAuditReport":           downstream("handleAuditLog", "appends the entry buildAuditEntryNote redacted; handleAuditLog is its only caller"),
	"internal/hook.writeAuditEntryReport": downstream("handleAuditLog",
		"legacy path used only when there is no repo root; appends the entry buildAuditEntryNote redacted"),
	"internal/hook.appendPolicyAudit":          guardOnly("appends the entry handleAuditLog built through buildAuditEntryNote, which redacted the tool input, and guards the line again with guardAuditLineFull", "guardAuditLineFull", "StampEligibility", "AppendSession"),
	"internal/hook.sealPolicyStream":           guardOnly("seals the live file's lines, which every audit writer redacted; the namespace line guard from LiveLineGuard checks them again", "LiveLineGuard", "RedactLive", "RedactLiveUntil", "guard", "payloadChanged", "writePendingPolicyChunk"),
	"internal/hook.payloadChanged":             checkpoint("CanonicalPayload", "Equal"),
	"internal/hook.prepareStreamPublication":   checkpoint("LiveLineGuard", "guardChanges", "installPublicationCopy"),
	"internal/hook.guardChanges":               checkpoint("CanonicalPayload", "guard", "Equal", "nonObjectToolInput"),
	"internal/hook.copyHoldsChange":            checkpoint("guardChanges"),
	"internal/hook.mayReplace":                 checkpoint("copyHoldsChange"),
	"internal/hook.importStagedRows":           exempt("payload from a staged copy's classified bytes, written to the machine-local archive, which keeps the original bytes by design; what is published from the archive is guarded by prepareStreamPublication"),
	"internal/hook.installPublicationCopy":     guardOnly("payload from the rows prepareStreamPublication kept after guardChanges; an existing copy is replaced only when mayReplace finds it holds a row the guard would change and loses no clean row", "mayReplace", "ReplacePublication", "WriteLocalAtomic"),
	"internal/hook.emitAuditSentinel":          guardOnly("builds the sentinel line from the session ID, a timestamp and redactReason's output, inside an AppendMonotonic callback the scan cannot follow, then guardAuditLineNote checks it", "redactReason", "guardAuditLineNote", "AppendMonotonic"),
	"internal/hook.emitLegacySentinel":         guardOnly("builds the sentinel line from the session ID, a timestamp and redactReason's output, then guardAuditLineNote checks it", "redactReason", "guardAuditLineNote"),
	"internal/hook.writePendingPolicyChunk":    downstream("sealPolicyStream", "writes only the pending prefix already verified by the namespace guard"),
	"internal/hook.LiveLineGuard":              checkpoint("sessionLineGuard", "missionLineGuard"),
	"internal/hook.QuarantineChunkWithPolicy":  checkpoint("NewPathRedactor", "quarantineReason", "sessionLineGuard", "missionLineGuard", "QuarantineLocal"),
	"internal/hook.quarantineReason":           checkpoint("Content", "LeakRule", "Leaks"),
	"internal/lineguard.SessionLineGuardFor":   checkpoint("CredentialPassLine", "RedactLegacyLine", "GuardAuditLineFull"),
	"internal/lineguard.MissionLineGuardFor":   checkpoint("GuardMissionEvent", "CredentialPassLine", "GuardAuditLineFull"),
	"internal/auditimport.migrateAuditSession": guardOnly("replaces a session's local audit file with lines the session line guard redacted", "SessionLineGuardFor", "guard", "CanonicalPayload", "CheckLegacyIdentity", "ReplaceLocalFile"),
	"internal/lineguard.GuardMissionEvent":     checkpoint("RedactRecord", "CheckBytes"),
	"internal/hook.appendRawAuditLines":        sink(1, "MigrateAudit's append; migrateOneSession redacts the lines first"),
	"internal/hook.redactReason":               checkpoint("NewPathRedactor"),
	"internal/auditimport.RedactLegacyLines":   checkpoint("NewPathRedactor", "RedactLegacyLine"),
	"internal/lineguard.RedactLegacyLine":      checkpoint("RedactToolInputWith"),
	// These identity writers now delegate installation rather than opening files.
	"internal/hook.GenerateAgentFilesTo":    checkpoint("writeAgentFile"),
	"internal/hook.InstallAgentDefinitions": checkpoint("writeAgentFile"),

	// internal/audit: sealed chunks and markers.
	"internal/audit.AppendMonotonic":   payloadCheckpoint(3, "openMonotonic", "recoverAndAppend"),
	"internal/audit.AppendSession":     payloadCheckpoint(3, "appendFromFloor", "recoverAndAppend"),
	"internal/audit.openMonotonic":     exempt("opens or creates an empty machine-local audit log without writing a payload"),
	"internal/audit.recoverAndAppend":  payloadCheckpoint(3, "truncateTornTailAndRecover", "appendAtFloor"),
	"internal/audit.appendFromFloor":   payloadCheckpoint(4, "checkAppendTail", "appendAtFloor"),
	"internal/audit.appendAtFloor":     payloadCheckpoint(3, "line", "writeFile", "fsyncFile"),
	"internal/audit.WriteChunkAtomic":  sink(3, "seals lines already in the live file"),
	"internal/audit.writeMarkerAtomic": sink(2, "quarantine marker"),
	"internal/audit.WithLock":          exempt(reasonLock),
	"internal/audit.Quarantine":        exempt("re-seals live-file lines through its guardLine argument; the marker reason goes through the redactReason its caller passes (see guardedSinks)"),
	"internal/audit.AckTombstone":      exempt("renames an existing global tombstone: " + reasonGlobal),
	"internal/audit.renameRetire":      exempt("renames an existing sealed chunk to .corrupt; no new content"),
	"internal/audit.writeFileAtomic":   exempt("payload from the session tombstone the caller builds: " + reasonGlobal),
	"internal/audit.ReplaceLocalFile":  payloadCheckpoint(2, "EnsureLocalDir", "replaceAuditFile"),
	// ReplacePublication replaces a derived copy with bytes installPublicationCopy
	// built from rows guardChanges kept.
	"internal/audit.ReplacePublication": payloadCheckpoint(2, "ensureDestinationDir", "replaceAuditFile"),
	"internal/audit.replaceAuditFile":   sink(2, "local staging and atomic installation; callers validate destination class and guard payloads before passing data"),
	// WriteLocalAtomic installs via a function-valued os.Link, invisible to the
	// primitive matcher. Pin its implementation AND discover every payload caller.
	"internal/audit.WriteLocalAtomic": payloadCheckpoint(2, "CreateLocalTemp", "writeFile", "installLocalFile"),
	"internal/audit.QuarantineLocal":  guardOnly("re-seals the lines recoverLines returned, each guarded in decodeSalvageLine, and writes a marker whose reason the caller redacted", "recoverLines", "installRecovered", "writeMarker", "WriteLocalAtomic", "ReplaceLocalFile"),
	// The one recovery shared by QuarantineLocal and SalvageChunk: every line it
	// returns went through the caller's guard inside decodeSalvageLine.
	"internal/audit.recoverLines":                  checkpoint("decodeSalvageLine", "ReadLiveLines", "chunkEvidence", "CanonicalPayload"),
	"internal/audit.decodeSalvageLine":             checkpoint("guard", "CanonicalPayload"),
	"internal/audit.SalvageChunk":                  checkpoint("salvageBytes"),
	"internal/audit.salvageBytes":                  guardOnly("installs the lines recoverLines returned, each guarded in decodeSalvageLine, and markers that carry the caller's redacted reason", "recoverLines", "installRecovered", "writeMarker", "writeSharedMarker"),
	"internal/audit.RecoverHeldQuarantine":         checkpoint("salvageBytes", "recoverUnnamedHeld"),
	"internal/audit.recoverUnnamedHeld":            exempt("payload from the held bytes, of which it writes only the digest and size; none of their content, and the bytes are deleted"),
	"internal/audit.writeMarker":                   sink(3, "the one marker writer: merges into the marker on disk; carries a stem, ts bounds, a digest and the caller's redacted reason, no payload"),
	"internal/audit.installRecovered":              sink(4, "writes the lines recoverLines returned, each already guarded; reads the result back through ReadChunkVerified"),
	"internal/audit.installEachLine":               sink(4, "writes the lines recoverLines returned, each already guarded, one chunk per line; reads each back through ReadChunkVerified"),
	"internal/audit.writeSharedMarker":             sink(4, "availability marker beside a published chunk; its Reason is the caller's redacted reason and it carries no payload"),
	"internal/audit.RedactLive":                    checkpoint("redactLive"),
	"internal/audit.RedactLiveUntil":               checkpoint("redactLive"),
	"internal/audit.redactLive":                    guardOnly("rewrites the live file with lines the caller's guard returned", "guard", "CanonicalPayload", "archivedPayloads", "ReplaceLocalFile", "writeLiveCursor"),
	"internal/audit.LiveRepair.SaveLiveSealCursor": checkpoint("addArchiveStamp", "writeLiveCursor"),
	"internal/audit.writeLiveCursor":               exempt("writes only the checked offset, timestamps and inventory/prefix stamps; no audit payload"),
	"internal/audit.writeHistoryCheckpoint":        exempt("writes only checked chunk and canonical payload digests, timestamps and offsets"),
	"internal/audit.InvalidateAppendFloor":         exempt("replaces a machine-local append floor with a constant invalidation marker"),
	"internal/audit.saveAppendFloor":               exempt("writes only a verified timestamp, an offset, a bounded digest and file and archive directory identity metadata"),
	"internal/audit.ResetLiveSealCursor":           exempt("clears a local checkpoint by replacing it with a constant empty JSON object; no record payload"),
	"internal/audit.TryLock":                       exempt(reasonLock),
	"internal/autorepair.repairOrphan":             checkpoint("QuarantineLocal", "salvage"),
	"internal/autorepair.recoverHeld":              checkpoint("RecoverHeldQuarantine"),
	"internal/audit.IndexTx.start":                 exempt("copies Git index bytes to a local candidate; no record payload is written by this helper"),
	"internal/audit.IndexTx.Commit":                exempt("installs the candidate Git index over the actual index; no record payload is written by this helper; sealPolicyStream checks the selected record files separately"),

	// Repository ADRs are in scope; standalone global ADRs share these helpers.
	"internal/adr.Store.withLock":   exempt(reasonLock),
	"internal/adr.Store.prepare":    checkpoint("Record", "Prose", "LeakRule"),
	"internal/adr.Store.writeQuiet": guardOnly("marshals only what Store.prepare returned; prepare redacts the ADR's text with Prose and Record and leak-checks it, but the scan does not follow its multiple return values", "prepare", "Marshal", "publish"),
	"internal/adr.Store.publish":    sink(1, "data is argument 1; Store.write marshals only Store.prepare output after shared redaction and leak checking"),

	// Publication's selected records are guarded by RedactPublicationSnapshot.
	// Do not classify publishLocked as downstream: it also merges existing
	// summary bytes and constructs the manifest from Git evidence afterward.
	"internal/provenance.Publisher.Publish":       checkpoint("RedactPublicationSnapshot", "publishLocked"),
	"internal/provenance.Publisher.publishLocked": guardOnly("writes the selected record snapshot, which Publish redacted with RedactPublicationSnapshot, and the summary union GuardPublicationSummary checked; TestPublicationRedactsSelectedRecords proves the files", "MergeSummary", "GuardPublicationSummary", "BuildSources", "Encode", "stageBytes", "installFile"),
	// Generic publicationRedact[T] is checked through its own entry below.
	"internal/mission.RedactPublicationSnapshot":  checkpoint("ValidatePublicationSnapshot", "RedactRecord", "guardWrite"),
	"internal/mission.publicationRedact":          checkpoint("RedactedYAML", "guardWrite"),
	"internal/mission.GuardPublicationSummary":    checkpoint("InvalidText", "DuplicateJSONKey", "decodeJSONGeneric", "guardValue", "RedactRecord", "DeepEqual"),
	"internal/provenance.Repository.BuildSources": checkpoint("validate"),
	"internal/provenance.validate":                checkpoint("LeakRuleFor", "LeakRule", "InvalidText"),
	"internal/provenance.Encode":                  checkpoint("Marshal", "Digest"),
	// These helpers use function-valued rename and Git stdin respectively. The
	// payload arguments are installFile(rel, data) index 1 and
	// stageBytes(ctx, path, data) index 2. Checkpoints pin their implementations;
	// publishLocked guards both summary unions with GuardPublicationSummary.
	"internal/provenance.Publisher.installFile": payloadCheckpoint(1, "CreateLocalTemp", "Write", "Rename"),
	"internal/provenance.Repository.stageBytes": payloadCheckpoint(2, "Read", "git"),

	"internal/repair.Plan.Apply": exempt("opens existing lock files with O_RDWR to tryLock, then deletes explicitly selected obsolete files; writes no new record content"),

	// Self-repair (DES-084). Step 5 archives record-tree trace into the local
	// archive: every payload reaches archiver.install already redacted, by
	// the shared record redactor, the path redactor's Body pass, or the
	// seal's own line guards.
	"internal/autorepair.lockHeld":                    exempt(reasonLock),
	"internal/autorepair.archiver.archiveAndDelete":   exempt("opens the mission-state or audit stream lock to TryLock, then deletes the inventoried original; the archive copy is written by archiver.install"),
	"internal/autorepair.archiver.archiveReflections": exempt("opens the mission-state lock to TryLock, then deletes the legacy aggregate; the envelopes are written by archiver.install"),
	"internal/autorepair.archiver.install":            sink(1, "installs payload argument 1 via ReplaceLocalFile after proving an existing destination is byte-equal; reflections, prompt, jsonl and diagnostic redact and leak-check the bytes first"),
	"internal/autorepair.archiver.reflections":        guardOnly("payload from the legacy aggregate its caller read and archiveReflections inventoried; builds each envelope from the contract's decision and a reflection RedactReflection redacted, then leak-checks the result; the decision is tracked authority already redacted at write", "RedactReflection", "LegacyReflectionEnvelope", "LeakRule", "install"),
	"internal/autorepair.archiver.prompt":             guardOnly("payload from the tracked prompt.md its caller read; installs the Body-redacted prompt, and a consent record that holds only IDs, a digest and publish=false", "Body", "LeakRule", "install"),
	"internal/autorepair.archiver.jsonl":              guardOnly("payload from the tracked jsonl file its caller read; installs lines passed through the seal's line guard, a function value the scan cannot name", "guard", "install"),
	"internal/autorepair.archiver.diagnostic":         checkpoint("Body", "LeakRule", "install"),
	// internal/autorepair: the step and repair locks, the stamp (the repair log
	// rows are above).
	"internal/autorepair.acquire":              exempt("creates and flocks an empty lock file; writes no content"),
	"internal/autorepair.WriteStamp":           guardOnly("redacts the free-text Residual fields with Prose by field assignment, which the scan does not follow, then marshals the stamp into the local zone", "Prose"),
	"internal/autorepair.runConfigFile":        exempt("rename and directory sync only; no content written"),
	"internal/autorepair.deleteSessionsIgnore": exempt("rewrites the user's .gitignore with exact sessions-ignore lines removed; every remaining byte is the user's own, and no value is added that a redactor would need to see"),

	// cmd/ethos.
	"cmd/ethos.editContent":           exempt("identity graph: operator edits an attribute file by hand"),
	"cmd/ethos.ensureLocalExtIgnored": checkpoint("EnsureLocalIgnored"),
	"cmd/ethos.exportSoulSpec":        exempt("out of scope (identity graph): exports identity content to a directory the operator names"),
	"cmd/ethos.writeConfigFile":       exempt("out of scope: .punt-labs/ethos.yaml repo config; payload from the key and value flags the operator typed, or the config file ethos setup built"),
}

// outOfScopePackages are packages whose writes are the identity graph,
// operator-authored configuration, or untracked global state, not mission
// or audit records. A package in neither this list nor writerRegistry
// fails the test when it gains a writer.
var outOfScopePackages = map[string]string{
	"cmd/e2e-attribute":       "developer test tool",
	"internal/attribute":      "operator-authored talents, personalities, writing styles",
	"internal/claudemd":       "import lines in CLAUDE.md",
	"internal/claudesettings": "permission rules in .claude/settings.json",
	"internal/doctor":         "health-check probe files",
	"internal/enable":         "enablement markers, deposited guides, .gitignore lines",
	"internal/githook":        "git hook scripts",
	"internal/identity":       "operator-authored identities and extensions",
	"internal/role":           "operator-authored roles",
	"internal/seed":           "starter content deployed by ethos seed",
	"internal/session":        "session roster: " + reasonGlobal,
	"internal/team":           "operator-authored teams",
	"internal/testhelpers":    "fixture repositories and git shims written under t.TempDir; never a record",
	"internal/vendor":         "vendored team content",
}

// chokePoints are the functions that apply the shared redactor, named by
// package directory and receiver type. A writer in an in-scope package must call
// one of them. A method of the same name on another type, or a function of the
// same name in another package, does not count. The three snapshot functions
// build the --full export's TrackedFile values, and every TrackedFile
// construction in the module is itself checked, so their results are redacted.
var chokePoints = map[string]bool{
	"internal/mission.RedactedYAML":                true,
	"internal/mission.RedactRecord":                true,
	"internal/mission.RedactRecordNotify":          true,
	"internal/mission.RedactedYAMLNotify":          true,
	"internal/mission.Store.prepareTraceSummary":   true,
	"internal/mission.redactYAMLDoc":               true,
	"internal/mission.redactJSONLines":             true,
	"internal/hook.redactToolInput":                true,
	"internal/hook.redactToolInputQuiet":           true,
	"internal/hook.redactReason":                   true,
	"internal/hook.redactLegacyLines":              true,
	"internal/auditimport.RedactLegacyLines":       true,
	"internal/redact.Prose":                        true,
	"internal/mission.PathRedactor.Body":           true,
	"internal/mission.PathRedactor.Content":        true,
	"internal/mission.Store.SnapshotFullTrace":     true,
	"internal/mission.Store.snapshotExportPrompts": true,
	"internal/mission.Store.snapshotExportEvents":  true,
}

// guardPassThrough names the leak guards that return their data argument,
// by index. A guard is a check, not a redactor, so it neither makes raw
// bytes redacted nor raw.
var guardPassThrough = map[string]int{"internal/mission.guardWrite": 1}

var (
	realOnce  sync.Once
	realFuncs map[string]*funcInfo
)

// scanReal scans the repository as it is checked in, once per test binary.
func scanReal(t *testing.T) map[string]*funcInfo {
	t.Helper()
	realOnce.Do(func() {
		realFuncs = scanAllUnits(loadReal(t, filepath.Join("..", ".."), []string{"linux", "darwin", "windows"}, nil))
	})
	require.NotNil(t, realFuncs)
	return realFuncs
}

// TestTrackedWritersAreRedacted replaces the claim that used to sit in
// PathRedactor's doc comment ("every artifact ethos writes into a
// git-tracked tree passes through one of these") with a check.
func TestTrackedWritersAreRedacted(t *testing.T) {
	funcs := scanReal(t)
	require.Greater(t, len(funcs), 500, "scan found implausibly few functions; the load is broken")

	assert.Empty(t, checkWriters(funcs, writerRegistry, outOfScopePackages, chokePoints))
}
