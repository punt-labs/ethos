package redact

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestSecrets_OrdinaryTextUnchanged pins PL-2173: GitHub Actions permission
// scopes and an empty URL query parameter are not credentials.
func TestSecrets_OrdinaryTextUnchanged(t *testing.T) {
	for _, in := range []string{
		"id-token:write + contents:write",
		"id-token: write",
		"`id-token: write` / `contents: write`",
		"`id-token: write` permission",
		"permissions:\n  id-token: write\n  contents: read\n",
		"permissions: {id-token: write}",
		"id-token: read",
		"id-token: none",
		"voxd.py has _TokenRedactFilter that strips ?token= from access log messages",
		"strips ?token= from the log and &token= from the next",
	} {
		t.Run(in, func(t *testing.T) {
			assert.Equal(t, in, SecretsString(in))
		})
	}
}

// TestSecrets_RedactsOnlyTheValue pins that a redaction never consumes
// characters outside the secret: a closing backtick, a line break, a literal
// \n escape and the words after it all survive.
func TestSecrets_RedactsOnlyTheValue(t *testing.T) {
	tests := []struct{ name, in, want string }{
		{"closing backtick", "`token: abc123` / `x`", "`token: [redacted-secret]` / `x`"},
		{"backtick then prose", "`token=abc123` permission", "`token=[redacted-secret]` permission"},
		{"newline", "token: abc123\nnext: line", "token: [redacted-secret]\nnext: line"},
		{"escaped newline", `token: abc123\nnext: line`, `token: [redacted-secret]\nnext: line`},
		{"escaped tab", `token=abc123\tnext`, `token=[redacted-secret]\tnext`},
		{"following word", "token=abc123 and more", "token=[redacted-secret] and more"},
		{"query", "GET /x?token=abc123def456 HTTP/1.1", "GET /x?token=[redacted-secret] HTTP/1.1"},
		{"query amp", "/x?a=1&token=abc123def456&b=2", "/x?a=1&token=[redacted-secret]&b=2"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := SecretsString(tt.in)
			assert.Equal(t, tt.want, got)
			assert.Equal(t, got, SecretsString(got), "idempotent")
		})
	}
}

// TestSecrets_RealTokensStillRedacted pins that the exemptions above do not
// let a credential through in the same positions.
func TestSecrets_RealTokensStillRedacted(t *testing.T) {
	jwt := "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.abcdefghijklmnopqrstuv"
	for _, in := range []string{
		"token=ghp_" + strings.Repeat("a", 36),
		"id-token: " + jwt,
		"`id-token: " + jwt + "`",
		"id-token: abc123def456ghi789",
		"?token=abc123def456abc123def456",
		"id-token:write-but-secret-xyz987",
	} {
		t.Run(in, func(t *testing.T) {
			got := SecretsString(in)
			assert.Contains(t, got, SecretToken)
			assert.NotContains(t, got, "abc123def456")
			assert.NotContains(t, got, "eyJhbGci")
			assert.NotContains(t, got, strings.Repeat("a", 36))
			assert.NotContains(t, got, "xyz987")
		})
	}
}

// TestProseShapes pins the pass an upgrade may run over committed records:
// a recognizable credential, address and home path go; a name-only match stays.
func TestProseShapes(t *testing.T) {
	ghp := "ghp_" + strings.Repeat("a", 36)
	tests := []struct{ name, in, want string }{
		{"token shape", "use " + ghp + " now", "use [redacted-secret] now"},
		{"url password", "https://u:hunter2@host/x", "https://u:[redacted-secret]@host/x"},
		{"authorization", "Authorization: Bearer abc.def", "Authorization: Bearer [redacted-secret]"},
		{"email and home", "a@b.org in /home/al/x", "[redacted-email] in ~[redacted-user]/x"},
		{"name only", "max_tokens=4096 password: hunter2 --token x", "max_tokens=4096 password: hunter2 --token x"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ProseShapes(tt.in)
			assert.Equal(t, tt.want, got)
			assert.Equal(t, got, ProseShapes(got), "idempotent")
		})
	}
}

// TestSecrets_BacktickAndSpacedQueryCredentials pins two bypasses a narrower
// matcher must not open: a credential wrapped in backticks, and one spaced
// after a query parameter's '='.
func TestSecrets_BacktickAndSpacedQueryCredentials(t *testing.T) {
	ghp := "ghp_" + strings.Repeat("a", 36)
	jwt := "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.abcdefghijklmnopqrstuv"
	tests := []struct{ name, in, want string }{
		{"colon backtick", "password: `hunter2`", "password: `[redacted-secret]`"},
		{"env backtick", "run TOKEN=`abc123` now", "run TOKEN=`[redacted-secret]` now"},
		{"flag backtick", "tool --token `abc123` run", "tool --token `[redacted-secret]` run"},
		{"spaced ghp", "?token= " + ghp + " end", "?token= [redacted-secret] end"},
		{"spaced mixed", "x?token= AbC123def456 end", "x?token= [redacted-secret] end"},
		{"spaced jwt", "&key= " + jwt, "&key= [redacted-secret]"},
		{"spaced token jwt", "&token= " + jwt + ".", "&token= [redacted-secret]."},
		{"spaced long word", "?token= abcdefghijklmnop end", "?token= [redacted-secret] end"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := SecretsString(tt.in)
			assert.Equal(t, tt.want, got)
			assert.Equal(t, got, SecretsString(got), "idempotent")
		})
	}
	for _, in := range []string{"`token:` and `x`", "`id-token: write` / `contents: write`", "?token= from"} {
		assert.Equal(t, in, SecretsString(in), in)
	}
}
