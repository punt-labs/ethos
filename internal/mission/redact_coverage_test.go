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
// writer without being classified as in or out of scope still fails. Skipping
// a package is not skipping its functions: a writer there that reaches a
// function of a record package (recordPackages) or names a record path
// (recordSegments) fails unless outOfScopeWriters exempts it with a reason
// (checkOutOfScope).
//
// How it works. redact_scan_test.go type-checks every package of the module
// (go/packages, once for each of linux, darwin and windows) and identifies a
// function, method, variable or file by its go/types object, never by the
// spelling of a name. A function is a writer if it refers to an os function or
// *os.Root or *os.File method that creates or changes a file (called, or held
// as a value and called later), writes through a value whose type is *os.File
// or *bufio.Writer, uses io.Copy, io.CopyN, io.CopyBuffer, io.WriteString,
// fmt.Fprint* or an io.WriterTo's WriteTo into one, writes through an encoder,
// compressor, csv writer or logger built over one (json, yaml, xml, gob, gzip,
// zlib, flate, tar, csv, log), passes one to a function that takes it as an
// io.Writer (the call writes what its other arguments and receiver carry), or
// calls a registered sink.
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
//     of interface type, a channel) and is not handed a file at a call site; a
//     net or syscall write (syscall.Write, unix.Pwrite); mmap; a file reopened
//     through /proc/self/fd.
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
//   - Functions registered sink, exempt, guardOnly or downstream are not
//     required to build what they write from a choke point, but each of their
//     writes must be redacted, a literal, or the declared data argument (or a
//     file-contents parameter) passed through, or be declared in the entry with
//     rawWrite(call name, count, why). A raw write the entry does not declare
//     fails, and so does a declaration that no longer matches a write. A
//     downstream or data-argument entry is checked at its call sites. A declared
//     write is an assertion, and the byte tests are the proof: store_redact_test.go,
//     migrate_redact_test.go, scrub_redact_test.go, correction_redact_test.go,
//     cmd/ethos/redact_test.go, cmd/ethos/mission_export_full_redact_test.go and
//     quarantine_test.go.
//
// This test makes "a new writer was added and nobody routed it through the
// redactor" a build failure instead of a review hope; it does not replace them.

type writerClass int

const (
	// classCheckpoint: the function must call every function in calls, each named
	// by funcKey ("internal/redact.Prose"); a name with no dot is a call through a
	// function value the scan cannot resolve (a parameter or field).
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
	// raws are the writes of this function whose data the scan cannot show is
	// redacted, by the name of the call that writes it.
	raws map[string]rawWrite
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
	"internal/hook.writeDarwinHandoffProfile":  exempt("writes a private per-run sandbox policy consumed as executable configuration, not as a persisted record").rawWrite("WriteFile", 1, "the private per-run sandbox policy, consumed as executable configuration"),
	"internal/hook.writeGateResult":            guardOnly("writes the JSON handoff result to a local staging file after LeakRule rejects a Failure that holds a credential, a home path or an address; the record is machine-local and never tracked", "internal/redact.LeakRule").rawWrite("Write", 1, "the JSON handoff result, after LeakRule rejected a Failure that holds a credential, a home path or an address"),
	"internal/hook.copyHandoffScratchSeed":     exempt("copies a declared seed tree through os.Root into the private sandbox scratch directory; no record is authored or published"),
	"internal/hook.copyHandoffScratchSeedFile": exempt("copies one seed file through os.Root into the private sandbox scratch directory; the bytes are the user's checkout files, and redacting them would alter the sandbox inputs; no record is published").rawWrite("Copy", 1, "the user's checkout file, copied unchanged into the private sandbox scratch directory"),
	"internal/hook.executeHandoffSnapshot":     exempt("materializes the verification snapshot inside the private sandbox; no record is authored or published").rawWrite("Write", 1, "the manifest of the verification snapshot, written to a pipe of the private sandbox; no record is authored"),
	"internal/hook.extractHandoffRuntime":      exempt("extracts a digest-pinned runtime archive into a private staging tree; redacting it would alter the runtime"),
	"internal/hook.writeRuntimeMember":         exempt("writes one member of a digest-pinned runtime archive into a private staging tree; payload from the archive stream the digest verified").rawWrite("Copy", 1, "one member of the digest-pinned runtime archive, copied from the verified stream"),
	"internal/hook.writeHandoffDataFile":       exempt("writes one member of digest-checked public data into the private data mount; payload from the verified archive stream"),
	"internal/hook.runHandoffSandbox":          exempt("writes status lines to the inherited status pipe, fd 3, which is not a file; the one line that carries error text passes it through redact.Prose").rawWrite("Fprintln", 1, "a status line to the inherited status pipe, fd 3, which is no file").rawWrite("Fprintf", 2, "status lines to the inherited status pipe, fd 3, which is no file; the line that carries error text passes it through redact.Prose").rawWrite("enterHandoffSandbox", 1, "hands the status pipe, fd 3, which is no file, to the sandbox entry point beside the sandbox's own paths, manifest and argv; the entry point writes only status lines to it"),
	"internal/hook.appendEnvDefault":           exempt("appends one fixed export line to Claude Code's session-local environment file when it lacks that key; payload from the constant gitOptionalLocksExport its caller passes, and the file is never a repository record"),
	"internal/hook.writeAgentFileWithRename":   exempt("stages a generated .claude/agents definition; payload from identity content, which is operator-authored and out of scope (identity graph)"),
	"internal/hook.handoffSystemMemo.save":     guardOnly("saves a machine-local sandbox memo of file paths and stat identities, leak-checked with LeakRule; it is no record", "internal/redact.LeakRule").rawWrite("Write", 1, "the JSON memo of file paths and stat identities, leak-checked with LeakRule"),
	"internal/hook.saveBaseline":               exempt("writes what an agent's next stop compares with under .punt-labs/local/ethos/handoff-said: absolute worktree paths, changed file paths, branch names, read errors, content digests, commit ids and a time. Machine-local and never published: publication reads the record tree, and full export reads only named mission files under local trace and missions").rawWrite("WriteFile", 1, "the JSON baseline, with absolute worktree paths, in the machine-local handoff-said directory, which publish and export never read"),
	"internal/hook.withSaidDeferrals":          exempt("appends SHA-256 digests of deferral messages already said, no message text, under .punt-labs/local/ethos/handoff-said; machine-local and never published or exported").rawWrite("WriteString", 1, "one SHA-256 digest line in the machine-local handoff-said directory"),
	"internal/hook.handoffRenames":             exempt("copies Git index bytes to a private temporary candidate; no record payload is authored or published, and redacting binary index bytes would corrupt them").rawWrite("WriteFile", 1, "Git index bytes copied to a private temporary candidate; binary, no record text"),
	"internal/layout.CreateLocalTemp":          exempt("creates an empty 0600 staging file beneath the canonical local root; takes no payload and writes no content; record-writing callers retain their redaction and final-guard obligations"),
	"internal/hook.openEnvFile":                exempt("opens Claude Code's session-local CLAUDE_ENV_FILE solely to append the static export GIT_OPTIONAL_LOCKS=0 line; never publishes a repository record"),
	// This callback-based installer preserves a user-authored Git message, not
	// a captured mission/audit record. Pin its local staging boundary; the real
	// installed-hook tests cover the callback rename and message bytes.
	"internal/hook.installCommitMessage":         payloadCheckpoint(2, "internal/layout.CreateLocalTemp"),
	"internal/hook.handoffGitView.materialize":   exempt("writes an exact Git view, including binary pack bytes, into private sandbox staging; it does not author a record").rawWrite("WriteFile", 1, "an exact Git object or pack bytes written into private sandbox staging"),
	"internal/hook.handoffRuntime.extractLocked": exempt("extracts digest-pinned runtime bytes into a private sandbox tree; redacting them would alter the runtime"),
	"internal/hook.handoffRuntime.install":       exempt("installs the exact digest-pinned runtime archive in the machine-local store; it does not author a record"),
	"internal/hook.handoffData.install":          exempt("installs exact public HTTPS data with freshness and digest metadata in local storage; redacting the payload would alter the mounted data"),
	"internal/hook.liveApprovalPolicy.Approve":   exempt("stores a machine-local authorization with a Git directory identity, checkset slug, revision and grant ID; writes no policy content").rawWrite("Encode", 1, "the authorization record: a Git directory identity, checkset slug, revision and grant ID, encoded into a private staging file; machine-local"),
	"internal/hook.darwinLiveEvents.barrier":     exempt("writes an empty private FSEvents marker before removing its temporary directory; writes no record"),
	"internal/hook.mountHandoffProcAndDev":       exempt("creates empty mount targets for device files inside the private sandbox"),
	"internal/hook.mountHandoffSystem":           exempt("writes synthetic passwd and group files and creates empty bind targets inside the private sandbox; it does not write records").rawWrite("WriteFile", 2, "the synthetic passwd and group files of the private sandbox; constant account data"),
	"internal/hook.writeHandoffLoopbackHosts":    exempt("writes constant resolver files inside the private sandbox; it does not write records"),
	// internal/autorepair: the repair log (machine-local, global root).
	"internal/autorepair.FileLog.Logf": checkpoint("internal/redact.Prose"),
	// internal/mission: records.

	"internal/mission.migrateOneMissionLockedQ": exempt(
		"renames the staging directory whose files copyRedacted wrote through the redactor"),

	"internal/mission.writeContractBytes":            payloadCheckpoint(1, "internal/mission.writeContractBytesWithOutcome"),
	"internal/mission.writeContractFile":             payloadCheckpoint(1, "internal/mission.guardWrite", "internal/mission.writeContractBytes"),
	"internal/mission.writeContractBytesWithOutcome": sink(1, "installs payload argument 1; writeContractFile and writeBytesWithOutcome guard it first"),
	"internal/mission.restoreAtomicFile":             payloadCheckpoint(3, "internal/mission.installAtomicFile"),
	"internal/mission.installAtomicFile":             sink(3, "installs payload argument 3 via localReplace argument 2 or the legacy staging writer; writeAtomicFileWithWarning guards forward bytes and restoreAtomicFile restores saved destination bytes"),
	"internal/mission.writeAtomicFile":               payloadCheckpoint(3, "internal/mission.writeAtomicFileWithOutcome"),
	"internal/mission.writeAtomicFileWithOutcome":    payloadCheckpoint(3, "internal/mission.writeAtomicFileWithWarning"),
	"internal/mission.writeAtomicFileWithWarning":    payloadCheckpoint(3, "internal/mission.guardWrite", "internal/mission.installAtomicFile"),
	// Restoring saved bytes has its own entry point, installSavedBytes, which
	// restoreBytes alone calls. The rollback byte tests remain the dataflow
	// evidence; restore is not a redactor.
	"internal/mission.Store.installSavedBytes":                 payloadCheckpoint(1, "internal/mission.Store.persistenceCheckpoint", "internal/mission.Store.installBytes"),
	"internal/mission.Store.restoreBytes":                      guardOnly("payload from the destination's own previous content, read back before the failed write: "+reasonRollback, "internal/mission.Store.installSavedBytes"),
	"internal/mission.Store.installBytes":                      sink(1, "stages and renames payload argument 1; writeBytesWithOutcome guards it, installSavedBytes restores saved bytes"),
	"internal/mission.Store.AppendReflection":                  guardOnly(reasonRollback+": restoreAtomicFile gets the bytes read from the destination before the failed event; the forward write is writeReflectionsLockedNote's", "internal/mission.Store.writeReflectionsLockedNote", "internal/mission.restoreAtomicFile").rawWrite("restoreAtomicFile", 1, "the destination's own previous bytes put back unchanged after a failed event"),
	"internal/mission.Store.DisclaimDelegation":                guardOnly(reasonRollback+": restoreAtomicFile gets the bytes read from the destination before the failed event; the forward write is DisclaimDelegationRecord's", "internal/mission.DisclaimDelegationRecord", "internal/mission.restoreAtomicFile").rawWrite("restoreAtomicFile", 1, "the destination's own previous bytes put back unchanged after a failed event"),
	"internal/mission.Store.initializeCorrections":             guardOnly("writes a corrections document with no entries: a version, the mission ID and an empty list; it holds no free text").rawWrite("writeBytes", 1, "a corrections document with a version, the mission ID and an empty list; no free text"),
	"internal/mission.scrubWrite":                              sink(3, "write step of scrubFile; installScrubbed passes it the bytes scrubContent returned"),
	"internal/mission.installScrubbed":                         sink(2, "hands the scrubbed bytes to scrubWrite; scrubFileOutcome is its caller"),
	"internal/mission.scrubFileOutcome":                        guardOnly("rewrites a record with scrubContent's output: the record redacted by r.Content and redactYAMLDoc, or with only the credential patched; guardWrite checks the result", "internal/mission.guardWrite", "internal/mission.scrubInstall", "internal/mission.installScrubbed").rawWrite("installScrubbed", 1, "scrubContent's output, guarded by guardWrite"),
	"internal/mission.renameFile":                              exempt("function-valued os.Rename: moves an already staged file; adds no bytes"),
	"internal/mission.scrubInstall":                            sink(2, "installs bytes the scrub has already patched and guarded; callers are the scrub rewrite steps"),
	"internal/mission.finishTrackedTemp":                       exempt("payload from the TrackedFile its callers stage: writeTrackedFiles guards every Data with guardWrite before staging and restoreTrackedWith stages the destination's saved bytes; this writes it to a staging file"),
	"internal/audit.installLocalFile":                          exempt("function-valued os.Link: links an already staged file into place; adds no bytes"),
	"internal/audit.writeFile":                                 sink(1, "function-valued file write used by appendAtFloor and WriteLocalAtomic; its callers pass bytes they were handed, and those callers are checked"),
	"internal/hook.applyCommitMessage":                         exempt("rewrites the commit message file the operator is writing; payload from that file's own text plus trailer IDs validated against commitMissionID and commitDelegationID; not a mission or audit record").rawWrite("installCommitMessage", 1, "the operator's own commit message plus trailer IDs validated against commitMissionID and commitDelegationID"),
	"internal/hook.ApplyCommitMessage":                         exempt("passes os.Rename to the commit-message installer; the bytes are the operator's message plus trailer IDs validated against commitMissionID and commitDelegationID"),
	"internal/hook.withheldCursor.save":                        exempt("writes only a JSON list of int64 timestamps of withheld rows to the machine-local cursors directory; no audit payload").rawWrite("ReplaceLocalFile", 1, "a JSON list of int64 timestamps in the machine-local cursors directory"),
	"internal/hook.ensureNewlineBoundary":                      exempt("writes the single byte \\n to terminate a torn audit tail; no payload"),
	"internal/hook.writeAgentFileWithPolicy":                   exempt("payload from the generated .claude/agents definition built from identity content, which is operator-authored and out of scope (identity graph)"),
	"internal/mission.Store.appendTraceLine":                   sink(0, "appends the line prepareTraceSummary built; callers pass its output"),
	"internal/mission.writeSyncedFile":                         sink(1, "fsynced file write; callers redact"),
	"internal/mission.writeTrackedTemp":                        sink(0, "TrackedFile payload; writeTrackedFiles guards new bytes before invoking this staging callback; restoreTrackedWith stages only the saved destination bytes"),
	"internal/mission.localReplace":                            sink(2, "policy-local staging then rename; data is argument 2, not the policy or destination; forward callers guard bytes, rollback callers restore saved destination bytes"),
	"internal/mission.installPromptArtifact":                   sink(2, "immutable prompt/consent installation; retainDelegationPrompt receives the guarded prompt from WriteDelegationSkeletonWithPolicy and guards consent bytes; publishPromptLocked guards and compares the captured payload before installation"),
	"internal/mission.retainDelegationPrompt":                  payloadCheckpoint(3, "internal/mission.guardWrite", "internal/mission.installPromptArtifact").rawWrite("installPromptArtifact", 1, "the prompt its caller redacted in WriteDelegationSkeletonWithPolicy, guarded again by guardWrite"),
	"internal/mission.publishPromptLocked":                     guardOnly("installs the captured prompt payload after guardWrite and a byte-equality check against the retained copy; the prompt reaches it from retainDelegationPrompt's caller", "internal/mission.guardWrite", "internal/mission.installPromptArtifact").rawWrite("installPromptArtifact", 1, "the captured prompt payload, after guardWrite and a byte-equality check against the retained copy"),
	"internal/mission.Store.writeBytes":                        payloadCheckpoint(1, "internal/mission.Store.writeBytesWithOutcome"),
	"internal/mission.Store.writeBytesWithOutcome":             payloadCheckpoint(1, "internal/mission.guardWrite", "internal/mission.Store.installBytes"),
	"internal/mission.Store.writeContractNote":                 checkpoint("internal/mission.Store.writeContractNoteWithOutcome"),
	"internal/mission.Store.writeContractNoteWithOutcome":      checkpoint("internal/mission.Store.writeContractNoteAt"),
	"internal/mission.Store.writeContractNoteAt":               checkpoint("internal/mission.RedactedYAMLNotify", "internal/mission.Store.writeBytesWithOutcome"),
	"internal/mission.Store.writeResultsLockedNote":            checkpoint("internal/mission.Store.writeResultsLockedNoteWithOutcome"),
	"internal/mission.Store.writeResultsLockedNoteWithOutcome": checkpoint("internal/mission.RedactedYAMLNotify", "internal/mission.guardWrite", "internal/mission.Store.writeBytesWithOutcome"),
	"internal/mission.Store.persistIntent":                     guardOnly("writes the local reflection-intent receipt; ApplyReflection redacts the reflection with RedactRecordNotify before building it, and guardWrite leak-checks the bytes; the receipt is in the untracked local zone", "internal/mission.guardWrite", "internal/mission.localReplace").rawWrite("localReplace", 1, "the local reflection-intent receipt of a reflection redacted with RedactRecordNotify, leak-checked by guardWrite"),
	"internal/mission.Store.persistCorrectionIntent":           guardOnly("writes the local correction-intent receipt; guardWrite leak-checks the marshaled bytes; the receipt is in the untracked local zone", "internal/mission.guardWrite", "internal/mission.localReplace").rawWrite("localReplace", 1, "the local correction-intent receipt, leak-checked by guardWrite"),
	"internal/mission.Store.ApplyReflection":                   checkpoint("internal/mission.RedactRecordNotify", "internal/mission.guardWrite", "internal/mission.localReplace"),
	"internal/mission.Store.finishReflection":                  guardOnly("installs the local reflection envelope from the intent persistIntent wrote, whose reflection ApplyReflection redacted; guardWrite leak-checks the bytes; the envelope is in the untracked local zone", "internal/mission.guardWrite", "internal/mission.localReplace").rawWrite("localReplace", 2, "the local reflection envelope from the intent persistIntent wrote, whose reflection ApplyReflection redacted; guardWrite leak-checks the bytes"),
	"internal/mission.Store.appendRepositoryEvent":             guardOnly("appends an event to the mission stream's local live file with guardWrite's leak check; the live file is untracked, and sealPolicyStream guards its lines again before a chunk is published", "internal/mission.guardWrite", "internal/audit.AppendMonotonic"),
	"internal/mission.Store.deliverOperation":                  guardOnly("appends an event to the mission stream's local live file with guardWrite's leak check; the live file is untracked, and sealPolicyStream guards its lines again before a chunk is published", "internal/mission.guardWrite", "internal/audit.AppendMonotonic"),
	"internal/mission.WriteTrackedFiles":                       payloadCheckpoint(0, "internal/mission.writeTrackedFiles"),
	"internal/mission.Store.WriteExportFiles":                  payloadCheckpoint(0, "internal/mission.writeTrackedFiles", "internal/mission.finishTrackedTemp"),
	"internal/mission.writeTrackedFiles":                       payloadCheckpoint(1, "internal/mission.guardWrite", "stage", "internal/mission.restoreTrackedWith"),
	"internal/mission.restoreTrackedWith":                      guardOnly("payload from the destination's own previous content, which writeTrackedFiles read with os.ReadFile before the swap; it puts those bytes back unchanged through stage", "stage"),
	"cmd/ethos.writeExport":                                    payloadCheckpoint(2, "write"),

	"internal/mission.AcquireDelegationLock":            checkpoint("internal/mission.acquireDelegationLockPath"),
	"internal/mission.acquireDelegationLockPath":        exempt(reasonLock),
	"internal/mission.AcquireDispatchPendingLock":       exempt(reasonLock),
	"internal/mission.Store.withCreateLock":             exempt(reasonLock),
	"internal/mission.Store.withLock":                   checkpoint("internal/mission.Store.withMissionLock"),
	"internal/mission.Store.withMissionLock":            checkpoint("internal/mission.Store.withMissionLockWithOutcome"),
	"internal/mission.Store.withLockWithOutcome":        checkpoint("internal/mission.Store.withMissionLockWithOutcome"),
	"internal/mission.Store.withMissionLockWithOutcome": checkpoint("internal/mission.Store.withAuthorityLock"),
	"internal/mission.Store.withAuthorityLock":          checkpoint("internal/mission.Store.withStateFileLock"),
	"internal/mission.Store.withStateFileLock":          exempt(reasonLock),
	"internal/mission.confirmStreamDurability":          exempt("opens existing stream files with O_RDWR solely to Sync and Close; does not create, truncate or write payload bytes"),
	"internal/mission.withTraceLock":                    exempt(reasonLock),
	"internal/mission.acquireMissionLock":               exempt(reasonLock),
	"internal/mission.newReleaseFunc":                   exempt(reasonLock),
	"internal/mission.withFileLockTry":                  exempt(reasonLock),
	"internal/autorepair.runBeadAlias":                  guardOnly("re-encodes an existing contract with only the inputs.bead key renamed; ReplaceRecordFile guards the bytes with guardWrite, and no value is added that a redactor would need to see", "internal/mission.ReplaceRecordFile").rawWrite("ReplaceRecordFile", 1, "the existing contract re-encoded with one key renamed; ReplaceRecordFile guards the bytes with guardWrite"),
	"internal/mission.ReplaceRecordFile":                sink(1, "guards payload argument 1 with guardWrite, then installs it through localReplace; used by DES-084 repair steps that rewrite a contract's bytes"),
	"internal/mission.allocateCounter":                  exempt(reasonCounter),
	"internal/mission.writeCounterAtomic":               exempt(reasonCounter).rawWrite("WriteFile", 1, "a decimal ID counter; a number, no free text"),
	"internal/mission.writeSidecarFile":                 exempt("active-mission and delegation-binding sidecars; payload from validated mission, delegation and session IDs and a worker handle its callers format, in the " + reasonGlobal),

	// internal/hook: audit lines.
	// Choke points: each must still do what the writers that call it rely on.
	"internal/mission.RedactedYAML":              checkpoint("internal/mission.RedactedYAMLNotify"),
	"internal/mission.RedactedYAMLNotify":        checkpoint("internal/mission.RedactRecordNotify"),
	"internal/mission.RedactRecord":              checkpoint("internal/mission.RedactRecordNotify"),
	"internal/mission.RedactRecordNotify":        checkpoint("internal/mission.NewPathRedactor", "internal/redact.RecordPathsStatus"),
	"internal/mission.Store.prepareTraceSummary": checkpoint("internal/mission.RedactRecordNotify"),
	"internal/mission.redactYAMLDoc":             checkpoint(),
	"internal/mission.redactJSONLines":           checkpoint("internal/mission.redactOrdered"),

	"internal/hook.buildAuditEntry":                 checkpoint("internal/hook.buildAuditEntryNote"),
	"internal/hook.buildAuditEntryNote":             checkpoint("internal/hook.redactToolInputQuiet"),
	"internal/lineguard.RedactToolInput":            checkpoint("internal/lineguard.RedactToolInputQuiet"),
	"internal/lineguard.RedactToolInputQuiet":       checkpoint("internal/mission.NewPathRedactor", "internal/lineguard.RedactToolInputWith"),
	"internal/lineguard.RedactToolInputWith":        checkpoint("internal/lineguard.RedactSensitiveContent"),
	"internal/lineguard.RedactSensitiveContent":     checkpoint("internal/lineguard.SweepSecrets"),
	"internal/lineguard.SweepSecrets":               checkpoint("internal/redact.SecretsValue"),
	"internal/hook.HandleAuditLog":                  checkpoint("internal/hook.HandleAuditLogWithContext"),
	"internal/hook.HandleAuditLogWithContext":       checkpoint("internal/hook.HandleAuditLogWithPolicyContext", "internal/hook.handleAuditLog"),
	"internal/hook.HandleAuditLogWithPolicy":        checkpoint("internal/hook.HandleAuditLogWithPolicyContext"),
	"internal/hook.HandleAuditLogWithPolicyContext": checkpoint("internal/hook.handleAuditLog"),
	"internal/hook.handleAuditLog":                  checkpoint("internal/hook.buildAuditEntryNote"),
	"internal/hook.appendLiveAuditReport":           downstream("handleAuditLog", "appends the entry buildAuditEntryNote redacted; handleAuditLog is its only caller").data(3),
	"internal/hook.writeAuditEntryReport": downstream("handleAuditLog",
		"legacy path used only when there is no repo root; appends the entry buildAuditEntryNote redacted").data(1),
	"internal/hook.appendPolicyAudit":          guardOnly("appends the entry handleAuditLog built through buildAuditEntryNote, which redacted the tool input, and guards the line again with guardAuditLineFull", "internal/hook.guardAuditLineFull", "internal/audit.StampEligibility", "internal/audit.AppendSession").data(1),
	"internal/hook.sealPolicyStream":           guardOnly("seals the live file's lines, which every audit writer redacted; the namespace line guard from LiveLineGuard checks them again", "internal/hook.LiveLineGuard", "internal/audit.RedactLive", "internal/audit.RedactLiveUntil", "guard", "internal/hook.payloadChanged", "internal/hook.writePendingPolicyChunk").rawWrite("ReplaceLocalFile", 1, "the live file's remainder after the sealed prefix, lines already in the file, unchanged").rawWrite("writePendingPolicyChunk", 2, "the pending prefix of the live file, verified by the namespace line guard and re-checked by payloadChanged"),
	"internal/hook.payloadChanged":             checkpoint("internal/audit.CanonicalPayload", "bytes.Equal"),
	"internal/hook.prepareStreamPublication":   guardOnly("writes only the rows guardChanges kept, as new files at names no work-tree, index or HEAD entry holds, and never at a path HEAD holds even with the same bytes (headHolds); it never replaces or removes an existing copy", "internal/hook.LiveLineGuard", "internal/hook.guardChanges", "internal/audit.WriteLocalAtomic").rawWrite("WriteLocalAtomic", 1, "the rows guardChanges kept, as new files at names no tree, index or HEAD entry holds"),
	"internal/hook.guardChanges":               checkpoint("internal/audit.CanonicalPayload", "guard", "bytes.Equal", "internal/hook.nonObjectToolInput"),
	"internal/hook.emitAuditSentinel":          guardOnly("builds the sentinel line from the session ID, a timestamp and redactReason's output, inside an AppendMonotonic callback the scan cannot follow, then guardAuditLineNote checks it", "internal/hook.redactReason", "internal/hook.guardAuditLineNote", "internal/audit.AppendMonotonic"),
	"internal/hook.emitLegacySentinel":         guardOnly("builds the sentinel line from the session ID, a timestamp and redactReason's output, then guardAuditLineNote checks it", "internal/hook.redactReason", "internal/hook.guardAuditLineNote").rawWrite("Write", 1, "the sentinel line, built from the session ID, a timestamp and redactReason's output and guarded by guardAuditLineNote"),
	"internal/hook.writePendingPolicyChunk":    downstream("sealPolicyStream", "writes only the pending prefix already verified by the namespace guard").data(3).rawWrite("WriteLocalAtomic", 1, "the pending prefix the namespace line guard already verified"),
	"internal/hook.LiveLineGuard":              checkpoint("internal/hook.sessionLineGuard", "internal/hook.missionLineGuard"),
	"internal/hook.QuarantineChunkWithPolicy":  checkpoint("internal/mission.NewPathRedactor", "internal/hook.quarantineReason", "internal/hook.sessionLineGuard", "internal/hook.missionLineGuard", "internal/audit.QuarantineLocal"),
	"internal/hook.quarantineReason":           checkpoint("internal/mission.PathRedactor.Content", "internal/mission.LeakRule", "internal/mission.PathRedactor.Leaks"),
	"internal/lineguard.SessionLineGuardFor":   checkpoint("internal/lineguard.CredentialPassLine", "internal/lineguard.RedactLegacyLine", "internal/lineguard.GuardAuditLineFull"),
	"internal/lineguard.MissionLineGuardFor":   checkpoint("internal/lineguard.GuardMissionEvent", "internal/lineguard.CredentialPassLine", "internal/lineguard.GuardAuditLineFull"),
	"internal/auditimport.migrateAuditSession": guardOnly("replaces a session's local audit file with lines the session line guard redacted", "internal/lineguard.SessionLineGuardFor", "guard", "internal/audit.CanonicalPayload", "internal/audit.CheckLegacyIdentity", "internal/audit.ReplaceLocalFile").rawWrite("ReplaceLocalFile", 1, "the session's lines as the session line guard redacted them, joined by the guard callback the scan cannot name"),
	"internal/lineguard.GuardMissionEvent":     checkpoint("internal/mission.RedactRecord", "internal/mission.CheckBytes"),
	"internal/hook.appendRawAuditLines":        sink(1, "MigrateAudit's append; migrateOneSession redacts the lines first"),
	"internal/hook.redactReason":               checkpoint("internal/mission.NewPathRedactor"),
	"internal/auditimport.RedactLegacyLines":   checkpoint("internal/mission.NewPathRedactor", "internal/lineguard.RedactLegacyLine"),
	"internal/lineguard.RedactLegacyLine":      checkpoint("internal/lineguard.RedactToolInputWith"),
	// These identity writers now delegate installation rather than opening files.
	"internal/hook.GenerateAgentFilesTo":    checkpoint("internal/hook.writeAgentFile"),
	"internal/hook.InstallAgentDefinitions": checkpoint("internal/hook.writeAgentFile"),

	// internal/audit: sealed chunks and markers.
	"internal/audit.AppendMonotonic":   payloadCheckpoint(3, "internal/audit.openMonotonic", "internal/audit.recoverAndAppend"),
	"internal/audit.AppendSession":     payloadCheckpoint(3, "internal/audit.appendFromFloor", "internal/audit.recoverAndAppend"),
	"internal/audit.openMonotonic":     exempt("opens or creates an empty machine-local audit log without writing a payload"),
	"internal/audit.recoverAndAppend":  payloadCheckpoint(3, "internal/audit.truncateTornTailAndRecover", "internal/audit.appendAtFloor"),
	"internal/audit.appendFromFloor":   payloadCheckpoint(4, "internal/audit.checkAppendTail", "internal/audit.appendAtFloor"),
	"internal/audit.appendAtFloor":     payloadCheckpoint(3, "line", "internal/audit.writeFile", "internal/audit.fsyncFile"),
	"internal/audit.WriteChunkAtomic":  sink(3, "seals lines already in the live file"),
	"internal/audit.writeMarkerAtomic": sink(2, "quarantine marker").rawWrite("Write", 1, "the marker document its caller marshaled from a stem, ts bounds, a digest and the caller's redacted reason"),
	"internal/audit.WithLock":          exempt(reasonLock),
	"internal/audit.Quarantine":        exempt("re-seals live-file lines through its guardLine argument; the marker reason goes through the redactReason its caller passes (see guardedSinks)").rawWrite("WriteChunkAtomic", 1, "the live-file lines re-sealed through the guardLine argument the caller passes").rawWrite("writeMarkerAtomic", 1, "the marker; its reason goes through the redactReason its caller passes"),
	"internal/audit.AckTombstone":      exempt("renames an existing global tombstone: " + reasonGlobal),
	"internal/audit.renameRetire":      exempt("renames an existing sealed chunk to .corrupt; no new content"),
	"internal/audit.writeFileAtomic":   exempt("payload from the session tombstone the caller builds: " + reasonGlobal),
	"internal/audit.ReplaceLocalFile":  payloadCheckpoint(2, "internal/layout.EnsureLocalDir", "internal/audit.replaceAuditFile"),
	"internal/audit.replaceAuditFile":  sink(2, "local staging and atomic installation; callers validate destination class and guard payloads before passing data"),
	// WriteLocalAtomic installs via a function-valued os.Link, invisible to the
	// primitive matcher. Pin its implementation AND discover every payload caller.
	"internal/audit.WriteLocalAtomic": payloadCheckpoint(2, "internal/layout.CreateLocalTemp", "internal/audit.writeFile", "internal/audit.installLocalFile"),
	"internal/audit.QuarantineLocal":  guardOnly("re-seals the lines recoverLines returned, each guarded in decodeSalvageLine, and writes a marker whose reason the caller redacted", "internal/audit.recoverLines", "internal/audit.installRecovered", "internal/audit.writeMarker", "internal/audit.WriteLocalAtomic", "internal/audit.ReplaceLocalFile").rawWrite("installRecovered", 1, "the lines recoverLines returned, each guarded in decodeSalvageLine").rawWrite("ReplaceLocalFile", 1, "the retirement record JSON of the damaged chunk: digest, size and verified range; no payload").rawWrite("writeSharedMarker", 1, "a marker whose reason is the caller's redacted reason; no payload").rawWrite("WriteLocalAtomic", 2, "the damaged chunk original kept in the machine-local quarantine directory until recovery completes, and its retirement metadata beside it; never tracked"),
	// The one recovery shared by QuarantineLocal and SalvageChunk: every line it
	// returns went through the caller's guard inside decodeSalvageLine.
	"internal/audit.recoverLines":                  checkpoint("internal/audit.decodeSalvageLine", "internal/audit.ReadLiveLines", "internal/audit.chunkEvidence", "internal/audit.CanonicalPayload"),
	"internal/audit.decodeSalvageLine":             checkpoint("guard", "internal/audit.CanonicalPayload"),
	"internal/audit.SalvageChunk":                  checkpoint("internal/audit.salvageBytes"),
	"internal/audit.salvageBytes":                  guardOnly("installs the lines recoverLines returned, each guarded in decodeSalvageLine, and markers that carry the caller's redacted reason", "internal/audit.recoverLines", "internal/audit.installRecovered", "internal/audit.writeMarker", "internal/audit.writeSharedMarker").rawWrite("installRecovered", 1, "the lines recoverLines returned, each guarded in decodeSalvageLine").rawWrite("writeSharedMarker", 1, "a marker that carries the caller's redacted reason and no payload"),
	"internal/audit.RecoverHeldQuarantine":         checkpoint("internal/audit.salvageBytes", "internal/audit.recoverUnnamedHeld"),
	"internal/audit.recoverUnnamedHeld":            exempt("payload from the held bytes, of which it writes only the digest and size; none of their content, and the bytes are deleted").rawWrite("WriteLocalAtomic", 1, "a marker that holds only the digest and size of the held bytes, never their content"),
	"internal/audit.writeMarker":                   sink(3, "the one marker writer: merges into the marker on disk; carries a stem, ts bounds, a digest and the caller's redacted reason, no payload").rawWrite("replaceAuditFile", 1, "the marker merged on disk: a stem, ts bounds, a digest and the caller's redacted reason"),
	"internal/audit.installRecovered":              sink(4, "writes the lines recoverLines returned, each already guarded; reads the result back through ReadChunkVerified").rawWrite("ReplaceLocalFile", 1, "the lines recoverLines returned, each already guarded in decodeSalvageLine").rawWrite("WriteLocalAtomic", 1, "the lines recoverLines returned, each already guarded in decodeSalvageLine"),
	"internal/audit.installEachLine":               sink(4, "writes the lines recoverLines returned, each already guarded, one chunk per line; reads each back through ReadChunkVerified").rawWrite("WriteLocalAtomic", 1, "one line recoverLines returned, already guarded in decodeSalvageLine, written as its own chunk"),
	"internal/audit.writeSharedMarker":             sink(4, "availability marker beside a published chunk; its Reason is the caller's redacted reason and it carries no payload"),
	"internal/audit.RedactLive":                    checkpoint("internal/audit.redactLive"),
	"internal/audit.RedactLiveUntil":               checkpoint("internal/audit.redactLive"),
	"internal/audit.redactLive":                    guardOnly("rewrites the live file with lines the caller's guard returned", "guard", "internal/audit.CanonicalPayload", "internal/audit.archivedPayloads", "internal/audit.ReplaceLocalFile", "internal/audit.writeLiveCursor").rawWrite("ReplaceLocalFile", 1, "the live file rewritten with the lines the caller's guard function returned"),
	"internal/audit.LiveRepair.SaveLiveSealCursor": checkpoint("internal/audit.addArchiveStamp", "internal/audit.writeLiveCursor"),
	"internal/audit.writeLiveCursor":               exempt("writes only the checked offset, timestamps and inventory/prefix stamps; no audit payload").rawWrite("ReplaceLocalFile", 1, "the checked offset, timestamps and inventory and prefix stamps; no audit payload"),
	"internal/audit.writeHistoryCheckpoint":        exempt("writes only checked chunk and canonical payload digests, timestamps and offsets").rawWrite("ReplaceLocalFile", 1, "checked chunk and canonical-payload digests, timestamps and offsets; no audit payload"),
	"internal/audit.InvalidateAppendFloor":         exempt("replaces a machine-local append floor with a constant invalidation marker"),
	"internal/audit.saveAppendFloor":               exempt("writes only a verified timestamp, an offset, a bounded digest and file and archive directory identity metadata").rawWrite("ReplaceLocalFile", 1, "a verified timestamp, offset, bounded digest and directory identity; no audit payload"),
	"internal/audit.ResetLiveSealCursor":           exempt("clears a local checkpoint by replacing it with a constant empty JSON object; no record payload"),
	"internal/audit.TryLock":                       exempt(reasonLock),
	"internal/autorepair.repairOrphan":             checkpoint("internal/audit.QuarantineLocal", "internal/autorepair.salvage"),
	"internal/autorepair.recoverHeld":              checkpoint("internal/audit.RecoverHeldQuarantine"),
	"internal/audit.IndexTx.start":                 exempt("copies Git index bytes to a local candidate; no record payload is written by this helper").rawWrite("Write", 1, "binary Git index bytes copied into a local candidate file; no record text"),
	"internal/audit.IndexTx.Commit":                exempt("installs the candidate Git index over the actual index; no record payload is written by this helper; sealPolicyStream checks the selected record files separately"),

	// Repository ADRs are in scope; standalone global ADRs share these helpers.
	"internal/adr.Store.withLock":   exempt(reasonLock),
	"internal/adr.Store.prepare":    checkpoint("internal/redact.Record", "internal/redact.Prose", "internal/redact.LeakRule"),
	"internal/adr.Store.writeQuiet": guardOnly("marshals only what Store.prepare returned; prepare redacts the ADR's text with Prose and Record and leak-checks it, but the scan does not follow its multiple return values", "internal/adr.Store.prepare", "gopkg.in/yaml.v3.Marshal", "internal/adr.Store.publish").rawWrite("publish", 1, "the ADR bytes Store.prepare returned after Prose, Record and LeakRule; the scan does not follow prepare's multiple return values"),
	"internal/adr.Store.publish":    sink(1, "data is argument 1; Store.write marshals only Store.prepare output after shared redaction and leak checking"),

	// Publication's selected records are guarded by RedactPublicationSnapshot.
	// Do not classify publishLocked as downstream: it also merges existing
	// summary bytes and constructs the manifest from Git evidence afterward.
	"internal/provenance.Publisher.Publish":       checkpoint("internal/mission.RedactPublicationSnapshot", "internal/provenance.Publisher.publishLocked"),
	"internal/provenance.Publisher.publishLocked": guardOnly("writes the selected record snapshot, which Publish redacted with RedactPublicationSnapshot, and the summary union GuardPublicationSummary checked; TestPublicationRedactsSelectedRecords proves the files", "internal/provenance.MergeSummary", "internal/mission.GuardPublicationSummary", "internal/provenance.Repository.BuildSources", "internal/provenance.Encode", "internal/provenance.Repository.stageBytes", "internal/provenance.Publisher.installFile").rawWrite("installFile", 1, "the selected record snapshot, redacted by Publish with RedactPublicationSnapshot, and the summary union GuardPublicationSummary checked").rawWrite("stageBytes", 1, "the same snapshot bytes staged into the candidate Git index").rawWrite("Write", 1, "the candidate index bytes read back from the private index file, installed over the actual index lock").rawWrite("WriteFile", 2, "copies of the existing index and split-index bytes into the private staging directory"),
	// Generic publicationRedact[T] is checked through its own entry below.
	"internal/mission.RedactPublicationSnapshot":  checkpoint("internal/mission.ValidatePublicationSnapshot", "internal/mission.RedactRecord", "internal/mission.guardWrite"),
	"internal/mission.publicationRedact":          checkpoint("internal/mission.RedactedYAML", "internal/mission.guardWrite"),
	"internal/mission.GuardPublicationSummary":    checkpoint("internal/mission.InvalidText", "internal/redact.DuplicateJSONKey", "internal/mission.decodeJSONGeneric", "internal/mission.guardValue", "internal/mission.RedactRecord", "reflect.DeepEqual"),
	"internal/provenance.Repository.BuildSources": checkpoint("internal/provenance.validate"),
	"internal/provenance.validate":                checkpoint("internal/mission.LeakRuleFor", "internal/mission.LeakRule", "internal/mission.InvalidText"),
	"internal/provenance.Encode":                  checkpoint("gopkg.in/yaml.v3.Marshal", "internal/provenance.Digest"),
	// These helpers use function-valued rename and Git stdin respectively. The
	// payload arguments are installFile(rel, data) index 1 and
	// stageBytes(ctx, path, data) index 2. Checkpoints pin their implementations;
	// publishLocked guards both summary unions with GuardPublicationSummary.
	"internal/provenance.Publisher.installFile": payloadCheckpoint(1, "internal/layout.CreateLocalTemp", "os.File.Write", "os.Rename"),
	"internal/provenance.Repository.stageBytes": payloadCheckpoint(2, "internal/gitenv.Read", "internal/provenance.Repository.git"),

	"internal/repair.Plan.Apply": exempt("opens existing lock files with O_RDWR to tryLock, then deletes explicitly selected obsolete files; writes no new record content"),

	// Self-repair (DES-084). Step 5 archives record-tree trace into the local
	// archive: every payload reaches archiver.install already redacted, by
	// the shared record redactor, the path redactor's Body pass, or the
	// seal's own line guards.
	"internal/autorepair.lockHeld":                    exempt(reasonLock),
	"internal/autorepair.archiver.archiveAndDelete":   exempt("opens the mission-state or audit stream lock to TryLock, then deletes the inventoried original; the archive copy is written by archiver.install"),
	"internal/autorepair.archiver.archiveReflections": exempt("opens the mission-state lock to TryLock, then deletes the legacy aggregate; the envelopes are written by archiver.install"),
	"internal/autorepair.archiver.install":            sink(1, "installs payload argument 1 via ReplaceLocalFile after proving an existing destination is byte-equal; reflections, prompt, jsonl and diagnostic redact and leak-check the bytes first"),
	"internal/autorepair.archiver.reflections":        guardOnly("payload from the legacy aggregate its caller read and archiveReflections inventoried; builds each envelope from the contract's decision and a reflection RedactReflection redacted, then leak-checks the result; the decision is tracked authority already redacted at write", "internal/mission.RedactReflection", "internal/mission.LegacyReflectionEnvelope", "internal/mission.LeakRule", "internal/autorepair.archiver.install").rawWrite("install", 1, "an envelope built from a reflection RedactReflection redacted and the contract's decision, then leak-checked with LeakRule"),
	"internal/autorepair.archiver.prompt":             guardOnly("payload from the tracked prompt.md its caller read; installs the Body-redacted prompt, and a consent record that holds only IDs, a digest and publish=false", "internal/mission.PathRedactor.Body", "internal/mission.LeakRule", "internal/autorepair.archiver.install").rawWrite("install", 1, "the Body-redacted prompt, and a consent record of IDs, a digest and publish=false"),
	"internal/autorepair.archiver.jsonl":              guardOnly("payload from the tracked jsonl file its caller read; installs lines passed through the seal's line guard, a function value the scan cannot name", "guard", "internal/autorepair.archiver.install"),
	"internal/autorepair.archiver.diagnostic":         checkpoint("internal/mission.PathRedactor.Body", "internal/mission.LeakRule", "internal/autorepair.archiver.install"),
	// internal/autorepair: the step and repair locks, the stamp (the repair log
	// rows are above).
	"internal/autorepair.acquire":              exempt("creates and flocks an empty lock file; writes no content"),
	"internal/autorepair.WriteStamp":           guardOnly("redacts the free-text Residual fields with Prose by field assignment, which the scan does not follow, then marshals the stamp into the local zone", "internal/redact.Prose").rawWrite("Write", 1, "the layout stamp; its free-text Residual fields were redacted with Prose by field assignment, and the file is in the local zone"),
	"internal/autorepair.runConfigFile":        exempt("rename and directory sync only; no content written"),
	"internal/autorepair.deleteSessionsIgnore": exempt("rewrites the user's .gitignore with exact sessions-ignore lines removed; every remaining byte is the user's own, and no value is added that a redactor would need to see").rawWrite("WriteString", 1, "the user's own .gitignore lines minus the sessions-ignore lines; nothing is added"),

	// cmd/ethos.
	"cmd/ethos.editContent":           exempt("identity graph: operator edits an attribute file by hand").rawWrite("WriteFile", 1, "the attribute file the operator just edited by hand in their editor; identity graph, out of scope"),
	"cmd/ethos.ensureLocalExtIgnored": checkpoint("internal/enable.EnsureLocalIgnored"),
	"cmd/ethos.exportSoulSpec":        exempt("out of scope (identity graph): exports identity content to a directory the operator names").rawWrite("WriteFile", 2, "the SoulSpec files of one identity, written to the directory the operator named; identity graph, out of scope"),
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
	"internal/hook.buildAuditEntryNote":            true,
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
		root, err := filepath.Abs(filepath.Join("..", ".."))
		require.NoError(t, err)
		realFuncs = scanAllUnits(unitsOf(t, allGOOS, basePackages(t, root)))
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

	assert.Empty(t, checkAll(funcs))
}

// A rawWrite covers n writes, each made by a call written with name, whose
// bytes the scan cannot show are redacted. why says, for those writes
// specifically, why the bytes are no tracked mission or audit record.
type rawWrite struct {
	n   int
	why string
}

// rawWrite declares that the function makes n writes through calls named name
// whose data is not fed by a choke point. A write the entry does not declare
// fails the scan, so one more raw write cannot hide behind the reason of the
// function's other writes.
func (e writerEntry) rawWrite(name string, n int, why string) writerEntry {
	raws := make(map[string]rawWrite, len(e.raws)+1)
	for k, v := range e.raws {
		raws[k] = v
	}
	raws[name] = rawWrite{n: n, why: why}
	e.raws = raws
	return e
}

// data records the index of the parameter that carries the payload a caller
// hands the function, for an entry that is not a sink.
func (e writerEntry) data(index int) writerEntry {
	e.dataArg, e.hasDataArg = index, true
	return e
}

// checkAll is the whole invariant over a scan: the writer check on the
// registry, and the check that no out-of-scope package writes a record.
func checkAll(funcs map[string]*funcInfo) []string {
	bad := checkWriters(funcs, writerRegistry, outOfScopePackages, chokePoints)
	return append(bad, checkOutOfScope(funcs, outOfScopePackages, outOfScopeWriters)...)
}
