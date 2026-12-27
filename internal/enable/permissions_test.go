package enable

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestPermissionRulesCoverCLIMCPAndEveryGrantedCommand(t *testing.T) {
	wantAsk := []string{
		"Bash(ethos setup:*)",
		"Bash(ethos seed:*)",
		"Bash(ethos uninstall:*)",
		"Bash(ethos enable:*)",
		"Bash(ethos disable:*)",
		"Bash(ethos serve:*)",
		"Bash(ethos hook:*)",
		"Bash(ethos import:*)",
		"Bash(ethos export:*)",
		"Bash(ethos adr:*)",
		"Bash(ethos audit:*)",
		"Bash(ethos ext:*)",
		"Bash(ethos identity:*)",
		"Bash(ethos mission:*)",
		"Bash(ethos personality:*)",
		"Bash(ethos role:*)",
		"Bash(ethos session:*)",
		"Bash(ethos talent:*)",
		"Bash(ethos team:*)",
		"Bash(ethos vendor:*)",
		"Bash(ethos writing-style:*)",
		"mcp__plugin_ethos_self__adr",
		"mcp__plugin_ethos_self__ext",
		"mcp__plugin_ethos_self__identity",
		"mcp__plugin_ethos_self__mission",
		"mcp__plugin_ethos_self__personality",
		"mcp__plugin_ethos_self__role",
		"mcp__plugin_ethos_self__session",
		"mcp__plugin_ethos_self__talent",
		"mcp__plugin_ethos_self__team",
		"mcp__plugin_ethos_self__vendor",
		"mcp__plugin_ethos_self__writing_style",
		// Older enables granted one Skill rule per slash command and per
		// plugin skill of the time. The list is frozen: disable must withdraw
		// each rule after its command or skill has left the plugin.
		"Skill(ethos:ext)",
		"Skill(ethos:identity)",
		"Skill(ethos:personality)",
		"Skill(ethos:role)",
		"Skill(ethos:session)",
		"Skill(ethos:talent)",
		"Skill(ethos:team)",
		"Skill(ethos:writing-style)",
		"Skill(ethos:baseline-ops)",
		"Skill(ethos:create-from-project)", // msgguard: allow permission rule value, never printed
		"Skill(ethos:gstack-debug)",
		"Skill(ethos:gstack-design)",
		"Skill(ethos:gstack-plan)",
		"Skill(ethos:gstack-qa)",
		"Skill(ethos:gstack-review)",
		"Skill(ethos:gstack-ship)",
		"Skill(ethos:mission)",
		"Skill(ethos:optimize-team)",
	}
	wantAllow := []string{"Bash(ethos:*)", "mcp__plugin_ethos_self__*", "Skill(ethos:*)"}
	if !slices.Equal(PermissionRules["allow"], wantAllow) {
		t.Errorf("PermissionRules[allow] = %v, want %v", PermissionRules["allow"], wantAllow)
	}
	if got := PermissionRules["ask"]; len(got) != 0 {
		t.Errorf("new Ethos grants must not add ask rules: %v", got)
	}
	gotAsk := slices.Clone(legacyPermissionRules["ask"])
	wantAsk = append(wantAsk, "Bash(ethos -*)")
	slices.Sort(gotAsk)
	slices.Sort(wantAsk)
	if !slices.Equal(gotAsk, wantAsk) {
		t.Errorf("legacyPermissionRules[ask] = %v, want %v", gotAsk, wantAsk)
	}
	for _, rules := range PermissionRules {
		for _, rule := range rules {
			if strings.Contains(rule, "-dev") {
				t.Errorf("dev rule granted: %s", rule)
			}
		}
	}
}

func TestProjectSettingsDoNotPromptForEthos(t *testing.T) {
	settings := filepath.Join("..", "..", ".claude", "settings.json")
	for _, rule := range permissionList(t, settings, "ask") {
		if strings.HasPrefix(rule, "Bash(ethos ") || strings.HasPrefix(rule, "Skill(ethos:") ||
			strings.HasPrefix(rule, "mcp__plugin_ethos_self__") {
			t.Errorf("project settings still prompt for %s", rule)
		}
	}
}

func TestEnableDisableRoundTripsPermissionRules(t *testing.T) {
	dir := gitRepo(t)
	settings := filepath.Join(dir, ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(settings), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settings, []byte(`{"permissions":{"allow":["Read"]}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	enabled, err := Enable(dir)
	if err != nil {
		t.Fatalf("Enable: %v", err)
	}
	if !slices.ContainsFunc(enabled.Steps, func(s StepResult) bool {
		return s.Step == "permissions" && strings.Contains(s.Detail, "allow: Bash(ethos:*)") &&
			!strings.Contains(s.Detail, "ask:")
	}) {
		t.Errorf("enable report should list allows without asks: %+v", enabled.Steps)
	}
	if got, want := permissionList(t, settings, "allow"), []string{"Bash(ethos:*)", "Read", "Skill(ethos:*)", "mcp__plugin_ethos_self__*"}; !slices.Equal(got, want) {
		t.Errorf("after enable allow = %v, want %v", got, want)
	}
	if got := permissionList(t, settings, "ask"); !slices.Equal(got, PermissionRules["ask"]) {
		t.Errorf("after enable ask = %v, want %v", got, PermissionRules["ask"])
	}
	rep, err := Disable(dir, false)
	if err != nil {
		t.Fatalf("Disable: %v", err)
	}
	if got := permissionList(t, settings, "allow"); !slices.Equal(got, []string{"Read"}) {
		t.Errorf("after disable allow = %v, want [Read]", got)
	}
	if got := permissionList(t, settings, "ask"); len(got) != 0 {
		t.Errorf("after disable ask = %v, want []", got)
	}
	if !slices.ContainsFunc(rep.Steps, func(s StepResult) bool { return s.Step == "permissions" && s.Status == "done" }) {
		t.Errorf("disable report has no permissions step: %+v", rep.Steps)
	}
}

func TestEnableRefusesMalformedSettingsUntouched(t *testing.T) {
	dir := gitRepo(t)
	settings := filepath.Join(dir, ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(settings), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settings, []byte("{nope"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Enable(dir); err == nil {
		t.Fatal("Enable succeeded on a malformed settings.json")
	}
	if got := readFile(t, settings); got != "{nope" {
		t.Errorf("settings.json changed: %q", got)
	}
	for _, path := range []string{
		filepath.Join(dir, ".punt-labs", "ethos", "enabled"),
		filepath.Join(dir, ".punt-labs", "ethos", "CLAUDE.md"),
	} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("failed enable wrote %s", path)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "CLAUDE.md")); !os.IsNotExist(err) {
		t.Error("failed enable created CLAUDE.md")
	}
}

func TestRefusedDisableLeavesTheRepoEnabled(t *testing.T) {
	dir := gitRepo(t)
	if _, err := Enable(dir); err != nil {
		t.Fatalf("Enable: %v", err)
	}
	claudeMD := readFile(t, filepath.Join(dir, "CLAUDE.md"))
	settings := filepath.Join(dir, ".claude", "settings.json")
	if err := os.WriteFile(settings, []byte("{nope"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Disable(dir, false); err == nil {
		t.Fatal("Disable succeeded on a malformed settings.json")
	}
	if got := readFile(t, filepath.Join(dir, "CLAUDE.md")); got != claudeMD {
		t.Errorf("CLAUDE.md changed by a refused disable: %q", got)
	}
}

func permissionList(t *testing.T, path, tier string) []string {
	t.Helper()
	var doc struct {
		Permissions map[string][]string `json:"permissions"`
	}
	if err := json.Unmarshal([]byte(readFile(t, path)), &doc); err != nil {
		t.Fatal(err)
	}
	return doc.Permissions[tier]
}

func TestEnableAndDisableStripTheRetiredFlagRule(t *testing.T) {
	for _, verb := range []string{"enable", "disable"} {
		t.Run(verb, func(t *testing.T) {
			dir := gitRepo(t)
			if verb == "disable" {
				if _, err := Enable(dir); err != nil {
					t.Fatalf("Enable: %v", err)
				}
			}
			settings := filepath.Join(dir, ".claude", "settings.json")
			if err := os.MkdirAll(filepath.Dir(settings), 0o755); err != nil {
				t.Fatal(err)
			}
			seed := `{"permissions":{"ask":["Bash(ls:*)","Bash(ethos -*)","Bash(ethos setup:*)","mcp__plugin_ethos_self__mission","Skill(ethos:optimize-team)","Skill(ethos:gstack-plan)","Skill(ethos:identity)"],"deny":["Bash(git push --force:*)"]}}`
			if err := os.WriteFile(settings, []byte(seed), 0o644); err != nil {
				t.Fatal(err)
			}
			var err error
			if verb == "enable" {
				_, err = Enable(dir)
			} else {
				_, err = Disable(dir, true)
			}
			if err != nil {
				t.Fatalf("%s: %v", verb, err)
			}
			ask := permissionList(t, settings, "ask")
			if !slices.Equal(ask, []string{"Bash(ls:*)"}) {
				t.Errorf("after %s ask still holds the retired rule: %v", verb, ask)
			}
			if !slices.Contains(ask, "Bash(ls:*)") {
				t.Errorf("after %s ask lost an unrelated rule: %v", verb, ask)
			}
			if deny := permissionList(t, settings, "deny"); !slices.Equal(deny, []string{"Bash(git push --force:*)"}) {
				t.Errorf("after %s deny changed: %v", verb, deny)
			}
		})
	}
}

func TestDisableRemovesCurrentAndRetiredRulesInOneSet(t *testing.T) {
	if !slices.Contains(disableRules["ask"], "Bash(ethos -*)") {
		t.Errorf("disable set lacks the retired rule: %v", disableRules["ask"])
	}
	if !slices.Equal(disableRules["allow"], PermissionRules["allow"]) {
		t.Errorf("disable allow = %v, want %v", disableRules["allow"], PermissionRules["allow"])
	}
	for _, rule := range legacyPermissionRules["ask"] {
		if !slices.Contains(disableRules["ask"], rule) {
			t.Errorf("disable set lacks %s", rule)
		}
	}
}

func envMap(t *testing.T, path string) map[string]string {
	t.Helper()
	var doc struct {
		Env map[string]string `json:"env"`
	}
	if err := json.Unmarshal([]byte(readFile(t, path)), &doc); err != nil {
		t.Fatal(err)
	}
	return doc.Env
}

// TED-25: enable adds permission entries only. An env block is not among the
// entries the standard lets a tool register, so neither scope writes one.
func TestEnableWritesNoEnvBlock(t *testing.T) {
	dir := gitRepo(t)
	rep, err := Enable(dir)
	if err != nil {
		t.Fatalf("Enable: %v", err)
	}
	if slices.ContainsFunc(rep.Steps, func(s StepResult) bool { return s.Step == "env" }) {
		t.Errorf("enable report has an env step: %+v", rep.Steps)
	}
	if got := envMap(t, filepath.Join(dir, ".claude", "settings.json")); len(got) != 0 {
		t.Errorf("project enable wrote env = %v, want none", got)
	}

	local := gitRepo(t)
	if err := os.WriteFile(filepath.Join(local, ".gitignore"), []byte(".punt-labs/local/\nCLAUDE.local.md\n.claude/settings.local.json\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := EnableLocal(local, false); err != nil {
		t.Fatalf("EnableLocal: %v", err)
	}
	if got := envMap(t, filepath.Join(local, ".claude", "settings.local.json")); len(got) != 0 {
		t.Errorf("personal enable wrote env = %v, want none", got)
	}
}

// Older ethos wrote env.GIT_OPTIONAL_LOCKS="0"; disable still withdraws it.
func TestDisableRemovesLegacyGitOptionalLocksEnv(t *testing.T) {
	dir := gitRepo(t)
	settings := filepath.Join(dir, ".claude", "settings.json")
	if _, err := Enable(dir); err != nil {
		t.Fatalf("Enable: %v", err)
	}
	legacy := `{"permissions":{"allow":["Bash(ethos:*)"]},"env":{"GIT_OPTIONAL_LOCKS":"0"}}`
	if err := os.WriteFile(settings, []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	disabled, err := Disable(dir, false)
	if err != nil {
		t.Fatalf("Disable: %v", err)
	}
	if !slices.ContainsFunc(disabled.Steps, func(s StepResult) bool {
		return s.Step == "env" && s.Status == "done" && strings.Contains(s.Detail, "GIT_OPTIONAL_LOCKS=0")
	}) {
		t.Errorf("disable report missing env step: %+v", disabled.Steps)
	}
	if got := envMap(t, settings); len(got) != 0 {
		t.Errorf("after disable env = %v, want empty", got)
	}
}

// Enable writes no env block and no longer reads one, so a malformed env must
// not make disable refuse: it is left alone, the ethos rules are still removed,
// and the report warns.
func TestDisableToleratesMalformedEnvBlock(t *testing.T) {
	for name, body := range map[string]string{
		"env not an object": `{"permissions":{"allow":["Bash(ethos:*)"]},"env":"oops"}`,
		"key not a string":  `{"permissions":{"allow":["Bash(ethos:*)"]},"env":{"GIT_OPTIONAL_LOCKS":0}}`,
	} {
		t.Run(name, func(t *testing.T) {
			dir := gitRepo(t)
			settings := filepath.Join(dir, ".claude", "settings.json")
			if _, err := Enable(dir); err != nil {
				t.Fatalf("Enable: %v", err)
			}
			if err := os.WriteFile(settings, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
			rep, err := Disable(dir, false)
			if err != nil {
				t.Fatalf("Disable refused on a malformed env block: %v", err)
			}
			got := readFile(t, settings)
			if strings.Contains(got, "Bash(ethos:*)") {
				t.Errorf("ethos rule not removed: %s", got)
			}
			if !strings.Contains(got, `"env"`) {
				t.Errorf("malformed env was not left alone: %s", got)
			}
			if !strings.Contains(strings.Join(rep.Warnings, "\n"), "env") {
				t.Errorf("no warning about the env block: %v", rep.Warnings)
			}
		})
	}
}

func TestEnablePreservesUserGitOptionalLocksOverride(t *testing.T) {
	dir := gitRepo(t)
	settings := filepath.Join(dir, ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(settings), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settings, []byte(`{"env":{"GIT_OPTIONAL_LOCKS":"1"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Enable(dir); err != nil {
		t.Fatalf("Enable: %v", err)
	}
	if got := envMap(t, settings)["GIT_OPTIONAL_LOCKS"]; got != "1" {
		t.Errorf("after enable env.GIT_OPTIONAL_LOCKS = %q, want user override %q", got, "1")
	}
	if _, err := Disable(dir, false); err != nil {
		t.Fatalf("Disable: %v", err)
	}
	if got := envMap(t, settings)["GIT_OPTIONAL_LOCKS"]; got != "1" {
		t.Errorf("after disable env.GIT_OPTIONAL_LOCKS = %q, want user override %q", got, "1")
	}
}
