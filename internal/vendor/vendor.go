// Package vendor snapshots a complete, self-standing identity set into a
// repo's .punt-labs/ethos/ (DES-057 Part B).
//
// It differs from `ethos export`, which converts one identity into a
// foreign format and loses roles, teams, and extensions by contract.
// Vendor copies native files and follows references to a fixed point, so
// the result resolves on a machine with no global ethos store at all.
//
// The command plans by default. It writes into git-tracked space, and
// the closure can be much larger than the handles named — see closure().
package vendor

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/punt-labs/ethos/v4/internal/attribute"
	"github.com/punt-labs/ethos/v4/internal/checkset"
	"github.com/punt-labs/ethos/v4/internal/identity"
	"github.com/punt-labs/ethos/v4/internal/role"
	"github.com/punt-labs/ethos/v4/internal/team"
)

// Sources is the read side of a vendor run.
//
// Roots is the layered read chain in precedence order (repo, bundle,
// global) — the same order the layered stores consult. Vendor resolves
// the FILE behind each reference by probing these roots itself, because
// a layered store reports the content it resolved, not which layer the
// bytes came from, and vendor copies bytes.
type Sources struct {
	Checks string
	// ProjectChecksRoots applies only to Checks, not identity/role references.
	ProjectChecksRoots []string
	Roots              []string
	Identities         identity.IdentityStore
	Roles              *role.LayeredStore
	Teams              *team.LayeredStore
}

// Options control a vendor run.
type Options struct {
	Handles      []string // explicit seeds
	Team         string   // seed from a team's members
	All          bool     // seed from every readable identity
	Dest         string   // --to; the vendored set's root
	Prune        bool     // remove managed files the closure does not contain
	Apply        bool     // write; without it the run only plans
	AllowExtKeys []string // per-key credential-guard overrides, "<ns>/<key>"
	GuardChecks  bool     // refuse replacing different project checks at the default destination
	SkipExt      bool     // leave every identity's extension files out of the set
	// KeepManifest keeps every entry, extension list and seed an existing
	// manifest records; one that cannot be read stops the run, and it is not
	// rewritten when only the timestamp would change. A gap in the set that
	// lies in a file the run does not copy is then reported in Plan.Gaps
	// rather than failing the run, and a gap in a copied file fails it before
	// anything is written.
	KeepManifest bool
	// CheckSources makes a plan fail where --apply would find no source file.
	CheckSources bool
	// Adding names identities whose file the caller writes into Dest before
	// the set is applied, so no source layer needs to hold it.
	Adding []string

	// DestBoundary is the resolved checkout root when Dest is the default
	// inside it. Every component from it down to Dest must then be a real
	// directory; without it only Dest itself is checked.
	DestBoundary string
}

// ExtFile is one extension base file in the closure.
type ExtFile struct {
	Namespace string
	File      string // base file name, e.g. "quarry.yaml"
	Src       string // absolute source path
}

// Plan is what a vendor run would write (or wrote, under --apply). It is
// the whole user-facing result: the closure, the blast radius, the
// credential findings, and what --prune would remove.
type Plan struct {
	Dest          string   `json:"dest"`
	Seeds         []string `json:"seeds"`
	Identities    []string `json:"identities"`
	Personalities []string `json:"personalities,omitempty"`
	WritingStyles []string `json:"writing_styles,omitempty"`
	Talents       []string `json:"talents,omitempty"`
	Roles         []string `json:"roles,omitempty"`
	Teams         []string `json:"teams,omitempty"`
	Checks        []string `json:"checks,omitempty"`
	// Ext is keyed by handle. It stays out of the wire shape: consumers
	// need the count, and the authoritative per-file record is the
	// manifest, not a command response.
	Ext          map[string][]ExtFile `json:"-"`
	ExtFiles     int                  `json:"ext_files"`
	Pruned       []string             `json:"pruned,omitempty"`
	Prune        bool                 `json:"prune"`
	Warnings     []Finding            `json:"warnings,omitempty"`
	Applied      bool                 `json:"applied"`
	FilesWritten int                  `json:"files_written"`
	// Gaps names, one sentence each and starting with the path under Dest,
	// what the files a KeepManifest run does not copy lack.
	Gaps []string `json:"-"`
}

// ExtCount returns the number of extension base files in the closure.
func (p *Plan) ExtCount() int {
	n := 0
	for _, files := range p.Ext {
		n += len(files)
	}
	return n
}

// Vendorer runs the closure walk and the copy.
type Vendorer struct {
	src   Sources
	opts  Options
	allow allowSet
}

// New validates options and returns a Vendorer.
//
// --no-teams and --from are rejected at the flag layer rather than here;
// both would let a user produce an incomplete set that the command still
// calls complete, which is the one guarantee vendor makes.
func New(src Sources, opts Options) (*Vendorer, error) {
	if src.Identities == nil || src.Teams == nil || src.Roles == nil {
		return nil, fmt.Errorf("vendor: identity, team, and role stores are required")
	}
	if len(src.Roots) == 0 {
		return nil, fmt.Errorf("vendor: at least one source root is required")
	}
	if opts.Dest == "" {
		return nil, fmt.Errorf("vendor: a destination is required")
	}
	allow, err := parseAllowExtKeys(opts.AllowExtKeys)
	if err != nil {
		return nil, err
	}
	return &Vendorer{src: src, opts: opts, allow: allow}, nil
}

// Run computes the closure, enforces the credential guard, and — under
// --apply — writes the snapshot, its manifest, and verifies the result
// before reporting success.
func (v *Vendorer) Run() (*Plan, error) {
	if err := v.checkDestRoot(); err != nil {
		return nil, err
	}
	seeds, err := v.seeds()
	if err != nil {
		return nil, err
	}
	if len(seeds) == 0 {
		return nil, fmt.Errorf("vendor: no identities selected — name one or more handles, or use --team or --all")
	}

	p, err := v.closure(seeds)
	if err != nil {
		return nil, err
	}
	p.Dest = v.opts.Dest
	p.Prune = v.opts.Prune
	p.ExtFiles = p.ExtCount()
	if err := v.guardProjectChecks(); err != nil {
		return nil, err
	}

	// The guard runs before anything is written, on the plan, so a
	// blocked key stops a dry run too. A warning that fires only after
	// the bytes are in the working tree is one `git add` from being
	// committed and is invisible in CI.
	warnings, err := v.guard(p)
	if err != nil {
		return nil, err
	}
	p.Warnings = warnings

	pruned, err := v.prunable(p)
	if err != nil {
		return nil, err
	}
	p.Pruned = pruned

	// A dry run reports what --apply would refuse: a link in a snapshot's
	// destination path stops both.
	if err := v.checkSnapshotDestinations(p); err != nil {
		return nil, err
	}

	// A dry run that does not look for sources has no file list to judge.
	if v.opts.Apply || v.opts.KeepManifest || v.opts.CheckSources {
		if err := v.checkDestDirs(p); err != nil {
			return nil, err
		}
	}

	m := buildManifest(p, time.Now())
	current := false
	if v.opts.KeepManifest {
		if current, err = manifestCurrent(v.opts.Dest, m); err != nil {
			return nil, err
		}
	}

	// Judge the planned set before the first write.
	if v.opts.KeepManifest {
		if p.Gaps, err = v.plannedGaps(p, m); err != nil {
			return nil, err
		}
	}

	if !v.opts.Apply {
		if v.opts.CheckSources {
			if _, err := v.items(p); err != nil {
				return nil, err
			}
		}
		return p, nil
	}

	if err := v.write(p); err != nil {
		return nil, err
	}
	if !current {
		if err := writeManifest(v.opts.Dest, m); err != nil {
			return nil, err
		}
	}
	if v.opts.Prune {
		if err := v.prune(p); err != nil {
			return nil, err
		}
	}
	p.Applied = true

	// Verify what was actually written, not what was planned. The
	// postcondition here IS repo-only's precondition, so the producing
	// half and the consuming half cannot drift.
	if err := v.verify(p); err != nil {
		return nil, fmt.Errorf("vendor wrote an incomplete set: %w", err)
	}
	return p, nil
}

// verify checks that the set at Dest resolves on its own. A run that keeps the
// manifest answers only for the files it copied.
func (v *Vendorer) verify(p *Plan) error {
	if !v.opts.KeepManifest {
		return Verify(v.opts.Dest)
	}
	items, err := v.items(p)
	if err != nil {
		return err
	}
	p.Gaps, err = gaps(v.opts.Dest, v.copied(p, items))
	return err
}

// seeds resolves the starting handles. --all is mutually exclusive with
// --team and explicit positional handles, so it is the sole path when
// used. Otherwise --team and explicit positional handles combine: the
// result is their union, deduplicated.
func (v *Vendorer) seeds() ([]string, error) {
	if v.opts.All {
		result, err := v.src.Identities.List()
		if err != nil {
			return nil, fmt.Errorf("listing identities: %w", err)
		}
		// An unreadable identity means --all would silently vendor a
		// subset. Refuse rather than produce a set that claims to be
		// everything.
		if len(result.Warnings) > 0 {
			return nil, fmt.Errorf("vendor --all: some identities are unreadable: %s",
				strings.Join(result.Warnings, "; "))
		}
		out := make([]string, 0, len(result.Identities))
		for _, id := range result.Identities {
			out = append(out, id.Handle)
		}
		sort.Strings(out)
		return out, nil
	}

	var out []string
	if v.opts.Team != "" {
		t, err := v.src.Teams.Load(v.opts.Team)
		if err != nil {
			return nil, fmt.Errorf("loading team %q: %w", v.opts.Team, err)
		}
		for _, m := range t.Members {
			out = appendUnique(out, m.Identity)
		}
	}
	for _, h := range v.opts.Handles {
		out = appendUnique(out, h)
	}
	sort.Strings(out)
	return out, nil
}

// extFiles lists an identity's extension BASE files in its source layer.
//
// `<ns>.local.yaml` is skipped by name, and only regular files are
// accepted. Both matter: a symlink named `quarry.yaml` pointing at
// `quarry.local.yaml` — or at ~/.ssh/id_rsa — would smuggle content past
// the name skip if vendor followed it, so the check is lstat and the
// answer for a non-regular file is a refusal, not a silent skip.
func (v *Vendorer) extFiles(handle string) ([]ExtFile, error) {
	dir, ok := v.find(filepath.Join("identities", handle+".ext"))
	if !ok {
		return nil, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("reading extensions for %q: %w", handle, err)
	}
	var out []ExtFile
	for _, e := range entries {
		name := e.Name()
		if strings.HasSuffix(name, identity.ExtLocalSuffix) || !strings.HasSuffix(name, ".yaml") {
			continue
		}
		src := filepath.Join(dir, name)
		info, err := os.Lstat(src)
		if err != nil {
			return nil, fmt.Errorf("stat %s: %w", src, err)
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf(
				"refusing to vendor %s: not a regular file (mode %s) — a link here could copy content the name-based .local skip is meant to exclude",
				src, info.Mode().Type())
		}
		out = append(out, ExtFile{
			Namespace: strings.TrimSuffix(name, ".yaml"),
			File:      name,
			Src:       src,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].File < out[j].File })
	return out, nil
}

func (v *Vendorer) guardProjectChecks() error {
	if !v.opts.GuardChecks || v.src.Checks == "" || v.src.Checks == "none" {
		return nil
	}
	if err := v.guardProjectCheckSet(); err != nil {
		return err
	}
	return v.guardProjectSnapshot()
}

// guardProjectSnapshot refuses to replace, or leave stale, a committed snapshot
// of the project check set that differs from the source's.
func (v *Vendorer) guardProjectSnapshot() error {
	rel := snapshotRel(v.src.Checks)
	dest, exists, err := regularPath(v.opts.Dest, rel)
	if err != nil {
		return fmt.Errorf("vendor: project snapshot destination: %w", err)
	}
	if !exists {
		return nil
	}
	cs, err := v.checkSource(v.src.Checks)
	if err != nil {
		return err
	}
	if cs.snapshot == "" {
		return fmt.Errorf("vendor: destination snapshot %s has no counterpart in %s; refusing to replace the default destination; choose an explicit --to destination", dest, cs.root)
	}
	want, err := os.ReadFile(cs.snapshot)
	if err != nil {
		return err
	}
	existing, err := os.ReadFile(dest)
	if err != nil {
		return err
	}
	if !bytes.Equal(want, existing) {
		return fmt.Errorf("vendor: project snapshot %s differs from %s; refusing to replace the default destination; choose an explicit --to destination", cs.snapshot, dest)
	}
	return nil
}

func (v *Vendorer) guardProjectCheckSet() error {
	rel := filepath.Join("checks", v.src.Checks+".yaml")
	dest := filepath.Join(v.opts.Dest, rel)
	info, err := os.Lstat(dest)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("vendor: project check destination %s is not a regular file", dest)
	}
	source, ok := v.find(rel)
	if !ok {
		return fmt.Errorf("vendor: %s not found in any source layer", rel)
	}
	want, err := os.ReadFile(source)
	if err != nil {
		return err
	}
	existing, err := os.ReadFile(dest)
	if err != nil {
		return err
	}
	if !bytes.Equal(want, existing) {
		return fmt.Errorf("vendor: project check %s differs from %s; refusing to replace the default destination; choose an explicit --to destination", source, dest)
	}
	return nil
}

// guard classifies every ext key name in the closure and refuses the run
// when any is credential-named. Returns the WARN-class findings.
func (v *Vendorer) guard(p *Plan) ([]Finding, error) {
	var blocked, warned []Finding
	for _, handle := range p.Identities {
		for _, e := range p.Ext[handle] {
			keys, err := readExtKeys(e.Src)
			if err != nil {
				return nil, fmt.Errorf("reading %s: %w", e.Src, err)
			}
			for _, k := range keys {
				f := Finding{Handle: handle, Namespace: e.Namespace, Key: k, Verdict: Classify(k)}
				switch {
				case f.Verdict == Block && v.allow.allows(f):
					// An explicit per-key exemption. Still surfaced, so the
					// decision stays visible in the run's output.
					warned = append(warned, f)
				case f.Verdict == Block:
					blocked = append(blocked, f)
				case f.Verdict == Warn:
					warned = append(warned, f)
				}
			}
		}
	}
	if len(blocked) > 0 {
		return nil, blockError(blocked)
	}
	return sortFindings(warned), nil
}

// copyItem is one file a run copies.
type copyItem struct{ src, dst string }

// write copies the closure into the destination.
func (v *Vendorer) write(p *Plan) error {
	items, err := v.items(p)
	if err != nil {
		return err
	}
	for _, it := range items {
		if err := copyRegular(it.src, it.dst); err != nil {
			return err
		}
	}
	p.FilesWritten = len(items)
	return nil
}

// items finds the source of every file the closure needs.
func (v *Vendorer) items(p *Plan) ([]copyItem, error) {
	var items []copyItem

	add := func(rel string) error {
		src, ok := v.find(rel)
		if !ok {
			return fmt.Errorf("vendor: %s not found in any source layer", rel)
		}
		items = append(items, copyItem{src, filepath.Join(v.opts.Dest, rel)})
		return nil
	}

	for _, h := range p.Identities {
		if !slices.Contains(v.opts.Adding, h) {
			if err := add(filepath.Join("identities", h+".yaml")); err != nil {
				return nil, err
			}
		}
		for _, e := range p.Ext[h] {
			items = append(items, copyItem{e.Src, filepath.Join(v.opts.Dest, "identities", h+".ext", e.File)})
		}
	}
	for _, group := range []struct {
		dir   string
		ext   string
		slugs []string
	}{
		{attribute.Personalities.DirName, ".md", p.Personalities},
		{attribute.WritingStyles.DirName, ".md", p.WritingStyles},
		{attribute.Talents.DirName, ".md", p.Talents},
		{"roles", ".yaml", p.Roles},
		{"teams", ".yaml", p.Teams},
		{"checks", ".yaml", p.Checks},
	} {
		for _, slug := range group.slugs {
			if group.dir != "checks" {
				if err := add(filepath.Join(group.dir, slug+group.ext)); err != nil {
					return nil, err
				}
				continue
			}
			cs, err := v.checkSource(slug)
			if err != nil {
				return nil, err
			}
			items = append(items, copyItem{cs.set, filepath.Join(v.opts.Dest, "checks", slug+".yaml")})
			if cs.snapshot == "" {
				continue
			}
			if _, _, err := regularPath(v.opts.Dest, snapshotRel(slug)); err != nil {
				return nil, fmt.Errorf("vendor: snapshot destination: %w", err)
			}
			items = append(items, copyItem{cs.snapshot, filepath.Join(v.opts.Dest, snapshotRel(slug))})
		}
	}

	return items, nil
}

// find returns the first source root holding rel, honoring layer
// precedence. Only regular files and directories are accepted, and the
// stat is an lstat, so no link in a source layer can redirect a copy.
func (v *Vendorer) find(rel string) (string, bool) {
	roots := v.src.Roots
	if rel == filepath.Join("checks", v.src.Checks+".yaml") && len(v.src.ProjectChecksRoots) > 0 {
		roots = v.src.ProjectChecksRoots
	}
	return findInRoots(roots, rel)
}

func findInRoots(roots []string, rel string) (string, bool) {
	root, ok := rootHolding(roots, rel)
	if !ok {
		return "", false
	}
	return filepath.Join(root, rel), true
}

// rootHolding returns the first root that holds rel as a regular file or
// directory.
func rootHolding(roots []string, rel string) (string, bool) {
	for _, root := range roots {
		if root == "" {
			continue
		}
		info, err := os.Lstat(filepath.Join(root, rel))
		if err != nil {
			continue
		}
		if info.IsDir() || info.Mode().IsRegular() {
			return root, true
		}
	}
	return "", false
}

// checkDestRoot refuses a destination that a symlink could redirect, before
// planning, copying or pruning touch it. Dest itself must not be a link; with a
// DestBoundary, neither may any directory from the boundary down to Dest. A
// component that does not exist yet ends the check: it will be created here.
func (v *Vendorer) checkDestRoot() error {
	dest := filepath.Clean(v.opts.Dest)
	paths := []string{dest}
	if b := filepath.Clean(v.opts.DestBoundary); v.opts.DestBoundary != "" {
		rel, err := filepath.Rel(b, dest)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return fmt.Errorf("vendor: destination %s is outside the checkout %s", dest, b)
		}
		paths = nil
		p := b
		if rel != "." {
			for _, part := range strings.Split(rel, string(filepath.Separator)) {
				p = filepath.Join(p, part)
				paths = append(paths, p)
			}
		}
	}
	for _, p := range paths {
		info, err := os.Lstat(p)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("vendor: checking destination %s: %w", p, err)
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return fmt.Errorf("vendor: refusing destination %s: it is a symlink", p)
		}
	}
	return nil
}

// checkDestDirs refuses a link among the directories below Dest that hold a
// file the run writes. A link at the file itself is replaced by the write.
func (v *Vendorer) checkDestDirs(p *Plan) error {
	items, err := v.items(p)
	if err != nil {
		return err
	}
	for _, rel := range slices.Sorted(maps.Keys(v.copied(p, items))) {
		dir := v.opts.Dest
		parts := strings.Split(rel, "/")
		for _, part := range parts[:len(parts)-1] {
			dir = filepath.Join(dir, part)
			info, err := os.Lstat(dir)
			if errors.Is(err, fs.ErrNotExist) {
				break
			}
			if err != nil {
				return fmt.Errorf("vendor: checking destination %s: %w", dir, err)
			}
			if info.Mode()&fs.ModeSymlink != 0 {
				return fmt.Errorf("vendor: refusing destination %s: it is a symlink", dir)
			}
		}
	}
	return nil
}

// checkSnapshotDestinations refuses a link in the destination path of any
// snapshot the run would write.
func (v *Vendorer) checkSnapshotDestinations(p *Plan) error {
	for _, slug := range p.Checks {
		cs, err := v.checkSource(slug)
		if err != nil {
			return err
		}
		if cs.snapshot == "" {
			continue
		}
		if _, _, err := regularPath(v.opts.Dest, snapshotRel(slug)); err != nil {
			return fmt.Errorf("vendor: snapshot destination: %w", err)
		}
	}
	return nil
}

// checkSource is where check set slug comes from. snapshot is empty when the
// set's own layer holds none: LoadForHandoff reads a snapshot only from the
// layer that holds the set, so one in another layer is not this set's.
type checkSource struct{ root, set, snapshot string }

// checkSource finds the set and its snapshot, and rejects a snapshot that
// LoadForHandoff would not accept, before anything is written.
func (v *Vendorer) checkSource(slug string) (checkSource, error) {
	roots := v.src.Roots
	if slug == v.src.Checks && len(v.src.ProjectChecksRoots) > 0 {
		roots = v.src.ProjectChecksRoots
	}
	setRel := filepath.Join("checks", slug+".yaml")
	root, ok := rootHolding(roots, setRel)
	if !ok {
		return checkSource{}, fmt.Errorf("vendor: %s not found in any source layer", setRel)
	}
	cs := checkSource{root: root, set: filepath.Join(root, setRel)}
	snap, exists, err := regularPath(root, snapshotRel(slug))
	if err != nil {
		return checkSource{}, fmt.Errorf("vendor: snapshot source: %w", err)
	}
	if !exists {
		return cs, nil
	}
	set, err := checkset.NewLayeredStoreWithBundle(root, "", "", true).LoadForHandoff(slug)
	if err != nil {
		return checkSource{}, fmt.Errorf("vendor: loading check set %s: %w", cs.set, err)
	}
	if set.InvalidSnapshotSidecarReason != "" {
		return checkSource{}, fmt.Errorf("vendor: %s", checkset.SidecarRejection(set.InvalidSnapshotSidecarReason))
	}
	cs.snapshot = snap
	return cs, nil
}

// regularPath follows rel below root one component at a time. A missing
// component means the file is absent (exists is false); a symlink at any
// component, a non-directory in the middle, a final component that is not a
// regular file, or any error other than ErrNotExist is an error naming the path.
func regularPath(root, rel string) (path string, exists bool, err error) {
	path = root
	parts := strings.Split(rel, string(filepath.Separator))
	for i, part := range parts {
		path = filepath.Join(path, part)
		info, err := os.Lstat(path)
		if errors.Is(err, fs.ErrNotExist) {
			return "", false, nil
		}
		if err != nil {
			return "", false, fmt.Errorf("checking %s: %w", path, err)
		}
		switch {
		case info.Mode()&fs.ModeSymlink != 0:
			return "", false, fmt.Errorf("refusing %s: it is a symlink", path)
		case i < len(parts)-1 && !info.IsDir():
			return "", false, fmt.Errorf("refusing %s: not a directory (mode %s)", path, info.Mode().Type())
		case i == len(parts)-1 && !info.Mode().IsRegular():
			return "", false, fmt.Errorf("refusing %s: not a regular file (mode %s)", path, info.Mode().Type())
		}
	}
	return path, true, nil
}

// copyRegular copies one regular file, creating parent directories.
// The source is lstat'd: vendor never follows a link out of the store.
func copyRegular(src, dst string) error {
	info, err := os.Lstat(src)
	if err != nil {
		return fmt.Errorf("stat %s: %w", src, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("refusing to vendor %s: not a regular file (mode %s)", src, info.Mode().Type())
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return fmt.Errorf("reading %s: %w", src, err)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return fmt.Errorf("creating %s: %w", filepath.Dir(dst), err)
	}
	return writeFile(dst, data)
}

// writeFile writes data to path. A link there is replaced, not followed: its
// target is not part of the set.
func writeFile(path string, data []byte) error {
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return fmt.Errorf("writing %s: %w", path, err)
	case info.Mode()&fs.ModeSymlink != 0:
		if err := os.Remove(path); err != nil {
			return fmt.Errorf("replacing link %s: %w", path, err)
		}
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	return nil
}

// managedDirs are the only directories vendor writes or prunes. Anything
// else under the destination — agents/, missions/, CLAUDE.md — belongs
// to the repo, not to vendor.
var managedDirs = []string{
	"checks",
	"identities",
	attribute.Personalities.DirName,
	attribute.WritingStyles.DirName,
	attribute.Talents.DirName,
	"roles",
	"teams",
}

// prunable lists managed files the destination holds that the closure
// does not, so a plan shows what --prune would remove before it removes
// it. `*.local.yaml` is never listed: it is untracked machine-local
// state that vendor does not own and must not delete.
func (v *Vendorer) prunable(p *Plan) ([]string, error) {
	keep := map[string]bool{ManifestPath(v.opts.Dest): true}
	for _, h := range p.Identities {
		keep[filepath.Join(v.opts.Dest, "identities", h+".yaml")] = true
		for _, e := range p.Ext[h] {
			keep[filepath.Join(v.opts.Dest, "identities", h+".ext", e.File)] = true
		}
	}
	for _, g := range []struct {
		dir, ext string
		slugs    []string
	}{
		{attribute.Personalities.DirName, ".md", p.Personalities},
		{attribute.WritingStyles.DirName, ".md", p.WritingStyles},
		{attribute.Talents.DirName, ".md", p.Talents},
		{"roles", ".yaml", p.Roles},
		{"teams", ".yaml", p.Teams},
		{"checks", ".yaml", p.Checks},
	} {
		for _, slug := range g.slugs {
			keep[filepath.Join(v.opts.Dest, g.dir, slug+g.ext)] = true
			if g.dir != "checks" {
				continue
			}
			// Keep the snapshot only while the set's source layer has one; a
			// snapshot the source deleted goes like any other stale file.
			cs, err := v.checkSource(slug)
			if err != nil {
				return nil, err
			}
			if cs.snapshot != "" {
				keep[filepath.Join(v.opts.Dest, snapshotRel(slug))] = true
			}
		}
	}

	var out []string
	for _, dir := range managedDirs {
		root := filepath.Join(v.opts.Dest, dir)
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				if os.IsNotExist(err) {
					return nil
				}
				return err
			}
			if d.IsDir() || keep[path] {
				return nil
			}
			if strings.HasSuffix(d.Name(), identity.ExtLocalSuffix) {
				return nil // machine-local, not vendor's to delete
			}
			out = append(out, path)
			return nil
		})
		if err != nil && !os.IsNotExist(err) {
			return nil, fmt.Errorf("scanning %s: %w", root, err)
		}
	}
	sort.Strings(out)
	return out, nil
}

// prune removes the files prunable listed.
func (v *Vendorer) prune(p *Plan) error {
	for _, path := range p.Pruned {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("pruning %s: %w", path, err)
		}
	}
	return nil
}

// snapshotRel is the path, relative to a layer root, of the handoff snapshot
// that pins the runtime of check set slug.
func snapshotRel(slug string) string {
	return filepath.Join("checks", "snapshots", slug+".yaml")
}
