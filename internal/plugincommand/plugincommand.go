// Package plugincommand names the slash commands ethos ships through its
// Claude Code plugin (plugin/commands/<name>.md), so usage capture can count a
// typed /ethos:<name> without recording anything a person typed after it.
//
// The set is a literal, not a runtime read of plugin/commands/, because an
// installed binary has no plugin directory beside it. TestCommandsMatchPluginDir
// keeps the literal in sync with the plugin/commands/ tree.
package plugincommand

// commands is the authoritative set of ethos-plugin slash command names. The
// development plugin's <name>-dev.md files are the same commands under the
// ethos-dev: prefix and are not separate names.
var commands = map[string]bool{
	"disable":       true,
	"enable":        true,
	"ext":           true,
	"identity":      true,
	"personality":   true,
	"role":          true,
	"session":       true,
	"talent":        true,
	"team":          true,
	"writing-style": true,
}

// Is reports whether name is a slash command ethos ships through its plugin.
func Is(name string) bool {
	return commands[name]
}

// Names returns the ethos-plugin slash command names. The slice is a fresh copy
// the caller may sort or mutate; order is unspecified.
func Names() []string {
	out := make([]string, 0, len(commands))
	for name := range commands {
		out = append(out, name)
	}
	return out
}
