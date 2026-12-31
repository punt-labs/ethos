package hook

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/punt-labs/ethos/v4/internal/attribute"
	"github.com/punt-labs/ethos/v4/internal/identity"
	"github.com/punt-labs/ethos/v4/internal/role"
	"github.com/punt-labs/ethos/v4/internal/team"
	"github.com/punt-labs/ethos/v4/internal/testhelpers"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBuildPersonaBlock_Full(t *testing.T) {
	id := &identity.Identity{
		Name:                "Claude Agento",
		Handle:              "claude",
		Kind:                "agent",
		PersonalityContent:  "# Friendly Direct\n\nCOO / VP Engineering for Punt Labs.\n\n## Core Traits\n\n- Direct but warm\n- Data over adjectives",
		WritingStyleContent: "# Direct With Quips\n\nWriting style for Claude.\n\n## Rules\n\n- Keep sentences under 30 words\n- Lead with the answer",
		Talents:             []string{"product-strategy", "formal-methods"},
	}

	got := BuildPersonaBlock(id)

	// Opening line uses first sentence without double period.
	assert.Contains(t, got, "You are Claude Agento (claude), COO / VP Engineering for Punt Labs.")
	assert.NotContains(t, got, "Punt Labs..")

	// First paragraph is deduplicated — remaining content starts with
	// ## Core Traits sub-heading, but ## Personality is still emitted
	// first so cmd/e2e-attribute can always find it.
	assert.Contains(t, got, "## Personality")
	assert.Contains(t, got, "## Core Traits")
	assert.Contains(t, got, "Direct but warm")
	assert.Contains(t, got, "Data over adjectives")
	// The opening sentence should NOT appear again.
	assert.Equal(t, 1, strings.Count(got, "COO / VP Engineering for Punt Labs"))
	// Top-level heading stripped.
	assert.NotContains(t, got, "# Friendly Direct")

	// Writing style has sub-headings, so ## Rules sub-heading preserved.
	assert.Contains(t, got, "## Rules")
	assert.Contains(t, got, "Keep sentences under 30 words")
	assert.NotContains(t, got, "# Direct With Quips")
	assert.Contains(t, got, "## Talents")
	assert.Contains(t, got, "product-strategy, formal-methods")
}

func TestBuildPersonaBlock_NoPersonality(t *testing.T) {
	id := &identity.Identity{
		Name:                "Alice",
		Handle:              "alice",
		Kind:                "human",
		WritingStyleContent: "# Concise\n\nShort and clear.\n\n- No wasted words",
		Talents:             []string{"engineering"},
	}

	got := BuildPersonaBlock(id)

	assert.Contains(t, got, "You are Alice (alice).")
	assert.NotContains(t, got, "## Personality")
	// Content after heading has no sub-headings, so ## Writing Style wrapper.
	assert.Contains(t, got, "## Writing Style")
	assert.NotContains(t, got, "# Concise") // Top-level heading stripped.
	assert.Contains(t, got, "No wasted words")
	assert.Contains(t, got, "## Talents")
	assert.Contains(t, got, "engineering")
}

func TestBuildPersonaBlock_NoWritingStyle(t *testing.T) {
	id := &identity.Identity{
		Name:               "Bob",
		Handle:             "bob",
		Kind:               "agent",
		PersonalityContent: "# Methodical\n\nQuiet and patient.\n\n- Think before acting",
		Talents:            []string{"debugging"},
	}

	got := BuildPersonaBlock(id)

	assert.Contains(t, got, "You are Bob (bob)")
	assert.Contains(t, got, "## Personality")
	assert.Contains(t, got, "Think before acting")
	assert.NotContains(t, got, "## Writing Style")
	assert.Contains(t, got, "## Talents")
}

func TestBuildPersonaBlock_NoTalents(t *testing.T) {
	id := &identity.Identity{
		Name:               "Carol",
		Handle:             "carol",
		Kind:               "human",
		PersonalityContent: "# Calm\n\nCalm engineer.\n\n- Stay focused",
	}

	got := BuildPersonaBlock(id)

	assert.Contains(t, got, "You are Carol (carol)")
	assert.Contains(t, got, "## Personality")
	assert.NotContains(t, got, "## Talents")
}

func TestBuildPersonaBlock_PersonalityMarkerAlwaysPresent(t *testing.T) {
	// Regression: content whose post-first-paragraph remainder starts with
	// its own "##" sub-heading must still get the MarkerPersonality
	// wrapper. cmd/e2e-attribute slices a captured system prompt by this
	// marker; a personality file shaped like this one used to emit no
	// marker at all, so its bytes silently attributed to "preamble".
	id := &identity.Identity{
		Name:               "Eve",
		Handle:             "eve",
		Kind:               "agent",
		PersonalityContent: "# Rigorous\n\nFormal methods specialist.\n\n## Rigor\n\n- Prove it",
	}

	got := BuildPersonaBlock(id)

	require.Contains(t, got, MarkerPersonality)
	idx := strings.Index(got, MarkerPersonality)
	require.Contains(t, got, "## Rigor")
	require.Less(t, idx, strings.Index(got, "## Rigor"), "MarkerPersonality must precede the content's own sub-heading")
}

func TestBuildPersonaBlock_HeadingOnlyWritingStyle(t *testing.T) {
	id := &identity.Identity{
		Name:                "Dave",
		Handle:              "dave",
		Kind:                "agent",
		PersonalityContent:  "# Calm\n\nCalm engineer.\n\n- Stay focused",
		WritingStyleContent: "# Just a title",
	}

	got := BuildPersonaBlock(id)

	// Heading-only writing style should not produce empty section.
	assert.NotContains(t, got, "## Writing Style")
	assert.Contains(t, got, "## Personality")
	assert.Contains(t, got, "Stay focused")
}

func TestBuildPersonaBlock_EmptyContent(t *testing.T) {
	id := &identity.Identity{
		Name:   "Empty",
		Handle: "empty",
		Kind:   "agent",
	}

	got := BuildPersonaBlock(id)

	// No personality or writing style -- should return empty.
	assert.Equal(t, "", got)
}

func TestBuildPersonaBlock_NilIdentity(t *testing.T) {
	got := BuildPersonaBlock(nil)
	assert.Equal(t, "", got)
}

func TestBuildPersonaBlock_FirstLineExtraction(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    string // substring expected in the "You are" line
	}{
		{
			name:    "heading then blank then description",
			content: "# Friendly\n\nA warm and direct communicator.\n\n- Rule one",
			want:    "A warm and direct communicator.",
		},
		{
			name:    "heading then description no blank",
			content: "# Friendly\nA warm communicator.\n- Rule one",
			want:    "A warm communicator.",
		},
		{
			name:    "no heading just text",
			content: "A warm communicator.\n\n- Rule one",
			want:    "A warm communicator.",
		},
		{
			name:    "only heading",
			content: "# Friendly",
			want:    ".", // just the period after handle
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			id := &identity.Identity{
				Name:               "Test",
				Handle:             "test",
				Kind:               "agent",
				PersonalityContent: tt.content,
			}
			got := BuildPersonaBlock(id)
			// The first line should contain the expected substring.
			first := strings.SplitN(got, "\n", 2)[0]
			assert.Contains(t, first, tt.want)
		})
	}
}

func TestFirstContentSentence(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    string
	}{
		{
			name:    "single line opening",
			content: "# Friendly\n\nCOO / VP Engineering for Punt Labs.\n\n## Core\n\n- Rule one",
			want:    "COO / VP Engineering for Punt Labs.",
		},
		{
			name:    "multi-line wrapping before period",
			content: "# McIlroy\n\nCLI specialist sub-agent. Principles from the Unix philosophy and\nMcIlroy's work on software componentization.\n\n## Core\n\n- Rule one",
			want:    "CLI specialist sub-agent. Principles from the Unix philosophy and McIlroy's work on software componentization.",
		},
		{
			name:    "stops at blank line",
			content: "# Heading\n\nFirst paragraph line one\nline two\n\nSecond paragraph.",
			want:    "First paragraph line one line two",
		},
		{
			name:    "heading only",
			content: "# Heading",
			want:    "",
		},
		{
			name:    "empty content",
			content: "",
			want:    "",
		},
		{
			name:    "period mid-sentence continues to end",
			content: "# Title\n\nDr. Smith wrote the spec and\nimplemented it.\n\nMore text.",
			want:    "Dr. Smith wrote the spec and implemented it.",
		},
		{
			name:    "bullets only after heading",
			content: "# Style\n\n## Section\n\n- Rule one\n- Rule two",
			want:    "",
		},
		{
			name:    "paragraph then bullets",
			content: "# Style\n\nShort and clear.\n\n- Rule one",
			want:    "Short and clear.",
		},
		{
			name:    "indented continuation after bullet",
			content: "# Style\n\n## Reporting\n\n- Lead with the answer: yes, no, or \"I don't know\" — then\n  context\n- Data over adjectives",
			want:    "",
		},
		{
			name:    "star bullets skipped",
			content: "# Title\n\n* Star bullet\n* Another",
			want:    "",
		},
		{
			name:    "plus bullets skipped",
			content: "# Title\n\n+ Plus bullet\n\nProse here.",
			want:    "Prose here.",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := firstContentSentence(tt.content)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestStripLeadingHeading(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    string
	}{
		{
			name:    "top-level heading",
			content: "# Friendly Direct\n\n## Role\n\n- Something",
			want:    "## Role\n\n- Something",
		},
		{
			name:    "sub-heading preserved",
			content: "## Role\n\n- Something",
			want:    "## Role\n\n- Something",
		},
		{
			name:    "no heading",
			content: "Some text here.\n\n- Item",
			want:    "Some text here.\n\n- Item",
		},
		{
			name:    "heading only",
			content: "# Just a title",
			want:    "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := stripLeadingHeading(tt.content)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestSkipFirstParagraph(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    string
	}{
		{
			name:    "heading + paragraph + more content",
			content: "# Friendly Direct\n\nCOO / VP Engineering for Punt Labs.\n\n## Core Traits\n\n- Direct but warm",
			want:    "## Core Traits\n\n- Direct but warm",
		},
		{
			name:    "multi-line first paragraph",
			content: "# Title\n\nFirst line\nsecond line.\n\n## Next\n\n- Item",
			want:    "## Next\n\n- Item",
		},
		{
			name:    "heading only — preserved for downstream stripping",
			content: "# Just a heading",
			want:    "# Just a heading",
		},
		{
			name:    "heading + paragraph only",
			content: "# Title\n\nOnly paragraph.",
			want:    "",
		},
		{
			name:    "no heading",
			content: "First paragraph.\n\n## Section\n\n- Item",
			want:    "## Section\n\n- Item",
		},
		{
			name:    "all bullets — no prose paragraph to skip",
			content: "# Style\n\n- Rule one\n- Rule two",
			want:    "# Style\n\n- Rule one\n- Rule two",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := skipFirstParagraph(tt.content)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestBuildTeamContext_Full(t *testing.T) {
	dir := t.TempDir()
	s := identity.NewStore(dir)
	rs := role.NewLayeredStore("", dir)
	ps := attribute.NewStore(dir, attribute.Personalities)
	ws := attribute.NewStore(dir, attribute.WritingStyles)

	// Create personality files so Load resolves PersonalityContent.
	require.NoError(t, ps.Save(&attribute.Attribute{
		Slug:    "data-driven",
		Content: "# Data Driven\n\nDirect and quantitative.\n\n- Replace adjectives with numbers",
	}))
	require.NoError(t, ps.Save(&attribute.Attribute{
		Slug:    "friendly-direct",
		Content: "# Friendly Direct\n\nCOO / VP Engineering for Punt Labs.\n\n- Takes ownership of everything downstream",
	}))

	// Create writing style files.
	require.NoError(t, ws.Save(&attribute.Attribute{
		Slug:    "concise-quantified",
		Content: "# Concise Quantified\n\nShort and data-driven.\n\n- Under 30 words",
	}))
	require.NoError(t, ws.Save(&attribute.Attribute{
		Slug:    "direct-with-quips",
		Content: "# Direct With Quips\n\nLead with the answer, occasional humor.\n\n- Facts first",
	}))

	// Create talent files so identity validation passes.
	ts := attribute.NewStore(dir, attribute.Talents)
	require.NoError(t, ts.Save(&attribute.Attribute{Slug: "product-strategy", Content: "# Product Strategy\n\nMarket analysis and roadmaps."}))
	require.NoError(t, ts.Save(&attribute.Attribute{Slug: "management", Content: "# Management\n\nTeam leadership and delegation."}))
	require.NoError(t, ts.Save(&attribute.Attribute{Slug: "engineering", Content: "# Engineering\n\nSoftware design and implementation."}))

	// Create identities with personality, writing style, and talents.
	require.NoError(t, s.Save(&identity.Identity{
		Name:         "Test Human",
		Handle:       "test-human",
		Kind:         "human",
		Personality:  "data-driven",
		WritingStyle: "concise-quantified",
		Talents:      []string{"product-strategy"},
	}))
	require.NoError(t, s.Save(&identity.Identity{
		Name:         "Claude Agento",
		Handle:       "claude",
		Kind:         "agent",
		Personality:  "friendly-direct",
		WritingStyle: "direct-with-quips",
		Talents:      []string{"management", "engineering"},
	}))

	// Create roles.
	require.NoError(t, rs.Save(&role.Role{
		Name:             "ceo",
		Responsibilities: []string{"Sets strategic direction", "Makes go/no-go decisions"},
	}))
	require.NoError(t, rs.Save(&role.Role{
		Name:             "coo",
		Responsibilities: []string{"Execution quality and velocity"},
	}))

	tm := &team.Team{
		Name: "punt-labs",
		Members: []team.Member{
			{Identity: "test-human", Role: "ceo"},
			{Identity: "claude", Role: "coo"},
		},
		Collaborations: []team.Collaboration{
			{From: "coo", To: "ceo", Type: "reports_to"},
		},
	}

	got := BuildTeamContext(tm, rs, s, "claude")

	// Team header and member names.
	assert.Contains(t, got, "## Team: punt-labs")
	assert.Contains(t, got, "Test Human (test-human) — ceo")
	assert.Contains(t, got, "Claude Agento (claude) — coo")

	// Non-self member: full personality content.
	assert.Contains(t, got, "Direct and quantitative.")
	assert.Contains(t, got, "Replace adjectives with numbers")

	// Non-self member: full writing style content.
	assert.Contains(t, got, "#### Writing Style")
	assert.Contains(t, got, "Short and data-driven.")
	assert.Contains(t, got, "Under 30 words")

	// Non-self member: talents.
	assert.Contains(t, got, "Talents: product-strategy")

	// Self member (claude): only role responsibilities, no personality/writing style/talents.
	assert.Contains(t, got, "Execution quality and velocity")
	assert.NotContains(t, got, "Takes ownership of everything downstream")
	assert.NotContains(t, got, "Talents: management, engineering")

	// Role responsibilities for non-self.
	assert.Contains(t, got, "#### Responsibilities")
	assert.Contains(t, got, "Sets strategic direction")
	assert.Contains(t, got, "Makes go/no-go decisions")

	// Collaborations.
	assert.Contains(t, got, "### Collaborations")
	assert.Contains(t, got, "coo → ceo (reports_to)")
}

func TestBuildTeamContext_NilTeam(t *testing.T) {
	got := BuildTeamContext(nil, nil, nil, "")
	assert.Equal(t, "", got)
}

func TestBuildTeamContext_NoRoles(t *testing.T) {
	tm := &team.Team{
		Name: "test-team",
		Members: []team.Member{
			{Identity: "alice", Role: "dev"},
		},
	}

	// No role store — should still emit member name.
	got := BuildTeamContext(tm, nil, nil, "")

	assert.Contains(t, got, "## Team: test-team")
	assert.Contains(t, got, "alice — dev")
}

func TestBuildTeamSection_ResolveError(t *testing.T) {
	// A malformed ethos.yaml causes ResolveTeam to return an error.
	// BuildTeamSection must surface it as a visible warning section.
	repoRoot := t.TempDir()
	testhelpers.MakeGitDir(t, repoRoot)
	puntDir := filepath.Join(repoRoot, ".punt-labs")
	require.NoError(t, os.MkdirAll(puntDir, 0o755))
	require.NoError(t, os.WriteFile(
		filepath.Join(puntDir, "ethos.yaml"),
		[]byte("team: [unclosed\n"),
		0o644))

	orig, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(repoRoot))
	t.Cleanup(func() { os.Chdir(orig) }) //nolint:errcheck

	ts := team.NewLayeredStore("", t.TempDir())
	got := BuildTeamSection(ts, nil, nil, "")

	assert.Contains(t, got, "## Team")
	assert.Contains(t, got, "the repository configuration could not be read")
}

func TestBuildTeamSection_TeamLoadError(t *testing.T) {
	// A valid config naming a team that doesn't exist on disk.
	repoRoot := t.TempDir()
	testhelpers.MakeGitDir(t, repoRoot)
	puntDir := filepath.Join(repoRoot, ".punt-labs")
	require.NoError(t, os.MkdirAll(puntDir, 0o755))
	require.NoError(t, os.WriteFile(
		filepath.Join(puntDir, "ethos.yaml"),
		[]byte("team: nonexistent-team\n"),
		0o644))

	orig, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(repoRoot))
	t.Cleanup(func() { os.Chdir(orig) }) //nolint:errcheck

	ts := team.NewLayeredStore("", t.TempDir())
	got := BuildTeamSection(ts, nil, nil, "")

	assert.Contains(t, got, "## Team")
	assert.Contains(t, got, "team load failed")
}

// A member listed once per role is written once, with every role.
func TestBuildTeamContext_SeveralRoles(t *testing.T) {
	dir := t.TempDir()
	s := identity.NewStore(dir)
	rs := role.NewLayeredStore("", dir)
	require.NoError(t, attribute.NewStore(dir, attribute.Personalities).Save(
		&attribute.Attribute{Slug: "plain", Content: "# Plain\n\nSays it once."}))
	require.NoError(t, attribute.NewStore(dir, attribute.WritingStyles).Save(
		&attribute.Attribute{Slug: "short", Content: "# Short\n\nShort words."}))
	require.NoError(t, attribute.NewStore(dir, attribute.Talents).Save(
		&attribute.Attribute{Slug: "go", Content: "# Go\n\nGo."}))
	require.NoError(t, s.Save(&identity.Identity{Name: "Bee", Handle: "bee", Kind: "agent",
		Personality: "plain", WritingStyle: "short", Talents: []string{"go"}}))
	require.NoError(t, rs.Save(&role.Role{Name: "specialist", Responsibilities: []string{"Writes packages"}}))
	require.NoError(t, rs.Save(&role.Role{Name: "implementer", Responsibilities: []string{"Implements stages"}}))
	tm := &team.Team{Name: "t", Members: []team.Member{
		{Identity: "bee", Role: "specialist"}, {Identity: "bee", Role: "implementer"},
	}}

	got := BuildTeamContext(tm, rs, s, "")
	for _, once := range []string{"### Bee (bee) — specialist, implementer\n", "Says it once.", "Short words.", "Talents: go",
		"#### Responsibilities (specialist)\n- Writes packages\n", "#### Responsibilities (implementer)\n- Implements stages\n"} {
		assert.Equal(t, 1, strings.Count(got, once), "%q in:\n%s", once, got)
	}

	self := BuildTeamContext(tm, rs, s, "bee")
	assert.NotContains(t, self, "Says it once.")
	assert.Contains(t, self, "#### Responsibilities (specialist)\n- Writes packages\n")
	assert.Contains(t, self, "#### Responsibilities (implementer)\n- Implements stages\n")
}
