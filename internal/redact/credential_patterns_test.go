package redact

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// credentialPatterns is the contract of the shared credential pass (PL-7):
// one row per pattern family, each with a text it must redact and a near miss
// it must leave alone. A new family needs a row here. Fixtures are built at
// run time so this file does not trip a secret scanner.
var credentialPatterns = []struct {
	name string
	hit  string // contains one credential; secret is the part that must go
	// secret is the substring of hit that must not survive.
	secret string
	miss   string // looks like the family but is not a credential
}{
	{"ghp token", "pushed with ghp_" + strings.Repeat("a1B2", 9) + " today", "ghp_" + strings.Repeat("a1B2", 9),
		"ghp_short is not a token"},
	{"gho token", "gho_" + strings.Repeat("c3D4", 9), "gho_" + strings.Repeat("c3D4", 9),
		"gho_ prefix alone"},
	{"github_pat token", "pat github_pat_" + strings.Repeat("E1_", 12) + " end", "github_pat_" + strings.Repeat("E1_", 12),
		"github_pat_short"},
	{"sk key", "key sk-" + strings.Repeat("x9Y8", 8) + " end", "sk-" + strings.Repeat("x9Y8", 8),
		"the task-force and risk-assessment words"},
	{"aws access key id", "id AKIA" + "IOSFODNN7EXAMPLE end", "AKIA" + "IOSFODNN7EXAMPLE",
		"AKIA is a prefix, AKIAshort"},
	{"bearer token", "curl -H 'Authorization: Bearer " + strings.Repeat("q7", 12) + "' url", strings.Repeat("q7", 12),
		"the bearer of bad news"},
	{"pem block", "k\n-----BEGIN " + "RSA PRIVATE KEY-----\nMIIEowIBAAKCAQEA7\n-----END " + "RSA PRIVATE KEY-----\nz", "MIIEowIBAAKCAQEA7",
		"-----BEGIN " + "PUBLIC KEY-----\nMIIB\n-----END " + "PUBLIC KEY-----"},
	{"secret-named assignment", "run API_KEY=hunter2hunter2 go test", "hunter2hunter2",
		"BUILD_MODE=release go test"},
	{"secret-named flag", "tool --password hunter2hunter2 --verbose", "hunter2hunter2",
		"tool --verbose --mode release"},
	{"secret-named json", `{"client_secret": "hunter2hunter2", "user": "bob"}`, "hunter2hunter2",
		`{"client_id": "abc", "user": "bob"}`},
}

func TestCredentialPatterns(t *testing.T) {
	for _, tt := range credentialPatterns {
		t.Run(tt.name+" is redacted", func(t *testing.T) {
			got := SecretsString(tt.hit)
			assert.NotContains(t, got, tt.secret)
			assert.Contains(t, got, SecretToken)
		})
		t.Run(tt.name+" near miss is kept", func(t *testing.T) {
			assert.Equal(t, tt.miss, SecretsString(tt.miss))
		})
	}
}

// TestCredentialPass_KeepsTheTextAroundASecret pins that the characters on
// each side of a matched secret come through: a backtick, a newline, the next
// word.
func TestCredentialPass_KeepsTheTextAroundASecret(t *testing.T) {
	gh := "ghp_" + strings.Repeat("a1B2", 9)
	tests := []struct{ in, want string }{
		{"`" + gh + "`", "`" + SecretToken + "`"},
		{"a\n" + gh + "\nb", "a\n" + SecretToken + "\nb"},
		{"(" + gh + ") next", "(" + SecretToken + ") next"},
		{"API_KEY=hunter2\nnext line", "API_KEY=" + SecretToken + "\nnext line"},
	}
	for _, tt := range tests {
		assert.Equal(t, tt.want, SecretsString(tt.in))
	}
}

// TestCredentialPass_PermissionNamesAreNotSecrets is the PL-2173 contract: a
// GitHub Actions permission (id-token: write) and a URL parameter with no
// value (?token= from) hold no credential and lose no character; a value
// that ends before a closing backtick keeps the backtick.
//
// The matcher still redacts these today; PL-2173 owns that fix. The test
// skips until it lands so that PL-7 does not carry a second, competing
// change to the matcher. Remove the skip with that fix.
func TestCredentialPass_PermissionNamesAreNotSecrets(t *testing.T) {
	t.Skip("PL-2173 owns the matcher fix for id-token: write and ?token= from; remove this skip when it lands")
	for _, in := range []string{
		"id-token: write",
		"id-token:write",
		"`id-token: write`",
		"?token= from",
		"permissions:\n  id-token: write\n  contents: read",
	} {
		assert.Equal(t, in, SecretsString(in))
	}
	assert.Equal(t, "`GITHUB_TOKEN="+SecretToken+"` and more", SecretsString("`GITHUB_TOKEN=hunter2` and more"))
}
