package fideo

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestRenameExclusive runs the platform's no-replace rename on the test's own
// filesystem: it leaves a taken name alone, saying so with fs.ErrExist, and
// moves the file to a free one. Skipped where the platform or filesystem has
// none, as renameNoReplace then looks before it renames.
func TestRenameExclusive(t *testing.T) {
	dir := t.TempDir()
	tmp, dest := filepath.Join(dir, "tmp"), filepath.Join(dir, "dest")
	writeSized(t, tmp, 10, 't')
	writeSized(t, dest, 20, 'd')

	err := renameExclusive(tmp, dest)
	if errors.Is(err, errors.ErrUnsupported) {
		t.Skipf("no exclusive rename here: %v", err)
	}
	if !errors.Is(err, fs.ErrExist) {
		t.Fatalf("renameExclusive onto a taken name: %v, want an error matching fs.ErrExist", err)
	}
	if b, _ := os.ReadFile(dest); string(b) != strings.Repeat("d", 20) {
		t.Fatal("the file at the taken name was changed")
	}

	if err := os.Remove(dest); err != nil {
		t.Fatal(err)
	}
	if err := renameExclusive(tmp, dest); err != nil {
		t.Fatalf("renameExclusive onto a free name: %v", err)
	}
	if b, _ := os.ReadFile(dest); string(b) != strings.Repeat("t", 10) {
		t.Errorf("dest holds %q, want the moved file", b)
	}
	if mayExist(tmp) {
		t.Error("the moved file is still at its old name")
	}
}
