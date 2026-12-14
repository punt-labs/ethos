package doctor

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/autorepair"
	"github.com/punt-labs/ethos/v4/internal/enable"
	"github.com/punt-labs/ethos/v4/internal/resolve"
)

func writeGlobalStamp(t *testing.T, global string, s autorepair.Stamp) {
	t.Helper()
	require.NoError(t, autorepair.WriteStamp(autorepair.GlobalStampPath(global), s, func(d string) error { return os.MkdirAll(d, 0o700) }))
}

func TestCheckStorage(t *testing.T) {
	phys := func(t *testing.T) string {
		d, err := filepath.EvalSymlinks(t.TempDir())
		require.NoError(t, err)
		return d
	}
	t.Run("no stamp warns", func(t *testing.T) {
		r := CheckStorage(resolve.Located{}, filepath.Join(phys(t), "g"))
		assert.Equal(t, "Storage", r.Name)
		assert.Equal(t, "WARN", r.Status)
		assert.Contains(t, r.Detail, "no layout stamp")
	})
	t.Run("current passes", func(t *testing.T) {
		g := filepath.Join(phys(t), "g")
		writeGlobalStamp(t, g, autorepair.Stamp{Version: autorepair.LayoutVersion, RepairedAt: "2026-11-09T10:00:00Z", Items: 4})
		r := CheckStorage(resolve.Located{}, g)
		assert.Equal(t, "PASS", r.Status)
		assert.Equal(t, "layout v6 (upgraded 2026-11-09T10:00:00Z, 4 items)", r.Detail)
	})
	t.Run("residuals are not a pass", func(t *testing.T) {
		g := filepath.Join(phys(t), "g")
		writeGlobalStamp(t, g, autorepair.Stamp{Version: autorepair.LayoutVersion, Residual: []autorepair.Residual{
			{Step: "round-decisions", ID: "m-1", Reason: "incomplete history"},
			{Step: "global-audit", ID: "s-1", Reason: "unreadable"},
		}})
		r := CheckStorage(resolve.Located{}, g)
		assert.Equal(t, "WARN", r.Status)
		assert.Contains(t, r.Detail, "2 condition(s) need action")
	})
	t.Run("old stamp warns", func(t *testing.T) {
		g := filepath.Join(phys(t), "g")
		writeGlobalStamp(t, g, autorepair.Stamp{Version: 4})
		assert.Equal(t, "WARN", CheckStorage(resolve.Located{}, g).Status)
	})
	t.Run("repository stamp missing warns", func(t *testing.T) {
		g := filepath.Join(phys(t), "g")
		writeGlobalStamp(t, g, autorepair.Stamp{Version: autorepair.LayoutVersion})
		store := phys(t)
		require.NoError(t, os.MkdirAll(filepath.Join(store, ".punt-labs", "ethos"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(store, resolve.ProjectEnabledFile), nil, 0o644))
		r := CheckStorage(resolve.Located{Store: store, Checkout: store}, g)
		assert.Equal(t, "WARN", r.Status)
		assert.Contains(t, r.Detail, "repository")
	})
	t.Run("personal stamp counts unless the project marker decides", func(t *testing.T) {
		g := filepath.Join(phys(t), "g")
		writeGlobalStamp(t, g, autorepair.Stamp{Version: autorepair.LayoutVersion, Items: 1})
		store := phys(t)
		loc := resolve.Located{Store: store, Checkout: store}
		p, err := loc.Layout()
		require.NoError(t, err)
		ensureDir := func(d string) error { return os.MkdirAll(d, 0o700) }
		path := autorepair.PersonalRepositoryStampPath(p)
		stamp := autorepair.Stamp{Version: autorepair.LayoutVersion, Items: 2}
		require.NoError(t, autorepair.WriteStamp(path, stamp, ensureDir))
		r := CheckStorage(loc, g)
		assert.Equal(t, "PASS", r.Status, "an off checkout expects no repository stamp, and reads none")
		assert.Contains(t, r.Detail, "1 items")
		require.NoError(t, os.WriteFile(filepath.Join(store, resolve.LocalEnabledFile), nil, 0o600))
		r = CheckStorage(loc, g)
		assert.Equal(t, "PASS", r.Status)
		assert.Contains(t, r.Detail, "3 items")

		stamp.Residual = []autorepair.Residual{{
			Step: "overlays", ID: "teammate/vox", Class: autorepair.ClassActionable,
			Reason: "overlay unreadable", Action: "check file permissions",
		}}
		require.NoError(t, autorepair.WriteStamp(path, stamp, ensureDir))
		r = CheckStorage(loc, g)
		assert.Equal(t, "WARN", r.Status)
		assert.Contains(t, r.Detail, "1 condition(s) need action")
		assert.Equal(t, []string{"action needed: overlays teammate/vox: overlay unreadable; check file permissions"}, r.Lines)

		projectMarker := filepath.Join(store, resolve.ProjectEnabledFile)
		require.NoError(t, ensureDir(filepath.Dir(projectMarker)))
		require.NoError(t, os.WriteFile(projectMarker, nil, 0o600))
		r = CheckStorage(loc, g)
		assert.Equal(t, "WARN", r.Status)
		assert.Contains(t, r.Detail, "no layout stamp for the repository store")
		assert.Empty(t, r.Lines)

		require.NoError(t, autorepair.WriteStamp(autorepair.RepositoryStampPath(p), autorepair.Stamp{
			Version: autorepair.LayoutVersion, Items: 4,
		}, ensureDir))
		r = CheckStorage(loc, g)
		assert.Equal(t, "PASS", r.Status)
		assert.Contains(t, r.Detail, "5 items")
	})
	t.Run("repository residuals count", func(t *testing.T) {
		g := filepath.Join(phys(t), "g")
		writeGlobalStamp(t, g, autorepair.Stamp{Version: autorepair.LayoutVersion, Items: 1})
		store := phys(t)
		rs := autorepair.Stamp{Version: autorepair.LayoutVersion, Items: 2, Residual: []autorepair.Residual{{Step: "x", ID: "y", Reason: "z"}}}
		markShared(t, store)
		path := filepath.Join(store, ".punt-labs", "local", "ethos", autorepair.StampName)
		require.NoError(t, autorepair.WriteStamp(path, rs, func(d string) error { return os.MkdirAll(d, 0o700) }))
		r := CheckStorage(resolve.Located{Store: store, Checkout: store}, g)
		assert.Equal(t, "WARN", r.Status)
		assert.Contains(t, r.Detail, "1 condition(s) need action")
	})
	t.Run("repository current sums items", func(t *testing.T) {
		g := filepath.Join(phys(t), "g")
		writeGlobalStamp(t, g, autorepair.Stamp{Version: autorepair.LayoutVersion, RepairedAt: "2026-11-09T10:00:00Z", Items: 1})
		store := phys(t)
		rs := autorepair.Stamp{Version: autorepair.LayoutVersion, RepairedAt: "2026-11-09T10:00:01Z", Items: 2}
		markShared(t, store)
		path := filepath.Join(store, ".punt-labs", "local", "ethos", autorepair.StampName)
		require.NoError(t, autorepair.WriteStamp(path, rs, func(d string) error { return os.MkdirAll(d, 0o700) }))
		r := CheckStorage(resolve.Located{Store: store, Checkout: store}, g)
		assert.Equal(t, "PASS", r.Status)
		assert.Contains(t, r.Detail, "3 items")
	})
}

// Windows is not a shipped target: Ensure compiles and does nothing there, so
// the row must not promise that the next command repairs anything.
func TestCheckStorageOnWindowsSaysNotSupported(t *testing.T) {
	old := storageGOOS
	storageGOOS = "windows"
	t.Cleanup(func() { storageGOOS = old })
	d, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	r := CheckStorage(resolve.Located{}, filepath.Join(d, "g"))
	assert.Equal(t, "WARN", r.Status)
	assert.Contains(t, r.Detail, "not supported")
	assert.NotContains(t, r.Detail, "repairs it")
}

// The row states what it found and points at the log; it never promises what a
// later command will do, because a step may defer.
func TestCheckStorageMessagesPromiseNothing(t *testing.T) {
	d, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	missing := CheckStorage(resolve.Located{}, filepath.Join(d, "g"))
	assert.Equal(t, "no layout stamp for the global store; see ~/.punt-labs/ethos/logs/ethos.log", missing.Detail)

	g := filepath.Join(d, "old")
	writeGlobalStamp(t, g, autorepair.Stamp{Version: 4})
	old := CheckStorage(resolve.Located{}, g)
	assert.Equal(t, "the global store is at layout v4, not v6; see ~/.punt-labs/ethos/logs/ethos.log", old.Detail)
}

// A repository whose only residuals are the final state of pre-v4.21 mission
// history must read PASS: WARN is for a condition a person can act on.
func TestCheckStorageSettledResidualsPass(t *testing.T) {
	d, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	g := filepath.Join(d, "g")
	writeGlobalStamp(t, g, autorepair.Stamp{Version: autorepair.LayoutVersion, Residual: []autorepair.Residual{
		{Step: "round-decisions", ID: "m-1", Reason: "incomplete legacy history, mission fenced from lifecycle writes"},
		{Step: "round-decisions", ID: "m-2", Reason: "incomplete legacy history, mission fenced from lifecycle writes"},
	}})
	r := CheckStorage(resolve.Located{}, g)
	assert.Equal(t, "PASS", r.Status)
	assert.Contains(t, r.Detail, "2 legacy missions fenced, no action needed")
}

func TestCheckStorageActionableWarnsWithAction(t *testing.T) {
	d, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	g := filepath.Join(d, "g")
	writeGlobalStamp(t, g, autorepair.Stamp{Version: autorepair.LayoutVersion, Residual: []autorepair.Residual{
		{Step: "round-decisions", ID: "m-1", Class: autorepair.ClassSettled, Reason: "incomplete legacy history, mission fenced from lifecycle writes"},
		{Step: "gitignore", ID: ".gitignore: .punt-labs/ethos/sessions", Class: autorepair.ClassActionable, Reason: ".gitignore line 7 ignores the sessions record directory; the line is safe to delete", Action: "delete line 7 of .gitignore"},
	}})
	r := CheckStorage(resolve.Located{}, g)
	assert.Equal(t, "WARN", r.Status)
	assert.Contains(t, r.Detail, "1 condition(s) need action")
	assert.Contains(t, r.Detail, ".gitignore line 7")
	assert.Contains(t, r.Detail, "safe to delete")
	assert.Contains(t, r.Detail, "delete line 7 of .gitignore", "the action is in the WARN")
	require.Len(t, r.Lines, 2)
	assert.True(t, strings.HasPrefix(r.Lines[0], "action needed: "))
	assert.True(t, strings.HasPrefix(r.Lines[1], "settled: "))
}

// A stamp written by an older binary has no class; the known fenced reason
// must read as settled so existing repositories pass without a re-repair.
func TestCheckStorageOldStampFencedPasses(t *testing.T) {
	d, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	g := filepath.Join(d, "g")
	raw := "version: 6\nresidual:\n- step: round-decisions\n  id: m-1\n  reason: incomplete legacy history, mission fenced from lifecycle writes\n"
	require.NoError(t, os.MkdirAll(g, 0o700))
	require.NoError(t, os.WriteFile(autorepair.GlobalStampPath(g), []byte(raw), 0o600))
	r := CheckStorage(resolve.Located{}, g)
	assert.Equal(t, "PASS", r.Status)
	assert.Contains(t, r.Detail, "1 legacy missions fenced, no action needed")
}

func TestResidualEffectiveClass(t *testing.T) {
	for _, c := range []struct {
		name string
		r    autorepair.Residual
		want autorepair.Class
	}{
		{"explicit wins", autorepair.Residual{Class: autorepair.ClassActionable, Step: "round-decisions", Reason: "x, mission fenced from lifecycle writes"}, autorepair.ClassActionable},
		{"old fenced", autorepair.Residual{Step: "round-decisions", Reason: "legacy evidence refused by redaction, mission fenced from lifecycle writes"}, autorepair.ClassSettled},
		{"old imported", autorepair.Residual{Step: "global-missions", Reason: "imported; global copy kept"}, autorepair.ClassSettled},
		{"old unloadable", autorepair.Residual{Step: "round-decisions", Reason: "contract cannot be loaded, mission fenced from lifecycle writes"}, autorepair.ClassActionable},
		{"old write failure", autorepair.Residual{Step: "round-decisions", Reason: "mission authority cannot be written, mission fenced from lifecycle writes"}, autorepair.ClassActionable},
		{"old other step", autorepair.Residual{Step: "sessions", Reason: "x, mission fenced from lifecycle writes"}, autorepair.ClassActionable},
		{"old unknown", autorepair.Residual{Step: "gitignore", Reason: "z"}, autorepair.ClassActionable},
	} {
		t.Run(c.name, func(t *testing.T) { assert.Equal(t, c.want, c.r.EffectiveClass()) })
	}
}

// A repository whose layout cannot be resolved must not PASS on the global
// stamp alone: its own stamp was not checked.
func TestCheckStorageLayoutErrorWarns(t *testing.T) {
	d, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	g := filepath.Join(d, "g")
	writeGlobalStamp(t, g, autorepair.Stamp{Version: autorepair.LayoutVersion})
	store := t.TempDir()
	loc := resolve.Located{Store: store, Checkout: store, ConfigErr: errors.New("record: must be blame or full")}
	r := CheckStorage(loc, g)
	assert.Equal(t, "WARN", r.Status)
	assert.Contains(t, r.Detail, "repository layout stamp not checked")
	assert.Contains(t, r.Detail, "record: must be blame or full")
}

// Every actionable residual names its action in the WARN; none hides behind a
// count.
func TestCheckStorageWarnNamesEveryAction(t *testing.T) {
	d, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	g := filepath.Join(d, "g")
	var rs []autorepair.Residual
	for _, id := range []string{"a", "b", "c", "d", "e"} {
		rs = append(rs, autorepair.Residual{Step: "gitignore", ID: id, Class: autorepair.ClassActionable, Reason: "reason-" + id, Action: "action-" + id})
	}
	writeGlobalStamp(t, g, autorepair.Stamp{Version: autorepair.LayoutVersion, Residual: rs})
	r := CheckStorage(resolve.Located{}, g)
	assert.Equal(t, "WARN", r.Status)
	for _, id := range []string{"a", "b", "c", "d", "e"} {
		assert.Contains(t, r.Detail, "reason-"+id)
		assert.Contains(t, r.Detail, "action-"+id)
	}
	assert.NotContains(t, r.Detail, "and 2 more")
}

// An old actionable residual with no action still names one.
func TestCheckStorageOldActionableGetsFallbackAction(t *testing.T) {
	d, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	g := filepath.Join(d, "g")
	raw := "version: 6\nresidual:\n- step: gitignore\n  id: x\n  reason: old thing\n"
	require.NoError(t, os.MkdirAll(g, 0o700))
	require.NoError(t, os.WriteFile(autorepair.GlobalStampPath(g), []byte(raw), 0o600))
	r := CheckStorage(resolve.Located{}, g)
	assert.Equal(t, "WARN", r.Status)
	assert.Contains(t, r.Detail, "ethos.log for step gitignore; clears when the condition no longer holds")
}

// A credential-shaped name in an action does not reach the screen even from a
// stamp another tool wrote.
func TestCheckStorageRedactsAction(t *testing.T) {
	d, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	g := filepath.Join(d, "g")
	const token = "ghp_abcdefghijklmnopqrstuvwxyz0123456789"
	raw := "version: 6\nresidual:\n- class: actionable\n  step: leftovers\n  id: x\n  reason: r\n  action: delete " + token + ".lock\n"
	require.NoError(t, os.MkdirAll(g, 0o700))
	require.NoError(t, os.WriteFile(autorepair.GlobalStampPath(g), []byte(raw), 0o600))
	r := CheckStorage(resolve.Located{}, g)
	assert.NotContains(t, r.Detail, token)
	for _, l := range r.Lines {
		assert.NotContains(t, l, token)
	}
}

// A repository-layout WARN still lists the global stamp's residuals under
// --verbose.
func TestCheckStorageLayoutWarnKeepsGlobalLines(t *testing.T) {
	d, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	g := filepath.Join(d, "g")
	writeGlobalStamp(t, g, autorepair.Stamp{Version: autorepair.LayoutVersion, Residual: []autorepair.Residual{
		{Step: "gitignore", ID: "x", Class: autorepair.ClassActionable, Reason: "r", Action: "do x"},
	}})
	store := t.TempDir()
	loc := resolve.Located{Store: store, Checkout: store, ConfigErr: errors.New("record: must be blame or full")}
	r := CheckStorage(loc, g)
	assert.Equal(t, "WARN", r.Status)
	require.Len(t, r.Lines, 1)
	assert.Contains(t, r.Lines[0], "do x")
}

// Where ethos is off, doctor must not ask the user to change the repository
// (TED-23, TED-37): a missing repository stamp and a missing ignore rule are
// the expected state, not a warning.
func TestChecksDoNotNudgeWhereEthosIsOff(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files []string
	}{
		{"never enabled", nil},
		{"opted out", []string{resolve.ProjectOptOutFile}},
		{"locally disabled", []string{resolve.ProjectEnabledFile, resolve.LocalDisabledFile}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := gitRepo(t)
			for _, rel := range tc.files {
				p := filepath.Join(root, filepath.FromSlash(rel))
				require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
				require.NoError(t, os.WriteFile(p, nil, 0o644))
			}
			g := filepath.Join(t.TempDir(), "g")
			writeGlobalStamp(t, g, autorepair.Stamp{Version: autorepair.LayoutVersion})
			real, err := filepath.EvalSymlinks(root)
			require.NoError(t, err)

			ext := CheckLocalExtNotTracked(real)
			assert.Equal(t, "PASS", ext.Status, ext.Detail)
			assert.Equal(t, "not enabled here", ext.Detail)
			st := CheckStorage(resolve.Located{Store: real, Checkout: real}, g)
			assert.Equal(t, "PASS", st.Status, st.Detail)
		})
	}
}

// Doctor asks the question the next repair asks (autorepair.RepairModeFor), so
// it never reports a stamp the next command will not write, and it reads the
// stamp the engine reads. Each state is a checkout with its stamps on disk.
func TestCheckStorageAgreesWithRepairInEveryState(t *testing.T) {
	phys := func(t *testing.T) string {
		d, err := filepath.EvalSymlinks(t.TempDir())
		require.NoError(t, err)
		return d
	}
	touch := func(t *testing.T, root, rel string) {
		p := filepath.Join(root, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, nil, 0o644))
	}
	ensureDir := func(d string) error { return os.MkdirAll(d, 0o700) }
	old := autorepair.Stamp{Version: autorepair.LayoutVersion - 1}
	current := autorepair.Stamp{Version: autorepair.LayoutVersion, Items: 1}
	actionable := autorepair.Stamp{Version: autorepair.LayoutVersion, Residual: []autorepair.Residual{{
		Step: "overlays", ID: "teammate/vox", Class: autorepair.ClassActionable,
		Reason: "overlay unreadable", Action: "check file permissions"}}}
	legacyBlock := "# ethos runtime (never track) — DES-058 live zone + mission locks\n.punt-labs/ethos/missions/*/log.jsonl\n"

	for _, tc := range []struct {
		name         string
		setup        func(t *testing.T, checkout string)
		shared, pers *autorepair.Stamp
		mode         autorepair.RepairMode
		status       string
		contains     string
	}{
		{"opted out, old shared stamp", func(t *testing.T, c string) { touch(t, c, resolve.ProjectOptOutFile) },
			&old, nil, autorepair.RepairOff, "PASS", ""},
		{"locally disabled, old shared stamp", func(t *testing.T, c string) { touch(t, c, resolve.LocalDisabledFile) },
			&old, nil, autorepair.RepairOff, "PASS", ""},
		{"opted out with a legacy block and no stamp", func(t *testing.T, c string) {
			touch(t, c, resolve.ProjectOptOutFile)
			require.NoError(t, os.WriteFile(filepath.Join(c, ".gitignore"), []byte(legacyBlock), 0o644))
		}, nil, nil, autorepair.RepairOff, "PASS", ""},
		{"personal, old shared stamp, actionable personal stamp", func(t *testing.T, c string) { touch(t, c, resolve.LocalEnabledFile) },
			&old, &actionable, autorepair.RepairPersonal, "WARN", "overlay unreadable"},
		{"personal, old shared stamp, current personal stamp", func(t *testing.T, c string) { touch(t, c, resolve.LocalEnabledFile) },
			&old, &current, autorepair.RepairPersonal, "PASS", ""},
		{"personal, current shared stamp wins", func(t *testing.T, c string) { touch(t, c, resolve.LocalEnabledFile) },
			&current, &actionable, autorepair.RepairPersonal, "PASS", ""},
		{"shared, no stamp", func(t *testing.T, c string) { touch(t, c, resolve.ProjectEnabledFile) },
			nil, nil, autorepair.RepairFull, "WARN", "no layout stamp for the repository store"},
		{"shared, current stamp", func(t *testing.T, c string) { touch(t, c, resolve.ProjectEnabledFile) },
			&current, nil, autorepair.RepairFull, "PASS", ""},
		{"no marker, legacy block, no stamp", func(t *testing.T, c string) {
			require.NoError(t, os.WriteFile(filepath.Join(c, ".gitignore"), []byte(legacyBlock), 0o644))
		}, nil, nil, autorepair.RepairFull, "WARN", "no layout stamp for the repository store"},
	} {
		for _, linked := range []bool{false, true} {
			name := tc.name
			if linked {
				name += " (linked worktree)"
			}
			t.Run(name, func(t *testing.T) {
				store := phys(t)
				checkout := store
				if linked {
					checkout = phys(t) // markers live in the checkout, stamps in the store
				}
				tc.setup(t, checkout)
				// The engine serves a store only once it has a .punt-labs directory.
				require.NoError(t, os.MkdirAll(filepath.Join(store, ".punt-labs"), 0o755))
				mode, err := autorepair.RepairModeFor(checkout)
				require.NoError(t, err)
				require.Equal(t, tc.mode, mode, "the repair decision for this state")
				g := filepath.Join(phys(t), "g")
				writeGlobalStamp(t, g, autorepair.Stamp{Version: autorepair.LayoutVersion})
				loc := resolve.Located{Store: store, Checkout: checkout}
				p, err := loc.Layout()
				require.NoError(t, err)
				if tc.shared != nil {
					require.NoError(t, autorepair.WriteStamp(autorepair.RepositoryStampPath(p), *tc.shared, ensureDir))
				}
				if tc.pers != nil {
					require.NoError(t, autorepair.WriteStamp(autorepair.PersonalRepositoryStampPath(p), *tc.pers, ensureDir))
				}
				r := CheckStorage(loc, g)
				assert.Equal(t, tc.status, r.Status, r.Detail)
				assert.Contains(t, r.Detail, tc.contains)
			})
		}
	}
}

// When the enablement state cannot be read, the command gate skips the
// repository pass; doctor says so as a FAIL naming the cause, and never falls
// back to expecting a stamp.
func TestCheckStorageFailsWhenTheEnablementStateCannotBeRead(t *testing.T) {
	d, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	g := filepath.Join(d, "g")
	writeGlobalStamp(t, g, autorepair.Stamp{Version: autorepair.LayoutVersion})
	store := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(store, resolve.ProjectEnabledFile), 0o755)) // a directory, not a marker
	_, merr := autorepair.RepairModeFor(store)
	require.Error(t, merr)

	r := CheckStorage(resolve.Located{Store: store, Checkout: store}, g)
	assert.Equal(t, "FAIL", r.Status)
	assert.Contains(t, r.Detail, resolve.ProjectEnabledFile)
}

// A current clean stamp records what the repair found; it does not see what
// the repository is like now. Doctor adds the live checks, so a negation that
// defeats the ignore rule, or a local-zone file the index tracks, shows even
// when the stamp is clean.
func TestCheckStorageShowsLiveGuardResiduals(t *testing.T) {
	git := func(t *testing.T, dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
	}
	setup := func(t *testing.T) (resolve.Located, string) {
		d, err := filepath.EvalSymlinks(t.TempDir())
		require.NoError(t, err)
		repo := filepath.Join(d, "repo")
		require.NoError(t, os.MkdirAll(filepath.Join(repo, ".punt-labs", "ethos"), 0o755))
		git(t, repo, "init", "-q", "-b", "main")
		require.NoError(t, os.WriteFile(filepath.Join(repo, resolve.ProjectEnabledFile), nil, 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(repo, ".gitignore"), []byte(".punt-labs/local/\n"), 0o644))
		g := filepath.Join(d, "g")
		writeGlobalStamp(t, g, autorepair.Stamp{Version: autorepair.LayoutVersion})
		loc := resolve.Located{Store: repo, Checkout: repo}
		p, perr := loc.Layout()
		require.NoError(t, perr)
		require.NoError(t, autorepair.WriteStamp(autorepair.RepositoryStampPath(p), autorepair.Stamp{Version: autorepair.LayoutVersion}, func(d string) error { return os.MkdirAll(d, 0o700) }))
		return loc, g
	}
	t.Run("clean", func(t *testing.T) {
		loc, g := setup(t)
		assert.Equal(t, "PASS", CheckStorage(loc, g).Status)
	})
	t.Run("a negation defeats the ignore rule", func(t *testing.T) {
		loc, g := setup(t)
		require.NoError(t, os.WriteFile(filepath.Join(loc.Checkout, ".punt-labs", ".gitignore"), []byte("!local/\n"), 0o644))
		r := CheckStorage(loc, g)
		assert.Equal(t, "WARN", r.Status, r.Detail)
		assert.Contains(t, r.Detail, "not ignored")
	})
	t.Run("the index tracks a local-zone file", func(t *testing.T) {
		loc, g := setup(t)
		f := filepath.Join(loc.Checkout, ".punt-labs", "local", "ethos", "state.txt")
		require.NoError(t, os.MkdirAll(filepath.Dir(f), 0o755))
		require.NoError(t, os.WriteFile(f, []byte("x\n"), 0o600))
		git(t, loc.Checkout, "add", "-f", "--", ".punt-labs/local/ethos/state.txt")
		r := CheckStorage(loc, g)
		assert.Equal(t, "WARN", r.Status, r.Detail)
		assert.Contains(t, r.Detail, "tracks")
	})
}

// A personal checkout is protected by .git/info/exclude, which ethos writes
// there and no tracked file carries. Doctor accepts that protection.
func TestCheckStorageAcceptsAPersonalExclude(t *testing.T) {
	d, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	repo := filepath.Join(d, "repo")
	require.NoError(t, os.MkdirAll(filepath.Join(repo, filepath.Dir(resolve.LocalEnabledFile)), 0o755))
	out, gerr := exec.Command("git", "init", "-q", "-b", "main", repo).CombinedOutput()
	require.NoError(t, gerr, string(out))
	require.NoError(t, os.WriteFile(filepath.Join(repo, resolve.LocalEnabledFile), nil, 0o644))
	exclude := filepath.Join(repo, ".git", "info", "exclude")
	require.NoError(t, os.MkdirAll(filepath.Dir(exclude), 0o755))
	require.NoError(t, os.WriteFile(exclude, []byte("/.punt-labs/local/\n"), 0o644))
	g := filepath.Join(d, "g")
	writeGlobalStamp(t, g, autorepair.Stamp{Version: autorepair.LayoutVersion})
	loc := resolve.Located{Store: repo, Checkout: repo}
	p, perr := loc.Layout()
	require.NoError(t, perr)
	require.NoError(t, autorepair.WriteStamp(autorepair.RepositoryStampPath(p), autorepair.Stamp{Version: autorepair.LayoutVersion}, func(d string) error { return os.MkdirAll(d, 0o700) }))

	r := CheckStorage(loc, g)
	assert.Equal(t, "PASS", r.Status, r.Detail)
}

// A stale stamp does not hide a live finding: doctor names both the layout
// version and the un-ignored local zone.
func TestCheckStorageNamesLiveResidualsBesideAStaleStamp(t *testing.T) {
	d, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	repo := filepath.Join(d, "repo")
	require.NoError(t, os.MkdirAll(filepath.Join(repo, ".punt-labs", "ethos"), 0o755))
	out, gerr := exec.Command("git", "init", "-q", "-b", "main", repo).CombinedOutput()
	require.NoError(t, gerr, string(out))
	require.NoError(t, os.WriteFile(filepath.Join(repo, resolve.ProjectEnabledFile), nil, 0o644))
	// A nested rule un-ignores the local zone.
	require.NoError(t, os.WriteFile(filepath.Join(repo, ".punt-labs", ".gitignore"), []byte("!local/\n"), 0o644))
	g := filepath.Join(d, "g")
	writeGlobalStamp(t, g, autorepair.Stamp{Version: autorepair.LayoutVersion - 1})

	r := CheckStorage(resolve.Located{Store: repo, Checkout: repo}, g)
	assert.Equal(t, "WARN", r.Status)
	assert.Contains(t, r.Detail, "layout v", "the stale stamp is named")
	assert.Contains(t, r.Detail, "local zone is not ignored", "the live finding is named too")
}

// Where the store has no .punt-labs directory the engine serves no repository
// and writes no repository stamp, so doctor expects none. A linked worktree
// enabled personally beside a main checkout that never used ethos is such a
// case.
func TestCheckStorageExpectsNoStampWhereTheEngineServesNoRepository(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	base, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	main, wt := filepath.Join(base, "main"), filepath.Join(base, "wt")
	require.NoError(t, os.MkdirAll(main, 0o755))
	git := func(args ...string) {
		out, gerr := exec.Command("git", append([]string{"-C", main, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...).CombinedOutput()
		require.NoError(t, gerr, string(out))
	}
	git("init", "-q", "-b", "main")
	git("commit", "-q", "--allow-empty", "-m", "init")
	git("worktree", "add", "-q", wt)
	_, err = enable.EnableLocal(wt, false)
	require.NoError(t, err)
	g := filepath.Join(base, "global")
	writeGlobalStamp(t, g, autorepair.Stamp{Version: autorepair.LayoutVersion})

	r := CheckStorage(resolve.Located{Store: main, Checkout: wt}, g)
	assert.NotContains(t, r.Detail, "no layout stamp for the repository store")
	assert.Equal(t, "PASS", r.Status, r.Detail)
}
