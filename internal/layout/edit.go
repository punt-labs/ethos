package layout

import "os"

// FileEdit is what one locked read-modify-write did to a file. The writer fills
// it while it holds the file's lock, so Before and After are the bytes that
// were read and the bytes that were written, never a later re-read. A rollback
// uses them to restore the file only while it still holds After.
type FileEdit struct {
	Path    string // the file written (a link's resolved target)
	Changed bool   // false when nothing was written
	// Unverified: the rename succeeded but the directory it landed in could not
	// be confirmed afterwards (Changed is true).
	Unverified bool
	Existed    bool        // the file existed before the edit
	Mode       os.FileMode // its permission bits before the edit, when it existed
	Installed  os.FileMode // the permission bits the writer installed, read inside its locked edit
	Before     []byte
	After      []byte
}
