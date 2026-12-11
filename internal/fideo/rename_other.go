//go:build !darwin && !linux && !windows

package fideo

import (
	"errors"
	"os"
)

// renameExclusive reports that this platform has no no-replace rename that
// fideo uses, so renameNoReplace looks before it renames.
func renameExclusive(oldpath, newpath string) error {
	return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: errors.ErrUnsupported}
}
