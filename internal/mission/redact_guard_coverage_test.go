package mission

import (
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// guardedSinks are the functions that put bytes into the tracked mission and
// audit tree, each with the guard it must call on the final bytes before
// they reach the file. The redaction passes upstream are best effort; this
// is the check that holds whatever they missed.
var guardedSinks = map[string]string{
	"internal/hook.writeGateResult":                            "internal/redact.LeakRule",
	"internal/hook.handoffSystemMemo.save":                     "internal/redact.LeakRule",
	"internal/mission.writeContractFile":                       "internal/mission.guardWrite",
	"internal/mission.writeAtomicFileWithWarning":              "internal/mission.guardWrite",
	"internal/mission.writeSyncedFile":                         "internal/mission.guardWrite",
	"internal/mission.WriteTrackedFiles":                       "internal/mission.writeTrackedFiles",
	"internal/mission.Store.WriteExportFiles":                  "internal/mission.writeTrackedFiles",
	"internal/mission.writeTrackedFiles":                       "internal/mission.guardWrite",
	"internal/mission.Store.writeBytesWithOutcome":             "internal/mission.guardWrite",
	"internal/mission.Store.persistIntent":                     "internal/mission.guardWrite",
	"internal/mission.Store.persistCorrectionIntent":           "internal/mission.guardWrite",
	"internal/mission.Store.ApplyReflection":                   "internal/mission.guardWrite",
	"internal/mission.Store.finishReflection":                  "internal/mission.guardWrite",
	"internal/mission.Store.applySharedCorrection":             "internal/mission.guardWrite",
	"internal/mission.WriteDelegationSkeletonWithPolicy":       "internal/mission.guardWrite",
	"internal/mission.Store.writeResultsLockedNoteWithOutcome": "internal/mission.guardWrite",
	"internal/mission.Store.writeReflectionsLockedNote":        "internal/mission.guardWrite",
	"internal/mission.Store.appendEventLocked":                 "internal/mission.guardWrite",
	"internal/mission.Store.appendRepositoryEvent":             "internal/mission.guardWrite",
	"internal/mission.Store.deliverOperation":                  "internal/mission.guardWrite",
	"internal/mission.Store.appendTraceLine":                   "internal/mission.guardWrite",
	"internal/mission.Store.prepareTraceSummary":               "internal/mission.guardWrite",
	"internal/hook.sealPolicyStream":                           "guard",
	"internal/hook.prepareStreamPublication":                   "internal/hook.guardChanges",
	"internal/mission.ReplaceRecordFile":                       "internal/mission.guardWrite",
	"internal/auditimport.migrateAuditSession":                 "guard",
	"internal/auditimport.redactFileInPlace":                   "internal/auditimport.RedactLegacyLines",
	"internal/auditimport.RedactLegacyLines":                   "internal/lineguard.GuardAuditLineFull",
	"internal/audit.QuarantineLocal":                           "internal/audit.recoverLines",
	"internal/audit.SalvageChunk":                              "internal/audit.salvageBytes",
	"internal/audit.salvageBytes":                              "internal/audit.recoverLines",
	"internal/audit.recoverLines":                              "internal/audit.decodeSalvageLine",
	"internal/audit.decodeSalvageLine":                         "guard",
	"internal/audit.redactLive":                                "guard",
	"internal/audit.Quarantine":                                "guardLine",
	"internal/hook.appendPolicyAudit":                          "internal/hook.guardAuditLineFull",
	"internal/hook.appendLiveAuditReport":                      "internal/hook.guardAuditLineFull",
	"internal/hook.writeAuditEntryReport":                      "internal/hook.guardAuditLineFull",
	"internal/hook.appendRawAuditLines":                        "internal/hook.guardAuditLineNote",
	"internal/hook.emitAuditSentinel":                          "internal/hook.guardAuditLineNote",
	"internal/hook.emitLegacySentinel":                         "internal/hook.guardAuditLineNote",
	"cmd/ethos.runMissionExport":                               "cmd/ethos.writeExport",
	"internal/adr.Store.writeQuiet":                            "internal/adr.Store.prepare",
	"internal/adr.Store.prepare":                               "internal/redact.LeakRule",
	"internal/provenance.Publisher.Publish":                    "internal/mission.RedactPublicationSnapshot",
	"internal/provenance.Publisher.publishLocked":              "internal/mission.GuardPublicationSummary",
	"internal/provenance.validate":                             "internal/mission.LeakRule",
	"internal/mission.RedactPublicationSnapshot":               "internal/mission.guardWrite",
	"internal/mission.publicationRedact":                       "internal/mission.guardWrite",
	"internal/mission.GuardPublicationSummary":                 "internal/mission.guardValue",
}

// guardAllowed are the registered sinks that do not call a guard themselves,
// each with why every byte they receive is already guarded. A sink is listed
// only with an exact source-chain rationale. The raw damaged-byte exception is
// limited to QuarantineLocal's canonical-local quarantine destination.
var guardAllowed = map[string]string{
	"internal/audit.appendFromFloor":                 "AppendSession opens existing machine-local audit history and forwards only the callback from appendPolicyAudit, which calls guardAuditLineFull before stamping consent",
	"internal/audit.appendAtFloor":                   "appends the line its callback returns; AppendSession receives guardAuditLineFull output and AppendMonotonic receives guardWrite-checked mission events",
	"internal/audit.WriteChunkAtomic":                "the production caller audit.Quarantine checks recovered lines with guardLine before sealing; the old hook.sealDirLocked now exists only in a test fixture",
	"internal/audit.writeMarkerAtomic":               "quarantine marker whose reason went through redactReason, which replaces a reason that still leaks",
	"internal/mission.localReplace":                  "forward callers writeBytesWithOutcome, persistIntent, persistCorrectionIntent, ApplyReflection, finishReflection, applySharedCorrection and WriteDelegationSkeletonWithPolicy call guardWrite; writeBytesWithOutcome(false) via restoreBytes and restoreAtomicFile restore saved destination bytes only",
	"internal/mission.writeContractBytesWithOutcome": "writeContractFile guards bytes before writeContractBytes delegates; writeBytesWithOutcome guards forward bytes before installation, or restores saved destination bytes through restoreBytes with guarding disabled",
	"internal/mission.installAtomicFile":             "writeAtomicFileWithWarning guards forward bytes; restoreAtomicFile restores saved delegation/reflection destination bytes without re-redaction; the writer registry discovers every caller of installAtomicFile and restoreAtomicFile",
	"internal/mission.installPromptArtifact":         "retainDelegationPrompt receives prompt bytes already guarded by WriteDelegationSkeletonWithPolicy, and guardWrite-checks marshaled consent; publishPromptLocked guardWrite-checks and compares exact bytes to captured consent before installation; the writer registry discovers every payload caller of this sink and retainDelegationPrompt",
	"internal/mission.writeTrackedTemp":              "staging callback passed by WriteTrackedFiles to writeTrackedFiles, which guardWrite-checks every new payload; restoreTrackedWith uses the same callback only for saved destination bytes",
	"internal/mission.restoreTrackedWith":            "puts back the destination's own previous bytes, which writeTrackedFiles read before the swap and which were guarded or redacted when first written; it adds no new bytes",
	"internal/audit.WriteLocalAtomic":                "sealPolicyStream requires canonical equality with its namespace guard before local archival or publication; QuarantineLocal guards recovered lines, receives a quarantineReason-checked marker, and stores raw damaged bytes ONLY at p.LocalRoot()/quarantine/<stream-hash>/<digest>.corrupt (retirement records contain a constant, digest, size and timestamp)",
	"internal/audit.replaceAuditFile":                "ReplaceLocalFile forwards only sealPolicyStream canonical-guard-equal immutable payloads, MigrateAuditWithPolicy final sessionLineGuard output (refusing unsafe existing identities), or QuarantineLocal generated diagnostics; QuarantineLocal also calls directly for the explicitly selected published marker with a quarantineReason-checked reason and numeric availability bounds; raw originals go only through WriteLocalAtomic into S quarantine",
	"internal/provenance.Publisher.installFile":      "publishLocked passes it the selected snapshot RedactPublicationSnapshot redacted and the summary union GuardPublicationSummary checked; it is registered with a payload index, so every caller is checked",
	"internal/adr.Store.publish":                     "Store.writeQuiet is its sole caller and marshals Store.prepare output; prepare applies shared redact.Record/redact.Prose and rejects every field with redact.LeakRule for repository ADRs; standalone ADRs remain global",
}

// guardScopes are the packages whose writers reach the tracked tree.
var guardScopes = []string{"internal/mission.", "internal/hook.", "internal/lineguard.", "internal/auditimport.", "internal/audit.", "internal/adr.", "internal/provenance.", "cmd/ethos."}

// TestTrackedSinksCallTheGuard is the source scan for the sink guard: every
// function in a tracked-tree package that creates or renames a file is either
// registered exempt (it writes nothing a record carries) or a guarded sink
// that calls its guard, and every guarded sink still exists and calls it. A
// writer added later with neither fails here.
func TestTrackedSinksCallTheGuard(t *testing.T) {
	funcs := scanReal(t)

	var bad []string
	for key, g := range guardedSinks {
		fi, ok := funcs[key]
		if !ok {
			bad = append(bad, key+": registered as a guarded sink but not found")
			continue
		}
		if !calls(fi, g) {
			bad = append(bad, key+": does not call "+g)
		}
	}
	for key, fi := range funcs {
		if !fi.prims || !inGuardScope(key) {
			continue
		}
		if _, ok := guardedSinks[key]; ok {
			continue
		}
		if e, ok := writerRegistry[key]; ok && e.class == classExempt {
			continue
		}
		if _, ok := guardAllowed[key]; ok {
			continue
		}
		if e, ok := writerRegistry[key]; ok && e.class == classSink {
			bad = append(bad, key+": a sink in the writer registry with no entry in guardedSinks")
			continue
		}
		bad = append(bad, key+": creates a file and is neither exempt nor a guarded sink")
	}
	sort.Strings(bad)
	assert.Empty(t, bad)
}

func inGuardScope(key string) bool {
	for _, p := range guardScopes {
		if strings.HasPrefix(key, p) {
			return true
		}
	}
	return false
}

// TestTrackedSinksCallTheGuard_Mutant proves the scan fails on an unguarded
// writer.
func TestTrackedSinksCallTheGuard_Mutant(t *testing.T) {
	funcs := scanFuncs(t, map[string]string{"internal/mission/x.go": "package mission\nimport \"os\"\nfunc stray() { os.WriteFile(\"a\", nil, 0) }\n"})
	fi, ok := funcs["internal/mission.stray"]
	require.True(t, ok)
	assert.True(t, fi.prims)
	assert.False(t, calls(fi, "internal/mission.guardWrite"))
}
