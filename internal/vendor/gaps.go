package vendor

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/punt-labs/ethos/v4/internal/identity"
	"github.com/punt-labs/ethos/v4/internal/layout"
	"github.com/punt-labs/ethos/v4/internal/repomiss"
	"gopkg.in/yaml.v3"
)

// gaps checks the set at root. A missing reference that a copied file names is
// an error; every other one is returned as a sentence naming the file that
// names it. copied holds slash-separated paths under root.
func gaps(root string, copied map[string]bool) ([]string, error) {
	r, err := Check(root)
	if err != nil {
		return nil, err
	}
	var warn, refuse []string
	for _, m := range r.Missing {
		if m.Kind == repomiss.KindExt {
			handle, ns, _ := strings.Cut(m.Slug, "/")
			warn = append(warn, fmt.Sprintf("%s names extension file identities/%s.ext/%s.yaml, which the repository lacks",
				ManifestName, handle, ns))
			continue
		}
		for _, file := range r.namedBy[refKey(m)] {
			line := fmt.Sprintf("%s names %s/%s, which the repository lacks", file, m.Kind, m.Slug)
			if copied[file] {
				refuse = append(refuse, line)
				continue
			}
			warn = append(warn, line)
		}
	}
	if len(refuse) > 0 {
		return nil, fmt.Errorf("the copy would not resolve on its own: %s", strings.Join(refuse, "; "))
	}
	sort.Strings(warn)
	return slices.Compact(warn), nil
}

// copied is the set of files the run writes, the caller's additions included.
func (v *Vendorer) copied(p *Plan, items []copyItem) map[string]bool {
	out := map[string]bool{}
	for _, it := range items {
		if rel, err := filepath.Rel(v.opts.Dest, it.dst); err == nil {
			out[filepath.ToSlash(rel)] = true
		}
	}
	for _, h := range v.opts.Adding {
		if slices.Contains(p.Identities, h) {
			out["identities/"+h+".yaml"] = true
		}
	}
	return out
}

// plannedGaps builds the set the run would leave at Dest in a temporary
// directory and checks it there, so that a refusal writes nothing to Dest.
// The directory is under os.TempDir, not the repository local zone: a refused
// run must not create that zone in a repository that may not ignore it yet.
func (v *Vendorer) plannedGaps(p *Plan, m *Manifest) (_ []string, err error) {
	items, err := v.items(p)
	if err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp("", layout.ScratchDirPattern("ethos-vendor-plan"))
	if err != nil {
		return nil, fmt.Errorf("vendor: staging the planned set: %w", err)
	}
	defer func() { err = errors.Join(err, os.RemoveAll(tmp)) }()

	if err := mirrorSet(v.opts.Dest, tmp); err != nil {
		return nil, fmt.Errorf("vendor: staging the planned set: %w", err)
	}
	for _, it := range items {
		rel, err := filepath.Rel(v.opts.Dest, it.dst)
		if err != nil {
			return nil, err
		}
		if err := stage(it.src, tmp, rel); err != nil {
			return nil, err
		}
	}
	for _, h := range v.opts.Adding {
		if !slices.Contains(p.Identities, h) {
			continue
		}
		id, err := v.src.Identities.Load(h, identity.Reference(true))
		if err != nil {
			return nil, fmt.Errorf("loading identity %q: %w", h, err)
		}
		data, err := yaml.Marshal(id)
		if err != nil {
			return nil, fmt.Errorf("encoding identity %q: %w", h, err)
		}
		dir := filepath.Join(tmp, "identities")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
		if err := os.WriteFile(filepath.Join(dir, h+".yaml"), data, 0o600); err != nil {
			return nil, err
		}
	}
	// writeManifest replaces what mirrorSet brought over.
	if err := writeManifest(tmp, m); err != nil {
		return nil, err
	}
	return gaps(tmp, v.copied(p, items))
}

// mirrorSet copies the managed directories of the set at from into to, by
// content: a link is read through and never recreated, so that no staged write
// can reach its target.
func mirrorSet(from, to string) error {
	for _, dir := range managedDirs {
		// The set's files are at most one directory below a managed one.
		if err := mirrorDir(from, to, dir, 1); err != nil {
			return err
		}
	}
	return nil
}

// mirrorDir stages the files of from/dir under to, descending depth directories.
func mirrorDir(from, to, dir string, depth int) error {
	entries, err := os.ReadDir(filepath.Join(from, dir))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), identity.ExtLocalSuffix) {
			continue
		}
		rel := filepath.Join(dir, e.Name())
		path, err := filepath.EvalSymlinks(filepath.Join(from, rel))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("%s: %w", filepath.Join(from, rel), err)
		}
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		switch {
		case !info.IsDir():
			err = stage(path, to, rel)
		case depth > 0:
			err = mirrorDir(from, to, rel, depth-1)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// stage puts src at rel under root. Completeness asks only whether an
// extension file is there, and it may hold a credential, so it is left empty.
func stage(src, root, rel string) error {
	dst := filepath.Join(root, rel)
	if !strings.HasSuffix(filepath.Dir(rel), ".ext") {
		return copyRegular(src, dst)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	return os.WriteFile(dst, nil, 0o600)
}
