package main

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
)

// On macOS the launcher is a fixed system path, so a directory earlier in
// PATH cannot supply another program named open. Linux has no one fixed
// location for xdg-open, so it stays a PATH lookup.
func TestBrowserLauncher(t *testing.T) {
	assert.Equal(t, "/usr/bin/open", browserLauncher("darwin"))
	assert.True(t, filepath.IsAbs(browserLauncher("darwin")))
	assert.Equal(t, "xdg-open", browserLauncher("linux"))
	assert.Empty(t, browserLauncher("windows"))
}
