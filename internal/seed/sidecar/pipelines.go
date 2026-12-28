// Package sidecar holds what internal/mission and internal/seed both need of
// the content compiled into the binary. It imports nothing from ethos.
package sidecar

import "embed"

// Pipelines holds pipelines/<name>.yaml.
//
//go:embed pipelines/*.yaml
var Pipelines embed.FS

// RetiredArchetypes are the mission types ethos no longer ships. Their files
// stay embedded so a stored mission of one of these types still loads by its
// rules. Seed does not write them, and a new mission cannot use one unless the
// repository or active bundle holds its file.
var RetiredArchetypes = []string{"audit", "design", "orchestrate", "report", "test"}
