package redact

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// pass, pwd, credential(s) and auth name a credential only as a whole component
// of a name, split on _ - . and a change of case. As substrings they sit inside
// ordinary words (author, authority, passage, bypass).
func TestSecrets_WholeComponentNames(t *testing.T) {
	redacted := []struct{ name, in, want string }{
		{"env pass", "DB_PASS=hunter2", "DB_PASS=[redacted-secret]"},
		{"env pwd", "MYSQL_PWD=hunter2", "MYSQL_PWD=[redacted-secret]"},
		{"env credentials", "CREDENTIALS=abc12345", "CREDENTIALS=[redacted-secret]"},
		{"env credential", "AWS_CREDENTIAL=abc12345", "AWS_CREDENTIAL=[redacted-secret]"},
		{"env auth", "AUTH=abc12345", "AUTH=[redacted-secret]"},
		{"env auth leading", "AUTH_TOKEN_X=abc12345", "AUTH_TOKEN_X=[redacted-secret]"},
		{"lower", "db_pass=hunter2", "db_pass=[redacted-secret]"},
		{"camel", "dbPass=hunter2", "dbPass=[redacted-secret]"},
		{"camel auth", "proxyAuth=hunter2", "proxyAuth=[redacted-secret]"},
		{"kebab", "my-auth: hunter2", "my-auth: [redacted-secret]"},
		{"spaced equals", "DB_PASS = hunter2", "DB_PASS = [redacted-secret]"},
		{"colon", "credentials: abc12345", "credentials: [redacted-secret]"},
		{"query", "/x?pass=hunter2&b=2", "/x?pass=[redacted-secret]&b=2"},
		{"flag", "mysql --pwd hunter2 -e x", "mysql --pwd [redacted-secret] -e x"},
		{"json", `{"db_pass": "hunter2"}`, `{"db_pass": "[redacted-secret]"}`},
	}
	for _, tt := range redacted {
		t.Run("redacts "+tt.name, func(t *testing.T) {
			got := SecretsString(tt.in)
			assert.Equal(t, tt.want, got)
			assert.Equal(t, got, SecretsString(got), "idempotent")
		})
	}
	ordinary := []string{
		"AUTHOR=jim",
		"AUTHORITY=example",
		"PASSAGE=12",
		"BYPASS_CACHE=1",
		"author: Jim Freeman",
		"Author: J. F. wrote this",
		"authority: the registrar",
		"authorized=true",
		"passage: Genesis 1",
		"bypass=1",
		"compass=north",
		"trespass: none",
		"credentialed=yes",
		"oauth=1",
		`{"author": "jim"}`,
		"/x?author=jim&passage=1",
		"mysql --author jim",
	}
	for _, in := range ordinary {
		t.Run("keeps "+in, func(t *testing.T) {
			assert.Equal(t, in, SecretsString(in))
		})
	}
}

func TestIsSecretKey_WholeComponentNames(t *testing.T) {
	for _, name := range []string{"pass", "PASS", "db_pass", "dbPass", "MYSQL_PWD", "pwd", "credentials", "CREDENTIAL", "auth", "AUTH", "proxy-auth", "user.auth"} {
		assert.True(t, IsSecretKey(name), name)
	}
	for _, name := range []string{"author", "AUTHOR", "authority", "passage", "bypass", "compass", "credentialed", "oauth", "name", "Authorize"} {
		assert.False(t, IsSecretKey(name), name)
	}
}
