package mission

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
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
//   - `ethos mission export` output (cmd/ethos).
//
// Out of scope, by operator ruling: the identity graph (identities,
// personalities, writing styles, talents, roles, teams, agents),
// generated .claude/agents/*.md, .punt-labs/ethos.yaml and the vendor
// manifests. They carry identity data on purpose; an identity's email is
// its beadle binding and must not be redacted. Those packages are listed
// in outOfScopePackages with that reason, so a package that gains a
// writer without being classified as in or out of scope still fails.
//
// What the rule proves. A function in an in-scope package is a writer if
// it refers to an os file-creating primitive (called or held as a value,
// including in a package-level var), writes to an *os.File it holds (Write,
// WriteString, WriteAt, ReadFrom, io.Copy, io.WriteString), or calls a
// registered sink. An unregistered writer must call a redaction choke point,
// and the data argument of each write (os.WriteFile argument 1, a file write,
// or the index recorded for a sink; a sink without one fails) must be made
// only of choke-point output and literals. A choke point is named by package,
// or by receiver type for a method (chokePoints), so a method of the same
// name on another type does not count. Operands combine as redacted, neutral
// (a literal) or raw: one raw operand of a concatenation, a call or an
// append makes the whole raw. A redacted path in another argument does not
// count. The first argument of x = append(x, ...) is the accumulator and adds
// no bytes. A choke point held in a variable (f := r.Content) counts when f
// is called. A function that opens a file and makes no write the scan
// recognizes fails. A registered checkpoint that writes without a data index
// fails, so each helper that passes a payload on carries its index and its
// callers are checked.
//
// What the rule does not prove. It is intra-function and name-based: it does
// not follow data across calls, and a helper that wraps a choke point but
// returns raw bytes is accepted. It resolves a method by the bare name of its
// receiver type, not its package. It ignores statement order and scope:
// x := Body(b); x = b, and a shadowing redeclaration of x, are not caught,
// because any assignment from a choke point makes a variable not declared
// "var x T" redacted. A field assignment (s.F = Prose(s.F)) and a callback
// are not followed. Writes through fmt.Fprint*, bufio, a json.Encoder or a
// subprocess are not seen. Functions registered exempt, guardOnly or
// downstream skip the per-write check on a reason; each reason is an
// assertion, and the byte tests are the proof: store_redact_test.go,
// migrate_redact_test.go, scrub_redact_test.go, correction_redact_test.go,
// cmd/ethos/redact_test.go and quarantine_test.go. This test makes "a new
// writer was added and nobody routed it through the redactor" a build
// failure instead of a review hope; it does not replace them.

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
	// dataArg is that argument's index. A classSink without one fails.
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
	"internal/hook.copyGateInput":             exempt("copies declared input bytes to the sandbox's private tmpfs solely for verification and execution; never publishes a record"),
	"internal/hook.materializeGateSymlink":    exempt("recreates declared symlinks inside the private sandbox snapshot; never publishes a record"),
	"internal/hook.cloneDarwinGateInput":      exempt("copies declared inputs inside the private sandbox snapshot; never publishes a record"),
	"internal/hook.pinHandoffStripe":          exempt("opens or creates an empty machine-local lock file for flock; writes no payload"),
	"internal/hook.probeDarwinHandoff":        exempt("writes fixed self-test fixture bytes in a private temporary directory; no record content"),
	"internal/hook.writeDarwinHandoffProfile": exempt("writes a private per-run sandbox policy consumed as executable configuration, not as a persisted record"),
	"internal/hook.writeGateResult":           checkpoint("LeakRule"),
	"internal/hook.handoffSystemMemo.save":    guardOnly("saves a machine-local sandbox memo of file paths and stat identities, leak-checked with LeakRule; it is no record", "LeakRule"),
	"internal/hook.handoffRenames":            exempt("copies Git index bytes to a private temporary candidate; no record payload is authored or published, and redacting binary index bytes would corrupt them"),
	"internal/layout.CreateLocalTemp":         exempt("creates an empty 0600 staging file beneath the canonical local root; takes no payload and writes no content; record-writing callers retain their redaction and final-guard obligations"),
	"internal/hook.openEnvFile":               exempt("opens Claude Code's session-local CLAUDE_ENV_FILE solely to append the static export GIT_OPTIONAL_LOCKS=0 line; never publishes a repository record"),
	// This callback-based installer preserves a user-authored Git message, not
	// a captured mission/audit record. Pin its local staging boundary; the real
	// installed-hook tests cover the callback rename and message bytes.
	"internal/hook.installCommitMessage":         checkpoint("CreateLocalTemp"),
	"internal/hook.handoffGitView.materialize":   exempt("writes an exact Git view, including binary pack bytes, into private sandbox staging; it does not author a record"),
	"internal/hook.handoffRuntime.extractLocked": exempt("extracts digest-pinned runtime bytes into a private sandbox tree; redacting them would alter the runtime"),
	"internal/hook.handoffRuntime.fetch":         exempt("streams a published runtime archive to the digest-verified installer, not to a record"),
	"internal/hook.InstallHandoffRuntimeFile":    exempt("streams a local runtime archive to the digest-verified installer, not to a record"),
	"internal/hook.handoffRuntime.install":       exempt("installs the exact digest-pinned runtime archive in the machine-local store; it does not author a record"),
	"internal/hook.handoffData.refresh":          exempt("streams public HTTPS data to the local data installer, not to a record"),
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
	"internal/mission.Store.restoreBytes":                      guardOnly(reasonRollback, "installSavedBytes"),
	"internal/mission.Store.installBytes":                      sink(1, "stages and renames payload argument 1; writeBytesWithOutcome guards it, installSavedBytes restores saved bytes"),
	"internal/mission.Store.AppendReflection":                  guardOnly(reasonRollback+": restoreAtomicFile gets the bytes read from the destination before the failed event; the forward write is writeReflectionsLockedNote's", "writeReflectionsLockedNote", "restoreAtomicFile"),
	"internal/mission.Store.DisclaimDelegation":                guardOnly(reasonRollback+": restoreAtomicFile gets the bytes read from the destination before the failed event; the forward write is DisclaimDelegationRecord's", "DisclaimDelegationRecord", "restoreAtomicFile"),
	"internal/mission.Store.initializeCorrections":             guardOnly("writes a corrections document with no entries: a version, the mission ID and an empty list; it holds no free text"),
	"internal/mission.scrubWrite":                              sink(3, "write step of scrubFile; installScrubbed passes it the bytes scrubContent returned"),
	"internal/mission.installScrubbed":                         sink(2, "hands the scrubbed bytes to scrubWrite; scrubFileOutcome is its caller"),
	"internal/mission.scrubFileOutcome":                        guardOnly("rewrites a record with scrubContent's output: the record redacted by r.Content and redactYAMLDoc, or with only the credential patched; guardWrite checks the result", "guardWrite", "scrubInstall", "installScrubbed"),
	"internal/mission.renameFile":                              exempt("function-valued os.Rename: moves an already staged file; adds no bytes"),
	"internal/mission.scrubInstall":                            sink(2, "installs bytes the scrub has already patched and guarded; callers are the scrub rewrite steps"),
	"internal/mission.finishTrackedTemp":                       exempt("writes TrackedFile.Data into a staging file for writeTrackedTemp, a sink whose callers are checked"),
	"internal/audit.installLocalFile":                          exempt("function-valued os.Link: links an already staged file into place; adds no bytes"),
	"internal/audit.writeFile":                                 sink(1, "function-valued file write used by appendAtFloor and WriteLocalAtomic; its callers pass bytes they were handed, and those callers are checked"),
	"internal/hook.ApplyCommitMessage":                         exempt("passes os.Rename to the commit-message installer; the bytes are the operator's message plus trailer IDs validated against commitMissionID and commitDelegationID"),
	"internal/hook.recordWithheld":                             exempt("writes only a JSON list of int64 timestamps of withheld rows to the machine-local cursors directory; no audit payload"),
	"internal/hook.ensureNewlineBoundary":                      exempt("writes the single byte \\n to terminate a torn audit tail; no payload"),
	"internal/hook.writeAgentFileWithPolicy":                   exempt("generated .claude/agents definition built from identity content, which is operator-authored and out of scope (identity graph)"),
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
	"internal/mission.WriteTrackedFiles":                       checkpoint("writeTrackedFiles"),
	"internal/mission.Store.WriteExportFiles":                  checkpoint("writeTrackedFiles", "finishTrackedTemp"),
	"internal/mission.writeTrackedFiles":                       checkpoint("guardWrite", "stage", "restoreTrackedWith"),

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
	"internal/mission.writeSidecarFile":                 exempt("active-mission and delegation-binding sidecars: IDs, " + reasonGlobal),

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
	"internal/hook.prepareStreamPublication":   guardOnly("publishes only sealed lines the namespace line guard leaves unchanged; a line it would change is withheld and stays in the local archive", "LiveLineGuard", "guard", "CanonicalPayload", "WriteLocalAtomic"),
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
	"internal/audit.writeFileAtomic":   exempt("session tombstone: " + reasonGlobal),
	"internal/audit.ReplaceLocalFile":  payloadCheckpoint(2, "EnsureLocalDir", "replaceAuditFile"),
	"internal/audit.replaceAuditFile":  sink(2, "local staging and atomic installation; callers validate destination class and guard payloads before passing data"),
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
	"internal/audit.recoverUnnamedHeld":            exempt("writes a held-loss record of the held bytes' digest and size only; none of their content, and the bytes are deleted"),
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
	"internal/audit.StagePublication":              exempt("copies Git index bytes to a local candidate and installs that index; no record payload is written by this helper; sealPolicyStream checks the selected record files separately"),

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
	// Generic publicationRedact[T] calls are not visible to the call matcher;
	// assert its own implementation below without changing the scanner.
	"internal/mission.RedactPublicationSnapshot":  checkpoint("ValidatePublicationSnapshot", "RedactRecord", "guardWrite"),
	"internal/mission.publicationRedact":          checkpoint("RedactedYAML", "guardWrite"),
	"internal/mission.GuardPublicationSummary":    checkpoint("InvalidText", "DuplicateJSONKey", "decodeJSONGeneric", "guardValue", "RedactRecord", "DeepEqual"),
	"internal/provenance.Repository.BuildSources": checkpoint("validate"),
	"internal/provenance.validate":                checkpoint("LeakRuleFor", "LeakRule", "InvalidText"),
	"internal/provenance.Encode":                  checkpoint("Marshal", "Digest"),
	// These helpers use function-valued rename and Git stdin respectively,
	// neither of which the os primitive matcher discovers automatically. The
	// payload arguments are installFile(rel, data) index 1 and
	// stageBytes(ctx, path, data) index 2. Checkpoints pin their implementations;
	// publishLocked guards both summary unions with GuardPublicationSummary.
	"internal/provenance.Publisher.installFile": payloadCheckpoint(1, "CreateLocalTemp", "Write", "rename"),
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
	"internal/autorepair.archiver.reflections":        guardOnly("builds each envelope from the contract's decision and a reflection RedactReflection redacted, then leak-checks the result; the decision is tracked authority already redacted at write", "RedactReflection", "LegacyReflectionEnvelope", "LeakRule", "install"),
	"internal/autorepair.archiver.prompt":             guardOnly("installs the Body-redacted prompt, and a consent record that holds only IDs, a digest and publish=false", "Body", "LeakRule", "install"),
	"internal/autorepair.archiver.jsonl":              guardOnly("installs lines passed through the seal's line guard, a function value the scan cannot name", "guard", "install"),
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
	"cmd/ethos.writeConfigFile":       exempt("out of scope: .punt-labs/ethos.yaml repo config"),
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

// chokePoints are the functions that apply the shared redactor. A writer
// in an in-scope package must call one of them. A function is named by its
// qualified name, "<dir>.<Func>", so a function of another package or another
// type that happens to be called Content does not count; a method is named
// "<Type>.<Method>" and counts only on a receiver the scan can show to be of
// that type (a parameter, a receiver, a struct field, or the result of a
// constructor in redactorConstructors).
var chokePoints = map[string]bool{
	"internal/mission.RedactedYAML":          true,
	"internal/mission.RedactRecord":          true,
	"internal/mission.RedactRecordNotify":    true,
	"internal/mission.RedactedYAMLNotify":    true,
	"Store.prepareTraceSummary":              true,
	"internal/mission.redactYAMLDoc":         true,
	"internal/mission.redactJSONLines":       true,
	"internal/hook.redactToolInput":          true,
	"internal/hook.redactToolInputQuiet":     true,
	"internal/hook.redactReason":             true,
	"internal/hook.redactLegacyLines":        true,
	"internal/auditimport.RedactLegacyLines": true,
	"internal/redact.Prose":                  true,
	"PathRedactor.Body":                      true,
	"PathRedactor.Content":                   true,
}

// guardPassThrough names the leak guards that return their data argument,
// by index. A guard is a check, not a redactor, so it neither makes raw
// bytes redacted nor raw.
var guardPassThrough = map[string]int{"internal/mission.guardWrite": 1}

// redactorConstructors names, as "<dir>.<Func>", the functions whose first
// result is a value of the named type, so a variable assigned from one has
// that type. A constructor of the same name in another package earns nothing.
var redactorConstructors = map[string]string{"internal/mission.NewPathRedactor": "PathRedactor"}

// osWritePrims are the os functions that create or move a file. Any
// reference to one counts as a write, called or held as a value.
var osWritePrims = map[string]bool{
	"WriteFile": true, "OpenFile": true, "Create": true, "CreateTemp": true,
	"Rename": true, "Symlink": true, "Link": true, "Truncate": true,
}

// moduleDir is the import path prefix of this module's packages.
const moduleDir = "github.com/punt-labs/ethos/v4/"

type callSite struct {
	name string // bare name of the callee
	qual string // "<dir>.<Func>", "<Type>.<Method>", or "" when the callee cannot be named
	os   bool   // a call to os.<name>
	io   bool   // a call to io.<name>
	recv ast.Expr
	args []ast.Expr
}

type funcInfo struct {
	key     string
	prims   bool                         // refers to an os write primitive, called or not
	opens   bool                         // opens a file: os.OpenFile, Create or CreateTemp
	callees map[string]bool              // bare names of every function it calls
	calls   []callSite                   // every call, with its arguments
	quals   map[*ast.CallExpr]string     // qualified callee of each call
	assigns map[string][]ast.Expr        // local name -> every expression assigned to it
	zero    map[string]bool              // local names declared "var x T" with no value
	types   map[string]string            // local name -> bare type name, where the scan can tell
	files   map[string]bool              // local names that hold an *os.File
	fields  map[string]map[string]string // struct type -> field -> bare type name (shared)
}

// scanFuncs parses sources (path relative to the repo root -> content)
// and returns every function keyed "<dir>.<Func>" or "<dir>.<Type>.<Method>".
func scanFuncs(t *testing.T, sources map[string]string) map[string]*funcInfo {
	t.Helper()
	out := map[string]*funcInfo{}
	fset := token.NewFileSet()
	type parsed struct {
		f       *ast.File
		dir     string
		imports map[string]string // alias -> directory of the package, or the import path outside the module
	}
	var files []parsed
	fields := map[string]map[string]string{}
	for path, src := range sources {
		f, err := parser.ParseFile(fset, path, src, 0)
		require.NoError(t, err, path)
		p := parsed{f: f, dir: filepath.ToSlash(filepath.Dir(path)), imports: map[string]string{}}
		for _, imp := range f.Imports {
			ip := strings.Trim(imp.Path.Value, `"`)
			alias := ip[strings.LastIndex(ip, "/")+1:]
			if imp.Name != nil {
				alias = imp.Name.Name
			}
			p.imports[alias] = strings.TrimPrefix(ip, moduleDir)
		}
		files = append(files, p)
		noteStructFields(f, fields)
	}
	for _, p := range files {
		for _, d := range p.f.Decls {
			switch d := d.(type) {
			case *ast.FuncDecl:
				if d.Body == nil {
					continue
				}
				name := d.Name.Name
				fi := newFuncInfo(fields)
				if d.Recv != nil && len(d.Recv.List) > 0 {
					rt := d.Recv.List[0]
					name = recvName(rt.Type) + "." + name
					for _, id := range rt.Names {
						fi.types[id.Name] = typeName(rt.Type)
					}
				}
				fi.key = p.dir + "." + name
				noteParams(fi, d.Type.Params)
				fi.scan(p.dir, p.imports, d.Body)
				mergeFunc(out, fi)
			case *ast.GenDecl:
				// A package-level var or const holds code too: a func literal
				// that writes, or a write primitive held as a value.
				for _, spec := range d.Specs {
					vs, ok := spec.(*ast.ValueSpec)
					if !ok || len(vs.Values) == 0 {
						continue
					}
					// "var a, b = f, g" declares two functions: record each name
					// with its own initializer, so a writer is not hidden behind
					// an exempt neighbour. With one multi-value initializer
					// every name shares it.
					for i, name := range vs.Names {
						fi := newFuncInfo(fields)
						fi.key = p.dir + "." + name.Name
						if len(vs.Values) == len(vs.Names) {
							fi.scan(p.dir, p.imports, vs.Values[i])
						} else {
							for _, v := range vs.Values {
								fi.scan(p.dir, p.imports, v)
							}
						}
						mergeFunc(out, fi)
					}
				}
			}
		}
	}
	return out
}

func newFuncInfo(fields map[string]map[string]string) *funcInfo {
	return &funcInfo{
		callees: map[string]bool{}, quals: map[*ast.CallExpr]string{}, assigns: map[string][]ast.Expr{},
		zero: map[string]bool{}, types: map[string]string{}, files: map[string]bool{}, fields: fields,
	}
}

// mergeFunc adds fi to out. Platform-split files define the same function
// twice; merging them keeps neither build's body invisible.
func mergeFunc(out map[string]*funcInfo, fi *funcInfo) {
	prev, ok := out[fi.key]
	if !ok {
		out[fi.key] = fi
		return
	}
	prev.prims = prev.prims || fi.prims
	prev.opens = prev.opens || fi.opens
	for c := range fi.callees {
		prev.callees[c] = true
	}
	prev.calls = append(prev.calls, fi.calls...)
	for n, q := range fi.quals {
		prev.quals[n] = q
	}
	for k, v := range fi.assigns {
		prev.assigns[k] = append(prev.assigns[k], v...)
	}
	for k := range fi.zero {
		prev.zero[k] = true
	}
	for k, v := range fi.types {
		prev.types[k] = v
	}
	for k := range fi.files {
		prev.files[k] = true
	}
}

// noteStructFields records, for each struct type of f, the bare type name of
// each field, so a call on a.red can be traced to the type of red.
func noteStructFields(f *ast.File, fields map[string]map[string]string) {
	for _, d := range f.Decls {
		gd, ok := d.(*ast.GenDecl)
		if !ok {
			continue
		}
		for _, spec := range gd.Specs {
			ts, ok := spec.(*ast.TypeSpec)
			if !ok {
				continue
			}
			st, ok := ts.Type.(*ast.StructType)
			if !ok {
				continue
			}
			if fields[ts.Name.Name] == nil {
				fields[ts.Name.Name] = map[string]string{}
			}
			for _, fl := range st.Fields.List {
				for _, id := range fl.Names {
					fields[ts.Name.Name][id.Name] = typeName(fl.Type)
				}
			}
		}
	}
}

// typeName is the bare name of a type expression: *mission.PathRedactor is
// PathRedactor; os.File is "File" and a pointer to it is also recognised by
// isOSFile.
func typeName(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.StarExpr:
		return typeName(x.X)
	case *ast.Ident:
		return x.Name
	case *ast.SelectorExpr:
		return x.Sel.Name
	case *ast.IndexExpr:
		return typeName(x.X)
	}
	return ""
}

// isOSFile reports whether e is os.File or *os.File.
func isOSFile(e ast.Expr) bool {
	if s, ok := e.(*ast.StarExpr); ok {
		e = s.X
	}
	sel, ok := e.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	x, ok := sel.X.(*ast.Ident)
	return ok && x.Name == "os" && sel.Sel.Name == "File"
}

func noteParams(fi *funcInfo, params *ast.FieldList) {
	if params == nil {
		return
	}
	for _, p := range params.List {
		for _, id := range p.Names {
			if tn := typeName(p.Type); tn != "" {
				fi.types[id.Name] = tn
			}
			if isOSFile(p.Type) {
				fi.files[id.Name] = true
			}
		}
	}
}

// scan walks node, which is the body of a function or the value of a
// package-level var, and fills fi.
func (fi *funcInfo) scan(dir string, imports map[string]string, node ast.Node) {
	ast.Inspect(node, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncLit:
			noteParams(fi, n.Type.Params)
		case *ast.AssignStmt:
			noteAssign(fi, n.Lhs, n.Rhs)
			fi.noteTypes(dir, imports, n.Lhs, n.Rhs)
		case *ast.RangeStmt:
			noteAssign(fi, []ast.Expr{n.Key, n.Value}, []ast.Expr{n.X})
		case *ast.ValueSpec:
			lhs := make([]ast.Expr, len(n.Names))
			for i, id := range n.Names {
				lhs[i] = id
				if n.Type != nil {
					if tn := typeName(n.Type); tn != "" {
						fi.types[id.Name] = tn
					}
					if isOSFile(n.Type) {
						fi.files[id.Name] = true
					}
				}
			}
			noteAssign(fi, lhs, n.Values)
			fi.noteTypes(dir, imports, lhs, n.Values)
			if len(n.Values) == 0 {
				for _, id := range n.Names {
					fi.zero[id.Name] = true
				}
			}
		case *ast.SelectorExpr:
			// A reference counts, called or held as a value: wf := os.WriteFile.
			if x, ok := n.X.(*ast.Ident); ok && x.Name == "os" && osWritePrims[n.Sel.Name] {
				fi.prims = true
				fi.opens = fi.opens || n.Sel.Name == "OpenFile" || n.Sel.Name == "Create" || n.Sel.Name == "CreateTemp"
			}
		case *ast.CallExpr:
			cs := callSite{args: n.Args}
			fun := n.Fun
			switch f := fun.(type) {
			case *ast.IndexExpr: // an explicit instantiation, F[T](...)
				fun = f.X
			case *ast.IndexListExpr:
				fun = f.X
			}
			switch fn := fun.(type) {
			case *ast.Ident:
				cs.name = fn.Name
				cs.qual = dir + "." + fn.Name
			case *ast.SelectorExpr:
				cs.name, cs.recv = fn.Sel.Name, fn.X
				if x, ok := fn.X.(*ast.Ident); ok {
					if tn := fi.types[x.Name]; tn != "" {
						cs.qual = tn + "." + fn.Sel.Name
					} else if target, imported := imports[x.Name]; imported {
						cs.qual = target + "." + fn.Sel.Name
						cs.os = target == "os"
						cs.io = target == "io"
					}
				} else if tn := fi.typeOf(fn.X); tn != "" {
					cs.qual = tn + "." + fn.Sel.Name
				}
			}
			if cs.name != "" {
				fi.callees[cs.name] = true
				fi.calls = append(fi.calls, cs)
				fi.quals[n] = cs.qual
			}
		}
		return true
	})
}

// typeOf is the bare type name of e where the scan can tell: a local with a
// known type, or a field of one.
func (fi *funcInfo) typeOf(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.Ident:
		return fi.types[x.Name]
	case *ast.ParenExpr:
		return fi.typeOf(x.X)
	case *ast.StarExpr:
		return fi.typeOf(x.X)
	case *ast.SelectorExpr:
		if base := fi.typeOf(x.X); base != "" {
			return fi.fields[base][x.Sel.Name]
		}
	}
	return ""
}

// noteTypes records the types and files that an assignment shows: a composite
// literal, a constructor in redactorConstructors, and os.OpenFile, Create or
// CreateTemp for a file.
func (fi *funcInfo) noteTypes(dir string, imports map[string]string, lhs, rhs []ast.Expr) {
	if len(lhs) == 0 {
		return
	}
	first, ok := lhs[0].(*ast.Ident)
	if !ok || len(rhs) == 0 {
		return
	}
	r := rhs[0]
	if u, ok := r.(*ast.UnaryExpr); ok {
		r = u.X
	}
	switch x := r.(type) {
	case *ast.CompositeLit:
		if tn := typeName(x.Type); tn != "" {
			fi.types[first.Name] = tn
		}
	case *ast.CallExpr:
		switch fn := x.Fun.(type) {
		case *ast.Ident:
			if tn := redactorConstructors[dir+"."+fn.Name]; tn != "" {
				fi.types[first.Name] = tn
			}
		case *ast.SelectorExpr:
			if tn := redactorConstructors[selectorPkg(fn, imports)+"."+fn.Sel.Name]; tn != "" {
				fi.types[first.Name] = tn
			}
			if p, ok := fn.X.(*ast.Ident); ok && p.Name == "os" &&
				(fn.Sel.Name == "OpenFile" || fn.Sel.Name == "Create" || fn.Sel.Name == "CreateTemp") {
				fi.files[first.Name] = true
			}
		}
	}
}

// selectorPkg returns the package directory that the qualifier of fn names,
// or "" when the qualifier is not an imported package.
func selectorPkg(fn *ast.SelectorExpr, imports map[string]string) string {
	if p, ok := fn.X.(*ast.Ident); ok {
		return imports[p.Name]
	}
	return ""
}

// noteAssign records, for each identifier on the left, the expression
// assigned to it: its own right-hand side, or the sole call it unpacks.
func noteAssign(fi *funcInfo, lhs, rhs []ast.Expr) {
	for i, l := range lhs {
		id, ok := l.(*ast.Ident)
		if !ok {
			continue
		}
		switch {
		case len(rhs) == len(lhs):
			fi.assigns[id.Name] = append(fi.assigns[id.Name], rhs[i])
		case len(rhs) == 1:
			fi.assigns[id.Name] = append(fi.assigns[id.Name], rhs[0])
		}
	}
}

// flow says where the bytes of an expression come from.
type flow int

const (
	flowNeutral  flow = iota // a literal: it adds no caller data
	flowRedacted             // produced by a choke point
	flowRaw                  // anything else: a parameter, a field, an unredacted call
)

// join is the flow of an expression made of two parts: raw if either part is
// raw, else redacted if either is, else neutral. A redacted operand does not
// excuse a raw one beside it.
func join(a, b flow) flow {
	if a == flowRaw || b == flowRaw {
		return flowRaw
	}
	if a == flowRedacted || b == flowRedacted {
		return flowRedacted
	}
	return flowNeutral
}

func joinAll(es []ast.Expr, fi *funcInfo, choke map[string]bool, path map[string]bool) flow {
	f := flowNeutral
	for _, a := range es {
		f = join(f, exprFlow(a, fi, choke, path))
	}
	return f
}

// redacted reports whether the bytes of e come from a choke point and from
// nothing else but literals: every operand of a concatenation, every argument
// of a call that is not itself a choke point, and every element of an append
// must be redacted or a literal. Local variables are followed to what is
// assigned to them. path holds the variables being resolved now, to stop
// cycles.
func redacted(e ast.Expr, fi *funcInfo, choke map[string]bool, path map[string]bool) bool {
	return exprFlow(e, fi, choke, path) == flowRedacted
}

func exprFlow(e ast.Expr, fi *funcInfo, choke map[string]bool, path map[string]bool) flow {
	switch x := e.(type) {
	case *ast.BasicLit:
		return flowNeutral
	case *ast.Ident:
		switch x.Name {
		case "nil", "true", "false":
			return flowNeutral
		}
		return identFlow(x.Name, fi, choke, path)
	case *ast.ParenExpr:
		return exprFlow(x.X, fi, choke, path)
	case *ast.StarExpr:
		return exprFlow(x.X, fi, choke, path)
	case *ast.UnaryExpr:
		return exprFlow(x.X, fi, choke, path)
	case *ast.BinaryExpr:
		return join(exprFlow(x.X, fi, choke, path), exprFlow(x.Y, fi, choke, path))
	case *ast.IndexExpr:
		return exprFlow(x.X, fi, choke, path)
	case *ast.SliceExpr:
		return exprFlow(x.X, fi, choke, path)
	case *ast.TypeAssertExpr:
		return exprFlow(x.X, fi, choke, path)
	case *ast.KeyValueExpr:
		return exprFlow(x.Value, fi, choke, path)
	case *ast.CompositeLit:
		return joinAll(x.Elts, fi, choke, path)
	case *ast.FuncLit:
		return flowNeutral
	case *ast.CallExpr:
		if choke[fi.quals[x]] {
			return flowRedacted
		}
		// A guard returns its data argument, checked or not changed: it
		// redacts nothing, so the result is as redacted as that argument.
		if i, ok := guardPassThrough[fi.quals[x]]; ok && i < len(x.Args) {
			return exprFlow(x.Args[i], fi, choke, path)
		}
		// A choke point held as a function value (f := r.Content) is
		// redacted when f is called.
		if id, ok := x.Fun.(*ast.Ident); ok && fi.holdsChoke(id.Name, choke) {
			return flowRedacted
		}
		// A conversion, append or any other call: the result is as redacted
		// as its arguments, all of them.
		return joinAll(x.Args, fi, choke, path)
	}
	return flowRaw
}

// holdsChoke reports whether the local name is assigned a choke point as a
// value, without calling it.
func (fi *funcInfo) holdsChoke(name string, choke map[string]bool) bool {
	for _, a := range fi.assigns[name] {
		if s, ok := a.(*ast.SelectorExpr); ok {
			if tn := fi.typeOf(s.X); tn != "" && choke[tn+"."+s.Sel.Name] {
				return true
			}
		}
	}
	return false
}

// identFlow is the flow of the local variable name. A variable declared
// "var x T" is as redacted as all its assignments together; any other is
// redacted if some assignment is. A name with no assignment is a parameter or
// a package-level value, and is raw.
func identFlow(name string, fi *funcInfo, choke map[string]bool, path map[string]bool) flow {
	if path[name] {
		return flowNeutral
	}
	path[name] = true
	defer delete(path, name)

	as := fi.assigns[name]
	if len(as) == 0 {
		return flowRaw
	}
	if fi.zero[name] {
		f := flowNeutral
		for _, a := range as {
			f = join(f, assignFlow(name, a, fi, choke, path))
		}
		return f
	}
	for _, a := range as {
		if assignFlow(name, a, fi, choke, path) == flowRedacted {
			return flowRedacted
		}
	}
	return flowRaw
}

// assignFlow is the flow of the expression a, assigned to name. In
// name = append(name, ...) the first argument is name itself, which adds no
// bytes; only the rest count.
func assignFlow(name string, a ast.Expr, fi *funcInfo, choke map[string]bool, path map[string]bool) flow {
	if c, ok := a.(*ast.CallExpr); ok {
		if fn, ok := c.Fun.(*ast.Ident); ok && fn.Name == "append" && len(c.Args) > 0 {
			if id, ok := c.Args[0].(*ast.Ident); ok && id.Name == name {
				return joinAll(c.Args[1:], fi, choke, path)
			}
		}
	}
	return exprFlow(a, fi, choke, path)
}

func recvName(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.StarExpr:
		return recvName(x.X)
	case *ast.Ident:
		return x.Name
	case *ast.IndexExpr:
		return recvName(x.X)
	}
	return "?"
}

func bareName(key string) string {
	if i := strings.LastIndex(key, "."); i >= 0 {
		return key[i+1:]
	}
	return key
}

func keyDir(key string) string {
	// "<dir>.<Func>" or "<dir>.<Type>.<Method>": dir ends before the first
	// '.' that follows the last '/'.
	slash := strings.LastIndex(key, "/")
	dot := strings.Index(key[slash+1:], ".")
	return key[:slash+1+dot]
}

// dataArgIndex reports whether cs writes bytes to disk through os.WriteFile
// or a registered sink, and which argument carries them.
func dataArgIndex(cs callSite, fi *funcInfo, sinks map[string]writerEntry) (int, bool) {
	if cs.os && cs.name == "WriteFile" {
		return 1, true
	}
	if e, ok := sinks[cs.name]; ok {
		return e.dataArg, true
	}
	if id, ok := cs.recv.(*ast.Ident); ok && fi.files[id.Name] {
		switch cs.name {
		case "Write", "WriteString", "WriteAt", "ReadFrom":
			return 0, true
		}
	}
	if cs.io && len(cs.args) > 0 {
		if id, ok := cs.args[0].(*ast.Ident); ok && fi.files[id.Name] {
			switch cs.name {
			case "Copy", "CopyN", "CopyBuffer", "WriteString":
				return 1, true
			}
		}
	}
	return 0, false
}

// callsChoke reports whether fi calls a choke point anywhere.
func callsChoke(fi *funcInfo, choke map[string]bool) bool {
	for _, q := range fi.quals {
		if choke[q] {
			return true
		}
	}
	return false
}

// checkWriters returns one message per violation of the coverage
// invariant over funcs.
func checkWriters(funcs map[string]*funcInfo, registry map[string]writerEntry, exemptPkgs map[string]string, choke map[string]bool) []string {
	var bad []string

	sinks := map[string]writerEntry{}
	for k, e := range registry {
		if e.class == classSink || e.hasDataArg {
			sinks[bareName(k)] = e
		}
	}

	// A function is a writer when it refers to an os write primitive, calls a
	// registered sink, or writes to a file it holds.
	writers := map[string]bool{}
	for k, fi := range funcs {
		if _, ok := exemptPkgs[keyDir(k)]; ok {
			continue
		}
		if fi.prims {
			writers[k] = true
			continue
		}
		for _, cs := range fi.calls {
			if _, ok := dataArgIndex(cs, fi, sinks); ok {
				writers[k] = true
			}
		}
	}

	// An unregistered writer, and a registered checkpoint that is not a
	// pass-through of a payload argument, must build the bytes it writes from
	// a choke point. A checkpoint registered with a data-argument index is
	// checked at its callers instead.
	for k := range writers {
		fi := funcs[k]
		e, registered := registry[k]
		if registered && (e.class != classCheckpoint || e.hasDataArg) {
			continue
		}
		if !registered && !callsChoke(fi, choke) {
			bad = append(bad, fmt.Sprintf(
				"writer %s calls no redaction choke point: build its content with mission.RedactedYAML or mission.RedactRecord, or register it as a sink, downstream or exempt with a reason", k))
			continue
		}
		// Presence is not enough: each write must itself be fed by a
		// choke point, or one redacted file excuses an unredacted one.
		recognized := false
		for _, cs := range fi.calls {
			idx, isWrite := dataArgIndex(cs, fi, sinks)
			if !isWrite {
				continue
			}
			recognized = true
			if idx >= len(cs.args) || !redacted(cs.args[idx], fi, choke, map[string]bool{}) {
				bad = append(bad, fmt.Sprintf(
					"writer %s: the %s call's data argument is not fed by a redaction choke point; redact the bytes it writes", k, cs.name))
			}
		}
		if fi.opens && !recognized {
			bad = append(bad, fmt.Sprintf(
				"writer %s opens a file but no write to it is one the scan recognizes (Write, WriteString, WriteAt, ReadFrom, io.Copy, io.WriteString); register it with a reason", k))
		}
	}

	for k, e := range registry {
		fi, exists := funcs[k]
		if !exists {
			bad = append(bad, fmt.Sprintf("stale registry entry %s: no such function", k))
			continue
		}
		if e.class != classCheckpoint && !writers[k] {
			bad = append(bad, fmt.Sprintf("stale registry entry %s: no longer writes a file or calls a sink", k))
		}
		if e.class == classSink && !e.hasDataArg {
			bad = append(bad, fmt.Sprintf("sink %s has no data-argument index; register it with sink(index, reason)", k))
		}
		if e.class != classCheckpoint && strings.TrimSpace(e.reason) == "" {
			bad = append(bad, fmt.Sprintf("registry entry %s has no reason", k))
		}
		switch e.class {
		case classCheckpoint, classGuardOnly:
			for _, c := range e.calls {
				if !fi.callees[c] {
					bad = append(bad, fmt.Sprintf("%s is registered as redacting but does not call %s", k, c))
				}
			}
		case classDownstream:
			via := keyDir(k) + "." + e.via
			vfi, vok := funcs[via]
			vreg, vregOK := registry[via]
			redactsHere := vok && (vregOK && (vreg.class == classCheckpoint || vreg.class == classGuardOnly))
			if vok {
				redactsHere = redactsHere || callsChoke(vfi, choke)
			}
			if !redactsHere {
				bad = append(bad, fmt.Sprintf("%s is downstream of %s, which neither calls a redaction choke point nor is a registered checkpoint", k, via))
			}
			var callers []string
			for ck, cfi := range funcs {
				if cfi.callees[bareName(k)] {
					callers = append(callers, ck)
				}
			}
			sort.Strings(callers)
			if len(callers) != 1 || callers[0] != via {
				bad = append(bad, fmt.Sprintf("%s must have %s as its only caller, has %v", k, via, callers))
			}
		}
	}
	sort.Strings(bad)
	return bad
}

// loadSources reads every non-test .go file under the packages that can
// write into a tracked tree.
func loadSources(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, top := range []string{"cmd", "internal", "plugin"} {
		err := filepath.WalkDir(filepath.Join(root, top), func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return nil
			}
			b, rerr := os.ReadFile(p)
			if rerr != nil {
				return rerr
			}
			rel, rerr := filepath.Rel(root, p)
			if rerr != nil {
				return rerr
			}
			out[filepath.ToSlash(rel)] = string(b)
			return nil
		})
		require.NoError(t, err)
	}
	return out
}

// badImports reports every import the writer scan cannot see through:
// io/ioutil (a second spelling of the os write primitives) and an os
// import under any other name (an alias, a dot or a blank import), which
// hides os.WriteFile from the call matcher.
func badImports(t *testing.T, sources map[string]string) []string {
	t.Helper()
	var bad []string
	fset := token.NewFileSet()
	for path, src := range sources {
		f, err := parser.ParseFile(fset, path, src, parser.ImportsOnly)
		require.NoError(t, err, path)
		for _, imp := range f.Imports {
			p := strings.Trim(imp.Path.Value, `"`)
			switch {
			case p == "io/ioutil":
				bad = append(bad, path+": imports io/ioutil; use os")
			case p == "os" && imp.Name != nil:
				bad = append(bad, fmt.Sprintf("%s: imports os as %s; import it unaliased so the writer scan sees it", path, imp.Name.Name))
			}
		}
	}
	sort.Strings(bad)
	return bad
}

func TestScannedSourcesImportOsPlainly(t *testing.T) {
	assert.Empty(t, badImports(t, loadSources(t, filepath.Join("..", ".."))))
}

func TestBadImports_Mutants(t *testing.T) {
	get := func(src string) []string {
		return badImports(t, map[string]string{"internal/p/p.go": src})
	}
	assert.Empty(t, get("package p\nimport \"os\"\n"))
	assert.Empty(t, get("package p\nimport (\n\t\"fmt\"\n\t\"os/exec\"\n)\n"))
	require.Len(t, get("package p\nimport \"io/ioutil\"\n"), 1)
	got := get("package p\nimport o \"os\"\n")
	require.Len(t, got, 1)
	assert.Contains(t, got[0], "imports os as o")
	assert.Len(t, get("package p\nimport . \"os\"\n"), 1)
	assert.Len(t, get("package p\nimport _ \"os\"\n"), 1)
}

// TestTrackedWritersAreRedacted replaces the claim that used to sit in
// PathRedactor's doc comment ("every artifact ethos writes into a
// git-tracked tree passes through one of these") with a check.
func TestTrackedWritersAreRedacted(t *testing.T) {
	funcs := scanFuncs(t, loadSources(t, filepath.Join("..", "..")))
	require.Greater(t, len(funcs), 500, "scan found implausibly few functions; the walk is broken")

	assert.Empty(t, checkWriters(funcs, writerRegistry, outOfScopePackages, chokePoints))
}

// TestCheckWriters_Mutants proves the checker fails when it should: a
// stray WriteFile, a stray caller of a sink, a redactor call removed
// from a writer, a hollowed-out choke point, a stale entry, and a
// downstream entry with a second caller.
func TestCheckWriters_Mutants(t *testing.T) {
	const base = `package p
import "os"
func RedactRecord(s string) string { return s }
func Inner(b []byte) error { return os.WriteFile("x", b, 0o600) }
func WriteRecord(s string) error { return Inner([]byte(RedactRecord(s))) }
func Lock() error { _, err := os.OpenFile("l", 0, 0); return err }
`
	choke := map[string]bool{"internal/p.RedactRecord": true}
	registry := func() map[string]writerEntry {
		return map[string]writerEntry{
			"internal/p.Inner":        sink(0, "test sink"),
			"internal/p.Lock":         exempt("lock"),
			"internal/p.RedactRecord": checkpoint(),
		}
	}
	run := func(src string, reg map[string]writerEntry) []string {
		return checkWriters(scanFuncs(t, map[string]string{"internal/p/p.go": src}), reg, nil, choke)
	}

	t.Run("baseline passes", func(t *testing.T) {
		assert.Empty(t, run(base, registry()))
	})

	t.Run("a stray WriteFile fails", func(t *testing.T) {
		src := base + "\nfunc Stray(b []byte) error { return os.WriteFile(\"y\", b, 0o600) }\n"
		got := run(src, registry())
		require.Len(t, got, 1)
		assert.Contains(t, got[0], "writer internal/p.Stray calls no redaction choke point")
	})

	t.Run("a stray os.Create fails", func(t *testing.T) {
		src := base + "\nfunc Stray() { os.Create(\"y\") }\n"
		got := run(src, registry())
		require.Len(t, got, 1)
		assert.Contains(t, got[0], "internal/p.Stray")
	})

	t.Run("a stray caller of a sink fails", func(t *testing.T) {
		src := base + "\nfunc Stray(b []byte) error { return Inner(b) }\n"
		got := run(src, registry())
		require.Len(t, got, 1)
		assert.Contains(t, got[0], "internal/p.Stray")
	})

	t.Run("removing the redactor call from a writer fails", func(t *testing.T) {
		src := strings.Replace(base, "Inner([]byte(RedactRecord(s)))", "Inner([]byte(s))", 1)
		got := run(src, registry())
		require.Len(t, got, 1)
		assert.Contains(t, got[0], "internal/p.WriteRecord calls no redaction choke point")
	})

	t.Run("hollowing out a choke point fails", func(t *testing.T) {
		reg := registry()
		reg["internal/p.RedactRecord"] = checkpoint("NewPathRedactor")
		got := run(base, reg)
		require.Len(t, got, 1)
		assert.Contains(t, got[0], "RedactRecord is registered as redacting but does not call NewPathRedactor")
	})

	t.Run("a stale entry fails", func(t *testing.T) {
		reg := registry()
		reg["internal/p.Gone"] = exempt("was a lock")
		got := run(base, reg)
		require.Len(t, got, 1)
		assert.Contains(t, got[0], "stale registry entry internal/p.Gone")
	})

	t.Run("an exempt entry that no longer writes fails", func(t *testing.T) {
		src := strings.Replace(base, `_, err := os.OpenFile("l", 0, 0); return err`, `return nil`, 1)
		got := run(src, registry())
		require.Len(t, got, 1)
		assert.Contains(t, got[0], "no longer writes")
	})

	t.Run("a reasonless exemption fails", func(t *testing.T) {
		reg := registry()
		reg["internal/p.Lock"] = exempt("")
		got := run(base, reg)
		require.Len(t, got, 1)
		assert.Contains(t, got[0], "has no reason")
	})

	t.Run("downstream needs its single registered caller", func(t *testing.T) {
		reg := registry()
		reg["internal/p.Inner"] = downstream("WriteRecord", "only WriteRecord calls it")
		reg["internal/p.WriteRecord"] = checkpoint("RedactRecord")
		assert.Empty(t, run(base, reg))
		src := base + "\nfunc Other(b []byte) { _ = Inner(b) }\n"
		got := strings.Join(run(src, reg), "\n")
		assert.Contains(t, got, "must have internal/p.WriteRecord as its only caller")
	})

	t.Run("a body-only writer passes only through Body or Content", func(t *testing.T) {
		src := base + "\nfunc Prompt(b []byte) error { return Inner(Body(b)) }\nfunc Body(b []byte) []byte { return b }\n"
		got := checkWriters(scanFuncs(t, map[string]string{"internal/p/p.go": src}), registry(), nil,
			map[string]bool{"internal/p.RedactRecord": true, "internal/p.Body": true})
		assert.Empty(t, got)
		got = checkWriters(scanFuncs(t, map[string]string{"internal/p/p.go": src}), registry(), nil, choke)
		require.Len(t, got, 1)
		assert.Contains(t, got[0], "internal/p.Prompt")
	})

	t.Run("one redacted write does not excuse an unredacted one", func(t *testing.T) {
		const skeleton = `
func Body(b []byte) []byte { return b }
func Skeleton(body []byte, y string) error {
	if err := os.WriteFile("prompt.md", PROMPT, 0o600); err != nil {
		return err
	}
	data := RedactRecord(y)
	return Inner([]byte(data))
}
`
		chokeBody := map[string]bool{"internal/p.RedactRecord": true, "internal/p.Body": true}
		runBody := func(src string) []string {
			return checkWriters(scanFuncs(t, map[string]string{"internal/p/p.go": src}), registry(), nil, chokeBody)
		}
		got := runBody(base + strings.Replace(skeleton, "PROMPT", "body", 1))
		require.Len(t, got, 1)
		assert.Contains(t, got[0], "internal/p.Skeleton: the WriteFile call's data argument is not fed by a redaction choke point")
		assert.Empty(t, runBody(base+strings.Replace(skeleton, "PROMPT", "Body(body)", 1)))
		viaVar := strings.Replace(skeleton, "if err := os.WriteFile", "pb := Body(body)\n\tif err := os.WriteFile", 1)
		assert.Empty(t, runBody(base+strings.Replace(viaVar, "PROMPT", "pb", 1)))
	})

	t.Run("a redacted path does not excuse raw bytes", func(t *testing.T) {
		stray := func(body string) []string {
			return run(base+"\nfunc Stray(name string, dir string, b []byte) error {\n"+body+"\n}\n", registry())
		}
		got := stray(`return os.WriteFile(RedactRecord(name), b, 0o600)`)
		require.Len(t, got, 1)
		assert.Contains(t, got[0], "internal/p.Stray: the WriteFile call's data argument is not fed")
		got = stray(`return Inner(append([]byte(RedactRecord(dir)), b...))`)
		require.Len(t, got, 1)
		assert.Contains(t, got[0], "internal/p.Stray: the Inner call's data argument is not fed")
		assert.Empty(t, stray(`return os.WriteFile(name, []byte(RedactRecord(dir)), 0o600)`))
		assert.Empty(t, stray(`return Inner(append([]byte(RedactRecord(dir)), RedactRecord(name)...))`))
	})

	t.Run("an accumulator is as redacted as what is appended to it", func(t *testing.T) {
		acc := func(elem string) []string {
			return run(base+"\nfunc Stray(name string, b []byte) error {\n\tvar out []byte\n\tout = append(out, "+elem+"...)\n\treturn Inner(out)\n}\n", registry())
		}
		assert.Empty(t, acc(`[]byte(RedactRecord(name))`))
		got := acc(`b`)
		require.Len(t, got, 1)
		assert.Contains(t, got[0], "internal/p.Stray calls no redaction choke point")
	})

	t.Run("append does not skip a name that is not its own accumulator", func(t *testing.T) {
		const defs = "\nfunc Body(b []byte) []byte { return b }\nfunc fmtLine(a, b []byte) []byte { return a }\n"
		chokeBody := map[string]bool{"internal/p.RedactRecord": true, "internal/p.Body": true}
		stray := func(body string) []string {
			src := base + defs + "\nfunc Stray(body []byte) error {\n" + body + "\n}\n"
			return checkWriters(scanFuncs(t, map[string]string{"internal/p/p.go": src}), registry(), nil, chokeBody)
		}
		for name, body := range map[string]string{
			"var name reassigned to raw": `_ = Body(body)
	var raw []byte
	raw = body
	return os.WriteFile("p", append([]byte(RedactRecord("x")), raw...), 0o600)`,
			"name visited earlier in the expression": `return os.WriteFile("p", append(fmtLine(body, Body(body)), body...), 0o600)`,
			"name visited earlier through a variable": `h := fmtLine(body, Body(body))
	return os.WriteFile("p", append(h, body...), 0o600)`,
		} {
			got := stray(body)
			require.Len(t, got, 1, name)
			assert.Contains(t, got[0], "the WriteFile call's data argument is not fed", name)
		}
		assert.Empty(t, stray(`var out []byte
	out = append(out, Body(body)...)
	return os.WriteFile("p", out, 0o600)`))
		assert.Empty(t, stray(`var out []byte
	out = Body(body)
	return os.WriteFile("p", out, 0o600)`))
	})

	t.Run("a sink without a data-argument index fails", func(t *testing.T) {
		reg := registry()
		reg["internal/p.Inner"] = writerEntry{class: classSink, reason: "test sink"}
		got := run(base, reg)
		require.Len(t, got, 1)
		assert.Contains(t, got[0], "sink internal/p.Inner has no data-argument index")
	})

	t.Run("an out-of-scope package is skipped", func(t *testing.T) {
		got := checkWriters(
			scanFuncs(t, map[string]string{"internal/q/q.go": "package q\nimport \"os\"\nfunc F() { os.WriteFile(\"x\", nil, 0) }\n"}),
			nil, map[string]string{"internal/q": "identity graph"}, choke)
		assert.Empty(t, got)
	})
}

// TestCheckWriters_BypassMutants is one row per way a new tracked writer has
// slipped past the checker (PL-7 review). Each source writes raw bytes, so each
// must be reported.
func TestCheckWriters_BypassMutants(t *testing.T) {
	const base = `package p
import ("io"; "os")
var _ = io.Copy
func RedactRecord(s string) string { return s }
func Inner(b []byte) error { return os.WriteFile("x", b, 0o600) }
func WriteRecord(s string) error { return Inner([]byte(RedactRecord(s))) }
type Doc struct{ s string }
func (d Doc) Content() string { return d.s }
`
	choke := map[string]bool{"internal/p.RedactRecord": true, "PathRedactor.Content": true}
	registry := func() map[string]writerEntry {
		return map[string]writerEntry{
			"internal/p.Inner":        sink(0, "test sink"),
			"internal/p.RedactRecord": checkpoint(),
			"internal/p.Doc.Content":  checkpoint(),
		}
	}
	rows := []struct{ name, src string }{
		{"A package-level func literal", `var Stray = func(b []byte) error { return os.WriteFile("y", b, 0o600) }`},
		{"B Write on a passed-in file", `func Stray(f *os.File, b []byte) { f.Write(b) }`},
		{"B WriteString on a passed-in file", `func Stray(f *os.File, s string) { f.WriteString(s) }`},
		{"B ReadFrom on a passed-in file", `func Stray(f *os.File, r io.Reader) { f.ReadFrom(r) }`},
		{"C io.Copy into a passed-in file", `func Stray(f *os.File, r io.Reader) { io.Copy(f, r) }`},
		{"C io.WriteString into a passed-in file", `func Stray(f *os.File, s string) { io.WriteString(f, s) }`},
		{"D function-valued os.WriteFile", "var wf = os.WriteFile\nfunc Stray(b []byte) error { return wf(\"y\", b, 0o600) }"},
		{"D function-valued os.Rename", "var renameFile = os.Rename\n"},
		{"D function-valued os.Link", "var installLocalFile = os.Link\n"},
		{"E pass-through helper registered without a data index", "func Helper(b []byte) error { return Inner(b) }\nfunc Stray(b []byte) error { return Helper(b) }"},
		{"F redacted plus raw concatenated", `func Stray(s string, b []byte) error { return os.WriteFile("y", []byte(RedactRecord(s)+string(b)), 0o600) }`},
		{"G unrelated Content method", `func Stray(d Doc) error { return os.WriteFile("y", []byte(d.Content()), 0o600) }`},
		{"H a redaction call elsewhere excuses an OpenFile write", `func Stray(s string, b []byte) { _ = RedactRecord(s); f, _ := os.OpenFile("y", 0, 0); f.Write(b) }`},
		{"I second name of a grouped var next to an exempt one", `var Ok, Stray = func() error { return os.WriteFile("z", nil, 0o600) }, func(b []byte) error { return os.WriteFile("y", b, 0o600) }`},
		{"J constructor of the same name in another package", "func NewPathRedactor() Doc { return Doc{} }\nfunc Stray(s string) error { r := NewPathRedactor(); return os.WriteFile(\"y\", []byte(r.Content()), 0o600) }"},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			reg := registry()
			if strings.HasPrefix(row.name, "I ") {
				reg["internal/p.Ok"] = exempt("test: the first name of the group")
			}
			if strings.HasPrefix(row.name, "E ") {
				reg["internal/p.Helper"] = checkpoint("Inner") // a checkpoint that passes its payload on, with no index
			}
			got := checkWriters(scanFuncs(t, map[string]string{"internal/p/p.go": base + row.src + "\n"}), reg, nil, choke)
			assert.NotEmpty(t, got, "the checker accepted a writer of raw bytes")
		})
	}
	t.Run("control: the stray WriteFile is reported", func(t *testing.T) {
		src := base + "func Stray(b []byte) error { return os.WriteFile(\"y\", b, 0o600) }\n"
		assert.NotEmpty(t, checkWriters(scanFuncs(t, map[string]string{"internal/p/p.go": src}), registry(), nil, choke))
	})
	t.Run("control: the base is accepted", func(t *testing.T) {
		assert.Empty(t, checkWriters(scanFuncs(t, map[string]string{"internal/p/p.go": base}), registry(), nil, choke))
	})
}
