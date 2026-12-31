package schema

import (
	"strings"

	"github.com/punt-labs/ethos/v4/internal/checkset"
	"github.com/punt-labs/ethos/v4/internal/identity"
	"github.com/punt-labs/ethos/v4/internal/resolve"
	"github.com/punt-labs/ethos/v4/internal/role"
	"github.com/punt-labs/ethos/v4/internal/team"
)

// slugPattern is the handle/name slug regexp shared by identity, role, and
// team name fields.
const slugPattern = `^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`

const durationPattern = `^\+?(([0-9]+(\.[0-9]*)?|\.[0-9]+)(ns|us|µs|μs|ms|s|m|h))+$`

// Identity overlays the persisted identity fields.
var Identity = Entity{
	Name:   "Identity",
	Wire:   "identity",
	Struct: identity.Identity{},
	Overlay: map[string]Overlay{
		"name":          {Type: "string", Description: "Display name."},
		"handle":        {Type: "string (slug)", Pattern: slugPattern, Description: "Stable key; lowercase alphanumeric with hyphens."},
		"kind":          {Type: "enum", Enum: identity.KindValues, Description: "Either human or agent."},
		"email":         {Type: "string", Description: "Email address; must contain @ and no whitespace. Beadle binding."},
		"github":        {Type: "string", Description: "GitHub handle. Biff binding."},
		"agent":         {Type: "string (path)", Description: "Path to the Claude Code agent .md file."},
		"checks":        {Type: "string (slug)", Pattern: slugPattern, Description: "Check-set slug from checks/, or none to disable inherited checks."},
		"writing_style": {Type: "string (slug)", Description: "Slug referencing writing-styles/; e.g. concise-quantified."},
		"personality":   {Type: "string (slug)", Description: "Slug referencing personalities/; e.g. principal-engineer."},
		"talents":       {Type: "list of string (slug)", Description: "Slugs referencing talents/; e.g. engineering."},
		"skills":        {Type: "list of string (slug)", Description: "Slugs referencing Claude Code skills preloaded into this identity's generated agent frontmatter, on top of baseline-ops; e.g. mission."},
	},
}

// Role overlays the persisted role fields. model is a partial enum: the
// named aliases plus any claude-* identifier, so Enum holds the aliases and
// Pattern holds the claude-* half.
var Role = Entity{
	Name:   "Role",
	Wire:   "role",
	Struct: role.Role{},
	Overlay: map[string]Overlay{
		"name":             {Type: "string (slug)", Pattern: slugPattern, Description: "Role name; lowercase alphanumeric with hyphens."},
		"checks":           {Type: "string (slug)", Pattern: slugPattern, Description: "Check-set slug from checks/, or none to disable inherited checks."},
		"model":            {Type: "enum + pattern", Enum: role.ModelAliases, Pattern: "^claude-.+", AllowEmpty: true, Description: "Claude model: " + strings.Join(role.ModelAliases, ", ") + ", or any claude-* ID. Empty inherits."},
		"responsibilities": {Type: "list of string", Description: "What the role is accountable for."},
		"permissions":      {Type: "list of string", Description: "Permission grants for the role."},
		"tools":            {Type: "list of string", Description: "Tool names available to the role."},
		"safety_constraints": {
			Type:        "list of object",
			Description: "Tool-usage restrictions: {tool, message}.",
			Fields: map[string]Overlay{
				"tool":    {Type: "string", Description: "Tool name or pattern the restriction applies to."},
				"message": {Type: "string", Description: "Human-readable denial message."},
			},
		},
		"output_format": {Type: "string (markdown)", Description: "Body of the generated agent's Output Format section."},
	},
}

// Team overlays the persisted team fields.
var Team = Entity{
	Name:   "Team",
	Wire:   "team",
	Struct: team.Team{},
	Overlay: map[string]Overlay{
		"name":         {Type: "string (slug)", Pattern: slugPattern, Description: "Team name; lowercase alphanumeric with hyphens."},
		"repositories": {Type: "list of string", Description: "Repository paths the team owns."},
		"members": {
			Type:        "list of object",
			Description: "Identity-to-role bindings: {identity, role}. At least one required.",
			Fields: map[string]Overlay{
				"identity": {Type: "string", Description: "Identity handle of the member."},
				"role":     {Type: "string", Description: "Role name the member fills."},
			},
		},
		"collaborations": {
			Type:        "list of object",
			Description: "Directed role relationships: {from, to, type}.",
			Fields: map[string]Overlay{
				"from": {Type: "string", Description: "Source role name."},
				"to":   {Type: "string", Description: "Target role name."},
				"type": {Type: "enum", Enum: team.CollaborationTypes, Description: "One of reports_to, collaborates_with, delegates_to."},
			},
		},
	},
}

var CheckSet = Entity{
	Name: "CheckSet", Wire: "checks", Struct: checkset.Set{},
	Overlay: map[string]Overlay{
		"name":        {Type: "string (slug)", Pattern: slugPattern, Description: "Check-set name, matching its YAML filename."},
		"description": {Type: "string", Description: "Purpose of the check set."},
		"checks": {Type: "list of object", Description: "Named checks selected by stage and file scope.", Fields: map[string]Overlay{
			"name":           {Type: "string (slug)", Pattern: slugPattern, Description: "Unique check name within the set."},
			"stage":          {Type: "enum", Enum: []string{"edit", "commit", "handoff"}, Description: "Trigger stage."},
			"files":          {Type: "glob list or all", Description: "Checkout-relative glob list; all is forbidden at edit."},
			"exclude":        {Type: "list of glob", Description: "Additional excluded paths; scratch and machine-local paths are always excluded."},
			"run":            {Type: "list of string", Description: "Command argv; placeholders must occupy whole elements."},
			"adapter":        {Type: "enum", Enum: []string{"", "exec", "make", "go", "uv", "npm"}, AllowEmpty: true, Description: "Build-system adapter; empty means exec."},
			"go":             {Type: "enum", Enum: []string{"vet", "test", "build"}, Description: "Required verb for the go adapter."},
			"target":         {Type: "string", Pattern: checkset.MakeTargetPattern, Description: "Required make target; no file variable is injected."},
			"vars":           {Type: "map of string", Description: "Make variables with literal values, without dollars or placeholders."},
			"uv":             {Type: "list of string", Description: "Non-empty arguments to uv run; whole-element placeholders only."},
			"script":         {Type: "string", Description: "Required npm script present in package.json."},
			"on_fail":        {Type: "enum", Enum: []string{"advisory", "block"}, Description: "Failure feedback mode; defaults to advisory at edit, block otherwise."},
			"on_unavailable": {Type: "enum", Enum: []string{"block", "advise", "skip"}, Description: "Handoff only: what a stop does when the gate cannot run; absent follows on_fail."},
			"fail_on_output": {Type: "boolean", Description: "Treat non-empty stdout as failure even with exit zero."},
			"timeout":        {Type: "duration", Pattern: durationPattern, Description: "Positive Go duration; defaults to 10s/120s/10m. Runtime limits: edit 60s, commit 15m, handoff 29m (settings up to 30m are accepted and capped at 29m); must resolve to at least 1ns."},
			"cwd":            {Type: "enum", Enum: []string{"root", "package_dir", "file_dir"}, Description: "Working directory; defaults to root."},
			"snapshot": {Type: "object", Description: "Opt in to verified snapshot execution for a handoff check.", Fields: map[string]Overlay{
				"profile": {Type: "enum", Enum: []string{"linux-shell-v1"}, Description: "Linux namespace isolation profile for /bin/sh."},
				"inputs":  {Type: "list of string", Description: "Declared literal checkout-relative regular files."},
				"epoch":   {Type: "string", Description: "Cache epoch; change when the declared runtime changes."},
			}},
		}},
	},
}

var RepoConfig = Entity{
	Name: "RepoConfig", Wire: "repo-config", Struct: resolve.RepoConfig{},
	Overlay: map[string]Overlay{
		"agent":                {Type: "string (slug)", Description: "Default agent handle."},
		"team":                 {Type: "string (slug)", Description: "Team bound to the checkout."},
		"active_bundle":        {Type: "string (slug)", Description: "Active bundle name."},
		"resolution":           {Type: "enum", Enum: []string{"layered", "repo-only"}, Description: "Entity lookup policy."},
		"record":               {Type: "enum", Enum: []string{"blame", "full"}, Description: "Recording mode."},
		"max_delegation_depth": {Type: "integer", Description: "Delegation depth ceiling; zero inherits the default."},
		"checks":               {Type: "string (slug)", Pattern: slugPattern, Description: "Project check-set slug, or none; absent uses advisory marker defaults."},
		"tracker":              {Type: "string (one line)", Pattern: resolve.TrackerPattern, Description: "Free text naming the issue tracker, for agents to read; ethos never interprets it."},
	},
}

// Registry maps wire name to Entity for CLI and MCP dispatch.
var Registry = map[string]Entity{
	Identity.Wire:   Identity,
	Role.Wire:       Role,
	Team.Wire:       Team,
	CheckSet.Wire:   CheckSet,
	RepoConfig.Wire: RepoConfig,
}
