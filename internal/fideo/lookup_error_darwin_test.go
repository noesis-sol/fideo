package fideo

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestFinishInPlaceKeepsReencodeWhenUnsure pins fideo-1ke: plain --overwrite
// renames the re-encode over its source, and a failed lookup afterwards must
// not be read as "a different file" and have the re-encode removed. The os
// package is the real one; the lookup fails because of the directory's ACL.
func TestFinishInPlaceKeepsReencodeWhenUnsure(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "clip.mp4")
	writeSized(t, src, 200, 's')
	denyStatOfNewFiles(t, dir)
	tmp := tempOutputPath(src, src)
	writeSized(t, tmp, 100, 't')

	if _, err := finishInPlace(tmp, src, src, lookedUp(t, src), nil); err != nil {
		t.Fatalf("finishInPlace: %v", err)
	}
	got, err := os.ReadFile(src)
	if err != nil {
		t.Fatalf("the video is gone: the original was replaced, then the re-encode removed: %v", err)
	}
	if string(got) != strings.Repeat("t", 100) {
		t.Errorf("%s holds %d bytes starting %q, want the re-encode", src, len(got), got[:min(len(got), 1)])
	}
}

// denyStatOfNewFiles gives dir an inherited ACL entry under which files created
// there afterwards cannot be stat-ed, though they can still be read, renamed and
// removed. Files already in dir keep no such entry. It skips the test where the
// filesystem does not behave that way.
func denyStatOfNewFiles(t *testing.T, dir string) {
	t.Helper()
	const entry = "everyone deny readattr,file_inherit,only_inherit"
	if out, err := exec.Command("chmod", "+a", entry, dir).CombinedOutput(); err != nil {
		t.Skipf("chmod +a %q failed: %v %s", entry, err, out)
	}
	t.Cleanup(func() {
		// Drop the entries so the temp directory can be removed.
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			_ = exec.Command("chmod", "-N", filepath.Join(dir, e.Name())).Run()
		}
		_ = exec.Command("chmod", "-N", dir).Run()
	})
	probe := filepath.Join(dir, ".acl-probe")
	if err := os.WriteFile(probe, []byte("x"), 0o644); err != nil {
		t.Skipf("cannot create a file under the ACL: %v", err)
	}
	defer os.Remove(probe)
	if _, err := os.Stat(probe); err == nil || errors.Is(err, fs.ErrNotExist) {
		t.Skipf("a file created under the ACL is still stat-able here (err=%v)", err)
	}
}

// TestSameDestinationWhenOneCannotBeLookedUp pins the rule for sameDestination:
// Clip.mp4 and clip.mp4 are one name on a case-insensitive filesystem, and a
// file at that name which cannot be looked up must not make them two. Read as
// two, both conversions would be let through onto one file.
func TestSameDestinationWhenOneCannotBeLookedUp(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "Clip.mov")
	writeSized(t, src, 200, 's')
	if !sameFile(src, filepath.Join(dir, "clip.mov")) {
		t.Skip("this filesystem keeps Clip.mov and clip.mov apart")
	}
	a, b := filepath.Join(dir, "Clip.mp4"), filepath.Join(dir, "clip.mp4")
	if !sameDestination(a, b, src) {
		t.Fatal("with nothing at the destination, Clip.mp4 and clip.mp4 should be one destination here")
	}
	denyStatOfNewFiles(t, dir)
	writeSized(t, b, 300, 'n')
	if !sameDestination(a, b, src) {
		t.Error("a destination that cannot be looked up made Clip.mp4 and clip.mp4 two destinations")
	}
}

// TestInPlaceCollisionKelvinSignInExtension pins fideo-8q1: under --overwrite
// --format mkv, clip.mov is converted to clip.mkv, which a filesystem that folds
// case and Unicode forms holds as one name with clip.mKv spelled with the Kelvin
// sign (U+212A), a second video. When that video cannot be looked up, only the
// names can say so: the tail .mkv must match .mKv, three bytes longer, so both
// sources are refused rather than one encoded over the other.
func TestInPlaceCollisionKelvinSignInExtension(t *testing.T) {
	dir := t.TempDir()
	kelvin := "clip.mKv"
	if !oneName(t, dir, kelvin, "clip.mkv") {
		t.Skip("this filesystem keeps the Kelvin sign and k apart")
	}
	src := filepath.Join(dir, "clip.mov")
	writeSized(t, src, 200, 's')
	denyStatOfNewFiles(t, dir)
	other := filepath.Join(dir, kelvin)
	writeSized(t, other, 300, 'k')

	m := collisionModel("mkv", src, other)
	m.markInPlaceCollisions()
	for i, f := range m.files {
		if f.status != statusError {
			t.Errorf("file %d (%s) was not refused, though clip.mov's destination is the other video", i, f.name)
		}
	}
}
