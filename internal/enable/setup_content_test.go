package enable

import (
	"strings"
	"testing"
)

// TestSetupTroubleshootingHookRemedy pins the deposited setup guide's
// remedy for failing seal and trailer hook checks. The automatic storage
// upgrade never rewrites Git hooks, and personal `ethos enable` installs
// none, so the only remedy is `ethos enable --scope project` followed by a
// doctor rerun that proves the hooks now pass. An older guide told agents
// the storage upgrade would reinstall the hooks; agents then waited for a
// repair that never came while doctor kept failing hook currency.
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
		"currency",
		"run `ethos enable --scope project` in the affected checkout",
		"rerun `ethos doctor`",
		"does not",
	} {
		if !strings.Contains(entry, want) {
			t.Errorf("hook troubleshooting entry must contain %q; got:\n%s", want, entry)
		}
	}
	if strings.Contains(entry, "reinstalls the audit-seal") {
		t.Errorf("hook troubleshooting entry must not promise the storage upgrade reinstalls hooks; got:\n%s", entry)
	}
}
