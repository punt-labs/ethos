package redact

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestSecrets_OrdinaryTextUnchanged pins PL-2173: GitHub Actions permission
// scopes, a query parameter named in prose and a plain English phrase after
// "Bearer" are not credentials.
func TestSecrets_OrdinaryTextUnchanged(t *testing.T) {
	for _, in := range []string{
		"id-token:write + contents:write",
		"id-token: write",
		"`id-token: write` / `contents: write`",
		"`id-token: write` permission",
		"permissions:\n  id-token: write\n  contents: read\n",
		"permissions: {id-token: write}",
		"permissions.id-token: write",
		"id-token: read",
		"id-token: none",
		"id-token: 'write'",
		`id-token: "write"`,
		"ID-Token: Write",
		"id-token=write",
		`{"permissions": {"id-token": "write"}}`,
		`{\"id-token\": \"write\"}`,
		"voxd.py has _TokenRedactFilter that strips ?token= from access log messages",
		"strips ?token= from the log and &token= from the next",
		"?token=&next=1",
		"/x?token=#frag",
		"Bearer authentication-scheme-description",
		"`token=` is the parameter",
	} {
		t.Run(in, func(t *testing.T) {
			assert.Equal(t, in, SecretsString(in))
		})
	}
}

// TestSecrets_RedactsOnlyTheValue pins that a redaction never consumes
// characters outside the secret: a closing backtick, a line break, closing
// punctuation of a URL and the words after it all survive.
func TestSecrets_RedactsOnlyTheValue(t *testing.T) {
	tests := []struct{ name, in, want string }{
		{"closing backtick", "`token: abc123` / `x`", "`token: [redacted-secret]` / `x`"},
		{"backtick then prose", "`token=abc123` permission", "`token=[redacted-secret]` permission"},
		{"newline", "token: abc123\nnext: line", "token: [redacted-secret]\nnext: line"},
		{"following word", "token=abc123 and more", "token=[redacted-secret] and more"},
		{"query", "GET /x?token=abc123def456 HTTP/1.1", "GET /x?token=[redacted-secret] HTTP/1.1"},
		{"query amp", "/x?a=1&token=abc123def456&b=2", "/x?a=1&token=[redacted-secret]&b=2"},
		{"query fragment", "/x?token=abc123def456#top", "/x?token=[redacted-secret]#top"},
		{"query period", "see /x?token=abc123def456.", "see /x?token=[redacted-secret]."},
		{"query paren", "(https://h/x?token=abc123def456)", "(https://h/x?token=[redacted-secret])"},
		{"query comma", "/x?token=abc123def456, then", "/x?token=[redacted-secret], then"},
		{"unclosed backtick", "token=`abc123def rest", "token=[redacted-secret] rest"},
		{"opaque query in a ws url", "ws://127.0.0.1:8421/ws?token=Zk3pQ9vL2xR7", "ws://127.0.0.1:8421/ws?token=[redacted-secret]"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := SecretsString(tt.in)
			assert.Equal(t, tt.want, got)
			assert.Equal(t, got, SecretsString(got), "idempotent")
		})
	}
}

// TestSecrets_WholeCredential pins that no byte of a credential survives, even
// one holding a backtick, a backslash, a literal \n or a \temp-style path.
func TestSecrets_WholeCredential(t *testing.T) {
	for _, in := range []string{
		"password: ab`cd",
		"password=ab`cd`ef",
		`password: ab\ncd`,
		`password: C:\temp\new`,
		`PASSWORD=x\ty\rz`,
		`token: abc123\nnext: line`,
	} {
		t.Run(in, func(t *testing.T) {
			assert.Equal(t, SecretsString(in), SecretsString(SecretsString(in)))
			got := SecretsString(in)
			assert.Contains(t, got, SecretToken)
			for _, frag := range []string{"cd", "ef", "new", "y", "z", "next"} {
				if strings.Contains(in, frag) && !strings.HasPrefix(in, "token: abc123") {
					assert.NotContains(t, got, frag, in)
				}
			}
		})
	}
}

// TestSecrets_LeakProbes pins values an earlier version of this matcher let
// through and main redacted. Each must be fully redacted.
func TestSecrets_LeakProbes(t *testing.T) {
	tests := []struct{ in, want, gone string }{
		{"password: `my secret pass`", "password: `[redacted-secret]`", "secret pass"},
		{"secret=`a b`", "secret=`[redacted-secret]`", "a b"},
		{"--password `two words`", "--password `[redacted-secret]`", "two words"},
		{`--password \nhunter2`, "--password [redacted-secret]", "hunter2"},
		{`password=\thunter2`, "password=[redacted-secret]", "hunter2"},
		{"https://x.example/cb?password= letmein", "https://x.example/cb?password= [redacted-secret]", "letmein"},
		{"?token= abcdefgh", "?token= [redacted-secret]", "abcdefgh"},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			got := SecretsString(tt.in)
			assert.Equal(t, tt.want, got)
			assert.NotContains(t, got, tt.gone)
		})
	}
}

// TestSecrets_BearerAndCodeSpanLeaks pins two leaks from the security review:
// a lowercase opaque value after Bearer, and a backtick inside a value that
// does not close a code span.
func TestSecrets_BearerAndCodeSpanLeaks(t *testing.T) {
	tests := []struct{ in, want, gone string }{
		{"Bearer abcdefghijklmnopqrst", "Bearer [redacted-secret]", "abcdefghij"},
		{"Bearer abcdef-ghijkl-mnopqrst", "Bearer [redacted-secret]", "mnopqrst"},
		{"`x` password=abc`def", "`x` password=[redacted-secret]", "def"},
		{"`password=abc`def`", "`password=[redacted-secret]", "def"},
		{"`token: abc` / `x`", "`token: [redacted-secret]` / `x`", "abc"},
		{"(`token=abc`)", "(`token=[redacted-secret]`)", "abc"},
		{`{"token": "ab` + "`" + `cd"}`, `{"token": "[redacted-secret]"}`, "cd"},
		{"`a` \"password\": \"x`y\"", "`a` \"password\": \"[redacted-secret]\"", "y"},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			got := SecretsString(tt.in)
			assert.Equal(t, tt.want, got)
			assert.NotContains(t, got, tt.gone)
		})
	}
	for _, in := range []string{"Bearer authentication-scheme-description", "Bearer authentication scheme", "the Bearer token header"} {
		assert.Equal(t, in, SecretsString(in), in)
	}
}

// TestSecrets_BacktickSuffixNeverSurvives: a backtick inside a credential
// does not end it unless nothing of the credential follows. Each input has
// secret text after the backtick; none may survive, on the first pass or the
// second.
func TestSecrets_BacktickSuffixNeverSurvives(t *testing.T) {
	var ins []string
	for _, c := range []string{"/", ":", "!", "?", ">", "]", ".", ",", ";"} {
		ins = append(ins,
			"`token=abc`"+c+"more",
			"see `x?token=abc`"+c+"more",
			"x?token=abc`"+c+"more",
			"`password: abc`"+c+"more",
		)
	}
	ins = append(ins, "https://x/cb?token=abc`def", "https://x/cb?token=abc`def&a=b")
	for _, in := range ins {
		t.Run(in, func(t *testing.T) {
			got := SecretsString(in)
			assert.NotContains(t, got, "more")
			assert.NotContains(t, got, "def")
			assert.NotContains(t, got, "abc")
			assert.Equal(t, got, SecretsString(got), "second pass must change nothing")
		})
	}
}

// TestSecrets_ClosingBacktickKept: a backtick that closes the span is not
// part of the credential.
func TestSecrets_ClosingBacktickKept(t *testing.T) {
	tests := []struct{ in, want string }{
		{"run `token=abc` now", "run `token=[redacted-secret]` now"},
		{"(`token=abc`)", "(`token=[redacted-secret]`)"},
		{"`token=abc`.", "`token=[redacted-secret]`."},
		{"see `x?token=abc` now", "see `x?token=[redacted-secret]` now"},
	}
	for _, tt := range tests {
		assert.Equal(t, tt.want, SecretsString(tt.in), tt.in)
	}
}

// TestSecrets_QuotedValueWithBacktick: a quoted value ends at its own quote,
// never at a backtick, even after an earlier literal backtick on the line.
func TestSecrets_QuotedValueWithBacktick(t *testing.T) {
	tests := []struct{ in, want string }{
		{`{"a": "` + "`" + `", "password": "x` + "`" + `yz"}`, `{"a": "` + "`" + `", "password": "[redacted-secret]"}`},
		{"`a password=\"x`yz\"", "`a password=[redacted-secret]"},
		{"`a password='x`yz'", "`a password=[redacted-secret]"},
		{"`a` \"password\": \"x`yz\"", "`a` \"password\": \"[redacted-secret]\""},
	}
	for _, tt := range tests {
		got := SecretsString(tt.in)
		assert.Equal(t, tt.want, got, tt.in)
		assert.NotContains(t, got, "yz")
	}
}

// TestSecrets_AuthorizationAlwaysCredential: an explicit Authorization value
// is redacted whatever its shape, quoted or not, with or without a scheme.
func TestSecrets_AuthorizationAlwaysCredential(t *testing.T) {
	tests := []struct{ in, gone string }{
		{`Authorization = "Bearer abc"`, "abc"},
		{`"Authorization": "Bearer abc"`, "abc"},
		{`"authorization": "Basic dXNlcjpwdw"`, "dXNlcjpwdw"},
		{`"Authorization": "opaque"`, "opaque"},
		{`Authorization = 'Bearer abc'`, "abc"},
		{`{\"Authorization\": \"Bearer abc\"}`, "abc"},
		{`Authorization: Bearer abc`, "abc"},
		{`Authorization: Token abc`, "abc"},
	}
	for _, tt := range tests {
		got := SecretsString(tt.in)
		assert.NotContains(t, got, tt.gone, tt.in)
		assert.Contains(t, got, SecretToken, tt.in)
		assert.Equal(t, got, SecretsString(got), "second pass must change nothing")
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
		"id-token: 'write-but-secret-xyz987'",
		`{"id-token": "abc123def456"}`,
		"Bearer " + strings.Repeat("aB3", 8),
	} {
		t.Run(in, func(t *testing.T) {
			got := SecretsString(in)
			assert.Contains(t, got, SecretToken)
			assert.NotContains(t, got, "abc123def456")
			assert.NotContains(t, got, "eyJhbGci")
			assert.NotContains(t, got, strings.Repeat("a", 36))
			assert.NotContains(t, got, "xyz987")
			assert.NotContains(t, got, "aB3aB3")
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
		{"spaced short opaque", "?token= abcdef end", "?token= [redacted-secret] end"},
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
