//go:build windows

package auditimport

// Go has no portable Windows directory-fsync equivalent; this matches the other
// persistence code in the repository: the payload Sync is still required.
func syncDirectory(string) error { return nil }
