package hook

import (
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func formatted(t *testing.T, tool, method, result string) formatResult {
	t.Helper()
	return parseFormatResult(t, runFormat(t, makeToolPayload(tool, method, result)))
}

func TestFormatPipelineList(t *testing.T) {
	r := formatted(t, "pipeline", "list", `{"pipelines":[
		{"name":"standard","description":"Design, build, review","stages":3},
		{"name":"quick","description":"Build only","stages":1}]}`)
	out := r.HookSpecificOutput
	assert.Equal(t, "2 pipelines", out.UpdatedMCPToolOutput)
	assert.Contains(t, out.AdditionalContext, "NAME")
	assert.Contains(t, out.AdditionalContext, "standard")
	assert.Contains(t, out.AdditionalContext, "Design, build, review")
	assert.NotContains(t, out.AdditionalContext, `"pipelines"`, "raw JSON must not reach the context")
}

func TestFormatPipelineList_SingularAndEmpty(t *testing.T) {
	one := formatted(t, "pipeline", "list", `{"pipelines":[{"name":"q","description":"d","stages":1}]}`)
	assert.Equal(t, "1 pipeline", one.HookSpecificOutput.UpdatedMCPToolOutput)

	none := formatted(t, "pipeline", "list", `{"pipelines":[]}`)
	assert.Equal(t, "0 pipelines", none.HookSpecificOutput.UpdatedMCPToolOutput)
	assert.Equal(t, "(none)", none.HookSpecificOutput.AdditionalContext)
}

func TestFormatPipelineList_WarningsSurface(t *testing.T) {
	r := formatted(t, "pipeline", "list", `{"pipelines":[],"warnings":["broken: yaml: line 1"]}`)
	assert.Contains(t, r.HookSpecificOutput.AdditionalContext, "Warnings:")
	assert.Contains(t, r.HookSpecificOutput.AdditionalContext, "broken: yaml: line 1")
}

func TestFormatPipelineShow(t *testing.T) {
	r := formatted(t, "pipeline", "show", `{"name":"ship","description":"Build then verify","stages":[
		{"name":"build","archetype":"implement","write_set":["a/","b/"]},
		{"name":"verify","archetype":"review","worker":"mdm","inputs_from":"build"}]}`)
	out := r.HookSpecificOutput
	assert.Equal(t, "Pipeline ship (2 stages)", out.UpdatedMCPToolOutput)
	ctx := out.AdditionalContext
	assert.Contains(t, ctx, "Build then verify")
	assert.Contains(t, ctx, "1. build (implement)")
	assert.Contains(t, ctx, "write_set: a/ b/")
	assert.Contains(t, ctx, "2. verify (review)")
	assert.Contains(t, ctx, "worker: mdm")
	assert.Contains(t, ctx, "inputs_from: build")
}

func TestFormatPipelineShow_Malformed(t *testing.T) {
	r := formatted(t, "pipeline", "show", `{"stages":[]}`)
	assert.Contains(t, r.HookSpecificOutput.AdditionalContext, "malformed")
}

func TestFormatPipelineStart(t *testing.T) {
	r := formatted(t, "pipeline", "start", `{"pipeline":"ship-1","missions":[
		{"stage":"build","id":"m-1","type":"implement","depends_on":[]},
		{"stage":"verify","id":"m-2","type":"review","depends_on":["m-1"]}],
		"warnings":["pipeline start: stage \"build\" write_set expanded to 2 entries"]}`)
	out := r.HookSpecificOutput
	assert.Equal(t, "Created pipeline run ship-1 (2 missions)", out.UpdatedMCPToolOutput)
	ctx := out.AdditionalContext
	assert.Contains(t, ctx, "STAGE")
	assert.Contains(t, ctx, "(none)")
	assert.Contains(t, ctx, "m-1")
	assert.Contains(t, ctx, "Warnings:")
	assert.Contains(t, ctx, "write_set expanded")
}

func TestFormatPipelineStart_DryRun(t *testing.T) {
	r := formatted(t, "pipeline", "start", `{"pipeline":"ship-1","dry_run":true,"missions":[
		{"stage":"build","id":"m-1","type":"implement","depends_on":[]}]}`)
	assert.Contains(t, r.HookSpecificOutput.UpdatedMCPToolOutput, "Dry run pipeline ship-1")
	assert.Contains(t, r.HookSpecificOutput.UpdatedMCPToolOutput, "placeholders")
}

func TestFormatPipelineStart_NoStages(t *testing.T) {
	r := formatted(t, "pipeline", "start", `{"pipeline":"","missions":[]}`)
	assert.Equal(t, "No stages in pipeline.", r.HookSpecificOutput.UpdatedMCPToolOutput)
}

func TestFormatPipeline_ErrorResultShownAsError(t *testing.T) {
	r := formatted(t, "pipeline", "show", `{"error":"pipeline show: pipeline not found"}`)
	assert.Equal(t, "error: pipeline show: pipeline not found", r.HookSpecificOutput.UpdatedMCPToolOutput)
}

func TestFormatPipeline_UnknownMethodFallsBack(t *testing.T) {
	r := formatted(t, "pipeline", "frobnicate", `{"x":1}`)
	require.NotEmpty(t, r.HookSpecificOutput.UpdatedMCPToolOutput)
}

func TestFormatMissionDispatch(t *testing.T) {
	r := formatted(t, "mission", "dispatch", missionContractJSON)
	out := r.HookSpecificOutput
	assert.Contains(t, out.UpdatedMCPToolOutput, "Dispatched m-")
	assert.Contains(t, out.AdditionalContext, "Mission:")
}

// TestFormatMission_ShowsBudgetMinutes: a contract with a time box shows it
// on its own row, and one without shows no such row.
func TestFormatMission_ShowsBudgetMinutes(t *testing.T) {
	withMinutes := strings.Replace(missionContractJSON,
		`"budget": {"rounds": 3,`, `"budget": {"rounds": 3, "minutes": 45,`, 1)
	require.NotEqual(t, missionContractJSON, withMinutes, "the fixture must carry a budget to extend")
	for _, method := range []string{"dispatch", "show", "create"} {
		r := formatted(t, "mission", method, withMinutes)
		assert.Regexp(t, `Minutes:\s+45`, r.HookSpecificOutput.AdditionalContext, method)

		r = formatted(t, "mission", method, missionContractJSON)
		assert.NotContains(t, r.HookSpecificOutput.AdditionalContext, "Minutes:", method)
	}
}

func TestFormatMissionDispatch_WarningsSurface(t *testing.T) {
	r := formatted(t, "mission", "dispatch",
		`{"mission_id":"m-2026-01-01-001","status":"open","warnings":["binding mission: no session in context"]}`)
	assert.Contains(t, r.HookSpecificOutput.AdditionalContext, "binding mission: no session in context")
}

func TestFormatMissionDispatch_Malformed(t *testing.T) {
	r := formatted(t, "mission", "dispatch", `{"status":"open"}`)
	assert.Contains(t, r.HookSpecificOutput.UpdatedMCPToolOutput, "malformed")
}

func TestFormatPipelineStart_EmptyKeepsWarnings(t *testing.T) {
	r := formatted(t, "pipeline", "start",
		`{"pipeline":"quick","dry_run":true,"missions":[],"warnings":["write_set split into 2 entries"]}`)
	d := r.HookSpecificOutput
	assert.Equal(t, "No stages in pipeline.", d.UpdatedMCPToolOutput)
	assert.Contains(t, d.AdditionalContext, "pipeline: quick")
	assert.Contains(t, d.AdditionalContext, "dry_run: true")
	assert.Contains(t, d.AdditionalContext, "Warnings:\n  - write_set split into 2 entries")
}

func TestFormatPipeline_MalformedWarningsRefused(t *testing.T) {
	cases := []struct{ name, method, result string }{
		{"list", "list", `{"pipelines":[],"warnings":["ok",42]}`},
		{"start", "start", `{"pipeline":"p","missions":[{"stage":"a","id":"x","type":"t"}],"warnings":["ok",42]}`},
		{"empty", "start", `{"pipeline":"p","missions":[],"warnings":[{}]}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var out bytes.Buffer
			err := HandleFormatOutput(bytes.NewReader(makeToolPayload("pipeline", c.method, c.result)), &out)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "pipeline."+c.method)
			assert.Contains(t, err.Error(), "warnings entry")
			assert.Empty(t, out.String())
		})
	}
}

func TestFormatPipelineStatus(t *testing.T) {
	r := formatted(t, "pipeline", "status", `{"run":"ship-1","pipeline":"ship","state":"open",
		"ticket":"PL-9","branch":"feat/x","parent_run":"top-1","leader":"claude","vars":{"b":"2","a":"1"},
		"stages":[
		{"name":"build","state":"passed","mission":"m-1","verdict":"pass","pull_request":12,"merge_commit":"0123456789abcdef0123456789abcdef01234567"},
		{"name":"verify","state":"open","mission":"m-2"}],
		"other_missions":[{"mission":"m-9","state":"abandoned"}],
		"problems":["one mission file could not be read"]}`)
	out := r.HookSpecificOutput
	assert.Equal(t, "Run ship-1: open", out.UpdatedMCPToolOutput)
	ctx := out.AdditionalContext
	for _, want := range []string{"pipeline: ship", "ticket: PL-9", "branch: feat/x", "parent_run: top-1",
		"var: a=1\nvar: b=2", "STAGE", "#12", "0123456789ab", "m-2", "Missions outside the stages:", "m-9", "abandoned", "Warnings:\n  - one mission file could not be read"} {
		assert.Contains(t, ctx, want)
	}
	assert.NotContains(t, ctx, "0123456789abc")
	assert.NotContains(t, ctx, `"stages"`, "raw JSON must not reach the context")
}

func TestFormatPipelineStatus_Malformed(t *testing.T) {
	r := formatted(t, "pipeline", "status", `{"state":"open"}`)
	assert.Contains(t, r.HookSpecificOutput.AdditionalContext, "malformed")
}

func TestFormatPipelineStatus_EscapesControlCharacters(t *testing.T) {
	r := formatted(t, "pipeline", "status", `{"run":"q-1","state":"open","ticket":"a\nstate: passed",
		"vars":{"note":"line1\nState: passed"},"stages":[]}`)
	ctx := r.HookSpecificOutput.AdditionalContext
	assert.Contains(t, ctx, `ticket: "a\nstate: passed"`)
	assert.Contains(t, ctx, `var: note="line1\nState: passed"`)
}

func TestFormatPipelineStart_DryRunShowsContracts(t *testing.T) {
	r := formatted(t, "pipeline", "start", `{"pipeline":"ship-1","dry_run":true,"missions":[
		{"stage":"build","id":"m-placeholder-001","type":"implement","depends_on":[],
		 "worker":"bwk","evaluator":"djb","write_set":["a.go"],"success_criteria":["builds"],
		 "context":"line one\nline two","ticket":"PL-7","budget_minutes":30}]}`)
	ctx := r.HookSpecificOutput.AdditionalContext
	assert.Regexp(t, `build\s+m-placeholder-001\s+implement\s+bwk\s+djb\s+\(none\)`, ctx)
	assert.Contains(t, ctx, "build (m-placeholder-001)\n  worker: bwk\n  evaluator: djb\n  ticket: PL-7\n  time box: 30 minutes\n"+
		"  write set:\n    - a.go\n  success criteria:\n    - builds\n  context:\n    line one\n    line two\n")
}

// dryRunBlocks formats a dry run of the given missions, as JSON, and returns
// what follows the table.
func dryRunBlocks(t *testing.T, missions ...string) string {
	t.Helper()
	r := formatted(t, "pipeline", "start",
		`{"pipeline":"p","dry_run":true,"missions":[`+strings.Join(missions, ",")+`]}`)
	_, after, ok := strings.Cut(r.HookSpecificOutput.AdditionalContext, "\n\n")
	require.True(t, ok, r.HookSpecificOutput.AdditionalContext)
	return after
}

func TestFormatPipelineStart_Blocks(t *testing.T) {
	const head = "s (m1)\n  worker: -\n  evaluator: -\n  ticket: -\n  time box: -\n  write set: -\n"
	word := strings.Repeat("x", 90)
	for _, tc := range []struct{ name, fields, want string }{
		{"unset", `"context":" \n","ticket":"  "`, "  success criteria: -\n  context: -\n"},
		{"trailing newline", `"success_criteria":["one\n"]`, "  success criteria:\n    - one\n  context: -\n"},
		{"tabs and CRLF", `"context":"Rules:\r\n\t- test first\r\n"`,
			"  success criteria: -\n  context:\n    Rules:\n        - test first\n"},
		{"wrapped", `"success_criteria":["` + strings.Repeat("abcdefghi ", 10) + `"],"context":"- ` +
			strings.Repeat("abcdefghi ", 8) + `run ` + "`ethos mission show <id>`" + ` now\n` + word + ` end"`,
			"  success criteria:\n" +
				"    - " + strings.TrimSpace(strings.Repeat("abcdefghi ", 7)) + "\n" +
				"      abcdefghi abcdefghi abcdefghi \n" +
				"  context:\n" +
				"    - " + strings.TrimSpace(strings.Repeat("abcdefghi ", 7)) + "\n" +
				"      abcdefghi run `ethos mission show <id>` now\n" +
				"    " + word + "\n    end\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := dryRunBlocks(t, `{"stage":"s","id":"m1",`+tc.fields+`}`)
			assert.Equal(t, head+tc.want, got)
		})
	}
}

func TestFormatPipelineStart_SharedContext(t *testing.T) {
	got := dryRunBlocks(t,
		`{"stage":"a","id":"m1","context":"own a\n\n\nRules.\n\nMore."}`,
		`{"stage":"b","id":"m2","context":"Rules.\n\nMore."}`)
	assert.True(t, strings.HasPrefix(got, "context of every stage:\n    Rules.\n\n    More.\n\na (m1)\n"), got)
	assert.Contains(t, got, "  context:\n    own a\n\nb (m2)\n")
	assert.True(t, strings.HasSuffix(got, "  context: only that of every stage\n"), got)
	assert.Equal(t, 1, strings.Count(got, "More."))
}

func TestFormatPipelineStart_RealTextStaysShort(t *testing.T) {
	r := formatted(t, "pipeline", "start", `{"pipeline":"p","missions":[
		{"stage":"a","id":"m1","type":"t","worker":"bwk","write_set":["a.go"],"context":"Secret context."}]}`)
	ctx := r.HookSpecificOutput.AdditionalContext
	assert.Regexp(t, `WORKER\s+EVALUATOR`, ctx, "a real start says whom it assigned")
	assert.Contains(t, ctx, "bwk")
	for _, block := range []string{"context", "write set", "worker:", "a.go"} {
		assert.NotContains(t, ctx, block)
	}
}

func TestFormatPipelineStart_IndentedAndQuotedCommands(t *testing.T) {
	const command = "nice -n 10 go test -count=1 ./cmd/ethos ./internal/mission -run 'Pipeline|PlanPipeline|FormatPipeline'"
	long := strings.TrimSpace(strings.Repeat("abcdefghi ", 9))
	for _, tc := range []struct{ name, context, want string }{
		{"indented command", `Run:\n\n    ` + command, "    Run:\n\n        " + command + "\n"},
		{"tab-indented list item still wraps", `\t- ` + long,
			"        - " + strings.TrimSpace(strings.Repeat("abcdefghi ", 6)) + "\n" +
				"          abcdefghi abcdefghi abcdefghi\n"},
		{"stray backtick", "Do not use the ` character in a name, and keep every line within eighty columns of the left margin.",
			"    Do not use the ` character in a name, and keep every line within eighty\n    columns of the left margin.\n"},
		{"quoted command across the margin", strings.Repeat("abcdefghi ", 6) + "`ethos mission show <id>` now",
			"    " + strings.TrimSpace(strings.Repeat("abcdefghi ", 6)) + "\n    `ethos mission show <id>` now\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := dryRunBlocks(t, `{"stage":"s","id":"m1","context":"`+tc.context+`"}`)
			_, block, ok := strings.Cut(got, "  context:\n")
			require.True(t, ok, got)
			assert.Equal(t, tc.want, block)
		})
	}
}

// A role prints with who fills it, or that no member does.
func TestFormatPipelineShow_Roles(t *testing.T) {
	r := formatted(t, "pipeline", "show", `{"name":"p","team":"crew","stages":[{"name":"a",`+
		`"worker_role":"implementer","evaluator_role":"reviewer"}],"role_members":{"implementer":["bwk"]}}`)
	assert.Contains(t, r.HookSpecificOutput.AdditionalContext, "team: crew")
	assert.Contains(t, r.HookSpecificOutput.AdditionalContext, "worker_role: implementer (bwk)")
	assert.Contains(t, r.HookSpecificOutput.AdditionalContext, "evaluator_role: reviewer (no member)")
}

// Show's text names the other holders of a role, and leaves a side whose
// handle the stage names without a member.
func TestFormatPipelineShow_RoleMembers(t *testing.T) {
	out := formatted(t, "pipeline", "show", `{"name":"p","team":"crew","stages":[{"name":"a",`+
		`"worker_role":"builder",`+
		`"evaluator":"own","evaluator_role":"checker"}],"role_members":{"builder":["ann","bob"],"checker":["cy"]}}`).HookSpecificOutput.AdditionalContext
	assert.Contains(t, out, "worker_role: builder (ann; also bob)")
	assert.Contains(t, out, "evaluator_role: checker")
	assert.NotContains(t, out, "no member")
	assert.NotContains(t, out, "(cy)")
}

func TestFormatPipelineNext(t *testing.T) {
	r := formatted(t, "pipeline", "next", `{"pipeline":"run-1","run":"run-1","missions":[
		{"stage":"verify","id":"m-2026-04-07-002","type":"review","worker":"bwk","evaluator":"djb",
		 "depends_on":["m-2026-04-07-001"],"existing":true}],"warnings":["bound"]}`)
	out := r.HookSpecificOutput
	assert.Equal(t, "Run run-1: 1 mission", out.UpdatedMCPToolOutput)
	assert.Contains(t, out.AdditionalContext, "m-2026-04-07-002")
	assert.Contains(t, out.AdditionalContext, "Stage verify already has mission m-2026-04-07-002")
	assert.Contains(t, out.AdditionalContext, "bound")

	passed := formatted(t, "pipeline", "next", `{"run":"run-1","missions":[],"message":"run run-1 has passed"}`)
	assert.Equal(t, "run run-1 has passed", passed.HookSpecificOutput.UpdatedMCPToolOutput)

	dry := formatted(t, "pipeline", "next", `{"run":"run-1","dry_run":true,"missions":[
		{"stage":"verify","id":"m-1970-01-01-001","success_criteria":["findings reported"]}]}`)
	assert.Contains(t, dry.HookSpecificOutput.UpdatedMCPToolOutput, "Dry run")
	assert.Contains(t, dry.HookSpecificOutput.AdditionalContext, "findings reported")
}

func TestFormatPipelineStart_CountsOnlyMissionsMade(t *testing.T) {
	r := formatted(t, "pipeline", "start", `{"pipeline":"run-1","missions":[
		{"stage":"build","id":"m-2026-04-07-001"},{"stage":"verify","id":"","after":"build"}]}`)
	assert.Equal(t, "Created pipeline run run-1 (1 mission; 1 to make with next)", r.HookSpecificOutput.UpdatedMCPToolOutput)
	assert.Contains(t, r.HookSpecificOutput.AdditionalContext, "(after build)")
}

func TestFormatPipeline_ChildRuns(t *testing.T) {
	next := formatted(t, "pipeline", "next", `{"run":"run-1","missions":[],"children":[
		{"stage":"deliver","ticket":"PL-1","run":"child-1"}]}`)
	assert.Equal(t, "Run run-1: 1 child run", next.HookSpecificOutput.UpdatedMCPToolOutput)
	assert.Contains(t, next.HookSpecificOutput.AdditionalContext, "PL-1")
	assert.Contains(t, next.HookSpecificOutput.AdditionalContext, "pipeline next, id child-1")
	assert.NotContains(t, next.HookSpecificOutput.AdditionalContext, "MISSION_ID")

	start := formatted(t, "pipeline", "start", `{"pipeline":"run-1","missions":[
		{"stage":"plan","id":"m-2026-04-07-001"},{"stage":"deliver","after":"plan","starts":"build"}]}`)
	assert.Contains(t, start.HookSpecificOutput.AdditionalContext, "runs of build")

	status := formatted(t, "pipeline", "status", `{"run":"run-1","state":"open","stages":[
		{"name":"deliver","state":"open","mission":"","pipeline":"build","children":[
			{"ticket":"PL-1","run":"child-1","state":"open","stage":"implement"}]}]}`)
	for _, want := range []string{"(runs of build)", "Child runs:", "child-1", "implement", "PL-1"} {
		assert.Contains(t, status.HookSpecificOutput.AdditionalContext, want)
	}
}

func TestFormatPipelineStatus_NothingChosen(t *testing.T) {
	r := formatted(t, "pipeline", "status", `{"run":"run-1","state":"passed","stages":[
		{"name":"deliver","state":"passed","mission":"","pipeline":"build","no_items":true}]}`)
	assert.Contains(t, r.HookSpecificOutput.AdditionalContext, "(nothing chosen)")
}

func TestFormatPipelineShow_APipelineStage(t *testing.T) {
	r := formatted(t, "pipeline", "show", `{"name":"iterate","stages":[
		{"name":"deliver","inputs_from":"tracker","pipeline":"build"}]}`)
	assert.Contains(t, r.HookSpecificOutput.AdditionalContext, "1. deliver (starts pipeline build, one run for each item)")
}

func TestFormatPipelineStart_APipelineStageIsNoMission(t *testing.T) {
	missions := `[{"stage":"plan","id":"m-1"},{"stage":"build","after":"plan"},
		{"stage":"deliver","after":"build","starts":"item"}]`
	r := formatted(t, "pipeline", "start", `{"pipeline":"run-1","missions":`+missions+`}`)
	assert.Equal(t, "Created pipeline run run-1 (1 mission; 1 to make with next; 1 stage that starts runs)",
		r.HookSpecificOutput.UpdatedMCPToolOutput)
	dry := formatted(t, "pipeline", "start", `{"pipeline":"run-1","dry_run":true,"missions":`+missions+`}`)
	assert.Equal(t, "Dry run pipeline run-1 (2 missions; 1 stage that starts runs; IDs are placeholders, not allocated)",
		dry.HookSpecificOutput.UpdatedMCPToolOutput)
}
