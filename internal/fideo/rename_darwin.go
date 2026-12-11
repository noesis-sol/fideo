package fideo

import (
	"os"

	"golang.org/x/sys/unix"
)

// renameExclusive moves oldpath to newpath only while nothing is at newpath,
// checking and moving in one step (renamex_np with RENAME_EXCL). It fails with
// an error matching fs.ErrExist when newpath is taken, and one matching
// errors.ErrUnsupported (ENOTSUP) where the filesystem refuses the flag:
// exFAT does, FAT does not.
func renameExclusive(oldpath, newpath string) error {
	if err := unix.RenamexNp(oldpath, newpath, unix.RENAME_EXCL); err != nil {
		return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: err}
	}
	return nil
}
