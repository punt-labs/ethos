//go:build linux || darwin

package main

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
)

// Setup keeps a stored identity and says where it differs from the answers.
func TestSetup_SaysHowAStoredIdentityDiffers(t *testing.T) {
	home, repo := setupTestEnv(t)
	writeSetupFile(t, filepath.Join(home, ".punt-labs", "ethos", "identities", "jane.yaml"),
		"name: Old Jane\nhandle: jane\nkind: human\nemail: old@example.org\n")

	stderr := mustSetup(t, janeAnswers)

	for _, want := range []string{
		`kept: identity "jane" has name "Old Jane", not "Jane Doe"`,
		`kept: identity "jane" has email "old@example.org", not "jane@example.com"`,
		`kept: identity "jane" has github "", not "jane-gh"`,
	} {
		assert.Contains(t, stderr, want)
	}
	assert.Contains(t, treeOf(t, repo)[filepath.Join(".punt-labs", "ethos", "identities", "jane.yaml")], "old@example.org")

	// The same answers in another case are the same email and handle.
	stderr = mustSetup(t, "name: Old Jane\nhandle: jane\nemail: OLD@example.org\n")
	assert.NotContains(t, stderr, "kept:")
}
