package fideo

import (
	"os"

	"golang.org/x/sys/windows"
)

// renameExclusive moves oldpath to newpath only while nothing is at newpath:
// MoveFileEx without MOVEFILE_REPLACE_EXISTING checks and moves in one step. It
// fails with an error matching fs.ErrExist when newpath is taken.
func renameExclusive(oldpath, newpath string) error {
	from, err := windows.UTF16PtrFromString(oldpath)
	if err == nil {
		var to *uint16
		if to, err = windows.UTF16PtrFromString(newpath); err == nil {
			err = windows.MoveFileEx(from, to, 0)
		}
	}
	if err != nil {
		return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: err}
	}
	return nil
}
