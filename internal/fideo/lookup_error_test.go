package fideo

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// TestClobbersOtherFileAsksWhenUnsure pins fideo-82x: a destination fideo
// cannot look up may still hold another video, so the overwrite prompt must
// come up for it. An absent destination and the source itself still need none.
func TestClobbersOtherFileAsksWhenUnsure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs symlinks and Unix permission bits")
	}
	outDest := func(src string) string { return getOutputPath(src, "mp4") }
	formatDest := func(src string) string { return inPlaceDest(src, "mp4") }
	locked := func(dest func(string) string) func(string) string {
		return func(src string) string {
			return filepath.Join(filepath.Dir(src), "locked", filepath.Base(dest(src)))
		}
	}
	tests := []struct {
		name  string
		dest  func(src string) string
		plant func(t *testing.T, dest string)
		want  bool
	}{
		{"an out_ destination that is a dangling symlink", outDest, plantDanglingSymlink, true},
		{"an --overwrite --format destination that is a dangling symlink", formatDest, plantDanglingSymlink, true},
		{"an out_ destination that cannot be looked up", locked(outDest), plantUnreachable, true},
		{"an --overwrite --format destination that cannot be looked up", locked(formatDest), plantUnreachable, true},
		{"no destination yet", outDest, func(*testing.T, string) {}, false},
		{"plain --overwrite: the destination is the source", func(src string) string { return inPlaceDest(src, "") }, func(*testing.T, string) {}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			src := writeFiles(t, t.TempDir(), "clip.mov")[0]
			dest := tt.dest(src)
			tt.plant(t, dest)
			if got := clobbersOtherFile(videoFile{path: src, outPath: dest}); got != tt.want {
				t.Errorf("clobbersOtherFile(%s -> %s) = %v, want %v", filepath.Base(src), dest, got, tt.want)
			}
		})
	}
}

// plantDanglingSymlink puts a symlink to a missing file at dest: a directory
// entry that os.Stat reports as absent.
func plantDanglingSymlink(t *testing.T, dest string) {
	t.Helper()
	if err := os.Symlink(filepath.Join(filepath.Dir(dest), "missing.mp4"), dest); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
}

// plantUnreachable puts a file at dest, then takes away every permission on its
// directory, so looking dest up fails with "permission denied".
func plantUnreachable(t *testing.T, dest string) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root looks up files whatever their directory's permissions")
	}
	dir := filepath.Dir(dest)
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, dir, filepath.Base(dest))
	if err := os.Chmod(dir, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	if _, err := os.Lstat(dest); err == nil {
		t.Skip("the file is still reachable in a directory with no permissions")
	}
}
