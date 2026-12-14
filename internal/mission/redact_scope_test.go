package mission

import (
	"fmt"
	"go/ast"
	"go/constant"
	"sort"
	"strings"
)

// A package in outOfScopePackages is skipped whole, on the ruling that its
// writes are the identity graph and operator configuration. The ruling covers
// what those packages write, not what they could be made to write: a function
// there that writes a mission, audit, ADR or publication record would pass
// unseen. checkOutOfScope closes that gap by function.

// recordPackages are the packages that locate or write mission records, audit
// files, ADRs and publication records. A writer of an out-of-scope package that
// reaches a function of one of them, however indirectly, takes a record path or
// record bytes from it.
var recordPackages = map[string]bool{
	"internal/mission":     true,
	"internal/audit":       true,
	"internal/adr":         true,
	"internal/provenance":  true,
	"internal/hook":        true,
	"internal/lineguard":   true,
	"internal/auditimport": true,
	"internal/autorepair":  true,
	"internal/repair":      true,
}

// recordSegments are the path names under which those records are kept. A
// writer of an out-of-scope package that names one is building a record path by
// hand.
var recordSegments = map[string]bool{
	"missions": true, "missions.jsonl": true, "adrs": true, "delegations": true,
	"provenance": true, "reflection-intents": true, "contract.yaml": true,
	"results.yaml": true, "reflections.yaml": true, "prompt.md": true,
	".audit.jsonl": true, "audit.jsonl": true,
}

// outOfScopeWriters are the functions of an out-of-scope package that write and
// also reach a record package or name a record path, each with why that write is
// no mission or audit record.
var outOfScopeWriters = map[string]string{}

// checkOutOfScope returns one message per writer of an out-of-scope package that
// reaches a record layout function, and per stale exemption.
func checkOutOfScope(funcs map[string]*funcInfo, exemptPkgs map[string]string, fnExempt map[string]string) []string {
	var bad []string
	hit := map[string]bool{}
	for k, fi := range funcs {
		if _, ok := exemptPkgs[keyDir(k)]; !ok || !isWriter(fi) {
			continue
		}
		why := reachesRecordLayout(funcs, k)
		if why == "" {
			why = namesRecordPath(fi)
		}
		if why == "" {
			continue
		}
		hit[k] = true
		if r, ok := fnExempt[k]; ok && strings.TrimSpace(r) != "" {
			continue
		}
		bad = append(bad, fmt.Sprintf(
			"function %s is in an out-of-scope package and writes, but %s; it may write a mission, audit, ADR or publication record: route it through a choke point and move it in scope, or exempt it in outOfScopeWriters with a reason", k, why))
	}
	for k, r := range fnExempt {
		switch {
		case strings.TrimSpace(r) == "":
			bad = append(bad, fmt.Sprintf("outOfScopeWriters entry %s has no reason", k))
		case !hit[k]:
			bad = append(bad, fmt.Sprintf("stale outOfScopeWriters entry %s: it no longer writes while reaching a record layout function", k))
		}
	}
	sort.Strings(bad)
	return bad
}

func isWriter(fi *funcInfo) bool {
	if fi.prims {
		return true
	}
	for _, cs := range fi.calls {
		if cs.write {
			return true
		}
	}
	return false
}

// reachesRecordLayout returns what makes k reach a function of a record
// package through the calls of the module, or "".
func reachesRecordLayout(funcs map[string]*funcInfo, k string) string {
	seen := map[string]bool{k: true}
	queue := []string{k}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		fi := funcs[cur]
		if fi == nil {
			continue
		}
		callees := make([]string, 0, len(fi.calleeKeys))
		for c := range fi.calleeKeys {
			callees = append(callees, c)
		}
		sort.Strings(callees)
		for _, c := range callees {
			if seen[c] || !strings.Contains(c, ".") {
				continue
			}
			seen[c] = true
			if recordPackages[keyDir(c)] {
				if cur == k {
					return "it calls " + c
				}
				return "it reaches " + c + " through " + cur
			}
			queue = append(queue, c)
		}
	}
	return ""
}

// namesRecordPath returns a record path segment named by a constant string in
// the function, or "".
func namesRecordPath(fi *funcInfo) string {
	found := ""
	for _, p := range fi.parts {
		info := p.unit.info
		ast.Inspect(p.node, func(n ast.Node) bool {
			e, ok := n.(ast.Expr)
			if !ok || found != "" {
				return found == ""
			}
			tv, ok := info.Types[e]
			if !ok || tv.Value == nil || tv.Value.Kind() != constant.String {
				return true
			}
			s := constant.StringVal(tv.Value)
			if recordSegments[s] {
				found = "it names the record path " + fmt.Sprintf("%q", s)
				return false
			}
			for _, part := range strings.Split(s, "/") {
				if recordSegments[part] {
					found = "it names the record path " + fmt.Sprintf("%q", s)
					return false
				}
			}
			return true
		})
		if found != "" {
			break
		}
	}
	return found
}
