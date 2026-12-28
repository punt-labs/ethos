package doctor

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/punt-labs/ethos/v4/internal/bundle"
	"github.com/punt-labs/ethos/v4/internal/layout"
	"github.com/punt-labs/ethos/v4/internal/mission"
	"github.com/punt-labs/ethos/v4/internal/resolve"
	"github.com/punt-labs/ethos/v4/internal/seed/sidecar"
	"gopkg.in/yaml.v3"
)

// codeArchetypeNames derives the archetypes whose delegated-worker
// invariant is data-driven from the deployed YAML
// (Archetype.RequireDelegatedWorker) by reading the SAME embedded seed
// content `ethos seed` deploys from (sidecar.Archetypes), rather than a
// hand-maintained list.
//
// This is the fix for P2, ethos-e05k's failure mode recurring a second
// time inside the very check written to catch it: a hardcoded list can
// only ever monitor the archetypes someone remembered to add to it, so a
// third archetype gaining require_delegated_worker: true in the seed
// content would silently go unmonitored — the same "enforcement lost with
// a green check" shape as e05k itself, and the same shape C1 (this file's
// error-swallowing bug) already reproduced once. Deriving the list from
// the embed, the same pattern checklistAgentNames already uses for the
// seeded review-checklist agents (doctor.go), makes it structurally
// impossible for the monitored set to drift from what `ethos seed` ships.
//
// fsys and root are parameterized (rather than reading sidecar.Archetypes
// directly) so a test can inject a third archetype with the flag set and
// prove it gets picked up automatically — the property a hardcoded list
// could never demonstrate — without depending on the compile-time embed's
// actual current contents.
func codeArchetypeNames(fsys fs.FS, root string) ([]string, error) {
	entries, err := fs.ReadDir(fsys, root)
	if err != nil {
		return nil, fmt.Errorf("reading embedded %s: %w", root, err)
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".yaml") {
			continue
		}
		data, err := fs.ReadFile(fsys, root+"/"+e.Name())
		if err != nil {
			return nil, fmt.Errorf("reading seeded archetype %s: %w", e.Name(), err)
		}
		var a mission.Archetype
		if err := yaml.Unmarshal(data, &a); err != nil {
			return nil, fmt.Errorf("parsing seeded archetype %s: %w", e.Name(), err)
		}
		if a.RequireDelegatedWorker {
			names = append(names, strings.TrimSuffix(e.Name(), ".yaml"))
		}
	}
	sort.Strings(names)
	return names, nil
}

// CheckDelegatedWorkerArchetypes flags a mission type named by
// codeArchetypeNames whose require_delegated_worker is not true. The types
// are ones the binary ships, so only a repository or bundle file can change
// them; the detail names which. cfg is the request's configuration snapshot,
// nil when the repository has none or it could not be read.
func CheckDelegatedWorkerArchetypes(storeRoot string, cfg *resolve.RepoConfig, configErr error) Result {
	name := "Code archetype delegated-worker guard"

	if storeRoot == "" {
		return Result{Name: name, Status: "PASS", Detail: "not in a repo"}
	}
	if configErr != nil {
		return Result{Name: name, Status: "FAIL", Detail: fmt.Sprintf("could not load repo config: %s", configErr)}
	}

	monitored, err := codeArchetypeNames(sidecar.Archetypes, "archetypes")
	if err != nil {
		// A broken embed is a build-time defect, not a runtime condition to
		// swallow — reporting it as an ordinary FAIL-with-nothing-flagged
		// would misread as "everything is fine" when this check could not
		// even determine what to look at (matches checklistAgentNames'
		// precedent for the same failure shape).
		return Result{Name: name, Status: "FAIL", Detail: fmt.Sprintf("could not determine which archetypes require monitoring: %v", err)}
	}

	// The machine root is where a bundle the repository does not carry is
	// installed. Failing to find it must FAIL: the bundle layer would be
	// skipped and the check would pass types it never read.
	globalRoot, err := layout.MachineRoot()
	if err != nil {
		return Result{Name: name, Status: "FAIL", Detail: fmt.Sprintf("could not determine the machine ethos root: %v", err)}
	}
	bundleRoot, _, err := bundle.ResolveRootFromConfig(storeRoot, globalRoot, cfg)
	if err != nil {
		return Result{Name: name, Status: "FAIL", Detail: fmt.Sprintf("could not resolve the active bundle: %v", err)}
	}
	repoRoot := filepath.Join(storeRoot, ".punt-labs", "ethos")
	store := mission.NewArchetypeStoreWithBundle(repoRoot, bundleRoot, globalRoot)

	var stale, broken []string
	for _, n := range monitored {
		a, layer, err := store.LoadLayer(n)
		if err != nil {
			if errors.Is(err, mission.ErrArchetypeNotFound) {
				continue // not deployed anywhere — not this check's concern
			}
			// A YAML parse failure, a strict-decode rejection, a permission
			// error, or any other non-not-found error means this archetype's
			// require_delegated_worker invariant could not be read at all —
			// treating that as "nothing to enforce" is exactly ethos-e05k's
			// failure mode recurring one layer up, inside the check written
			// to catch it. Report it loudly instead, naming the file this
			// check tried to load.
			archLayer, archPath := archetypeAttemptedPath(repoRoot, bundleRoot, n)
			broken = append(broken, fmt.Sprintf("%s (%s, %s): %v", n, archLayer, archPath, err))
			continue
		}
		if !a.RequireDelegatedWorker {
			file := "built in"
			switch layer {
			case "repo-local":
				file = filepath.Join(repoRoot, "archetypes", n+".yaml")
			case "bundle":
				file = filepath.Join(bundleRoot, "archetypes", n+".yaml")
			}
			stale = append(stale, fmt.Sprintf("%s (%s, %s)", n, layer, file))
		}
	}
	if len(stale) == 0 && len(broken) == 0 {
		return Result{Name: name, Status: "PASS", Detail: fmt.Sprintf(
			"%s archetypes all require a delegated worker", strings.Join(monitored, ", "))}
	}
	sort.Strings(stale)
	sort.Strings(broken)
	var parts []string
	if len(stale) > 0 {
		parts = append(parts, "require_delegated_worker is not set on: "+strings.Join(stale, ", "))
	}
	if len(broken) > 0 {
		parts = append(parts, "could not load: "+strings.Join(broken, "; "))
	}
	return Result{Name: name, Status: "FAIL", Detail: strings.Join(parts, "; ")}
}

// archetypeAttemptedPath reports which layer and file LoadLayer(name) was
// reading when it returned a non-not-found error: the repository's file, else
// the bundle's, else the built-in one.
//
// Only a not-exist answer proves a file is absent: Lstat also fails for
// EACCES, EIO and symlink loops, and reporting a lower layer for those would
// send the user to the wrong file.
func archetypeAttemptedPath(repoRoot, bundleRoot, name string) (layer, path string) {
	for _, l := range []struct{ layer, root string }{{"repo-local", repoRoot}, {"bundle", bundleRoot}} {
		if l.root == "" {
			continue
		}
		file := filepath.Join(l.root, "archetypes", name+".yaml")
		_, err := os.Lstat(file)
		switch {
		case err == nil:
			return l.layer, file
		case !errors.Is(err, fs.ErrNotExist):
			return l.layer + " (unreadable)", file
		}
	}
	return "embedded", "built in"
}
