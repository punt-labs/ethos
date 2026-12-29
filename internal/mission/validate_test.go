package mission

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// validContract returns a fully-populated Contract that passes Validate.
// Tests mutate copies of this to exercise individual failure modes.
func validContract() Contract {
	return Contract{
		MissionID: "m-2026-04-07-001",
		Status:    StatusOpen,
		CreatedAt: "2026-04-07T21:30:00Z",
		UpdatedAt: "2026-04-07T21:30:00Z",
		Leader:    "claude",
		Worker:    "bwk",
		Evaluator: Evaluator{
			Handle:   "djb",
			PinnedAt: "2026-04-07T21:30:00Z",
		},
		Inputs: Inputs{
			Ticket: "ethos-07m.5",
			Files:  []string{"internal/session/store.go"},
		},
		WriteSet:        []string{"internal/mission/", "cmd/ethos/mission.go"},
		Tools:           []string{"Read", "Write", "Edit"},
		SuccessCriteria: []string{"make check passes"},
		Budget: Budget{
			Rounds:              3,
			ReflectionAfterEach: true,
		},
		CurrentRound: 1,
	}
}

func TestValidate_HappyPath(t *testing.T) {
	c := validContract()
	require.NoError(t, c.Validate())
}

func TestValidate(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(*Contract)
		wantErr string
	}{
		// Rule 1: mission_id pattern
		{
			name:    "rule 1: missing mission_id",
			mutate:  func(c *Contract) { c.MissionID = "" },
			wantErr: "invalid mission_id",
		},
		{
			name:    "rule 1: malformed mission_id",
			mutate:  func(c *Contract) { c.MissionID = "mission-001" },
			wantErr: "invalid mission_id",
		},
		{
			name:    "rule 1: bad date in mission_id",
			mutate:  func(c *Contract) { c.MissionID = "m-26-4-7-001" },
			wantErr: "invalid mission_id",
		},
		{
			name:    "rule 1: short counter in mission_id",
			mutate:  func(c *Contract) { c.MissionID = "m-2026-04-07-1" },
			wantErr: "invalid mission_id",
		},

		// Rule 4: updated_at RFC3339
		{
			name:    "rule 4: empty updated_at",
			mutate:  func(c *Contract) { c.UpdatedAt = "" },
			wantErr: "invalid updated_at",
		},
		{
			name:    "rule 4: malformed updated_at",
			mutate:  func(c *Contract) { c.UpdatedAt = "not-a-time" },
			wantErr: "invalid updated_at",
		},

		// Rule 5: status↔closed_at invariant
		{
			name:    "rule 5: open with closed_at set",
			mutate:  func(c *Contract) { c.ClosedAt = "2026-04-07T22:00:00Z" },
			wantErr: "status is open but closed_at is set",
		},
		{
			name: "rule 5: closed without closed_at",
			mutate: func(c *Contract) {
				c.Status = StatusClosed
			},
			wantErr: "closed_at is empty",
		},
		{
			name: "rule 5: failed without closed_at",
			mutate: func(c *Contract) {
				c.Status = StatusFailed
			},
			wantErr: "closed_at is empty",
		},
		{
			name: "rule 5: closed with malformed closed_at",
			mutate: func(c *Contract) {
				c.Status = StatusClosed
				c.ClosedAt = "not-a-time"
			},
			wantErr: "invalid closed_at",
		},

		// write_set_released_at: parseable as RFC3339 when set
		{
			name:    "malformed write_set_released_at",
			mutate:  func(c *Contract) { c.WriteSetReleasedAt = "not-a-time" },
			wantErr: "invalid write_set_released_at",
		},

		// Rule 2: status enum
		{
			name:    "rule 2: empty status",
			mutate:  func(c *Contract) { c.Status = "" },
			wantErr: "invalid status",
		},
		{
			name:    "rule 2: unknown status",
			mutate:  func(c *Contract) { c.Status = "in_progress" },
			wantErr: "invalid status",
		},

		// Rule 3: created_at RFC3339
		{
			name:    "rule 3: empty created_at",
			mutate:  func(c *Contract) { c.CreatedAt = "" },
			wantErr: "invalid created_at",
		},
		{
			name:    "rule 3: malformed created_at",
			mutate:  func(c *Contract) { c.CreatedAt = "yesterday" },
			wantErr: "invalid created_at",
		},
		{
			name:    "rule 3: missing timezone in created_at",
			mutate:  func(c *Contract) { c.CreatedAt = "2026-04-07T21:30:00" },
			wantErr: "invalid created_at",
		},

		// Rule 4: leader required
		{
			name:    "rule 4: empty leader",
			mutate:  func(c *Contract) { c.Leader = "" },
			wantErr: "leader is required",
		},
		{
			name:    "rule 4: whitespace-only leader",
			mutate:  func(c *Contract) { c.Leader = "   " },
			wantErr: "leader is required",
		},

		// Rule 5: worker required
		{
			name:    "rule 5: empty worker",
			mutate:  func(c *Contract) { c.Worker = "" },
			wantErr: "worker is required",
		},

		// Rule 6: evaluator.handle required
		{
			name:    "rule 6: empty evaluator handle",
			mutate:  func(c *Contract) { c.Evaluator.Handle = "" },
			wantErr: "evaluator.handle is required",
		},

		// Rule 7: evaluator.pinned_at RFC3339
		{
			name:    "rule 7: empty evaluator pinned_at",
			mutate:  func(c *Contract) { c.Evaluator.PinnedAt = "" },
			wantErr: "invalid evaluator.pinned_at",
		},
		{
			name:    "rule 7: malformed evaluator pinned_at",
			mutate:  func(c *Contract) { c.Evaluator.PinnedAt = "now" },
			wantErr: "invalid evaluator.pinned_at",
		},

		// Rule 8: write_set non-empty + path validation
		{
			name:    "rule 8: empty write_set",
			mutate:  func(c *Contract) { c.WriteSet = nil },
			wantErr: "write_set must contain at least one entry",
		},

		// Rule 9: budget.rounds in [1, 10]
		{
			name:    "rule 9: zero rounds",
			mutate:  func(c *Contract) { c.Budget.Rounds = 0 },
			wantErr: "budget.rounds 0 out of range",
		},
		{
			name:    "rule 9: negative rounds",
			mutate:  func(c *Contract) { c.Budget.Rounds = -1 },
			wantErr: "budget.rounds -1 out of range",
		},
		{
			name:    "rule 9: rounds above max",
			mutate:  func(c *Contract) { c.Budget.Rounds = 11 },
			wantErr: "budget.rounds 11 out of range",
		},

		// Rule 10: success_criteria non-empty
		{
			name:    "rule 10: empty success_criteria",
			mutate:  func(c *Contract) { c.SuccessCriteria = nil },
			wantErr: "success_criteria must contain at least one entry",
		},
		{
			name:    "rule 10: blank success_criteria entry",
			mutate:  func(c *Contract) { c.SuccessCriteria = []string{""} },
			wantErr: "success_criteria[0]: must not be empty",
		},
		{
			name:    "rule 10: whitespace-only success_criteria entry",
			mutate:  func(c *Contract) { c.SuccessCriteria = []string{"   "} },
			wantErr: "success_criteria[0]: must not be empty",
		},
		{
			name:    "rule 10: valid then blank success_criteria entry",
			mutate:  func(c *Contract) { c.SuccessCriteria = []string{"make check passes", ""} },
			wantErr: "success_criteria[1]: must not be empty",
		},

		// Rule 14: current_round in [1, budget.rounds]. Store.Create
		// and Store.loadLocked rewrite CurrentRound == 0 to 1 before
		// calling Validate, but a caller that builds a Contract
		// directly (MCP tests, hand-rolled fixtures) bypasses those
		// paths and must still see the range rejection.
		{
			name:    "rule 14: current_round zero",
			mutate:  func(c *Contract) { c.CurrentRound = 0 },
			wantErr: "current_round 0 out of range",
		},
		{
			name: "rule 14: current_round exceeds budget",
			mutate: func(c *Contract) {
				c.CurrentRound = 4
				c.Budget.Rounds = 3
			},
			wantErr: "current_round 4 out of range",
		},
		{
			name:    "rule 14: current_round above max budget",
			mutate:  func(c *Contract) { c.CurrentRound = 11 },
			wantErr: "current_round 11 out of range",
		},

		// Rule 6: type accepts empty (Store.Create defaults it),
		// rejects control characters when set.
		{
			name:    "rule 6: type with control character",
			mutate:  func(c *Contract) { c.Type = "implement\n" },
			wantErr: "type contains control character",
		},
		{
			name:    "rule 6: type with escape sequence",
			mutate:  func(c *Contract) { c.Type = "design\x1b" },
			wantErr: "type contains control character",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := validContract()
			tt.mutate(&c)
			err := c.Validate()
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}

// TestValidate_RejectsPathTraversal asserts that the write_set rejects
// every documented path-traversal form. This is a security boundary —
// the contract is the trust point, so the rule is enforced at parse time.
func TestValidate_RejectsPathTraversal(t *testing.T) {
	tests := []struct {
		name         string
		path         string
		wantErrMatch string
	}{
		{name: "parent escape", path: "../etc/passwd", wantErrMatch: "path traversal"},
		{name: "embedded parent escape", path: "internal/../../../tmp", wantErrMatch: "path traversal"},
		{name: "absolute unix path", path: "/etc/passwd", wantErrMatch: "relative path"},
		{name: "empty entry", path: "", wantErrMatch: "empty or whitespace"},
		{name: "whitespace-only entry", path: "   ", wantErrMatch: "empty or whitespace"},
		{name: "single dot dot", path: "..", wantErrMatch: "path traversal"},
		{name: "trailing parent", path: "internal/..", wantErrMatch: "path traversal"},
		{name: "backslash parent (windows form)", path: `internal\..\..\tmp`, wantErrMatch: "path traversal"},
		{name: "null byte", path: "internal/foo\x00/bar", wantErrMatch: "null byte"},
		{name: "null byte truncation", path: "allowed\x00../etc/passwd", wantErrMatch: "null byte"},
		{name: "newline", path: "internal/foo\nbar", wantErrMatch: "control character"},
		{name: "carriage return", path: "internal/foo\rbar", wantErrMatch: "control character"},
		{name: "escape", path: "internal/foo\x1bbar", wantErrMatch: "control character"},
		{name: "tab", path: "internal/foo\tbar", wantErrMatch: "control character"},
		{name: "DEL", path: "internal/foo\x7fbar", wantErrMatch: "control character"},
		{name: "windows drive letter upper", path: `C:\foo`, wantErrMatch: "drive letter"},
		{name: "windows drive letter lower", path: `d:\foo`, wantErrMatch: "drive letter"},
		{name: "windows drive letter with forward slash", path: "E:/foo", wantErrMatch: "drive letter"},
		{name: "UNC path backslash", path: `\\server\share\file`, wantErrMatch: "relative path"},
		{name: "UNC path forward slash", path: "//server/share/file", wantErrMatch: "relative path"},
		// Colon rejection: SubagentStart joins write_set entries with
		// `:` into ETHOS_VERIFIER_ALLOWLIST. A contract entry with an
		// embedded colon would smuggle a second allowlist entry past
		// admission control. Reject at the trust boundary.
		{name: "rejects embedded colon", path: "foo:/etc/passwd", wantErrMatch: "contains colon"},
		{name: "rejects mid-path colon", path: "internal/foo:bar.go", wantErrMatch: "contains colon"},
		{name: "rejects trailing colon", path: "internal/foo:", wantErrMatch: "contains colon"},
		// Root-claim rejection: a write_set entry that normalizes to
		// "the project root" (only `.` segments and slashes) would
		// silently bypass the conflict check because pathsOverlap
		// against an empty segment list returns false. Bugbot caught
		// this on PR #178; the per-entry validator now blocks the
		// input upstream so the conflict check never sees it.
		{name: "rejects lone dot", path: ".", wantErrMatch: "claims the project root"},
		{name: "rejects dot with trailing slash", path: "./", wantErrMatch: "claims the project root"},
		{name: "rejects dot-slash-dot", path: "./.", wantErrMatch: "claims the project root"},
		{name: "rejects multiple dot segments", path: "././", wantErrMatch: "claims the project root"},
		// Glob-root rejection, the same class one notation over
		// (ethos-qy7k round 2): now that containment is glob-aware, an
		// entry made only of glob metacharacters contains every path
		// in the repo while naming none of them.
		{name: "rejects bare doublestar", path: "**", wantErrMatch: "claims the whole tree"},
		{name: "rejects bare star", path: "*", wantErrMatch: "claims the whole tree"},
		{name: "rejects star slash doublestar", path: "*/**", wantErrMatch: "claims the whole tree"},
		{name: "rejects doublestar with trailing slash", path: "**/", wantErrMatch: "claims the whole tree"},
		{name: "rejects bare question mark", path: "?", wantErrMatch: "claims the whole tree"},
		{name: "rejects dot slash doublestar", path: "./**", wantErrMatch: "claims the whole tree"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := validContract()
			c.WriteSet = []string{tt.path}
			err := c.Validate()
			require.Error(t, err, "expected validation error for path %q", tt.path)
			assert.Contains(t, err.Error(), tt.wantErrMatch)
		})
	}
}

// TestValidate_RejectsControlCharsInHandles asserts that Leader,
// Worker, and Evaluator.Handle reject any value containing a C0
// control character. json.Marshal escapes control characters inside
// strings, so a newline in a handle doesn't literally forge a new
// JSONL log line; the real concerns are terminal/CLI injection via
// ANSI escape sequences in display output and downstream tools that
// don't unescape JSON. Reject at the trust boundary regardless.
func TestValidate_RejectsControlCharsInHandles(t *testing.T) {
	tests := []struct {
		name   string
		field  string // for error message context
		mutate func(*Contract)
	}{
		// Leader
		{name: "leader newline", field: "leader", mutate: func(c *Contract) { c.Leader = "claude\nFAKE" }},
		{name: "leader carriage return", field: "leader", mutate: func(c *Contract) { c.Leader = "claude\rFAKE" }},
		{name: "leader escape", field: "leader", mutate: func(c *Contract) { c.Leader = "claude\x1bFAKE" }},
		{name: "leader tab", field: "leader", mutate: func(c *Contract) { c.Leader = "claude\tFAKE" }},
		{name: "leader null byte", field: "leader", mutate: func(c *Contract) { c.Leader = "claude\x00FAKE" }},
		{name: "leader DEL", field: "leader", mutate: func(c *Contract) { c.Leader = "claude\x7fFAKE" }},

		// Worker
		{name: "worker newline", field: "worker", mutate: func(c *Contract) { c.Worker = "bwk\nFAKE" }},
		{name: "worker escape", field: "worker", mutate: func(c *Contract) { c.Worker = "bwk\x1bFAKE" }},

		// Evaluator.Handle
		{name: "evaluator newline", field: "evaluator.handle", mutate: func(c *Contract) { c.Evaluator.Handle = "djb\nFAKE" }},
		{name: "evaluator escape", field: "evaluator.handle", mutate: func(c *Contract) { c.Evaluator.Handle = "djb\x1bFAKE" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := validContract()
			tt.mutate(&c)
			err := c.Validate()
			require.Error(t, err, "expected validation error for %s", tt.name)
			assert.Contains(t, err.Error(), tt.field+" contains control character")
		})
	}
}

// TestValidate_WriteSetErrorsNameTheField asserts the M2 parity
// fix: the Contract.Validate path still names "write_set entry" in
// the error so the operator can locate the field they can fix. The
// result validator names "files_changed" instead — the two fields
// share one helper but surface different contexts.
func TestValidate_WriteSetErrorsNameTheField(t *testing.T) {
	cases := []struct {
		name string
		path string
	}{
		{"traversal", "../etc/passwd"},
		{"absolute", "/etc/passwd"},
		{"null byte", "internal/\x00bad"},
		{"control character", "internal/\nbad"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := validContract()
			c.WriteSet = []string{tc.path}
			err := c.Validate()
			require.Error(t, err)
			msg := err.Error()
			assert.Contains(t, msg, "write_set entry",
				"Contract.Validate must name write_set entry, got: %s", msg)
			assert.NotContains(t, msg, "files_changed",
				"Contract.Validate must not name files_changed, got: %s", msg)
		})
	}
}

// TestValidate_AcceptsSingleDotSegment asserts that `./foo` is treated
// as legitimate path syntax, not as path traversal. Single-dot segments
// are a common shell convention and do not escape the base directory.
// The reviewer suggested rejecting them; this was overridden — rejecting
// single-dot would produce false positives on legitimate paths.
func TestValidate_AcceptsSingleDotSegment(t *testing.T) {
	tests := []string{
		"./internal/mission/",
		"internal/./mission/",
		"./cmd/ethos/mission.go",
	}
	for _, path := range tests {
		t.Run(path, func(t *testing.T) {
			c := validContract()
			c.WriteSet = []string{path}
			require.NoError(t, c.Validate())
		})
	}
}

// TestValidate_AcceptsAnchoredGlobs asserts the glob-root rejection is
// scoped to the all-metacharacter form: a glob anchored under a real
// directory is a legitimate write_set entry and stays one.
func TestValidate_AcceptsAnchoredGlobs(t *testing.T) {
	tests := []string{
		"docs/**",
		"docs/**/",
		"internal/mission/*.go",
		"internal/**/store.go",
		"*.go",
		// Brackets are filename characters, not metacharacters, so a
		// bracketed name is an ordinary literal entry — never a
		// metacharacter-only claim on the whole tree.
		"[abc]",
		"docs/[draft].md",
		"app/routes/[id].tsx",
		"app/[id]/page.tsx",
	}
	for _, path := range tests {
		t.Run(path, func(t *testing.T) {
			c := validContract()
			c.WriteSet = []string{path}
			require.NoError(t, c.Validate())
		})
	}
}

// TestValidate_RejectsZeroWidthUnicode asserts that write_set entries
// containing invisible zero-width Unicode characters are rejected.
// These runes are invisible in most terminals and editors, making them
// a vector for path confusion: two paths that appear identical to the
// operator but differ by a BOM or ZWSP would be treated as distinct
// by the filesystem. Reject at the trust boundary.
func TestValidate_RejectsZeroWidthUnicode(t *testing.T) {
	tests := []struct {
		name string
		path string
	}{
		{name: "BOM prefix", path: "\uFEFFinternal/foo"},
		{name: "ZWSP embedded", path: "internal/\u200Bfoo"},
		{name: "ZWNJ embedded", path: "internal/\u200Cfoo"},
		{name: "ZWJ embedded", path: "internal/\u200Dfoo"},
		{name: "word joiner embedded", path: "internal/\u2060foo"},
		{name: "noncharacter FFFE embedded", path: "internal/\uFFFEfoo"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := validContract()
			c.WriteSet = []string{tt.path}
			err := c.Validate()
			require.Error(t, err, "expected validation error for path with zero-width char")
			assert.Contains(t, err.Error(), "zero-width Unicode character")
		})
	}
}

// TestValidate_ZeroWidthNoFalsePositive asserts that clean paths
// containing ordinary Unicode are not rejected by the zero-width check.
func TestValidate_ZeroWidthNoFalsePositive(t *testing.T) {
	paths := []string{
		"internal/mission/",
		"cmd/ethos/main.go",
		"docs/日本語/readme.md",
	}
	for _, p := range paths {
		t.Run(p, func(t *testing.T) {
			c := validContract()
			c.WriteSet = []string{p}
			require.NoError(t, c.Validate())
		})
	}
}

// TestValidate_TypeField asserts that empty Type passes validation
// (Store.Create and decodeAndValidate default it) and that a
// populated Type with clean content passes.
func TestValidate_TypeField(t *testing.T) {
	t.Run("empty type accepted", func(t *testing.T) {
		c := validContract()
		c.Type = ""
		require.NoError(t, c.Validate())
	})
	t.Run("implement type accepted", func(t *testing.T) {
		c := validContract()
		c.Type = "implement"
		require.NoError(t, c.Validate())
	})
	t.Run("design type accepted", func(t *testing.T) {
		c := validContract()
		c.Type = "design"
		require.NoError(t, c.Validate())
	})
	t.Run("custom type accepted", func(t *testing.T) {
		c := validContract()
		c.Type = "inbox"
		require.NoError(t, c.Validate())
	})
}

func TestValidate_NilContract(t *testing.T) {
	var c *Contract
	require.Error(t, c.Validate())
}

func TestValidate_Pipeline(t *testing.T) {
	tests := []struct {
		name     string
		pipeline string
		wantErr  string
	}{
		{name: "valid pipeline", pipeline: "sprint-walk-diff-2026-04-12"},
		{name: "empty pipeline accepted", pipeline: ""},
		{name: "control char rejected", pipeline: "sprint\n", wantErr: "control character"},
		{name: "too long rejected", pipeline: strings.Repeat("a", 129), wantErr: "exceeds maximum length"},
		{name: "uppercase rejected", pipeline: "Sprint-Walk", wantErr: "lowercase alphanumeric"},
		{name: "spaces rejected", pipeline: "sprint walk", wantErr: "lowercase alphanumeric"},
		{name: "leading hyphen rejected", pipeline: "-sprint", wantErr: "lowercase alphanumeric"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := validContract()
			c.Pipeline = tt.pipeline
			err := c.Validate()
			if tt.wantErr == "" {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
			}
		})
	}
}

// TestValidate_ExtractInto_HappyPath asserts that valid extract_into
// entries pass validation alongside an unchanged write_set. The empty
// case is the backward-compatible default — pre-DES-052 contracts
// must continue to validate.
func TestValidate_ExtractInto_HappyPath(t *testing.T) {
	tests := []struct {
		name        string
		extractInto []string
	}{
		{name: "empty extract_into accepted", extractInto: nil},
		{name: "single directory", extractInto: []string{"internal/foo/"}},
		{name: "directory without trailing slash", extractInto: []string{"internal/foo"}},
		{name: "multiple directories", extractInto: []string{"internal/foo/", "docs/"}},
		{name: "deep nested directory", extractInto: []string{"internal/foo/bar/baz/"}},
		{name: "dot directory", extractInto: []string{".tmp/"}},
		{name: "single segment dir", extractInto: []string{"docs"}},
		// Multi-trailing-slash input is accepted: TrimSuffix strips one
		// trailing slash and filepath.Base strips the rest, so the
		// extension check sees the same basename as the single-slash
		// case. Pins the trim semantics in case TrimSuffix is ever
		// replaced with TrimRight (which would still accept the input
		// but lose parity with archetype enforcement).
		{name: "multi-trailing-slash dir", extractInto: []string{"internal/foo///"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := validContract()
			c.ExtractInto = tt.extractInto
			require.NoError(t, c.Validate())
		})
	}
}

// TestValidate_ExtractInto_PerEntryRules asserts that the per-entry
// validator (rule 11) applies to every extract_into entry: traversal,
// absolute paths, control chars, drive letters, UNC, zero-width, and
// root-claim entries are rejected the same as for write_set.
func TestValidate_ExtractInto_PerEntryRules(t *testing.T) {
	tests := []struct {
		name         string
		path         string
		wantErrMatch string
	}{
		{name: "parent escape", path: "../etc", wantErrMatch: "path traversal"},
		{name: "absolute unix path", path: "/etc/", wantErrMatch: "relative path"},
		{name: "empty entry", path: "", wantErrMatch: "empty or whitespace"},
		{name: "null byte", path: "internal/\x00foo/", wantErrMatch: "null byte"},
		{name: "newline", path: "internal/foo\n/", wantErrMatch: "control character"},
		{name: "drive letter", path: `C:\foo\`, wantErrMatch: "drive letter"},
		{name: "UNC forward slash", path: "//server/share/", wantErrMatch: "relative path"},
		{name: "BOM prefix", path: "\uFEFFinternal/foo/", wantErrMatch: "zero-width"},
		{name: "lone dot", path: ".", wantErrMatch: "claims the project root"},
		{name: "dot slash", path: "./", wantErrMatch: "claims the project root"},
		{name: "embedded colon", path: "foo:/etc", wantErrMatch: "contains colon"},
		{name: "mid-path colon", path: "internal/foo:bar/", wantErrMatch: "contains colon"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := validContract()
			c.ExtractInto = []string{tt.path}
			err := c.Validate()
			require.Error(t, err, "expected validation error for extract_into %q", tt.path)
			assert.Contains(t, err.Error(), tt.wantErrMatch)
			assert.Contains(t, err.Error(), "extract_into",
				"error should name extract_into for caller diagnostics")
		})
	}
}

// TestValidate_ExtractInto_ZeroWidthAttribution locks the field-agnostic
// shape of the zero-width error from validateWriteSetEntry. The helper
// now serves both write_set and extract_into, so its message must not
// hardcode either source name — the caller prepends the field prefix.
// Regression: a hardcoded "write_set entry" inside the helper produced
// a double-source diagnostic on extract_into failures.
func TestValidate_ExtractInto_ZeroWidthAttribution(t *testing.T) {
	// "\uFEFF" is a BOM — invisible to the operator, but a distinct
	// rune to the filesystem. Use the escape form here so the BOM
	// never appears literally in source (go vet rejects a literal BOM
	// inside a Go source file).
	c := validContract()
	c.ExtractInto = []string{"\uFEFFinternal/foo/"}
	err := c.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "extract_into",
		"caller-supplied prefix names the failing field")
	assert.Contains(t, err.Error(), "zero-width",
		"helper message names the rejected class")
	assert.NotContains(t, err.Error(), "write_set entry",
		"helper must not attribute extract_into failures to write_set")
}

// TestValidate_ExtractInto_Rule17 asserts that an extract_into entry
// whose basename carries a code-file extension is rejected. Listing a
// specific known new file in write_set is the correct expression for
// that case.
func TestValidate_ExtractInto_Rule17(t *testing.T) {
	tests := []struct {
		name string
		path string
	}{
		{name: "go file", path: "internal/foo/bar.go"},
		{name: "test go file", path: "internal/foo/bar_test.go"},
		{name: "python file", path: "scripts/run.py"},
		{name: "typescript file", path: "app/component.ts"},
		{name: "tsx file", path: "app/component.tsx"},
		{name: "javascript file", path: "app/index.js"},
		{name: "markdown file", path: "README.md"},
		{name: "yaml file", path: "config.yaml"},
		{name: "yml file", path: "config.yml"},
		{name: "json file", path: "config.json"},
		{name: "toml file", path: "config.toml"},
		{name: "rust file", path: "src/lib.rs"},
		{name: "java file", path: "src/Main.java"},
		{name: "cpp file", path: "src/main.cpp"},
		{name: "c header", path: "src/main.h"},
		{name: "c file", path: "src/main.c"},
		{name: "uppercase extension", path: "README.MD"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := validContract()
			c.ExtractInto = []string{tt.path}
			err := c.Validate()
			require.Error(t, err, "expected rule 17 rejection for %q", tt.path)
			assert.Contains(t, err.Error(), "looks like a file",
				"error must point the leader at write_set: %v", err)
		})
	}
}

// TestValidate_ExtractInto_Rule17_AcceptsNonCodeExtensions asserts
// that directory-shaped entries whose basenames carry unfamiliar
// extensions are accepted. Rule 17 only forbids the closed code-file
// set so a directory like "data/v1.2/" or "reports/2026.05/" passes.
func TestValidate_ExtractInto_Rule17_AcceptsNonCodeExtensions(t *testing.T) {
	tests := []string{
		"data/v1.2/",
		"reports/2026.05",
		"internal/foo.bar/",
		"internal/foo.bar.baz",
	}
	for _, path := range tests {
		t.Run(path, func(t *testing.T) {
			c := validContract()
			c.ExtractInto = []string{path}
			require.NoError(t, c.Validate())
		})
	}
}

// A mission cannot wait on the mission it stands in for: that one ended
// without a pass, so only this one could satisfy the dependency.
func TestValidate_ReplacesInDependsOn(t *testing.T) {
	c := validContract()
	c.DependsOn = []string{"m-2026-04-12-001", "m-2026-04-12-002"}
	c.Replaces = "m-2026-04-12-002"
	err := c.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), `replaces "m-2026-04-12-002": also listed in depends_on`)

	c.DependsOn = []string{"m-2026-04-12-001"}
	require.NoError(t, c.Validate())
}

func TestValidate_DependsOn(t *testing.T) {
	tests := []struct {
		name      string
		dependsOn []string
		wantErr   string
	}{
		{name: "valid depends_on", dependsOn: []string{"m-2026-04-12-001", "m-2026-04-12-002"}},
		{name: "empty depends_on accepted", dependsOn: nil},
		{name: "malformed ID rejected", dependsOn: []string{"bad-id"}, wantErr: "invalid mission ID"},
		{name: "self-reference rejected", dependsOn: []string{"m-2026-04-07-001"}, wantErr: "self-reference"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := validContract()
			c.DependsOn = tt.dependsOn
			err := c.Validate()
			if tt.wantErr == "" {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
			}
		})
	}
}

// TestValidate_DelegationsField (DES-054 v5) — the optional delegations
// field round-trips through YAML and Validate accepts a contract that
// carries one or more templates. Empty stays the default. The match
// helper is exercised separately in delegation_test.go.
func TestValidate_DelegationsField(t *testing.T) {
	c := validContract()
	c.Delegations = []DelegationTemplate{
		{
			Role:             "reviewer",
			SpawnPattern:     "djb|mdm",
			InheritsContract: true,
		},
		{
			Role:         "fixer",
			SpawnPattern: "bwk",
			ExtractInto:  []string{"internal/hook/"},
		},
	}
	require.NoError(t, c.Validate(),
		"a populated delegations[] must not fail Validate")

	data, err := yaml.Marshal(&c)
	require.NoError(t, err)
	var rt Contract
	require.NoError(t, yaml.Unmarshal(data, &rt))
	assert.Equal(t, c.Delegations, rt.Delegations,
		"delegations[] must round-trip through YAML")

	// Empty list omits the field on marshal — confirms omitempty.
	c2 := validContract()
	out, err := yaml.Marshal(&c2)
	require.NoError(t, err)
	assert.NotContains(t, string(out), "delegations:",
		"empty delegations[] must be omitted on marshal")
}

// TestValidate_Preconditions covers rule 18: per-entry shape check
// over Contract.Preconditions. Empty list is the backward-compatible
// default (no read-set admission requirements). Each entry must name
// a valid Form, a non-empty Message, and (for explicit form) a non-
// empty RequireRead whose entries pass the per-entry path validator.
func TestValidate_Preconditions(t *testing.T) {
	tests := []struct {
		name    string
		precs   []Precondition
		wantErr string
	}{
		{
			name:  "empty list is the default",
			precs: nil,
		},
		{
			name: "implicit form with message",
			precs: []Precondition{
				{Form: PreconditionFormImplicit, Message: "read before write"},
			},
		},
		{
			name: "explicit form with require_read",
			precs: []Precondition{
				{
					Form:        PreconditionFormExplicit,
					RequireRead: []string{"internal/mission/store.go", "${inputs.files.0}"},
					Message:     "read the listed files",
				},
			},
		},
		{
			name: "unknown form rejected",
			precs: []Precondition{
				{Form: "synthesized", Message: "x"},
			},
			wantErr: "invalid form",
		},
		{
			name: "empty form rejected",
			precs: []Precondition{
				{Form: "", Message: "x"},
			},
			wantErr: "invalid form",
		},
		{
			name: "empty message rejected",
			precs: []Precondition{
				{Form: PreconditionFormImplicit, Message: ""},
			},
			wantErr: "message is required",
		},
		{
			name: "whitespace message rejected",
			precs: []Precondition{
				{Form: PreconditionFormImplicit, Message: "  \t"},
			},
			wantErr: "message is required",
		},
		{
			name: "control char in message rejected",
			precs: []Precondition{
				{Form: PreconditionFormImplicit, Message: "bad\nmessage"},
			},
			wantErr: "message contains control character",
		},
		{
			name: "explicit without require_read rejected",
			precs: []Precondition{
				{Form: PreconditionFormExplicit, Message: "x"},
			},
			wantErr: "explicit form requires non-empty require_read",
		},
		{
			name: "explicit with absolute path rejected",
			precs: []Precondition{
				{
					Form:        PreconditionFormExplicit,
					RequireRead: []string{"/etc/passwd"},
					Message:     "x",
				},
			},
			wantErr: "must be a relative path",
		},
		{
			name: "explicit with traversal rejected",
			precs: []Precondition{
				{
					Form:        PreconditionFormExplicit,
					RequireRead: []string{"internal/../../tmp/x"},
					Message:     "x",
				},
			},
			wantErr: "path traversal",
		},
		{
			name: "explicit with empty require_read entry rejected",
			precs: []Precondition{
				{
					Form:        PreconditionFormExplicit,
					RequireRead: []string{""},
					Message:     "x",
				},
			},
			wantErr: "cannot be empty",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := validContract()
			c.Preconditions = tt.precs
			err := c.Validate()
			if tt.wantErr == "" {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
			}
		})
	}
}

// TestValidate_Preconditions_RoundTrip pins that a populated
// Preconditions list round-trips through YAML with no field loss, and
// that an empty list is omitted on marshal (omitempty).
func TestValidate_Preconditions_RoundTrip(t *testing.T) {
	c := validContract()
	c.Preconditions = []Precondition{
		{
			Form:    PreconditionFormImplicit,
			Message: "implicit gate",
		},
		{
			Form:        PreconditionFormExplicit,
			RequireRead: []string{"${inputs.files.0}", "internal/hook/audit_reader.go"},
			Message:     "explicit gate",
		},
	}
	require.NoError(t, c.Validate())

	data, err := yaml.Marshal(&c)
	require.NoError(t, err)
	var rt Contract
	require.NoError(t, yaml.Unmarshal(data, &rt))
	assert.Equal(t, c.Preconditions, rt.Preconditions,
		"preconditions must round-trip through YAML")

	c2 := validContract()
	out, err := yaml.Marshal(&c2)
	require.NoError(t, err)
	assert.NotContains(t, string(out), "preconditions:",
		"empty preconditions list must be omitted on marshal")
}

// TestValidate_StripInputsPlaceholders directly exercises the
// substitution-stripping helper so the validator's accept of
// ${inputs.X} markers is not dependent on the full Validate path.
func TestValidate_StripInputsPlaceholders(t *testing.T) {
	tests := []struct {
		in, want string
	}{
		{"plain/path.go", "plain/path.go"},
		{"${inputs.target}", "x"},
		{"prefix/${inputs.target}", "prefix/x"},
		{"${inputs.a}/${inputs.b}", "x/x"},
		{"${inputs.}/x", "${inputs.}/x"}, // malformed — left in place
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			got := stripInputsPlaceholders(tt.in)
			assert.Equal(t, tt.want, got)
		})
	}
}

// TestEffectiveStrictPreconditions pins the pointer-deref helper:
// nil pointer resolves to true (fail closed by default), explicit
// false resolves to false (the documented escape hatch).
func TestEffectiveStrictPreconditions(t *testing.T) {
	t.Run("nil contract resolves to true", func(t *testing.T) {
		var c *Contract
		assert.True(t, c.EffectiveStrictPreconditions())
	})
	t.Run("nil pointer resolves to true", func(t *testing.T) {
		c := validContract()
		c.StrictPreconditions = nil
		assert.True(t, c.EffectiveStrictPreconditions())
	})
	t.Run("explicit true resolves to true", func(t *testing.T) {
		c := validContract()
		v := true
		c.StrictPreconditions = &v
		assert.True(t, c.EffectiveStrictPreconditions())
	})
	t.Run("explicit false resolves to false", func(t *testing.T) {
		c := validContract()
		v := false
		c.StrictPreconditions = &v
		assert.False(t, c.EffectiveStrictPreconditions())
	})
}
