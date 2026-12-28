package sidecar

import "embed"

// Archetypes holds archetypes/<name>.yaml.
//
//go:embed archetypes/*.yaml
var Archetypes embed.FS
