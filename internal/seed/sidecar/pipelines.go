// Package sidecar holds the pipeline templates compiled into the binary. It
// imports nothing from ethos, so internal/mission can read them.
package sidecar

import "embed"

// Pipelines holds pipelines/<name>.yaml.
//
//go:embed pipelines/*.yaml
var Pipelines embed.FS
