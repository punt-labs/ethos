package claudesettings

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// DeregisterEdit returns what it read and wrote, so a caller can roll it back.
func TestDeregisterEditReturnsTheRemovalAsAnEdit(t *testing.T) {
	root := t.TempDir()
	body := `{"permissions":{"allow":["Read","Bash(t:*)"]}}`
	path := writeSettings(t, root, body)
	removed, _, edit, err := DeregisterEdit(root, rules, nil, policy(t, root))
	if err != nil || !slices.Equal(removed, []string{"Bash(t:*)"}) {
		t.Fatalf("DeregisterEdit = %v, %v", removed, err)
	}
	if !edit.Changed || !edit.Existed || edit.Path != path || string(edit.Before) != body {
		t.Errorf("edit = %+v, want a changed edit of %s that read the original", edit, path)
	}
	if string(edit.After) != readString(t, path) {
		t.Errorf("edit.After = %q, file holds %q", edit.After, readString(t, path))
	}
}

// With nothing to remove the edit names the path and records no change.
func TestDeregisterEditWithNothingToRemoveChangesNothing(t *testing.T) {
	root := t.TempDir()
	path := writeSettings(t, root, `{"permissions":{"allow":["Read"]}}`)
	removed, _, edit, err := DeregisterEdit(root, rules, nil, policy(t, root))
	if err != nil || len(removed) != 0 || edit.Changed {
		t.Fatalf("DeregisterEdit = %v, %+v, %v", removed, edit, err)
	}
	if edit.Path != path {
		t.Errorf("edit.Path = %q, want %q", edit.Path, path)
	}
}

func TestDeregisterEditWithoutAFileCreatesNothing(t *testing.T) {
	root := t.TempDir()
	_, _, edit, err := DeregisterEdit(root, rules, nil, policy(t, root))
	if err != nil || edit.Changed || edit.Path != filepath.Join(root, ".claude", "settings.json") {
		t.Fatalf("DeregisterEdit = %+v, %v", edit, err)
	}
	if _, serr := os.Stat(filepath.Join(root, ".claude")); !os.IsNotExist(serr) {
		t.Error(".claude/ created by a no-op disable")
	}
}

// A file that cannot be parsed is refused, untouched.
func TestDeregisterEditRefusesAnUnparseableFile(t *testing.T) {
	root := t.TempDir()
	path := writeSettings(t, root, `{not json`)
	_, _, edit, err := DeregisterEdit(root, rules, nil, policy(t, root))
	if err == nil || edit.Changed {
		t.Fatalf("DeregisterEdit = %+v, %v, want a refusal", edit, err)
	}
	if got := readString(t, path); got != `{not json` {
		t.Errorf("file changed: %q", got)
	}
}

// An edit reports the permission bits it installed: the file's own, or 0644 for a new file.
func TestEditsReportTheModeTheyInstalled(t *testing.T) {
	root := t.TempDir()
	path := writeSettings(t, root, `{"permissions":{"allow":["Read"]}}`)
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, edit, err := RegisterEdit(root, rules, nil, policy(t, root))
	if err != nil || edit.Installed != 0o600 {
		t.Fatalf("RegisterEdit = %+v, %v, want Installed 0600", edit, err)
	}
	fresh := t.TempDir()
	_, _, created, err := RegisterEdit(fresh, rules, nil, policy(t, fresh))
	if err != nil || created.Installed != 0o644 {
		t.Fatalf("RegisterEdit new = %+v, %v, want Installed 0644", created, err)
	}
}
