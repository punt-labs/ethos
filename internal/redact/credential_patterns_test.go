package redact

import (
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// rep builds a run of n characters from unit. Fixtures are built at run time
// so this file does not trip a secret scanner.
func rep(unit string, n int) string { return strings.Repeat(unit, n) }

// credentialPatterns is the contract of the shared credential pass (PL-7):
// one row per pattern family, each with a text it must redact and a near miss
// it must leave alone. A new family needs a row here: TestCredentialTable_...
// ties the table to the regexes in redact.go and fails for a family without
// one.
//
// alt names the tokenShapes alternative the row exercises, with its {n,m}
// quantifiers removed so weakening one does not retire the row; named names
// the regexp variable the row exercises.
var credentialPatterns = []struct {
	name   string
	alt    string
	named  string
	hit    string // contains one credential
	secret string // the substring of hit that must not survive
	miss   string // looks like the family but is not a credential; kept whole
	// want is the whole expected output of hit when it is not hit with secret
	// replaced by SecretToken (a PEM block is replaced whole).
	want string
}{
	{name: "ghp token", alt: `gh[pousr]_[A-Za-z0-9]`,
		hit: "pushed with ghp_" + rep("a1B2", 9) + " today", secret: "ghp_" + rep("a1B2", 9),
		miss: "ghp_short is not a token"},
	{name: "gho token", alt: `gh[pousr]_[A-Za-z0-9]`,
		hit: "gho_" + rep("c3D4", 9), secret: "gho_" + rep("c3D4", 9),
		miss: "gho_ prefix alone"},
	{name: "ghs token", alt: `gh[pousr]_[A-Za-z0-9]`,
		hit: "server ghs_" + rep("e5F6", 9) + " ok", secret: "ghs_" + rep("e5F6", 9),
		miss: "ghs_" + rep("e", 19)},
	{name: "ghu token", alt: `gh[pousr]_[A-Za-z0-9]`,
		hit: "user ghu_" + rep("g7H8", 9) + " ok", secret: "ghu_" + rep("g7H8", 9),
		miss: "ghu_" + rep("g", 19)},
	{name: "ghr token", alt: `gh[pousr]_[A-Za-z0-9]`,
		hit: "refresh ghr_" + rep("i9J0", 9) + " ok", secret: "ghr_" + rep("i9J0", 9),
		miss: "ghr_" + rep("i", 19)},
	{name: "github_pat token", alt: `github_pat_[A-Za-z0-9_]`,
		hit: "pat github_pat_" + rep("E1_", 12) + " end", secret: "github_pat_" + rep("E1_", 12),
		miss: "github_pat_short"},
	// The near miss is one character short of the 20 the pattern needs, at a
	// real boundary: a blank before sk-.
	{name: "sk key", alt: `sk-(?:ant-)?[A-Za-z0-9_\-]`,
		hit: "key sk-" + rep("x9Y8", 8) + " end", secret: "sk-" + rep("x9Y8", 8),
		miss: " sk-" + rep("a", 19)},
	{name: "sk-ant key", alt: `sk-(?:ant-)?[A-Za-z0-9_\-]`,
		hit: "key sk-ant-" + rep("x9Y8", 8) + " end", secret: "sk-ant-" + rep("x9Y8", 8),
		miss: " sk-ant-" + rep("a", 12)},
	{name: "stripe live key", alt: `[sr]k_(?:live|test)_[A-Za-z0-9]`,
		hit: "stripe sk_live_" + rep("k1L2", 5) + " end", secret: "sk_live_" + rep("k1L2", 5),
		miss: " sk_live_" + rep("k", 15)},
	{name: "stripe restricted test key", alt: `[sr]k_(?:live|test)_[A-Za-z0-9]`,
		hit: "stripe rk_test_" + rep("m3N4", 5) + " end", secret: "rk_test_" + rep("m3N4", 5),
		miss: " rk_test_" + rep("m", 15)},
	{name: "slack token", alt: `xox[abposr]-[A-Za-z0-9\-]`,
		hit: "slack xoxb-" + rep("1234", 3) + " end", secret: "xoxb-" + rep("1234", 3),
		miss: " xoxb-" + rep("1", 9)},
	{name: "gitlab token", alt: `glpat-[A-Za-z0-9_\-]`,
		hit: "gitlab glpat-" + rep("o5P6", 6) + " end", secret: "glpat-" + rep("o5P6", 6),
		miss: " glpat-" + rep("o", 19)},
	{name: "google api key", alt: `AIza[0-9A-Za-z_\-]`,
		hit: "google AIza" + rep("q7R8", 8) + "q7R end", secret: "AIza" + rep("q7R8", 8) + "q7R",
		miss: " AIza" + rep("q", 34)},
	{name: "npm token", alt: `npm_[A-Za-z0-9]`,
		hit: "npm npm_" + rep("s9T0", 8) + " end", secret: "npm_" + rep("s9T0", 8),
		miss: " npm_" + rep("s", 29)},
	{name: "huggingface token", alt: `hf_[A-Za-z0-9]`,
		hit: "hf hf_" + rep("u1V2", 8) + " end", secret: "hf_" + rep("u1V2", 8),
		miss: " hf_" + rep("u", 29)},
	{name: "jwt", alt: `eyJ[A-Za-z0-9_\-]\.[A-Za-z0-9_\-]\.[A-Za-z0-9_\-]`,
		hit: "jwt eyJ" + rep("w", 8) + "." + rep("x", 8) + "." + rep("y", 8) + " end", secret: "eyJ" + rep("w", 8) + "." + rep("x", 8) + "." + rep("y", 8),
		miss: "eyJabcd." + rep("x", 8) + "." + rep("y", 8)},
	// AKIA/ASIA take exactly 16 more upper-case characters. The near miss is one
	// short, with a blank before the prefix.
	{name: "aws access key id", alt: `(?:AKIA|ASIA)[0-9A-Z]\b`,
		hit: "id AKIA" + "IOSFODNN7EXAMPLE end", secret: "AKIA" + "IOSFODNN7EXAMPLE",
		miss: " AKIA" + "ABCDEFGHIJKLMNO"},
	{name: "aws session key id", alt: `(?:AKIA|ASIA)[0-9A-Z]\b`,
		hit: "id ASIA" + "IOSFODNN7EXAMPLE end", secret: "ASIA" + "IOSFODNN7EXAMPLE",
		miss: " ASIA" + "ABCDEFGHIJKLMNO"},
	{name: "pem block", named: "pemRE",
		hit:    "k\n-----BEGIN " + "RSA PRIVATE KEY-----\nMIIEowIBAAKCAQEA7\n-----END " + "RSA PRIVATE KEY-----\nz",
		secret: "MIIEowIBAAKCAQEA7", want: "k\n" + SecretToken + "\nz",
		miss: "-----BEGIN " + "PUBLIC KEY-----\nMIIB\n-----END " + "PUBLIC KEY-----"},
	{name: "url userinfo password", named: "urlUserinfo",
		hit: "dsn postgres://app:hunter2hunter2@db.internal/x", secret: "hunter2hunter2",
		miss: "ssh://git@host.example/x and https://example.com/p"},
	{name: "authorization basic", named: "authHeader",
		hit: "Authorization: Basic dXNlcjpwYXNzd29yZA==", secret: "dXNlcjpwYXNzd29yZA==",
		miss: "the Authorization header is optional"},
	{name: "authorization token", named: "authHeader",
		hit: "Authorization: token abc123def456ghi789", secret: "abc123def456ghi789",
		miss: "Authorization is handled upstream"},
	{name: "quoted authorization", named: "authQuoted",
		hit: `Authorization = "Basic dXNlcjpwYXNzd29yZA=="`, secret: "Basic dXNlcjpwYXNzd29yZA==",
		miss: `"Authorization-Mode": "none"`},
	// A bare Bearer value outside an Authorization header: the header pass does
	// not see it, the bearer pass does.
	{name: "bare bearer token", named: "bearer",
		hit: "the proxy sent Bearer " + rep("q7", 12) + " back", secret: rep("q7", 12),
		miss: "the bearer of bad news"},
	{name: "secret-named assignment", named: "envAssign",
		hit: "run API_KEY=hunter2hunter2 go test", secret: "hunter2hunter2",
		miss: "BUILD_MODE=release go test"},
	{name: "secret-named colon assignment", named: "colonAssign",
		hit: "config password: hunter2hunter2", secret: "hunter2hunter2",
		miss: "config note: hunter2hunter2"},
	{name: "secret-named query parameter", named: "queryAssign",
		hit: "GET /cb?token=abcdef123456&next=1", secret: "abcdef123456",
		miss: "GET /cb?page=2&next=1"},
	{name: "secret-named flag", named: "flagValue",
		hit: "tool --password hunter2hunter2 --verbose", secret: "hunter2hunter2",
		miss: "tool --verbose --mode release"},
	{name: "secret-named json", named: "jsonPair",
		hit: `{"client_secret": "hunter2hunter2", "user": "bob"}`, secret: "hunter2hunter2",
		miss: `{"client_id": "abc", "user": "bob"}`},
	{name: "secret-named json inside a shell string", named: "jsonPairEsc",
		hit: `sh -c "echo {\"password\": \"hunter2hunter2\"}"`, secret: "hunter2hunter2",
		miss: `sh -c "echo {\"user\": \"bob\"}"`},
}

func TestCredentialPatterns(t *testing.T) {
	for _, tt := range credentialPatterns {
		t.Run(tt.name+" is redacted", func(t *testing.T) {
			// The whole output is pinned, so a pattern that eats the text
			// around the secret, or leaves part of it, fails.
			want := tt.want
			if want == "" {
				want = strings.Replace(tt.hit, tt.secret, SecretToken, 1)
			}
			assert.Equal(t, want, SecretsString(tt.hit))
		})
		t.Run(tt.name+" near miss is kept", func(t *testing.T) {
			assert.Equal(t, tt.miss, SecretsString(tt.miss))
		})
	}
}

// TestCredentialPatterns_SecretKeyedValues covers secretKey, the key-name
// pattern SecretsValue applies to a map: a value under a secret-named key is
// replaced and its neighbours are not.
func TestCredentialPatterns_SecretKeyedValues(t *testing.T) {
	in := map[string]any{"db_password": "hunter2hunter2", "user": "bob"}
	out, changed := SecretsValue(in)
	require.True(t, changed)
	m, ok := out.(map[string]any)
	require.True(t, ok)
	assert.Equal(t, SecretToken, m["db_password"])
	assert.Equal(t, "bob", m["user"])
}

// credentialRegexes are the regexp variables of redact.go that make up the
// credential pass. Each needs a row in credentialPatterns (tokenShapes needs
// one per alternative) or an entry in rowlessRegexes.
var credentialRegexes = map[string]*regexp.Regexp{
	"pemRE":              pemRE,
	"tokenShapes":        tokenShapes,
	"urlUserinfo":        urlUserinfo,
	"authHeader":         authHeader,
	"authQuoted":         authQuoted,
	"bearer":             bearer,
	"envAssign":          envAssign,
	"colonAssign":        colonAssign,
	"queryAssign":        queryAssign,
	"flagValue":          flagValue,
	"jsonPair":           jsonPair,
	"jsonPairEsc":        jsonPairEsc,
	"secretKey":          secretKey,
	"secretComponentKey": secretComponentKey,
}

// rowlessRegexes are credential regexes covered by a test that is not a row of
// credentialPatterns, with that test.
var rowlessRegexes = map[string]string{
	"secretKey":          "TestCredentialPatterns_SecretKeyedValues",
	"secretComponentKey": "TestIsSecretKey_WholeComponentNames",
}

// otherRegexes are the regexp variables of redact.go that are not part of the
// credential pass, with what each is for. A regexp added to redact.go that is
// in neither map fails the table check, so the author must decide.
var otherRegexes = map[string]string{
	"emailRE":          "address pass, tested with TestPathEmailPattern_Corpus",
	"scaleDomain":      "address pass exemption for image scale names, TestPathEmailPattern_Corpus",
	"continuation":     "address pass: an @ that continues an exempt scale name makes it an address, TestPathEmailPattern_ExemptNameFollowedByAnAt",
	"varRef":           "shell variable reference test for envAssign values",
	"homePath":         "home path pass",
	"homeSlug":         "home path pass for slugs",
	"authorizationKey": "key-name test for the Authorization header in SecretsValue",
	"placeholderKey":   "recognizes the redaction placeholder",
	"climbOut":         "path normalization",
	"handleRE":         "identifier validation",
	"sessionIDRE":      "identifier validation",
	"eventNameRE":      "identifier validation",
	"leakPath":         "leak check, not a redactor",
	"leakSlug":         "leak check, not a redactor",
	"leakSlugEnd":      "leak check, not a redactor",
	"leakSlugEndTilde": "leak check, not a redactor",
	"relPath":          "path classification",
	"upDir":            "path normalization",
	"absPath":          "path classification",
}

// TestCredentialTable_CoversEveryFamily ties credentialPatterns to redact.go:
// every alternative of tokenShapes and every credential regexp has a row, and
// every regexp variable in redact.go is classified. A new family without a
// row fails here.
func TestCredentialTable_CoversEveryFamily(t *testing.T) {
	rowAlts, rowNamed := map[string]bool{}, map[string]bool{}
	for _, r := range credentialPatterns {
		if r.alt != "" {
			rowAlts[r.alt] = true
		}
		if r.named != "" {
			rowNamed[r.named] = true
		}
	}

	var want []string
	for _, a := range tokenAlternatives(t, tokenShapes) {
		want = append(want, stripQuantifiers(a))
	}
	for _, a := range want {
		assert.True(t, rowAlts[a], "tokenShapes alternative %q has no row in credentialPatterns", a)
	}
	for a := range rowAlts {
		assert.Contains(t, want, a, "a row names alternative %q, which tokenShapes no longer has", a)
	}

	for name := range credentialRegexes {
		if name == "tokenShapes" {
			continue
		}
		_, rowless := rowlessRegexes[name]
		assert.True(t, rowNamed[name] || rowless, "credential regexp %s has no row in credentialPatterns", name)
	}
	for name := range rowNamed {
		_, ok := credentialRegexes[name]
		assert.True(t, ok, "a row names regexp %s, which is not in credentialRegexes", name)
	}

	declared := regexpSites(t, ".")
	for _, name := range declared {
		_, cred := credentialRegexes[name]
		_, other := otherRegexes[name]
		assert.True(t, cred || other, "regexp %s in redact.go is in neither credentialRegexes nor otherRegexes; classify it, and give a credential a row", name)
	}
	// The syntactic scan above misses a pattern that reaches a variable through
	// an alias of the compiler or a loop. The type of a package-level variable
	// does not: every one that holds a *regexp.Regexp, or a function or
	// container of them, is classified too.
	for _, name := range typedRegexpVars(t, ".") {
		_, cred := credentialRegexes[name]
		_, other := otherRegexes[name]
		assert.True(t, cred || other, "package variable %s holds a regexp (found by type) and is in neither credentialRegexes nor otherRegexes", name)
	}
	for name := range credentialRegexes {
		assert.Contains(t, declared, name, "credentialRegexes names %s, which redact.go no longer declares", name)
	}
	for name := range otherRegexes {
		assert.Contains(t, declared, name, "otherRegexes names %s, which redact.go no longer declares", name)
	}
}

// tokenAlternatives splits the top-level alternatives of the group that
// follows the boundary capture in tokenShapes.
func tokenAlternatives(t *testing.T, re *regexp.Regexp) []string {
	t.Helper()
	s := re.String()
	const open = "(?:"
	i := strings.Index(s, open)
	require.GreaterOrEqual(t, i, 0, "tokenShapes has no alternation group")
	body := strings.TrimSuffix(s[i+len(open):], ")")
	var alts []string
	depth, class, start := 0, false, 0
	for j := 0; j < len(body); j++ {
		switch c := body[j]; {
		case c == '\\':
			j++
		case class:
			class = c != ']'
		case c == '[':
			class = true
		case c == '(':
			depth++
		case c == ')':
			depth--
		case c == '|' && depth == 0:
			alts = append(alts, body[start:j])
			start = j + 1
		}
	}
	return append(alts, body[start:])
}

var quantifier = regexp.MustCompile(`\{[0-9]+(?:,[0-9]*)?\}`)

// stripQuantifiers removes {n}, {n,} and {n,m}, so a row stays tied to its
// alternative when only a length changes.
func stripQuantifiers(s string) string { return quantifier.ReplaceAllString(s, "") }

// regexpCompilers are the functions of package regexp that build a pattern.
var regexpCompilers = map[string]bool{"Compile": true, "MustCompile": true, "CompilePOSIX": true, "MustCompilePOSIX": true}

// regexpSites returns a name for every place a non-test file of the package in
// dir refers to a regexp compiler, called or held: any depth, any file, any
// import name or a dot import. A site that initializes a package-level
// variable is named for it (a second site in the same declaration is
// "name#2"); a site anywhere else is named "func <Name>" for its function,
// with "#2", "#3" for more in one function, or "var <Name>" in a declaration
// that is not a variable's initializer.
func regexpSites(t *testing.T, dir string) []string {
	t.Helper()
	fset := token.NewFileSet()
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	var files []*ast.File
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, 0)
		require.NoError(t, err)
		files = append(files, f)
	}
	var names []string
	{
		for _, f := range files {
			local, dot := "", false
			for _, imp := range f.Imports {
				if imp.Path.Value != `"regexp"` {
					continue
				}
				local = "regexp"
				if imp.Name != nil {
					local = imp.Name.Name
					dot = local == "."
				}
			}
			if local == "" {
				continue
			}
			count := map[string]int{}
			site := func(owner string) {
				count[owner]++
				if n := count[owner]; n > 1 {
					owner = fmt.Sprintf("%s#%d", owner, n)
				}
				names = append(names, owner)
			}
			find := func(root ast.Node, owner string) {
				ast.Inspect(root, func(n ast.Node) bool {
					switch x := n.(type) {
					case *ast.SelectorExpr:
						if id, ok := x.X.(*ast.Ident); ok && !dot && id.Name == local && regexpCompilers[x.Sel.Name] {
							site(owner)
						}
					case *ast.Ident:
						if dot && regexpCompilers[x.Name] {
							site(owner)
						}
					}
					return true
				})
			}
			for _, d := range f.Decls {
				switch d := d.(type) {
				case *ast.FuncDecl:
					if d.Body != nil {
						find(d.Body, "func "+d.Name.Name)
					}
				case *ast.GenDecl:
					for _, spec := range d.Specs {
						vs, ok := spec.(*ast.ValueSpec)
						if !ok || d.Tok != token.VAR {
							if ok {
								find(vs, "var "+vs.Names[0].Name)
							}
							continue
						}
						for i, v := range vs.Values {
							owner := vs.Names[0].Name
							if i < len(vs.Names) {
								owner = vs.Names[i].Name
							}
							find(v, owner)
						}
					}
				}
			}
		}
	}
	sort.Strings(names)
	return names
}

// typedRegexpVars type-checks the non-test files of the package in dir and
// returns every package-level variable whose type mentions regexp.Regexp: a
// pattern, a slice, map or struct of them, or a function that builds or takes
// one. It finds a pattern by what it is, not by how it was compiled.
func typedRegexpVars(t *testing.T, dir string) []string {
	t.Helper()
	fset := token.NewFileSet()
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	var files []*ast.File
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, 0)
		require.NoError(t, err)
		files = append(files, f)
	}
	conf := types.Config{Importer: importer.ForCompiler(fset, "source", nil)}
	pkg, err := conf.Check("p", fset, files, nil)
	require.NoError(t, err)
	var names []string
	for _, n := range pkg.Scope().Names() {
		if v, ok := pkg.Scope().Lookup(n).(*types.Var); ok && mentionsRegexp(v.Type(), map[types.Type]bool{}) {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	return names
}

func mentionsRegexp(t types.Type, seen map[types.Type]bool) bool {
	if seen[t] {
		return false
	}
	seen[t] = true
	switch x := t.(type) {
	case *types.Named:
		if o := x.Obj(); o.Pkg() != nil && o.Pkg().Path() == "regexp" && o.Name() == "Regexp" {
			return true
		}
		return mentionsRegexp(x.Underlying(), seen)
	case *types.Pointer:
		return mentionsRegexp(x.Elem(), seen)
	case *types.Slice:
		return mentionsRegexp(x.Elem(), seen)
	case *types.Array:
		return mentionsRegexp(x.Elem(), seen)
	case *types.Map:
		return mentionsRegexp(x.Key(), seen) || mentionsRegexp(x.Elem(), seen)
	case *types.Chan:
		return mentionsRegexp(x.Elem(), seen)
	case *types.Struct:
		for i := 0; i < x.NumFields(); i++ {
			if mentionsRegexp(x.Field(i).Type(), seen) {
				return true
			}
		}
	case *types.Signature:
		for _, tup := range []*types.Tuple{x.Params(), x.Results()} {
			for i := 0; i < tup.Len(); i++ {
				if mentionsRegexp(tup.At(i).Type(), seen) {
					return true
				}
			}
		}
	}
	return false
}

// TestTypedRegexpVars_FindsPatternsTheSyntaxScanMisses: a compiler held under
// another name, a loop that fills a slice, and a map of patterns reach a
// variable with no regexp.MustCompile call beside it.
func TestTypedRegexpVars_FindsPatternsTheSyntaxScanMisses(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		want      []string
	}{
		{"alias of the compiler", "var compileRE = regexp.MustCompile\nvar x = compileRE(`x`)", []string{"compileRE", "x"}},
		{"loop fills a slice", "var all []*regexp.Regexp\nfunc init() { for _, s := range []string{`a`} { all = append(all, regexp.MustCompile(s)) } }", []string{"all"}},
		{"map of patterns", "var m = map[string]*regexp.Regexp{}", []string{"m"}},
		{"struct holding a pattern", "var s struct{ re *regexp.Regexp }", []string{"s"}},
		{"plain pattern", "var a = regexp.MustCompile(`x`)", []string{"a"}},
		{"not a pattern", "var n = 3\nvar f = func(s string) string { return s }", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			src := "package p\nimport \"regexp\"\nvar _ = regexp.QuoteMeta\n" + tc.src + "\n"
			require.NoError(t, os.WriteFile(filepath.Join(dir, "p.go"), []byte(src), 0o600))
			assert.Equal(t, tc.want, typedRegexpVars(t, dir))
		})
	}
}

// TestRegexpSites_FindsEveryCompiler: each way a new pattern can enter the
// package without being a top-level regexp.MustCompile in redact.go is a site,
// so TestCredentialTable_CoversEveryFamily sees it.
func TestRegexpSites_FindsEveryCompiler(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		want      []string
	}{
		{"package-level MustCompile", "var a = regexp.MustCompile(`x`)", []string{"a"}},
		{"MustCompilePOSIX", "var a = regexp.MustCompilePOSIX(`x`)", []string{"a"}},
		{"Compile with its error", "var a, _ = regexp.Compile(`x`)", []string{"a"}},
		{"inside a function", "func f() *regexp.Regexp { return regexp.MustCompile(`x`) }", []string{"func f"}},
		{"two in one function", "func f() { regexp.MustCompile(`x`); regexp.MustCompile(`y`) }", []string{"func f", "func f#2"}},
		{"inside a slice of structs", "var tbl = []struct{ re *regexp.Regexp }{{regexp.MustCompile(`x`)}, {regexp.MustCompile(`y`)}}", []string{"tbl", "tbl#2"}},
		{"inside a func literal", "var g = func() *regexp.Regexp { return regexp.MustCompile(`x`) }", []string{"g"}},
		{"held as a value", "var mk = regexp.MustCompile", []string{"mk"}},
		{"grouped, second name", "var ( a = 1; b = regexp.MustCompile(`x`) )", []string{"b"}},
		{"in a method", "type T struct{}\nfunc (T) m() { _ = regexp.MustCompile(`x`) }", []string{"func m"}},
		{"in init", "func init() { _ = regexp.MustCompile(`x`) }", []string{"func init"}},
		{"unrelated name", "var a = other.MustCompile(`x`)", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			src := "package p\nimport \"regexp\"\nvar _ = regexp.QuoteMeta\n" + tc.src + "\n"
			if tc.name == "unrelated name" {
				src = "package p\nimport (\"regexp\"; other \"regexp\")\nvar _ = regexp.QuoteMeta\n" + tc.src + "\n"
				src = strings.Replace(src, "other.MustCompile", "notregexp.MustCompile", 1)
				src = strings.Replace(src, "import (\"regexp\"; other \"regexp\")", "import \"regexp\"\ntype nr struct{}\nvar notregexp = struct{ MustCompile func(string) int }{}", 1)
			}
			require.NoError(t, os.WriteFile(filepath.Join(dir, "p.go"), []byte(src), 0o600))
			assert.Equal(t, tc.want, regexpSites(t, dir))
		})
	}
	t.Run("aliased import", func(t *testing.T) {
		dir := t.TempDir()
		src := "package p\nimport re \"regexp\"\nvar a = re.MustCompile(`x`)\n"
		require.NoError(t, os.WriteFile(filepath.Join(dir, "p.go"), []byte(src), 0o600))
		assert.Equal(t, []string{"a"}, regexpSites(t, dir))
	})
	t.Run("dot import", func(t *testing.T) {
		dir := t.TempDir()
		src := "package p\nimport . \"regexp\"\nvar a = MustCompile(`x`)\n"
		require.NoError(t, os.WriteFile(filepath.Join(dir, "p.go"), []byte(src), 0o600))
		assert.Equal(t, []string{"a"}, regexpSites(t, dir))
	})
	t.Run("a second file", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "a.go"), []byte("package p\n"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "b.go"), []byte("package p\nimport \"regexp\"\nvar b = regexp.MustCompile(`x`)\n"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "c_test.go"), []byte("package p\nimport \"regexp\"\nvar c = regexp.MustCompile(`x`)\n"), 0o600))
		assert.Equal(t, []string{"b"}, regexpSites(t, dir), "a test file is not production code")
	})
}

// TestCredentialPass_KeepsTheTextAroundASecret pins that the characters on
// each side of a matched secret come through: a backtick, a newline, the next
// word.
func TestCredentialPass_KeepsTheTextAroundASecret(t *testing.T) {
	gh := "ghp_" + rep("a1B2", 9)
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
func TestCredentialPass_PermissionNamesAreNotSecrets(t *testing.T) {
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
