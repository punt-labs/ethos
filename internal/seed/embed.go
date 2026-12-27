package seed

import (
	"embed"
	"strings"
)

//go:embed sidecar/roles/*.yaml
var Roles embed.FS

//go:embed sidecar/talents/*.md
var Talents embed.FS

//go:embed sidecar/personalities/*.md
var Personalities embed.FS

//go:embed sidecar/writing-styles/*.md
var WritingStyles embed.FS

//go:embed sidecar/archetypes/*.yaml
var Archetypes embed.FS

//go:embed sidecar/pipelines/*.yaml
var Pipelines embed.FS

//go:embed sidecar/agents/*.md
var Agents embed.FS

//go:embed all:sidecar/bundles
var Bundles embed.FS

// ShipsBundle reports whether this binary embeds a bundle of that name, which
// is to say whether Seed can put it on disk.
func ShipsBundle(name string) bool {
	if name == "" || strings.ContainsAny(name, `/\`) {
		return false
	}
	entries, err := Bundles.ReadDir("sidecar/bundles/" + name)
	return err == nil && len(entries) > 0
}

// No sidecar skill is embedded for flat seeding anymore: every ethos skill
// (baseline-ops included) ships through the
// plugin as ethos:<skill> (plugin/skills/) per standards/plugins.md §Namespace
// scope, and generated agents reference it by that namespaced name. The
// sidecar/skills/README.md that documents this travels in Readmes below; the
// former flat copies left by an older binary are cleaned up on upgrade via
// seedRetiredSkills (pluginskill.Slugs).

//go:embed sidecar/identities/README.md sidecar/talents/README.md sidecar/personalities/README.md sidecar/writing-styles/README.md sidecar/roles/README.md sidecar/teams/README.md sidecar/skills/README.md sidecar/agents/README.md sidecar/README.md
var Readmes embed.FS
