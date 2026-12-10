package enable

import (
	"strings"
	"testing"
)

// TestSetupTroubleshootingHookRemedy pins the deposited setup guide's
// remedy for failing seal and trailer hook checks.
//
// SessionStart and the storage upgrade call RefreshHooksTo, which repairs a
// stale or missing section only in a project-enabled repo whose hooks sit in
// a private hooks directory. It skips a shared or tracked core.hooksPath, a
// hook symlinked into the work tree, and a malformed hook (refresh.go).
// `ethos enable --scope project` passes allowTracked and rewrites those too;
// personal `ethos enable` installs no hooks at all. The entry must send the
// agent to the explicit command and a doctor rerun, and must state the real
// limits of the automatic repair rather than either promising it (an older
// guide said the upgrade "reinstalls" the hooks) or denying it outright.
func TestSetupTroubleshootingHookRemedy(t *testing.T) {
	guide := string(Setup)
	_, after, found := strings.Cut(guide, "\n## Troubleshooting for the agent\n")
	if !found {
		t.Fatal("setup guide must keep its Troubleshooting for the agent section")
	}
	section, _, _ := strings.Cut(after, "\n## ")

	var entry string
	for _, item := range strings.Split(section, "\n- ") {
		if strings.Contains(item, "Seal hook") && strings.Contains(item, "Trailer hook") {
			entry = item
			break
		}
	}
	if entry == "" {
		t.Fatalf("no troubleshooting entry names the Seal hook and Trailer hook doctor checks:\n%s", section)
	}
	entry = strings.Join(strings.Fields(entry), " ")

	for _, want := range []string{
		// The four doctor rows (doctor.go: "Audit "+ShortName+" hook" and
		// Name+" currency").
		`"Audit seal hook"`,
		`"Audit trailer hook"`,
		`"Seal hook currency"`,
		`"Trailer hook currency"`,
		// The remedy and its proof.
		"run `ethos enable --scope project` in the affected checkout",
		"rerun `ethos doctor`",
		// The limits of the automatic repair, one per RefreshHooksTo skip.
		"shared or tracked `core.hooksPath`",
		"symlinked into the work tree",
		"malformed",
		"project-enabled",
		"Personal `ethos enable` installs no Git hooks",
	} {
		if !strings.Contains(entry, want) {
			t.Errorf("hook troubleshooting entry must contain %q; got:\n%s", want, entry)
		}
	}
	for _, banned := range []string{
		"reinstalls the audit-seal",
		"does not install or rewrite Git hooks",
		"never rewrites Git hooks",
	} {
		if strings.Contains(entry, banned) {
			t.Errorf("hook troubleshooting entry misstates the automatic repair with %q; got:\n%s", banned, entry)
		}
	}
}
