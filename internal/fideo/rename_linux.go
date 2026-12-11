package fideo

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// renameExclusive moves oldpath to newpath only while nothing is at newpath,
// checking and moving in one step (renameat2 with RENAME_NOREPLACE). It fails
// with an error matching fs.ErrExist when newpath is taken, and one matching
// errors.ErrUnsupported on a kernel or filesystem without the flag (EINVAL,
// ENOSYS).
func renameExclusive(oldpath, newpath string) error {
	err := unix.Renameat2(unix.AT_FDCWD, oldpath, unix.AT_FDCWD, newpath, unix.RENAME_NOREPLACE)
	if errors.Is(err, unix.EINVAL) {
		err = errors.ErrUnsupported
	}
	if err != nil {
		return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: err}
	}
	return nil
}
