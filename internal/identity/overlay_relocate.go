package identity

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// OverlayMove records one legacy overlay RelocateLegacyOverlays dealt with.
// Kept is true when the local destination already existed, so the legacy
// copy's unique keys were merged into it and the legacy copy deleted instead
// of moved. Neither path's values are ever reported.
type OverlayMove struct {
	Handle    string
	Namespace string
	Legacy    string
	Local     string
	Kept      bool
	// Replaced is true when the local copy held no keys and the legacy file
	// was moved over it.
	Replaced bool
	// Merged names the legacy keys copied into the kept local copy because it
	// did not carry them, so deleting the legacy copy loses no value. The kept
	// copy's value wins every key both copies hold. Values are never reported.
	Merged []string
}

// OverlayResidual names an overlay that cannot be relocated and was left in
// place. ID is "<handle>/<namespace>"; Reason never contains a value.
type OverlayResidual struct {
	ID     string
	Reason string
}

// RelocateLegacyOverlays moves every repository overlay still in its pre-DES-079
// sibling location (<handle>.ext/<ns>.local.yaml beside the identity) to the
// local zone. When the local destination exists and parses, every key only the
// legacy copy holds is written into it (its own value wins a shared key), and
// only then is the legacy copy deleted; when either does not parse, or the
// union would exceed MaxKeysPerNS, both files stay and the pair is reported as
// a residual. A refused (symlinked) legacy overlay is a residual too. Each
// handle is handled under its identity lock; a handle whose lock is held
// elsewhere is skipped and reported through busy. The merged identity is never
// read or written. A moved file keeps its bytes; a merged one is re-encoded,
// so its comments and key order are not kept.
//
// It returns the moves applied so far together with the first error.
func (s *Store) RelocateLegacyOverlays() (moves []OverlayMove, residuals []OverlayResidual, busy bool, err error) {
	if !s.config.repository {
		return nil, nil, false, nil
	}
	if err := s.validatePolicy(); err != nil {
		return nil, nil, false, err
	}
	entries, err := s.readDir(s.identitiesDir())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, false, nil
	}
	if err != nil {
		return nil, nil, false, fmt.Errorf("listing identities for overlay relocation: %w", err)
	}
	var handles []string
	for _, e := range entries {
		// A symlinked .ext entry is listed so it is reported, not silently skipped.
		if (e.IsDir() || e.Type()&os.ModeSymlink != 0) && strings.HasSuffix(e.Name(), ".ext") {
			handles = append(handles, strings.TrimSuffix(e.Name(), ".ext"))
		}
	}
	sort.Strings(handles)
	for _, h := range handles {
		legacy, err := s.legacyOverlays(h)
		var rp *repositoryPathError
		if errors.As(err, &rp) {
			residuals = append(residuals, OverlayResidual{ID: h, Reason: "extension directory is refused: " + rp.reason + " at " + rp.path})
			continue
		}
		if err != nil {
			return moves, residuals, busy, err
		}
		if len(legacy) == 0 {
			continue
		}
		err = s.withTryLock(h, func() error {
			for _, ns := range legacy {
				m, reason, err := s.relocateOverlay(h, ns)
				if m != nil {
					moves = append(moves, *m)
				}
				if reason != "" {
					residuals = append(residuals, OverlayResidual{ID: h + "/" + ns, Reason: reason})
				}
				if err != nil {
					return err
				}
			}
			return nil
		})
		if errors.Is(err, ErrLockBusy) {
			busy = true
			continue
		}
		if err != nil {
			return moves, residuals, busy, err
		}
	}
	return moves, residuals, busy, nil
}

// legacyOverlays lists the namespaces of handle with a legacy overlay file.
func (s *Store) legacyOverlays(handle string) ([]string, error) {
	files, err := s.readDir(s.ExtDir(handle))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("listing extensions of %q: %w", handle, err)
	}
	var out []string
	for _, f := range files {
		if n, ok := strings.CutSuffix(f.Name(), ExtLocalSuffix); ok && !f.IsDir() && n != "" {
			out = append(out, n)
		}
	}
	return out, nil
}

// relocateOverlay deals with one namespace; the caller holds the handle lock.
// It returns a non-nil move once the legacy file has been moved or deleted,
// even when making that change durable then fails. A non-empty reason means
// the namespace was left as it is.
func (s *Store) relocateOverlay(handle, namespace string) (m *OverlayMove, reason string, err error) {
	legacy := s.legacyExtLocalPath(handle, namespace)
	local := s.extLocalPath(handle, namespace)
	var rp *repositoryPathError
	if err := s.checkPath(legacy, false); errors.As(err, &rp) {
		return nil, "legacy overlay is refused: " + rp.reason + " at " + rp.path + "; left in place", nil
	} else if err != nil {
		return nil, "", err
	}
	if _, err := os.Lstat(legacy); errors.Is(err, os.ErrNotExist) {
		return nil, "", nil
	} else if err != nil {
		return nil, "", fmt.Errorf("examining legacy overlay %s: %w", legacy, err)
	}
	if s.keepLegacy != nil {
		if why := s.keepLegacy(legacy, local); why != "" {
			return nil, why, nil
		}
	}
	m = &OverlayMove{Handle: handle, Namespace: namespace, Legacy: legacy, Local: local}
	if err := s.checkPath(local, false); errors.As(err, &rp) {
		return nil, "local overlay is refused: " + rp.reason + " at " + rp.path + "; legacy copy kept", nil
	} else if err != nil {
		return nil, "", err
	}
	_, err = os.Lstat(local)
	switch {
	case err == nil:
		// The legacy copy may be the only readable one: delete it only after the
		// kept copy parses.
		kept, err := s.readExtFile(local)
		if err != nil {
			return nil, "local overlay unreadable; legacy copy kept", nil
		}
		old, err := s.readExtFile(legacy)
		if err != nil {
			return nil, "legacy overlay unreadable; left in place", nil
		}
		if len(kept) == 0 && len(old) > 0 {
			// A new copy with no keys parses but holds nothing to lose.
			m.Replaced = true
			if moved, err := s.moveOverlay(legacy, local); !moved {
				return nil, "", err
			} else if err != nil {
				return m, "", err
			}
			return m, "", nil
		}
		var missing []string
		for k, v := range old {
			if _, ok := kept[k]; ok {
				continue
			}
			// A key or value ExtSet would refuse is never copied, and never
			// named: a malformed key may itself be a pasted secret.
			if validateExtWrite(namespace, k, v) != nil {
				return nil, "legacy overlay holds a key or value that is not valid in an extension; both kept until it is corrected or removed", nil
			}
			missing = append(missing, k)
		}
		if len(kept)+len(missing) > MaxKeysPerNS {
			return nil, fmt.Sprintf("the legacy and local overlays together hold more than %d keys; both kept, and the namespace cannot be read until keys are removed from one copy so the two fit together, or the legacy copy is deleted", MaxKeysPerNS), nil
		}
		sort.Strings(missing)
		m.Kept = true
		m.Merged = missing
		// The legacy copy is deleted only once every key it alone holds is durably
		// in the kept copy. Anything short of that keeps it and reports a
		// residual, so the upgrade is retried rather than stamped done.
		if len(missing) > 0 {
			for _, k := range missing {
				kept[k] = old[k]
			}
			data, err := yaml.Marshal(kept)
			if err != nil {
				return nil, "", fmt.Errorf("marshaling merged overlay %s: %w", local, err)
			}
			if err := s.writeFile(local, data, false); err != nil {
				var pub *PublicationError
				if !errors.As(err, &pub) {
					return nil, "", fmt.Errorf("merging legacy overlay keys into %s: %w", local, err)
				}
				return nil, "merged keys " + strings.Join(missing, ", ") + " into the local copy but could not confirm it is durable; legacy copy kept until it is", nil
			}
		}
		// A copy merged by an earlier run whose durability was unconfirmed is
		// confirmed here, before the only other copy of its keys goes.
		if err := s.confirmPublication(local); err != nil {
			return nil, "could not confirm the local copy is durable; legacy copy kept until it is", nil
		}
		if err := s.removeFile(legacy); err != nil {
			var pub *PublicationError
			if errors.As(err, &pub) {
				return m, "", err // deleted; only its durability is unconfirmed
			}
			return nil, "", fmt.Errorf("deleting legacy overlay %s: %w", legacy, err)
		}
		return m, "", nil
	case !errors.Is(err, os.ErrNotExist):
		return nil, "", fmt.Errorf("examining overlay %s: %w", local, err)
	}
	if err := s.ensureDir(filepath.Dir(local)); err != nil {
		return nil, "", err
	}
	if moved, err := s.moveOverlay(legacy, local); !moved {
		return nil, "", err
	} else if err != nil {
		return m, "", err
	}
	return m, "", nil
}

// moveOverlay renames legacy over local, restricts it to 0600 (the local-zone
// writer creates overlays 0600; a legacy file may be wider) and confirms both
// directory entries. moved reports whether the rename happened; err may be
// non-nil with moved true when a later step failed.
func (s *Store) moveOverlay(legacy, local string) (moved bool, err error) {
	if err := os.Rename(legacy, local); err != nil {
		return false, fmt.Errorf("moving overlay %s to %s: %w", legacy, local, err)
	}
	if err := os.Chmod(local, 0o600); err != nil {
		return true, fmt.Errorf("restricting overlay %s: %w", local, err)
	}
	if err := s.confirmPublication(local); err != nil {
		return true, err
	}
	return true, s.confirmPublication(legacy)
}

// LeaveLegacyOverlaysWhere makes RelocateLegacyOverlays leave a legacy overlay
// in place, with the returned reason, when keep names one for its path. A
// personal checkout uses it to leave files git tracks alone.
func (s *Store) LeaveLegacyOverlaysWhere(keep func(legacy, local string) string) { s.keepLegacy = keep }
