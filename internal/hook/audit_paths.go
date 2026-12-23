package hook

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/punt-labs/ethos/v4/internal/audit"
	"github.com/punt-labs/ethos/v4/internal/mission"
)

// sessionDateFormat is the YYYY-MM-DD prefix on a per-session
// directory under <repoRoot>/.punt-labs/ethos/sessions/. UTC by
// convention so two operators in different timezones see the same
// directory name for the same session.
const sessionDateFormat = "2006-01-02"

// resolveAuditWritePath returns the absolute path to a session's
// audit JSONL file in the layer that should receive new appends.
//
// When repoRoot is non-empty, the path lives under
// <repoRoot>/.punt-labs/ethos/sessions/<YYYY-MM-DD>-<session-id>/audit.jsonl.
// The per-session directory is created if needed. If a directory
// with a different date prefix already exists for the same
// session-id (the wall clock has rolled over since the session
// started), that existing directory is reused — the date in the
// directory name is the session-start date, not the date of the
// most recent write.
//
// When repoRoot is empty, the legacy single-tree fallback is used:
// <globalSessionsDir>/<session-id>.audit.jsonl. The
// globalSessionsDir is created if needed so first-run installations
// outside a repo still produce a log.
//
// Errors only on mkdir failure; missing directories are created
// silently. Returns the resolved path on success.
func resolveAuditWritePath(repoRoot, globalSessionsDir, sessionID string, now time.Time) (string, error) {
	if err := mission.CheckSessionID(sessionID); err != nil {
		return "", err
	}
	if repoRoot == "" {
		if err := os.MkdirAll(globalSessionsDir, 0o700); err != nil {
			return "", fmt.Errorf("creating %s: %w", globalSessionsDir, err)
		}
		return legacyAuditPath(globalSessionsDir, sessionID), nil
	}
	dir, err := resolveRepoSessionDir(repoRoot, sessionID, now)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("creating %s: %w", dir, err)
	}
	return filepath.Join(dir, "audit.jsonl"), nil
}

// legacyAuditPath is the global audit log of sessionID outside a
// repository: <globalSessionsDir>/<session-id>.audit.jsonl.
//
// A malformed session ID maps to the placeholder name "_invalid", which no
// valid session ID matches; the writer refuses such an ID before it gets here.
func legacyAuditPath(globalSessionsDir, sessionID string) string {
	if mission.CheckSessionID(sessionID) != nil {
		sessionID = "_invalid"
	}
	return filepath.Join(globalSessionsDir, sessionID+".audit.jsonl")
}

// resolveRepoSessionDir returns the per-session directory under the
// repo's .punt-labs/ethos/sessions/ tree. Reuses an existing
// <date>-<session-id> directory when one exists (any date prefix);
// otherwise builds a fresh path with today's UTC date. Splitting the
// directory resolution from the path build lets the reader walk the
// same logic without an mkdir side effect.
func resolveRepoSessionDir(repoRoot, sessionID string, now time.Time) (string, error) {
	if err := mission.CheckSessionID(sessionID); err != nil {
		return "", err
	}
	base := filepath.Join(repoRoot, ".punt-labs", "ethos", "sessions")
	existing, err := findSessionDir(base, sessionID)
	if err != nil {
		return "", err
	}
	if existing != "" {
		return existing, nil
	}
	date := now.UTC().Format(sessionDateFormat)
	return filepath.Join(base, date+"-"+sessionID), nil
}

// findSessionDir walks <repoRoot>/.punt-labs/ethos/sessions and returns the
// path of the directory named exactly "<YYYY-MM-DD>-<sessionID>" (any date
// prefix). Returns the empty string and nil error when no such directory
// exists. A non-existent base directory is likewise the empty string, not an
// error.
//
// Used by both the writer (reuse-existing-or-create-new) and the reader
// (find-where-this-session-lives) so a session whose start date differs from
// the current day still resolves to one place. Matching goes through
// audit.SessionDirMatches — the same structural matcher the sealed-tree
// resolver uses — so seal and read never resolve a colliding id (e.g. "abc"
// vs "x-abc") to different directories.
func findSessionDir(base, sessionID string) (string, error) {
	if sessionID == "" {
		return "", fmt.Errorf("empty session id")
	}
	if err := mission.CheckSessionID(sessionID); err != nil {
		return "", err
	}
	id := sessionID
	entries, err := os.ReadDir(base)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", nil
		}
		return "", fmt.Errorf("reading %s: %w", base, err)
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if audit.SessionDirMatches(e.Name(), id) {
			return filepath.Join(base, e.Name()), nil
		}
	}
	return "", nil
}
