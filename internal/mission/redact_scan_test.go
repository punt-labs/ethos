package mission

import (
	"fmt"
	"go/ast"
	"go/build"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/tools/go/packages"
	"golang.org/x/tools/go/types/typeutil"
)

// This file is the type-checked scan behind TestTrackedWritersAreRedacted. It
// loads every package of the module with go/packages (or, for a mutant, a few
// synthetic packages with go/types), and identifies functions, callees,
// receivers and files by their types.Func and types.Var, never by the spelling
// of a name. The rules it applies are documented in redact_coverage_test.go.

// moduleDir is the import path prefix of this module's packages.
const moduleDir = "github.com/punt-labs/ethos/v4/"

// pkgUnit is one type-checked package.
type pkgUnit struct {
	dir   string // slash-separated, relative to the repository root
	path  string // import path
	files []*ast.File
	info  *types.Info
	fset  *token.FileSet
}

func dirOf(path string) string { return strings.TrimPrefix(path, moduleDir) }

func newInfo() *types.Info {
	return &types.Info{
		Types:      map[ast.Expr]types.TypeAndValue{},
		Defs:       map[*ast.Ident]types.Object{},
		Uses:       map[*ast.Ident]types.Object{},
		Selections: map[*ast.SelectorExpr]*types.Selection{},
		Implicits:  map[ast.Node]types.Object{},
	}
}

// funcKey names a function by package directory, receiver type and name:
// "<dir>.<Func>" or "<dir>.<Type>.<Method>". A function of the standard
// library keeps its import path ("os.WriteFile", "os.File.Write").
func funcKey(f *types.Func) string {
	f = f.Origin()
	if f.Pkg() == nil {
		return f.Name()
	}
	d := dirOf(f.Pkg().Path())
	if sig, ok := f.Type().(*types.Signature); ok && sig.Recv() != nil {
		rt := sig.Recv().Type()
		if p, ok := rt.(*types.Pointer); ok {
			rt = p.Elem()
		}
		if n, ok := rt.(*types.Named); ok {
			return d + "." + n.Obj().Name() + "." + f.Name()
		}
		return d + ".?." + f.Name()
	}
	return d + "." + f.Name()
}

// typeKey names a named type "<dir>.<Type>", or "" for any other type.
func typeKey(t types.Type) string {
	for {
		switch x := t.(type) {
		case *types.Pointer:
			t = x.Elem()
			continue
		case *types.Alias:
			t = types.Unalias(x)
			continue
		case *types.Named:
			if x.Obj().Pkg() == nil {
				return x.Obj().Name()
			}
			return dirOf(x.Obj().Pkg().Path()) + "." + x.Obj().Name()
		}
		return ""
	}
}

// varKey names a package-level variable "<pkg path>.<name>", or "" for any
// other variable. Objects of one package differ between the package's own
// check and an importer's, so package variables are matched by name.
func varKey(v *types.Var) string {
	if v.Pkg() == nil || v.IsField() || v.Parent() != v.Pkg().Scope() {
		return ""
	}
	return v.Pkg().Path() + "." + v.Name()
}

// ---- loading ---------------------------------------------------------------

var (
	stdOnce sync.Once
	stdImp  types.Importer
)

// stdImporter type-checks the standard library from source, once.
func stdImporter() types.Importer {
	stdOnce.Do(func() { stdImp = importer.ForCompiler(token.NewFileSet(), "source", nil) })
	return stdImp
}

type importerFunc func(path string) (*types.Package, error)

func (f importerFunc) Import(path string) (*types.Package, error) { return f(path) }

// loadSynthetic type-checks sources (path relative to the repository root ->
// content). A directory is a package named by its path under moduleDir, and the
// packages may import each other and the standard library. A type error in a
// source fails the test: a mutant that does not compile proves nothing.
func loadSynthetic(t *testing.T, sources map[string]string) []*pkgUnit {
	t.Helper()
	fset := token.NewFileSet()
	byDir := map[string][]*ast.File{}
	paths := make([]string, 0, len(sources))
	for p := range sources {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		f, err := parser.ParseFile(fset, p, sources[p], 0)
		require.NoError(t, err, p)
		d := filepath.ToSlash(filepath.Dir(p))
		byDir[d] = append(byDir[d], f)
	}
	var units []*pkgUnit
	pkgs := map[string]*types.Package{}
	var check func(dir string) *types.Package
	imp := importerFunc(func(path string) (*types.Package, error) {
		if d := dirOf(path); d != path {
			if _, ok := byDir[d]; ok {
				return check(d), nil
			}
		}
		return stdImporter().Import(path)
	})
	check = func(dir string) *types.Package {
		if p, ok := pkgs[dir]; ok {
			return p
		}
		info := newInfo()
		conf := types.Config{Importer: imp, Error: func(err error) { t.Errorf("synthetic source does not type-check: %v", err) }}
		pkg, _ := conf.Check(moduleDir+dir, fset, byDir[dir], info)
		pkgs[dir] = pkg
		units = append(units, &pkgUnit{dir: dir, path: moduleDir + dir, files: byDir[dir], info: info, fset: fset})
		return pkg
	}
	dirs := make([]string, 0, len(byDir))
	for d := range byDir {
		dirs = append(dirs, d)
	}
	sort.Strings(dirs)
	for _, d := range dirs {
		check(d)
	}
	return units
}

// modulePatterns are the package patterns of the whole module scan.
var modulePatterns = []string{"./cmd/...", "./internal/...", "./plugin/..."}

// loadPackages type-checks patterns once per GOOS, concurrently. Packages the
// patterns do not name are read from export data, not type-checked.
func loadPackages(t *testing.T, root string, goos []string, overlay map[string][]byte, patterns []string) [][]*packages.Package {
	t.Helper()
	loaded := make([][]*packages.Package, len(goos))
	errs := make([]error, len(goos))
	var wg sync.WaitGroup
	for i, g := range goos {
		wg.Add(1)
		go func() {
			defer wg.Done()
			loadSlots <- struct{}{}
			defer func() { <-loadSlots }()
			cfg := &packages.Config{
				Mode:    packages.NeedName | packages.NeedFiles | packages.NeedSyntax | packages.NeedTypes | packages.NeedTypesInfo | packages.NeedImports,
				Dir:     root,
				Env:     append(os.Environ(), "GOOS="+g, "CGO_ENABLED=0"),
				Overlay: overlay,
			}
			loaded[i], errs[i] = packages.Load(cfg, patterns...)
		}()
	}
	wg.Wait()
	for i := range goos {
		require.NoError(t, errs[i])
	}
	return loaded
}

// loadSlots bounds the type-checks running at once, so parallel mutant tests
// do not each hold three whole-module loads in memory.
var loadSlots = make(chan struct{}, 4)

// unitsOf builds the scan units of loaded, one list of packages per GOOS in the
// order of goos. A file is analysed once, under the first GOOS that includes it.
func unitsOf(t *testing.T, goos []string, loaded [][]*packages.Package) []*pkgUnit {
	t.Helper()
	var units []*pkgUnit
	seen := map[string]bool{}
	for i, g := range goos {
		for _, p := range loaded[i] {
			require.Empty(t, p.Errors, "%s (GOOS=%s) does not type-check; the scan would be unsound", p.PkgPath, g)
			u := &pkgUnit{dir: dirOf(p.PkgPath), path: p.PkgPath, info: p.TypesInfo, fset: p.Fset}
			for _, f := range p.Syntax {
				name := p.Fset.Position(f.Pos()).Filename
				if seen[name] {
					continue
				}
				seen[name] = true
				u.files = append(u.files, f)
			}
			if len(u.files) > 0 {
				units = append(units, u)
			}
		}
	}
	return units
}

var (
	baseOnce   sync.Once
	baseLoaded [][]*packages.Package
)

// basePackages is the checked-in tree type-checked for every GOOS, once per
// test binary.
func basePackages(t *testing.T, root string) [][]*packages.Package {
	t.Helper()
	baseOnce.Do(func() { baseLoaded = loadPackages(t, root, allGOOS, nil, modulePatterns) })
	require.NotNil(t, baseLoaded)
	return baseLoaded
}

// firstGOOS returns the first of allGOOS whose build includes file, or "" when
// none does.
func firstGOOS(file string) string {
	for _, g := range allGOOS {
		ctx := build.Default
		ctx.GOOS, ctx.CgoEnabled = g, false
		if ok, err := ctx.MatchFile(filepath.Dir(file), filepath.Base(file)); err == nil && ok {
			return g
		}
	}
	return ""
}

// allGOOS are the platforms whose files the scan reads.
var allGOOS = []string{"linux", "darwin", "windows"}

// loadSources reads every non-test Go source of cmd, internal and plugin under
// root, keyed by slash-separated path relative to root.
func loadSources(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, top := range []string{"cmd", "internal", "plugin"} {
		err := filepath.WalkDir(filepath.Join(root, top), func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return nil
			}
			b, rerr := os.ReadFile(p)
			if rerr != nil {
				return rerr
			}
			rel, rerr := filepath.Rel(root, p)
			if rerr != nil {
				return rerr
			}
			out[filepath.ToSlash(rel)] = string(b)
			return nil
		})
		require.NoError(t, err)
	}
	return out
}

// removeCalls edits sources so that function target no longer calls callee, and
// still type-checks: each call is replaced by a function literal that takes the
// call's arguments, ignores them and returns zero values of the call's result
// types. It returns the number of calls replaced. funcs is the scan of the
// unmodified tree.
func removeCalls(t *testing.T, funcs map[string]*funcInfo, sources map[string]string, root, target, callee string) int {
	t.Helper()
	fi := funcs[target]
	require.NotNil(t, fi, target)
	// An edit replaces start:end with head, the arguments (each a range of the
	// original, which may hold edits of its own) and tail.
	type edit struct {
		file       string
		start, end int
		head, tail string
		args       [][2]int
	}
	var edits []edit
	for _, cs := range fi.calls {
		if !slices.Contains(cs.keys, callee) {
			continue
		}
		fset, info := cs.part.unit.fset, cs.part.unit.info
		pos, end := fset.Position(cs.call.Pos()), fset.Position(cs.call.End())
		rel, err := filepath.Rel(root, pos.Filename)
		require.NoError(t, err)
		unitPath := cs.part.unit.path
		qualify := func(p *types.Package) string {
			if p.Path() == unitPath {
				return ""
			}
			return p.Name()
		}
		var results []string
		switch rt := info.TypeOf(cs.call).(type) {
		case *types.Tuple:
			for i := 0; i < rt.Len(); i++ {
				results = append(results, types.TypeString(rt.At(i).Type(), qualify))
			}
		case nil:
		default:
			if b, ok := rt.(*types.Basic); !ok || b.Kind() != types.Invalid {
				results = append(results, types.TypeString(rt, qualify))
			}
		}
		var zero, sig string
		for i, r := range results {
			zero += fmt.Sprintf("var z%d %s; ", i, r)
		}
		var names []string
		for i := range results {
			names = append(names, fmt.Sprintf("z%d", i))
		}
		if len(results) > 0 {
			sig = " (" + strings.Join(results, ", ") + ")"
			zero += "return " + strings.Join(names, ", ")
		}
		callArgs := cs.call.Args
		if cs.call.Ellipsis.IsValid() {
			callArgs = callArgs[:len(callArgs)-1] // the spread slice is dropped
		}
		e := edit{file: filepath.ToSlash(rel), start: pos.Offset, end: end.Offset,
			head: "func(_ ...any)" + sig + " { " + zero + " }(", tail: ")"}
		for _, a := range callArgs {
			e.args = append(e.args, [2]int{fset.Position(a.Pos()).Offset, fset.Position(a.End()).Offset})
		}
		edits = append(edits, e)
	}
	orig := map[string]string{}
	for _, e := range edits {
		orig[e.file] = sources[e.file]
	}
	// render returns orig[file][lo:hi] with every outermost edit inside it applied.
	var render func(file string, lo, hi int) string
	render = func(file string, lo, hi int) string {
		var in []edit
		for _, e := range edits {
			if e.file == file && e.start >= lo && e.end <= hi {
				in = append(in, e)
			}
		}
		sort.Slice(in, func(i, j int) bool { return in[i].start < in[j].start })
		var b strings.Builder
		at := lo
		for _, e := range in {
			if e.start < at {
				continue // inside an edit already rendered
			}
			b.WriteString(orig[file][at:e.start])
			b.WriteString(e.head)
			for i, a := range e.args {
				if i > 0 {
					b.WriteString(", ")
				}
				b.WriteString(render(file, a[0], a[1]))
			}
			b.WriteString(e.tail)
			at = e.end
		}
		b.WriteString(orig[file][at:hi])
		return b.String()
	}
	for file, src := range orig {
		sources[file] = render(file, 0, len(src))
	}
	return len(edits)
}

// scanSources scans the repository with the files of sources in place of the
// checked-in ones: a path whose content differs, or that is new, is overlaid
// on the real tree, so a mutant is type-checked against the real packages.
func scanSources(t *testing.T, sources map[string]string) map[string]*funcInfo {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	require.NoError(t, err)
	disk := loadSources(t, root)
	overlay := map[string][]byte{}
	for p, s := range sources {
		if disk[p] != s {
			overlay[filepath.Join(root, filepath.FromSlash(p))] = []byte(s)
		}
	}
	// checkWriters rewrites the call records of the map it is given, so every
	// scan builds its own, even from the shared baseline type-check.
	if len(overlay) == 0 {
		return scanAllUnits(unitsOf(t, allGOOS, basePackages(t, root)))
	}
	// A file is analysed under the first GOOS that includes it, so only that
	// GOOS is type-checked again with the mutant; the others keep the baseline
	// load, whose files the mutant does not touch. Within that GOOS only the
	// packages holding a mutated file are type-checked again, against their
	// imports' export data; every other package keeps its baseline load. The
	// scan joins packages by name (funcKey), not by types.Object, so packages
	// from the two loads combine.
	redo := map[string]bool{}
	dirs := map[string]bool{}
	for f := range overlay {
		g := firstGOOS(f)
		if g == "" {
			g = allGOOS[0] // excluded everywhere: the load reports it
		}
		redo[g] = true
		rel, err := filepath.Rel(root, filepath.Dir(f))
		require.NoError(t, err)
		dirs["./"+filepath.ToSlash(rel)] = true
	}
	base := basePackages(t, root)
	var goos []string
	for _, g := range allGOOS {
		if redo[g] {
			goos = append(goos, g)
		}
	}
	fresh := loadPackages(t, root, goos, overlay, slices.Sorted(maps.Keys(dirs)))
	loaded := make([][]*packages.Package, len(allGOOS))
	for i, g := range allGOOS {
		loaded[i] = base[i]
		j := slices.Index(goos, g)
		if j < 0 {
			continue
		}
		replaced := map[string]*packages.Package{}
		for _, p := range fresh[j] {
			replaced[p.PkgPath] = p
		}
		var merged []*packages.Package
		for _, p := range base[i] {
			if r, ok := replaced[p.PkgPath]; ok {
				merged = append(merged, r)
				delete(replaced, p.PkgPath)
				continue
			}
			merged = append(merged, p)
		}
		for _, p := range fresh[j] {
			if _, ok := replaced[p.PkgPath]; ok {
				merged = append(merged, p) // a package the mutant adds
			}
		}
		loaded[i] = merged
	}
	return scanAllUnits(unitsOf(t, allGOOS, loaded))
}

// ---- scanning --------------------------------------------------------------

// A funcPart is one body of a function: a declaration's body, or a
// package-level var's initializer. Platform-split files give one function
// several parts.
type funcPart struct {
	unit    *pkgUnit
	node    ast.Node
	built   bool
	assigns map[*types.Var][]*assignRec
	loops   []ast.Node
}

type assignRec struct {
	rhs     ast.Expr
	idx     int       // result position when rhs is a call that returns several values
	end     token.Pos // the assignment takes effect here
	scope   ast.Node  // innermost block that holds the statement
	accArgs []ast.Expr
	acc     bool // adds to the variable; does not replace what it held
}

type callSite struct {
	part  *funcPart
	call  *ast.CallExpr
	name  string   // bare name of the callee as written
	keys  []string // funcKey of every function the call may reach
	write bool     // writes the bytes of data
	data  []ast.Expr
}

// A payloadSite is where a payload struct gets its contents: a composite
// literal, or the right side of a store to one of its content fields.
type payloadSite struct {
	part *funcPart
	lit  *ast.CompositeLit
	rhs  ast.Expr
}

type funcInfo struct {
	key        string
	fn         *types.Func // nil for a package-level var holding a function
	sig        *types.Signature
	parts      []*funcPart
	prims      bool            // refers to an os write primitive, called or held
	opens      bool            // opens a file
	refKeys    map[string]bool // functions it refers to without calling them
	callees    map[string]bool // bare names of every function it calls
	calleeKeys map[string]bool // funcKey of every function it may call
	calls      []callSite
	payloads   []payloadSite
	takesData  bool // a parameter holds a payload: []byte, a payload struct or a data-named string
}

// writePrims are the functions and methods that create or change a file.
// Referring to one counts, called or held as a value.
var writePrims = map[string]bool{
	"os.WriteFile": true, "os.OpenFile": true, "os.Create": true, "os.CreateTemp": true,
	"os.Rename": true, "os.Symlink": true, "os.Link": true, "os.Truncate": true, "os.CopyFS": true,
	"io/ioutil.WriteFile": true, "io/ioutil.TempFile": true,
	"os.Root.Create": true, "os.Root.OpenFile": true, "os.Root.WriteFile": true,
	"os.Root.Rename": true, "os.Root.Symlink": true, "os.Root.Link": true,
	"os.File.Write": true, "os.File.WriteString": true, "os.File.WriteAt": true,
	"os.File.ReadFrom": true, "os.File.Truncate": true,
}

// opensFile are the prims that return a file the caller then writes.
var opensFile = map[string]bool{
	"os.OpenFile": true, "os.Create": true, "os.CreateTemp": true, "io/ioutil.TempFile": true,
	"os.Root.Create": true, "os.Root.OpenFile": true,
}

// payloadStructs are the struct types that carry file contents to a writer in
// another function, and the fields that hold the bytes.
var payloadStructs = map[string][]string{"internal/mission.TrackedFile": {"Data"}}

// payloadNames are the parameter names of type string that hold file contents.
var payloadNames = map[string]bool{"data": true, "content": true, "body": true, "payload": true, "text": true, "line": true, "lines": true}

// scanFuncs type-checks sources and returns every function.
func scanFuncs(t *testing.T, sources map[string]string) map[string]*funcInfo {
	t.Helper()
	return scanAllUnits(loadSynthetic(t, sources))
}

// scanAllUnits returns every function of units, keyed "<dir>.<Func>" or
// "<dir>.<Type>.<Method>".
func scanAllUnits(units []*pkgUnit) map[string]*funcInfo {
	out := map[string]*funcInfo{}
	a := &analysis{varInit: map[string]varInit{}, funcs: out}
	for _, u := range units {
		for _, f := range u.files {
			for _, d := range f.Decls {
				gd, ok := d.(*ast.GenDecl)
				if !ok || gd.Tok != token.VAR {
					continue
				}
				for _, spec := range gd.Specs {
					vs := spec.(*ast.ValueSpec)
					if len(vs.Values) != len(vs.Names) {
						continue
					}
					for i, name := range vs.Names {
						if v, ok := u.info.Defs[name].(*types.Var); ok {
							a.varInit[v.Pkg().Path()+"."+v.Name()] = varInit{u, vs.Values[i]}
						}
					}
				}
			}
		}
	}
	for _, u := range units {
		for _, f := range u.files {
			for _, d := range f.Decls {
				switch d := d.(type) {
				case *ast.FuncDecl:
					if d.Body == nil {
						continue
					}
					fn, ok := u.info.Defs[d.Name].(*types.Func)
					if !ok {
						continue
					}
					fi := a.info(out, funcKey(fn))
					p := &funcPart{unit: u, node: d.Body}
					fi.parts = append(fi.parts, p)
					fi.fn = fn
					fi.sig, _ = fn.Type().(*types.Signature)
					fi.takesData = fi.takesData || takesPayload(fn)
					a.scanPart(fi, p)
				case *ast.GenDecl:
					if d.Tok != token.VAR {
						continue
					}
					for _, spec := range d.Specs {
						vs := spec.(*ast.ValueSpec)
						// "var a, b = f, g" declares two functions: each name has its
						// own initializer. One multi-value initializer is shared.
						for i, name := range vs.Names {
							if len(vs.Values) == 0 {
								continue
							}
							fi := a.info(out, u.dir+"."+name.Name)
							var nodes []ast.Node
							if len(vs.Values) == len(vs.Names) {
								nodes = []ast.Node{vs.Values[i]}
							} else {
								for _, v := range vs.Values {
									nodes = append(nodes, v)
								}
							}
							for _, n := range nodes {
								p := &funcPart{unit: u, node: n}
								if lit, ok := n.(*ast.FuncLit); ok {
									fi.sig, _ = u.info.TypeOf(lit).(*types.Signature)
								}
								fi.parts = append(fi.parts, p)
								a.scanPart(fi, p)
							}
						}
					}
				}
			}
		}
	}
	return out
}

// takesPayload reports whether a parameter of fn holds file contents.
func takesPayload(fn *types.Func) bool {
	sig, ok := fn.Type().(*types.Signature)
	if !ok {
		return false
	}
	for i := 0; i < sig.Params().Len(); i++ {
		if isPayloadParam(sig.Params().At(i)) {
			return true
		}
	}
	return false
}

// isPayloadParam reports whether v holds file contents: a []byte, a payload
// struct or a slice of them, or a data-named string.
func isPayloadParam(v *types.Var) bool {
	t := v.Type()
	if s, ok := t.(*types.Slice); ok {
		if b, ok := s.Elem().Underlying().(*types.Basic); ok && b.Kind() == types.Byte {
			return true
		}
		t = s.Elem()
	}
	if _, ok := payloadStructs[typeKey(t)]; ok {
		return true
	}
	b, ok := t.Underlying().(*types.Basic)
	return ok && b.Kind() == types.String && payloadNames[strings.ToLower(v.Name())]
}

type varInit struct {
	unit *pkgUnit
	expr ast.Expr
}

// analysis holds what a scan shares across functions.
type analysis struct {
	varInit map[string]varInit
	sinks   map[string]writerEntry
	choke   map[string]bool
	// funcs is every scanned function, for following a helper's return values.
	funcs      map[string]*funcInfo
	helperBusy map[string]bool
	helperMemo map[string]flow
	cycle      bool // a helper return read itself while being followed
}

func (a *analysis) info(out map[string]*funcInfo, key string) *funcInfo {
	fi := out[key]
	if fi == nil {
		fi = &funcInfo{key: key, callees: map[string]bool{}, calleeKeys: map[string]bool{}, refKeys: map[string]bool{}}
		out[key] = fi
	}
	return fi
}

func bareCallName(call *ast.CallExpr) string {
	switch f := ast.Unparen(call.Fun).(type) {
	case *ast.Ident:
		return f.Name
	case *ast.SelectorExpr:
		return f.Sel.Name
	case *ast.IndexExpr:
		if id, ok := ast.Unparen(f.X).(*ast.Ident); ok {
			return id.Name
		}
		if s, ok := ast.Unparen(f.X).(*ast.SelectorExpr); ok {
			return s.Sel.Name
		}
	}
	return ""
}

// scanPart records the writes, calls and payload constructions of one body.
func (a *analysis) scanPart(fi *funcInfo, p *funcPart) {
	info := p.unit.info
	c := &flowCtx{a: a, p: p, busy: map[*types.Var]bool{}}
	called := map[*ast.Ident]bool{}
	ast.Inspect(p.node, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.Ident:
			if fn, ok := info.Uses[n].(*types.Func); ok {
				k := funcKey(fn)
				// A called *os.File method is a write only when its receiver is
				// a file and not the terminal; the call site decides.
				if writePrims[k] && !(strings.HasPrefix(k, "os.File.") && called[n]) {
					fi.prims = true
					fi.opens = fi.opens || opensFile[k]
				}
				if !called[n] {
					fi.refKeys[k] = true
				}
			}
		case *ast.CompositeLit:
			if _, ok := payloadStructs[typeKey(info.TypeOf(n))]; ok {
				fi.payloads = append(fi.payloads, payloadSite{part: p, lit: n})
			}
		case *ast.AssignStmt:
			// A store to a payload field builds the payload as a literal does.
			for i, l := range n.Lhs {
				sel, ok := ast.Unparen(l).(*ast.SelectorExpr)
				if !ok {
					continue
				}
				for _, f := range payloadStructs[typeKey(info.TypeOf(sel.X))] {
					if f == sel.Sel.Name {
						rhs := n.Rhs[0]
						if len(n.Rhs) == len(n.Lhs) {
							rhs = n.Rhs[i]
						}
						fi.payloads = append(fi.payloads, payloadSite{part: p, rhs: rhs})
					}
				}
			}
		case *ast.CallExpr:
			switch f := ast.Unparen(n.Fun).(type) {
			case *ast.Ident:
				called[f] = true
			case *ast.SelectorExpr:
				called[f.Sel] = true
			}
			cs := callSite{part: p, call: n, name: bareCallName(n)}
			if tv, ok := info.Types[ast.Unparen(n.Fun)]; ok && tv.IsType() {
				return true // a conversion
			}
			tgs := c.targets(n)
			for _, tg := range tgs {
				if tg.fn != nil {
					k := funcKey(tg.fn)
					cs.keys = append(cs.keys, k)
					fi.calleeKeys[k] = true
					if writePrims[k] && !strings.HasPrefix(k, "os.File.") {
						fi.prims = true
						fi.opens = fi.opens || opensFile[k]
					}
				}
			}
			// A call whose callee the scan cannot resolve (a function-valued
			// parameter or field) is known by the name it is written with. A call
			// of a declared function is known by its funcKey, never by its name, and
			// a call of a local closure by neither: naming a function or a closure
			// after a redactor does not call the redactor.
			if cs.name != "" {
				v, isVar := typeutil.Callee(info, n).(*types.Var)
				switch {
				case isVar && varKey(v) != "":
					// A package-level function variable is known by its own key.
					fi.calleeKeys[dirOf(v.Pkg().Path())+"."+v.Name()] = true
				case len(tgs) == 0:
					fi.callees[cs.name] = true
				}
			}
			cs.data, cs.write = c.writeData(n)
			fi.calls = append(fi.calls, cs)
		}
		return true
	})
}

// calls reports whether fi calls what a registry entry names: a funcKey
// ("internal/redact.Prose", "os.File.Write") is a declared function; a name
// with no dot is a call through a function value the scan cannot resolve.
func calls(fi *funcInfo, name string) bool {
	if strings.Contains(name, ".") {
		return fi.calleeKeys[name]
	}
	return fi.callees[name]
}

// ---- targets ---------------------------------------------------------------

// A target is one function a call may reach: a declared function or method, or
// a function literal. shift is 1 for a method expression, whose first argument
// is the receiver.
type target struct {
	fn    *types.Func
	lit   *ast.FuncLit
	shift int
}

type flowCtx struct {
	a    *analysis
	p    *funcPart
	busy map[*types.Var]bool
	// params are the parameters and receiver of the helper being followed.
	params map[*types.Var]bool

	recBusy map[*assignRec]bool
	lits    map[*ast.FuncLit]bool
}

// targets returns the functions call may reach: its callee, or, for a call of a
// variable that holds a function, every function assigned to the variable.
func (c *flowCtx) targets(call *ast.CallExpr) []target {
	info := c.p.unit.info
	fun := ast.Unparen(call.Fun)
	if lit, ok := fun.(*ast.FuncLit); ok {
		return []target{{lit: lit}}
	}
	switch o := typeutil.Callee(info, call).(type) {
	case *types.Func:
		shift := 0
		if sel, ok := fun.(*ast.SelectorExpr); ok {
			if s := info.Selections[sel]; s != nil && s.Kind() == types.MethodExpr {
				shift = 1
			}
		}
		return []target{{fn: o, shift: shift}}
	case *types.Var:
		return c.varTargets(o, call.Pos(), 0)
	}
	return nil
}

func (c *flowCtx) varTargets(v *types.Var, pos token.Pos, depth int) []target {
	if depth > 4 {
		return nil
	}
	if k := varKey(v); k != "" {
		init, ok := c.a.varInit[k]
		if !ok {
			return nil
		}
		ic := &flowCtx{a: c.a, p: &funcPart{unit: init.unit, node: init.expr}, busy: map[*types.Var]bool{}}
		return ic.refTargets(init.expr, depth+1)
	}
	var out []target
	for _, r := range c.p.recs()[v] {
		if r.rhs != nil && !r.acc {
			out = append(out, c.refTargets(r.rhs, depth+1)...)
		}
	}
	return out
}

// refTargets returns the functions e evaluates to, when e names one.
func (c *flowCtx) refTargets(e ast.Expr, depth int) []target {
	info := c.p.unit.info
	switch x := ast.Unparen(e).(type) {
	case *ast.FuncLit:
		return []target{{lit: x}}
	case *ast.Ident:
		switch o := info.Uses[x].(type) {
		case *types.Func:
			return []target{{fn: o}}
		case *types.Var:
			return c.varTargets(o, x.Pos(), depth)
		}
	case *ast.SelectorExpr:
		if s := info.Selections[x]; s != nil {
			if fn, ok := s.Obj().(*types.Func); ok {
				shift := 0
				if s.Kind() == types.MethodExpr {
					shift = 1
				}
				return []target{{fn: fn, shift: shift}}
			}
			return nil
		}
		switch o := info.Uses[x.Sel].(type) {
		case *types.Func:
			return []target{{fn: o}}
		case *types.Var:
			return c.varTargets(o, x.Pos(), depth)
		}
	}
	return nil
}

// ---- writes ----------------------------------------------------------------

// writeData reports whether call writes bytes to a file or to a registered sink,
// and the expressions whose bytes it writes.
func (c *flowCtx) writeData(call *ast.CallExpr) ([]ast.Expr, bool) {
	var data []ast.Expr
	write := false
	for _, tg := range c.targets(call) {
		if tg.fn == nil {
			continue
		}
		args := call.Args
		var recv ast.Expr
		if tg.shift == 1 && len(args) > 0 {
			recv, args = args[0], args[1:]
		} else if sel, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr); ok {
			if s := c.p.unit.info.Selections[sel]; s != nil && s.Kind() != types.MethodExpr {
				recv = sel.X
			}
		}
		k := funcKey(tg.fn)
		pick := func(i int) {
			write = true
			if i < len(args) {
				data = append(data, args[i])
			}
		}
		switch k {
		case "os.WriteFile", "io/ioutil.WriteFile", "os.Root.WriteFile":
			pick(1)
		case "os.File.Write", "os.File.WriteString", "os.File.WriteAt", "os.File.ReadFrom",
			"bufio.Writer.Write", "bufio.Writer.WriteString", "bufio.Writer.WriteByte",
			"bufio.Writer.WriteRune", "bufio.Writer.ReadFrom":
			if recv == nil || c.isFileWriter(recv, 0) {
				pick(0)
			}
		case "io.Writer.Write", "io.StringWriter.WriteString", "io.ReaderFrom.ReadFrom":
			if recv != nil && c.isFileWriter(recv, 0) {
				pick(0)
			}
		case "io.Copy", "io.CopyN", "io.CopyBuffer", "io.WriteString":
			if len(args) > 0 && c.isFileWriter(args[0], 0) {
				pick(1)
			}
		case "fmt.Fprint", "fmt.Fprintf", "fmt.Fprintln":
			if len(args) > 0 && c.isFileWriter(args[0], 0) {
				write = true
				data = append(data, args[1:]...)
			}
		case "encoding/json.Encoder.Encode", "gopkg.in/yaml.v3.Encoder.Encode", "encoding/xml.Encoder.Encode",
			"encoding/xml.Encoder.EncodeElement", "encoding/gob.Encoder.Encode",
			"compress/gzip.Writer.Write", "compress/zlib.Writer.Write", "compress/flate.Writer.Write",
			"archive/tar.Writer.Write", "encoding/csv.Writer.Write", "encoding/csv.Writer.WriteAll",
			"log.Logger.Print", "log.Logger.Printf", "log.Logger.Println":
			// A writer that wraps a file writes what it is handed into the file.
			if recv != nil && c.isFileWriter(recv, 0) {
				write = true
				data = append(data, args...)
			}
		default:
			if tg.fn.Name() == "WriteTo" && len(args) == 1 && c.isFileWriter(args[0], 0) {
				write = true
				if recv != nil {
					data = append(data, recv)
				}
			}
			if e, ok := c.a.sinks[k]; ok && (e.class == classSink || e.hasDataArg) {
				write = true
				if sig, ok := tg.fn.Type().(*types.Signature); ok && sig.Variadic() && e.dataArg >= sig.Params().Len()-1 {
					if e.dataArg < len(args) {
						data = append(data, args[e.dataArg:]...)
					}
				} else if e.dataArg < len(args) {
					data = append(data, args[e.dataArg])
				} else {
					data = append(data, call) // a missing data argument is never redacted
				}
			} else if d, ok := c.fileArgWrite(tg, args, recv); ok {
				write = true
				data = append(data, d...)
			}
		}
	}
	return data, write
}

// isStdStream reports whether e is os.Stdout, os.Stderr or os.Stdin.
func isStdStream(info *types.Info, e ast.Expr) bool {
	var id *ast.Ident
	switch x := e.(type) {
	case *ast.SelectorExpr:
		id = x.Sel
	case *ast.Ident:
		id = x
	default:
		return false
	}
	v, ok := info.Uses[id].(*types.Var)
	return ok && v.Pkg() != nil && v.Pkg().Path() == "os" && (v.Name() == "Stdout" || v.Name() == "Stderr" || v.Name() == "Stdin")
}

// embedsFile reports whether t is a struct that embeds a file or a buffered
// writer, so that Write is promoted from it.
func embedsFile(t types.Type, depth int) bool {
	if depth > 3 || t == nil {
		return false
	}
	if p, ok := t.(*types.Pointer); ok {
		t = p.Elem()
	}
	st, ok := t.Underlying().(*types.Struct)
	if !ok {
		return false
	}
	for i := 0; i < st.NumFields(); i++ {
		f := st.Field(i)
		if !f.Anonymous() {
			continue
		}
		if k := typeKey(f.Type()); k == "os.File" || k == "bufio.Writer" || embedsFile(f.Type(), depth+1) {
			return true
		}
	}
	return false
}

// isFileWriter reports whether e is a file, or a writer that goes to one: an
// *os.File, a *bufio.Writer, or an io.Writer variable that is assigned one.
func (c *flowCtx) isFileWriter(e ast.Expr, depth int) bool {
	if depth > 4 {
		return false
	}
	info := c.p.unit.info
	e = ast.Unparen(e)
	if isStdStream(info, e) {
		return false // the terminal, not a file
	}
	tk := typeKey(info.TypeOf(e))
	if tk == "os.File" || embedsFile(info.TypeOf(e), 0) {
		return true
	}
	if tk == "bufio.ReadWriter" {
		tk = "bufio.Writer" // it embeds one
	}
	// io.Writer(f) is f.
	if call, ok := e.(*ast.CallExpr); ok && len(call.Args) == 1 {
		if tv, ok := info.Types[ast.Unparen(call.Fun)]; ok && tv.IsType() {
			return c.isFileWriter(call.Args[0], depth+1)
		}
	}
	if id, ok := e.(*ast.Ident); ok {
		if v, ok := info.Uses[id].(*types.Var); ok && varKey(v) == "" {
			recs := c.p.recs()[v]
			for _, r := range recs {
				if r.rhs != nil && !r.acc && c.isFileWriter(r.rhs, depth+1) {
					return true
				}
			}
			// A *bufio.Writer with no visible origin (a parameter) may wrap a
			// file; the scan counts it as one.
			if wrapperTypes[tk] && len(recs) == 0 {
				return true
			}
		}
	}
	if _, ok := e.(*ast.SelectorExpr); ok && wrapperTypes[tk] {
		return true // a field of unknown origin
	}
	if u, ok := e.(*ast.UnaryExpr); ok {
		return c.isFileWriter(u.X, depth+1)
	}
	if call, ok := e.(*ast.CallExpr); ok {
		for _, tg := range c.targets(call) {
			if tg.fn == nil {
				continue
			}
			if wrapperCtors[funcKey(tg.fn)] {
				for _, a := range call.Args {
					if c.isFileWriter(a, depth+1) {
						return true
					}
				}
			}
		}
	}
	return false
}

// ---- data flow --------------------------------------------------------------

// flow says where the bytes of an expression come from.
type flow int

const (
	flowNeutral  flow = iota // a literal: it adds no caller data
	flowRedacted             // produced by a choke point
	flowRaw                  // anything else: a parameter, a field, an unredacted call
)

// join is the flow of an expression made of two parts: raw if either part is
// raw, else redacted if either is, else neutral.
func join(a, b flow) flow {
	if a == flowRaw || b == flowRaw {
		return flowRaw
	}
	if a == flowRedacted || b == flowRedacted {
		return flowRedacted
	}
	return flowNeutral
}

func (c *flowCtx) flows(es []ast.Expr) flow {
	f := flowNeutral
	for _, e := range es {
		f = join(f, c.flow(e))
	}
	return f
}

func (c *flowCtx) flow(e ast.Expr) flow { return c.flowAt(e, 0) }

// flowAt is the flow of e. idx picks the result of a call that returns several.
func (c *flowCtx) flowAt(e ast.Expr, idx int) flow {
	info := c.p.unit.info
	if tv, ok := info.Types[e]; ok && tv.Value != nil {
		return flowNeutral
	}
	switch x := e.(type) {
	case *ast.BasicLit:
		return flowNeutral
	case *ast.Ident:
		switch o := info.Uses[x].(type) {
		case *types.Var:
			if varKey(o) != "" {
				return flowRaw
			}
			return c.varFlow(o, x.Pos())
		case *types.Nil, *types.Const, *types.TypeName, *types.Func, *types.PkgName, *types.Builtin:
			return flowNeutral
		}
		return flowRaw
	case *ast.ParenExpr:
		return c.flowAt(x.X, idx)
	case *ast.StarExpr:
		return c.flow(x.X)
	case *ast.UnaryExpr:
		return c.flow(x.X)
	case *ast.BinaryExpr:
		return join(c.flow(x.X), c.flow(x.Y))
	case *ast.IndexExpr:
		return c.flow(x.X)
	case *ast.SliceExpr:
		return c.flow(x.X)
	case *ast.TypeAssertExpr:
		return c.flow(x.X)
	case *ast.KeyValueExpr:
		return c.flow(x.Value)
	case *ast.FuncLit:
		return flowNeutral
	case *ast.CompositeLit:
		return c.compositeFlow(x)
	case *ast.SelectorExpr:
		if s := info.Selections[x]; s != nil {
			if s.Kind() == types.FieldVal {
				if fields, ok := payloadStructs[typeKey(info.TypeOf(x.X))]; ok {
					for _, f := range fields {
						if f == x.Sel.Name {
							return c.flow(x.X)
						}
					}
					return flowNeutral // another field of a payload struct holds no contents
				}
			}
			// A field of a value a redaction choke point returned (the Raw of a
			// line of RedactLegacyLines's result) is part of what it redacted.
			if s.Kind() == types.FieldVal && c.flow(x.X) == flowRedacted {
				return flowRedacted
			}
			return flowRaw
		}
		if _, ok := info.Uses[x.Sel].(*types.Var); ok {
			return flowRaw
		}
		return flowNeutral
	case *ast.CallExpr:
		return c.callFlow(x, idx)
	}
	return flowRaw
}

func (c *flowCtx) compositeFlow(x *ast.CompositeLit) flow {
	fields, isPayload := payloadStructs[typeKey(c.p.unit.info.TypeOf(x))]
	f := flowNeutral
	for i, el := range x.Elts {
		if !isPayload {
			f = join(f, c.flow(el))
			continue
		}
		name := ""
		if kv, ok := el.(*ast.KeyValueExpr); ok {
			if id, ok := kv.Key.(*ast.Ident); ok {
				name = id.Name
			}
		} else if st, ok := c.p.unit.info.TypeOf(x).Underlying().(*types.Struct); ok && i < st.NumFields() {
			name = st.Field(i).Name()
		}
		for _, pf := range fields {
			if pf == name {
				f = join(f, c.flow(el))
			}
		}
	}
	return f
}

// callFlow is the flow of a call's result.
func (c *flowCtx) callFlow(call *ast.CallExpr, idx int) flow {
	info := c.p.unit.info
	fun := ast.Unparen(call.Fun)
	if tv, ok := info.Types[fun]; ok && tv.IsType() {
		if len(call.Args) == 1 {
			return c.flow(call.Args[0])
		}
		return flowNeutral
	}
	if b, ok := typeutil.Callee(info, call).(*types.Builtin); ok {
		switch b.Name() {
		case "len", "cap", "new", "make", "copy", "delete", "close", "panic", "print", "println", "clear", "recover", "real", "imag", "complex":
			return flowNeutral
		}
		return c.flows(call.Args)
	}
	ts := c.targets(call)
	if len(ts) > 0 {
		allChoke := true
		for _, tg := range ts {
			if tg.fn == nil || !c.a.choke[funcKey(tg.fn)] {
				allChoke = false
			}
		}
		if allChoke {
			return flowRedacted
		}
	}
	// A call into code outside this module is a source of bytes the scan
	// cannot see into: os.Getenv, os.ReadFile and os.UserHomeDir return text no
	// choke point made. Only the pure functions of pureExternal pass their
	// arguments through.
	for _, tg := range ts {
		if tg.fn != nil && !pureCall(tg.fn) {
			return flowRaw
		}
	}
	if len(ts) == 1 && ts[0].fn != nil {
		if i, ok := guardPassThrough[funcKey(ts[0].fn)]; ok && i < len(call.Args) {
			return c.flow(call.Args[i])
		}
	}
	f := flowNeutral
	litOnly := len(ts) > 0
	for _, tg := range ts {
		if tg.lit != nil {
			f = join(f, c.litFlow(tg.lit, idx))
		} else {
			litOnly = false
			// A helper of this module is followed into its return statements: one
			// that reads raw data hands it on, whatever arguments it was given.
			if tg.fn != nil {
				if hf, ok := c.helperFlow(tg.fn, idx); ok {
					f = join(f, hf)
				}
			}
		}
	}
	if litOnly {
		return f
	}
	f = join(f, c.flows(call.Args))
	if sel, ok := fun.(*ast.SelectorExpr); ok {
		if s := info.Selections[sel]; s != nil && s.Kind() != types.MethodExpr {
			f = join(f, c.flow(sel.X))
		}
	}
	return f
}

// pureExternal are the packages outside this module whose functions compute
// from their arguments and receiver alone: the result is as redacted as what
// went in. Anything else outside the module reads the world (os, net, time) and
// is raw.
var pureExternal = map[string]bool{
	"strings": true, "bytes": true, "strconv": true, "fmt": true,
	"path": true, "path/filepath": true,
	"unicode": true, "unicode/utf8": true,
	"encoding/json": true, "encoding/hex": true, "encoding/base64": true,
	"gopkg.in/yaml.v3": true,
	"sort":             true, "slices": true, "maps": true, "errors": true, "regexp": true,
}

// impureExternal are functions of a pure package that read the file system.
var impureExternal = map[string]bool{
	"path/filepath.Abs": true, "path/filepath.EvalSymlinks": true, "path/filepath.Glob": true,
	"path/filepath.Walk": true, "path/filepath.WalkDir": true,
}

// pureCall reports whether the result of calling fn is made only of its
// arguments and receiver. A function of this module is analysed by its body
// at the points that matter, so it counts as pure here.
func pureCall(fn *types.Func) bool {
	fn = fn.Origin()
	if fn.Pkg() == nil {
		return true // a method of the universe's error type
	}
	p := fn.Pkg().Path()
	if strings.HasPrefix(p, moduleDir) {
		return true
	}
	return pureExternal[p] && !impureExternal[funcKey(fn)]
}

// helperFlow is the flow of what fn, a function of this module, returns at
// position idx, judged by its own return statements. Its parameters and receiver
// count as neutral: the call adds the flow of its arguments and receiver itself.
// ok is false when the scan holds no body for fn (an interface method, a
// function outside the module), which leaves the call as it was.
func (c *flowCtx) helperFlow(fn *types.Func, idx int) (_ flow, ok bool) {
	fn = fn.Origin()
	if fn.Pkg() == nil || !strings.HasPrefix(fn.Pkg().Path(), moduleDir) {
		return flowNeutral, false
	}
	fi := c.a.funcs[funcKey(fn)]
	if fi == nil || len(fi.parts) == 0 {
		return flowNeutral, false
	}
	key := funcKey(fn) + "#" + strconv.Itoa(idx)
	if f, ok := c.a.helperMemo[key]; ok {
		return f, true
	}
	if c.a.helperBusy[key] {
		c.a.cycle = true
		return flowNeutral, true // a recursive return adds nothing new
	}
	if c.a.helperBusy == nil {
		c.a.helperBusy = map[string]bool{}
	}
	c.a.helperBusy[key] = true
	defer delete(c.a.helperBusy, key)
	outerCycle := c.a.cycle
	c.a.cycle = false
	sig, _ := fn.Type().(*types.Signature)
	if sig == nil {
		c.a.cycle = outerCycle
		return flowNeutral, false
	}
	params := map[*types.Var]bool{}
	if r := sig.Recv(); r != nil {
		params[r] = true
	}
	for i := 0; i < sig.Params().Len(); i++ {
		params[sig.Params().At(i)] = true
	}
	f := flowNeutral
	for _, part := range fi.parts {
		sub := &flowCtx{a: c.a, p: part, busy: map[*types.Var]bool{}, params: params}
		ast.Inspect(part.node, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.FuncLit:
				return false
			case *ast.ReturnStmt:
				switch {
				case len(n.Results) == 0:
					if sig.Results().Len() > 0 {
						f = join(f, flowRaw) // a bare return of named results
					}
				case len(n.Results) == 1:
					f = join(f, sub.flowAt(n.Results[0], idx))
				case idx < len(n.Results):
					f = join(f, sub.flow(n.Results[idx]))
				}
			}
			return true
		})
	}
	if !c.a.cycle {
		if c.a.helperMemo == nil {
			c.a.helperMemo = map[string]flow{}
		}
		c.a.helperMemo[key] = f
	}
	c.a.cycle = c.a.cycle || outerCycle
	return f, true
}

// litFlow is the flow of what a function literal returns at position idx. A
// call of a literal is as redacted as every value the literal returns.
func (c *flowCtx) litFlow(lit *ast.FuncLit, idx int) flow {
	if c.lits[lit] {
		return flowNeutral
	}
	if c.lits == nil {
		c.lits = map[*ast.FuncLit]bool{}
	}
	c.lits[lit] = true
	defer delete(c.lits, lit)
	f := flowNeutral
	ast.Inspect(lit.Body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.ReturnStmt:
			switch {
			case len(n.Results) == 0:
				if lit.Type.Results != nil {
					f = join(f, flowRaw) // a bare return of named results
				}
			case len(n.Results) == 1:
				f = join(f, c.flowAt(n.Results[0], idx))
			case idx < len(n.Results):
				f = join(f, c.flow(n.Results[idx]))
			}
		}
		return true
	})
	return f
}

// ---- variables ---------------------------------------------------------------

// recs returns the assignments to each local variable of the part.
func (p *funcPart) recs() map[*types.Var][]*assignRec {
	if p.built {
		return p.assigns
	}
	p.built = true
	p.assigns = map[*types.Var][]*assignRec{}
	info := p.unit.info
	lhsVar := func(e ast.Expr) (*types.Var, bool) {
		// The root variable of x, x[i], x.f, *x or (x), and whether the target
		// is the variable itself.
		self := true
		for {
			switch x := e.(type) {
			case *ast.ParenExpr:
				e = x.X
				continue
			case *ast.IndexExpr:
				e, self = x.X, false
				continue
			case *ast.SelectorExpr:
				if info.Selections[x] == nil {
					return nil, false
				}
				if _, isPayload := payloadStructs[typeKey(info.TypeOf(x.X))]; isPayload {
					hit := false
					for _, f := range payloadStructs[typeKey(info.TypeOf(x.X))] {
						hit = hit || f == x.Sel.Name
					}
					if !hit {
						return nil, false // a field that holds no contents
					}
				}
				e, self = x.X, false
				continue
			case *ast.StarExpr:
				e, self = x.X, false
				continue
			case *ast.Ident:
				if x.Name == "_" {
					return nil, false
				}
				if v, ok := info.Defs[x].(*types.Var); ok {
					return v, self
				}
				if v, ok := info.Uses[x].(*types.Var); ok && varKey(v) == "" {
					return v, self
				}
			}
			return nil, false
		}
	}
	var stack []ast.Node
	scopeOf := func() ast.Node {
		for i := len(stack) - 2; i >= 0; i-- {
			if _, ok := stack[i].(*ast.LabeledStmt); !ok {
				return stack[i]
			}
		}
		return p.node
	}
	add := func(v *types.Var, r *assignRec) { p.assigns[v] = append(p.assigns[v], r) }
	ast.Inspect(p.node, func(n ast.Node) bool {
		if n == nil {
			stack = stack[:len(stack)-1]
			return false
		}
		stack = append(stack, n)
		switch n := n.(type) {
		case *ast.ForStmt, *ast.RangeStmt:
			p.loops = append(p.loops, n)
			if rs, ok := n.(*ast.RangeStmt); ok {
				for _, k := range []ast.Expr{rs.Key, rs.Value} {
					if k == nil {
						continue
					}
					if v, self := lhsVar(k); v != nil {
						add(v, &assignRec{rhs: rs.X, end: rs.Body.Pos(), scope: rs.Body, acc: !self})
					}
				}
			}
		case *ast.AssignStmt:
			for i, l := range n.Lhs {
				v, self := lhsVar(l)
				if v == nil {
					continue
				}
				r := &assignRec{end: n.End(), scope: scopeOf()}
				switch {
				case n.Tok != token.ASSIGN && n.Tok != token.DEFINE: // x += e
					r.acc, r.accArgs = true, []ast.Expr{n.Rhs[min(i, len(n.Rhs)-1)]}
				case len(n.Rhs) == len(n.Lhs):
					r.rhs = n.Rhs[i]
				default:
					r.rhs, r.idx = n.Rhs[0], i
				}
				if r.rhs != nil && len(n.Rhs) == len(n.Lhs) {
					if call, ok := r.rhs.(*ast.CallExpr); ok && isAppendOf(info, call, v) {
						r.acc, r.accArgs, r.rhs = true, call.Args[1:], nil
					}
				}
				if !self && !r.acc {
					r.acc, r.accArgs = true, []ast.Expr{r.rhs}
					r.rhs = nil
				}
				add(v, r)
			}
		case *ast.ValueSpec:
			for i, name := range n.Names {
				v, ok := info.Defs[name].(*types.Var)
				if !ok {
					continue
				}
				r := &assignRec{end: n.End(), scope: scopeOf()}
				switch {
				case len(n.Values) == 0:
				case len(n.Values) == len(n.Names):
					r.rhs = n.Values[i]
				default:
					r.rhs, r.idx = n.Values[0], i
				}
				add(v, r)
			}
		case *ast.CallExpr:
			// copy(dst, src) stores src into the elements of dst.
			if b, ok := typeutil.Callee(info, n).(*types.Builtin); ok && b.Name() == "copy" && len(n.Args) == 2 {
				if v, _ := lhsVar(n.Args[0]); v != nil {
					add(v, &assignRec{end: n.End(), scope: scopeOf(), acc: true, accArgs: n.Args[1:]})
				}
			}
			// x.Method(args) on a local value (a buffer, a builder) puts args into x.
			if sel, ok := ast.Unparen(n.Fun).(*ast.SelectorExpr); ok && len(n.Args) > 0 {
				if s := info.Selections[sel]; s != nil && s.Kind() == types.MethodVal {
					if v, _ := lhsVar(sel.X); v != nil {
						add(v, &assignRec{end: n.End(), scope: scopeOf(), acc: true, accArgs: n.Args})
					}
				}
			}
		}
		return true
	})
	return p.assigns
}

// isAppendOf reports whether call is append(v, ...).
func isAppendOf(info *types.Info, call *ast.CallExpr, v *types.Var) bool {
	b, ok := typeutil.Callee(info, call).(*types.Builtin)
	if !ok || b.Name() != "append" || len(call.Args) == 0 {
		return false
	}
	id, ok := ast.Unparen(call.Args[0]).(*ast.Ident)
	if !ok {
		return false
	}
	return info.Uses[id] == v
}

func encloses(n ast.Node, pos token.Pos) bool { return n.Pos() <= pos && pos < n.End() }

// varFlow is the flow of local variable v read at pos. The last assignment that
// is in a block enclosing the read replaces what came before; assignments in
// blocks that do not enclose it, and those that follow it inside a loop, join.
// A variable with no assignment is a parameter, and is raw.
func (c *flowCtx) varFlow(v *types.Var, pos token.Pos) flow {
	recs := c.p.recs()[v]
	if len(recs) == 0 {
		if c.params[v] {
			return flowNeutral // a helper's own parameter: its caller supplies the flow
		}
		return flowRaw
	}
	var loop ast.Node
	for _, l := range c.p.loops {
		if encloses(l, pos) && (loop == nil || l.Pos() > loop.Pos()) {
			loop = l
		}
	}
	var killer *assignRec
	for _, r := range recs {
		if r.end <= pos && !r.acc && encloses(r.scope, pos) && (killer == nil || r.end > killer.end) {
			killer = r
		}
	}
	f, seen := flowNeutral, false
	for _, r := range recs {
		before := r.end <= pos
		back := loop != nil && !before && loop.Pos() <= r.end && r.end <= loop.End()
		if !before && !back {
			continue
		}
		if killer != nil && r != killer && before && r.end <= killer.end {
			continue
		}
		seen = true
		// A record already being evaluated is a cycle (a loop-carried
		// assignment reading itself); it adds nothing new.
		if c.recBusy[r] {
			continue
		}
		if c.recBusy == nil {
			c.recBusy = map[*assignRec]bool{}
		}
		c.recBusy[r] = true
		switch {
		case r.acc:
			f = join(f, c.flows(r.accArgs))
		case r.rhs == nil:
		default:
			f = join(f, c.flowAt(r.rhs, r.idx))
		}
		delete(c.recBusy, r)
	}
	if !seen {
		if c.params[v] {
			return flowNeutral // a parameter read before any assignment holds what the caller supplied
		}
		return flowRaw
	}
	return f
}

// ---- checking -----------------------------------------------------------------

func keyDir(key string) string {
	// "<dir>.<Func>" or "<dir>.<Type>.<Method>": dir ends before the first
	// '.' that follows the last '/'.
	slash := strings.LastIndex(key, "/")
	dot := strings.Index(key[slash+1:], ".")
	if dot < 0 {
		return key
	}
	return key[:slash+1+dot]
}

func callsChoke(fi *funcInfo, choke map[string]bool) bool {
	for k := range fi.calleeKeys {
		if choke[k] {
			return true
		}
	}
	return false
}

// checkWriters returns one message per violation of the coverage
// invariant over funcs.
func checkWriters(funcs map[string]*funcInfo, registry map[string]writerEntry, exemptPkgs map[string]string, choke map[string]bool) []string {
	var bad []string
	sinks := map[string]writerEntry{}
	for k, e := range registry {
		if e.class == classSink || e.hasDataArg {
			sinks[k] = e
		}
	}
	// The scan was built before the sinks were known to it; rescan its calls.
	for _, fi := range funcs {
		for i := range fi.calls {
			cs := &fi.calls[i]
			c := &flowCtx{a: &analysis{sinks: sinks, choke: choke, varInit: nil, funcs: funcs}, p: cs.part, busy: map[*types.Var]bool{}}
			cs.data, cs.write = c.writeData(cs.call)
		}
	}

	// A function is a writer when it refers to an os write primitive, calls a
	// registered sink, or writes to a file it holds.
	writers := map[string]bool{}
	for k, fi := range funcs {
		if _, ok := exemptPkgs[keyDir(k)]; ok {
			continue
		}
		if fi.prims {
			writers[k] = true
			continue
		}
		// A sink held as a value (passed to another function to call) writes
		// bytes the scan cannot follow.
		for r := range fi.refKeys {
			if _, ok := sinks[r]; ok {
				writers[k] = true
			}
		}
		for _, cs := range fi.calls {
			if cs.write {
				writers[k] = true
			}
		}
	}

	// One analysis for every check, so a helper's return flow is computed once.
	shared := &analysis{choke: choke, sinks: sinks, funcs: funcs}
	flowOf := func(cs callSite) *flowCtx {
		return &flowCtx{a: shared, p: cs.part, busy: map[*types.Var]bool{}}
	}

	// An unregistered writer, and a registered checkpoint that is not a
	// pass-through of a payload argument, must build the bytes it writes from
	// a choke point. A checkpoint registered with a data-argument index is
	// checked at its callers instead.
	for k := range writers {
		fi := funcs[k]
		e, registered := registry[k]
		if registered && (e.class != classCheckpoint || e.hasDataArg) {
			bad = append(bad, registeredWrites(k, fi, e, flowOf)...)
			continue
		}
		if !registered && !callsChoke(fi, choke) {
			bad = append(bad, fmt.Sprintf(
				"writer %s calls no redaction choke point: build its content with mission.RedactedYAML or mission.RedactRecord, or register it as a sink, downstream or exempt with a reason", k))
			continue
		}
		// Presence is not enough: each write must itself be fed by a choke
		// point, or one redacted file excuses an unredacted one.
		recognized := false
		for _, cs := range fi.calls {
			if !cs.write {
				continue
			}
			recognized = true
			c := flowOf(cs)
			if len(cs.data) == 0 {
				bad = append(bad, fmt.Sprintf("writer %s: the %s call's data argument is not fed by a redaction choke point; redact the bytes it writes", k, cs.name))
				continue
			}
			for _, d := range cs.data {
				if c.flow(d) != flowRedacted {
					bad = append(bad, fmt.Sprintf(
						"writer %s: the %s call's data argument is not fed by a redaction choke point; redact the bytes it writes", k, cs.name))
					break
				}
			}
		}
		if fi.opens && !recognized {
			bad = append(bad, fmt.Sprintf(
				"writer %s opens a file but no write to it is one the scan recognizes (Write, WriteString, WriteAt, ReadFrom, io.Copy, io.WriteString, fmt.Fprint*); register it with a reason", k))
		}
	}

	// A struct that carries file contents is built only from redacted bytes.
	for k, fi := range funcs {
		if _, ok := exemptPkgs[keyDir(k)]; ok {
			continue
		}
		if e, registered := registry[k]; registered && (e.class != classCheckpoint || e.hasDataArg) {
			continue
		}
		for _, ps := range fi.payloads {
			c := &flowCtx{a: shared, p: ps.part, busy: map[*types.Var]bool{}}
			var f flow
			var typ string
			if ps.lit != nil {
				f, typ = c.compositeFlow(ps.lit), typeKey(ps.part.unit.info.TypeOf(ps.lit))
			} else {
				f, typ = c.flow(ps.rhs), "payload"
			}
			if f != flowRedacted {
				bad = append(bad, fmt.Sprintf(
					"function %s builds a %s whose contents are not fed by a redaction choke point; redact the bytes it carries", k, typ))
			}
		}
	}

	for k, e := range registry {
		fi, exists := funcs[k]
		if !exists {
			bad = append(bad, fmt.Sprintf("stale registry entry %s: no such function", k))
			continue
		}
		if e.class != classCheckpoint && !writers[k] {
			bad = append(bad, fmt.Sprintf("stale registry entry %s: no longer writes a file or calls a sink", k))
		}
		if e.class == classSink && !e.hasDataArg {
			bad = append(bad, fmt.Sprintf("sink %s has no data-argument index; register it with sink(index, reason)", k))
		}
		if e.class != classCheckpoint && strings.TrimSpace(e.reason) == "" {
			bad = append(bad, fmt.Sprintf("registry entry %s has no reason", k))
		}
		if (e.class == classExempt || e.class == classGuardOnly) && fi.takesData && !strings.Contains(e.reason, "payload from") {
			bad = append(bad, fmt.Sprintf(
				"registry entry %s takes file contents as a parameter, so its reason must say where the payload comes from (\"payload from ...\")", k))
		}
		switch e.class {
		case classCheckpoint, classGuardOnly:
			for _, c := range e.calls {
				if !calls(fi, c) {
					bad = append(bad, fmt.Sprintf("%s is registered as redacting but does not call %s", k, c))
				}
			}
		case classDownstream:
			via := keyDir(k) + "." + e.via
			vfi, vok := funcs[via]
			vreg, vregOK := registry[via]
			redactsHere := vok && (vregOK && (vreg.class == classCheckpoint || vreg.class == classGuardOnly))
			if vok {
				redactsHere = redactsHere || callsChoke(vfi, choke)
			}
			if !redactsHere {
				bad = append(bad, fmt.Sprintf("%s is downstream of %s, which neither calls a redaction choke point nor is a registered checkpoint", k, via))
			}
			var callers []string
			for ck, cfi := range funcs {
				if cfi.calleeKeys[k] {
					callers = append(callers, ck)
				}
			}
			sort.Strings(callers)
			if len(callers) != 1 || callers[0] != via {
				bad = append(bad, fmt.Sprintf("%s must have %s as its only caller, has %v", k, via, callers))
			}
		}
	}
	sort.Strings(bad)
	out := bad[:0]
	for i, b := range bad {
		if i == 0 || b != bad[i-1] {
			out = append(out, b)
		}
	}
	return out
}

// payloadParams are the parameters whose bytes a registered function may write
// as they come: those that hold file contents (their provenance is the
// entry's "payload from" reason or the callers' data check) and the entry's
// declared data argument.
func payloadParams(sig *types.Signature, e writerEntry) map[*types.Var]bool {
	out := map[*types.Var]bool{}
	if sig == nil {
		return out
	}
	n := sig.Params().Len()
	for i := 0; i < n; i++ {
		v := sig.Params().At(i)
		if isPayloadParam(v) || (e.hasDataArg && (i == e.dataArg || (sig.Variadic() && i == n-1 && e.dataArg >= n-1))) {
			out[v] = true
		}
	}
	return out
}

// registeredWrites checks the writes of a function the registry classifies as
// a sink, exempt, guard-only or downstream (or a checkpoint that writes a
// payload argument). Such a function is not required to build what it writes
// from a choke point, but it is not excused from the question either: a write
// whose bytes are neither redacted, a literal, nor the function's own payload
// parameters must be declared in the entry, per call name and count, with the
// reason that write is no tracked record.
func registeredWrites(k string, fi *funcInfo, e writerEntry, flowOf func(callSite) *flowCtx) []string {
	var bad []string
	params := payloadParams(fi.sig, e)
	raw := map[string]int{}
	where := map[string][]string{}
	for _, cs := range fi.calls {
		if !cs.write {
			continue
		}
		c := flowOf(cs)
		c.params = params
		if len(cs.data) == 0 || c.flows(cs.data) == flowRaw {
			raw[cs.name]++
			pos := cs.part.unit.fset.Position(cs.call.Pos())
			where[cs.name] = append(where[cs.name], filepath.Base(pos.Filename)+":"+strconv.Itoa(pos.Line))
		}
	}
	names := make([]string, 0, len(raw))
	for n := range raw {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		d, ok := e.raws[n]
		switch {
		case !ok:
			bad = append(bad, fmt.Sprintf(
				"registered writer %s makes %d write(s) through %s (%s) whose bytes are not fed by a redaction choke point, a literal or its payload parameter; redact them or declare them with rawWrite(%q, %d, why)", k, raw[n], n, strings.Join(where[n], ", "), n, raw[n]))
		case d.n != raw[n]:
			bad = append(bad, fmt.Sprintf(
				"registered writer %s makes %d unredacted write(s) through %s (%s), its entry declares %d; each raw write needs its own declaration", k, raw[n], n, strings.Join(where[n], ", "), d.n))
		case strings.TrimSpace(d.why) == "":
			bad = append(bad, fmt.Sprintf("registered writer %s declares raw writes through %s with no reason", k, n))
		}
	}
	for n := range e.raws {
		if raw[n] == 0 {
			bad = append(bad, fmt.Sprintf("registry entry %s declares raw writes through %s, but none is unredacted now", k, n))
		}
	}
	return bad
}

// wrapperCtors are the functions that wrap a writer: the result writes to the
// file the argument is. The call itself writes nothing.
var wrapperCtors = map[string]bool{
	"io.MultiWriter": true, "bufio.NewWriter": true, "bufio.NewWriterSize": true, "bufio.NewReadWriter": true,
	"encoding/json.NewEncoder": true, "gopkg.in/yaml.v3.NewEncoder": true, "encoding/xml.NewEncoder": true,
	"encoding/gob.NewEncoder": true, "compress/gzip.NewWriter": true, "compress/gzip.NewWriterLevel": true,
	"compress/zlib.NewWriter": true, "compress/zlib.NewWriterLevel": true, "compress/zlib.NewWriterLevelDict": true,
	"compress/flate.NewWriter": true, "archive/tar.NewWriter": true, "encoding/csv.NewWriter": true, "log.New": true,
}

// wrapperTypes are the types of the values wrapperCtors return. One with no
// visible origin (a parameter, a field) may wrap a file, and the scan counts it
// as one.
var wrapperTypes = map[string]bool{
	"bufio.Writer": true, "encoding/json.Encoder": true, "gopkg.in/yaml.v3.Encoder": true,
	"encoding/xml.Encoder": true, "encoding/gob.Encoder": true, "compress/gzip.Writer": true,
	"compress/zlib.Writer": true, "compress/flate.Writer": true, "archive/tar.Writer": true,
	"encoding/csv.Writer": true, "log.Logger": true,
}

// fileArgWrite reports whether a call hands a file to a callee that takes it as
// a writer interface, which writes into it what the other arguments and the
// receiver carry: emit(f, raw) with emit(w io.Writer, s string). The callee
// cannot be told apart from a function that writes only constants, so the call
// is a write of its other arguments. A call that passes only the file and
// constants-free types (a wrapper constructor, a sync) carries no data and is
// not a write; a callee that takes the file as an *os.File is analysed on its
// own.
func (c *flowCtx) fileArgWrite(tg target, args []ast.Expr, recv ast.Expr) ([]ast.Expr, bool) {
	k := funcKey(tg.fn)
	if wrapperCtors[k] {
		return nil, false
	}
	sig, ok := tg.fn.Type().(*types.Signature)
	if !ok {
		return nil, false
	}
	info := c.p.unit.info
	var data []ast.Expr
	file := false
	for i, a := range args {
		if i < sig.Params().Len() && !(sig.Variadic() && i >= sig.Params().Len()-1) &&
			hasWriteMethod(sig.Params().At(i).Type()) && c.isFileWriter(a, 0) {
			file = true
			continue
		}
		if carriesNoText(info.TypeOf(a)) {
			continue
		}
		data = append(data, a)
	}
	if !file {
		return nil, false
	}
	if recv != nil && !c.isFileWriter(recv, 0) {
		data = append(data, recv)
	}
	return data, len(data) > 0
}

// hasWriteMethod reports whether t is an interface with a Write method.
func hasWriteMethod(t types.Type) bool {
	it, ok := t.Underlying().(*types.Interface)
	if !ok {
		return false
	}
	for i := 0; i < it.NumMethods(); i++ {
		if it.Method(i).Name() == "Write" {
			return true
		}
	}
	return false
}

// carriesNoText reports whether a value of type t is a context, a number or a
// bool: it cannot hold the text of a record.
func carriesNoText(t types.Type) bool {
	if t == nil {
		return false
	}
	if typeKey(t) == "context.Context" {
		return true
	}
	b, ok := t.Underlying().(*types.Basic)
	return ok && b.Info()&types.IsString == 0
}
