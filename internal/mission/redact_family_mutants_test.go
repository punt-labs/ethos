package mission

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// rawHelpers stand in for the redactors in a mutant: they keep the call's shape
// and return the value unredacted, so the write after them is kept and its bytes
// are raw.
const rawHelpers = `package mission

import "fmt"

func rawYAMLNotify[T any](repoRoot string, v T, checks ...func(redacted T) error) ([]byte, Announcement, error) {
	return []byte(fmt.Sprint(repoRoot, v)), nil, nil
}

func rawRecordNotify[T any](repoRoot string, v T) (T, Announcement, error) { return v, nil, nil }

func rawTraceSummary(c *Contract, result *Result) ([]byte, Announcement, error) {
	return []byte(fmt.Sprint(c, result)), nil, nil
}
`

// TestRealSourceMutants_WriterFamilies removes the redactor from one writer of
// each family of tracked record and keeps the write. Each mutant is the real
// file with one expression replaced, type-checked with the real packages, and
// the scan must report the writer it was made in.
func TestRealSourceMutants_WriterFamilies(t *testing.T) {
	for _, tc := range []struct {
		name, file, from, to string
		want                 []string
	}{
		{
			"the contract is marshalled without the redactor",
			"internal/mission/store.go",
			"data, say, err := RedactedYAMLNotify(s.repoRoot, *c, s.contractRedactionCheck(c))",
			"data, say, err := rawYAMLNotify(s.repoRoot, *c, s.contractRedactionCheck(c))",
			[]string{"internal/mission.Store.writeContractNoteAt is registered as redacting but does not call internal/mission.RedactedYAMLNotify"},
		},
		{
			"the results are marshalled without the redactor",
			"internal/mission/store.go",
			"data, say, err := RedactedYAMLNotify(s.repoRoot, resultsFile{Results: rs})",
			"data, say, err := rawYAMLNotify(s.repoRoot, resultsFile{Results: rs})",
			[]string{"internal/mission.Store.writeResultsLockedNoteWithOutcome is registered as redacting but does not call internal/mission.RedactedYAMLNotify"},
		},
		{
			"the reflections are marshalled without the redactor",
			"internal/mission/store.go",
			"data, say, err := RedactedYAMLNotify(s.repoRoot, reflectionsFile{Reflections: rs})",
			"data, say, err := rawYAMLNotify(s.repoRoot, reflectionsFile{Reflections: rs})",
			[]string{"writer internal/mission.Store.writeReflectionsLockedNote calls no redaction choke point"},
		},
		{
			"a reflection is applied without the redactor",
			"internal/mission/reflection_authority.go",
			"staged, _, err = RedactRecordNotify(s.repoRoot, staged)",
			"staged, _, err = rawRecordNotify(s.repoRoot, staged)",
			[]string{"internal/mission.Store.ApplyReflection is registered as redacting but does not call internal/mission.RedactRecordNotify"},
		},
		{
			"the delegation prompt skips the path redactor",
			"internal/mission/delegation.go",
			"body := redact.Body(payload.Prompt)",
			"body := append([]byte(nil), payload.Prompt...)\n\t_ = redact",
			[]string{"internal/mission.WriteDelegationSkeletonWithPolicy: the retainDelegationPrompt call's data argument is not fed by a redaction choke point"},
		},
		{
			"the delegation record is marshalled without the redactor",
			"internal/mission/delegation.go",
			"data, sayRecord, err := RedactedYAMLNotify(repoRoot, d)",
			"data, sayRecord, err := rawYAMLNotify(repoRoot, d)",
			[]string{"internal/mission.WriteDelegationSkeletonWithPolicy: the localReplace call's data argument is not fed by a redaction choke point"},
		},
		{
			"the missions.jsonl summary skips the record redactor",
			"internal/mission/trace.go",
			"summary, say, err := RedactRecordNotify(s.repoRoot, buildTraceSummary(c, result))",
			"summary, say, err := rawRecordNotify(s.repoRoot, buildTraceSummary(c, result))",
			[]string{"internal/mission.Store.prepareTraceSummary is registered as redacting but does not call internal/mission.RedactRecordNotify"},
		},
		{
			"the missions.jsonl line is built without prepareTraceSummary",
			"internal/mission/store.go",
			"traceLine, traceSay, err = s.prepareTraceSummary(c, gated)",
			"traceLine, traceSay, err = rawTraceSummary(c, gated)",
			[]string{"writer internal/mission.Store.close calls no redaction choke point"},
		},
		{
			"the ADR text skips the shared redactor",
			"internal/adr/repository.go",
			"next = redact.Prose(next)",
			"_ = redact.Prose",
			[]string{"internal/adr.Store.prepare is registered as redacting but does not call internal/redact.Prose"},
		},
		{
			"the live session audit entry is built from the raw hook input",
			"internal/hook/audit_log.go",
			"entry, rewritten := buildAuditEntryNote(input, sessionID, repoRoot, now)",
			"entry, rewritten := auditEntry{Tool: fmt.Sprint(input)}, false",
			[]string{"internal/hook.handleAuditLog"},
		},
		{
			"the sealed session audit stream skips the namespace line guard",
			"internal/hook/audit_repository.go",
			"guard := LiveLineGuard(p, s.Namespace)",
			"guard := audit.LineGuard(func(line []byte) ([]byte, string, bool) { return line, \"\", false })",
			[]string{"internal/hook.sealPolicyStream is registered as redacting but does not call internal/hook.LiveLineGuard"},
		},
		{
			"the publication snapshot is written without redacting it",
			"internal/provenance/publish.go",
			"mission.RedactPublicationSnapshot(",
			"rawPublicationSnapshot(",
			[]string{"internal/provenance.Publisher.Publish is registered as redacting but does not call internal/mission.RedactPublicationSnapshot"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sources := loadSources(t, "../..")
			orig, ok := sources[tc.file]
			require.True(t, ok, tc.file)
			require.Contains(t, orig, tc.from, "the mutation must replace real production text")
			sources[tc.file] = strings.Replace(orig, tc.from, tc.to, 1)
			sources["internal/mission/zz_raw_helpers.go"] = rawHelpers
			if strings.HasPrefix(tc.file, "internal/provenance/") {
				sources["internal/provenance/zz_raw_snapshot.go"] = `package provenance

import "github.com/punt-labs/ethos/v4/internal/mission"

func rawPublicationSnapshot(repoRoot string, s mission.PublicationSnapshot) (mission.PublicationSnapshot, error) {
	return s, nil
}
`
			}
			bad := strings.Join(checkAll(scanSources(t, sources)), "\n")
			for _, w := range tc.want {
				assert.Contains(t, bad, w, "the checker accepted the mutant")
			}
		})
	}
}
