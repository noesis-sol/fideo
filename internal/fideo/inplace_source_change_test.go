package fideo

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// lookedUp is the source at p as processFile looks it up before ffmpeg reads it.
func lookedUp(t *testing.T, p string) sourceLook {
	t.Helper()
	read, err := lookSource(p)
	if err != nil {
		t.Fatal(err)
	}
	return read
}

// TestFinishInPlaceLeavesAChangedSourceAlone pins fideo-2yt: --overwrite
// replaces or removes the source only while it is still the file the encode
// read. One that another program wrote over or put a new file in place of
// during the encode is left as it is, nothing is placed, and the error says so.
// A symlinked source is replaced as itself, so both the symlink and the file it
// points to must be unchanged.
func TestFinishInPlaceLeavesAChangedSourceAlone(t *testing.T) {
	tests := []struct {
		name   string
		src    string
		dest   string
		linked bool   // src is a symlink to elsewhere/real<ext>
		change string // what another program does during the encode: "", "rewritten", "swapped", "repointed"
	}{
		{"plain, untouched", "clip.mp4", "clip.mp4", false, ""},
		{"plain, written over", "clip.mp4", "clip.mp4", false, "rewritten"},
		{"plain, a new file put in its place", "clip.mp4", "clip.mp4", false, "swapped"},
		{"conversion, untouched", "clip.mov", "clip.mp4", false, ""},
		{"conversion, written over", "clip.mov", "clip.mp4", false, "rewritten"},
		{"conversion, a new file put in its place", "clip.mov", "clip.mp4", false, "swapped"},
		{"symlinked source, untouched", "clip.mp4", "clip.mp4", true, ""},
		{"symlinked source, the file it points to written over", "clip.mp4", "clip.mp4", true, "rewritten"},
		{"symlinked source, the file it points to replaced", "clip.mp4", "clip.mp4", true, "swapped"},
		{"symlinked source, pointed at another file", "clip.mp4", "clip.mp4", true, "repointed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			src := filepath.Join(dir, tt.src)
			dest := filepath.Join(dir, tt.dest)
			tmp := tempOutputPath(dest, src)
			target := src
			if tt.linked {
				target = filepath.Join(dir, "elsewhere", "real"+filepath.Ext(tt.src))
				if err := os.Mkdir(filepath.Dir(target), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			writeSized(t, target, 200, 's')
			// Written well before the encode, so writing over it moves its time.
			long := time.Now().Add(-time.Hour)
			if err := os.Chtimes(target, long, long); err != nil {
				t.Fatal(err)
			}
			if tt.linked {
				if err := os.Symlink(target, src); err != nil {
					t.Fatal(err)
				}
			}
			read := lookedUp(t, src)
			writeSized(t, tmp, 100, 't')

			// The newer version is the source's size, so only its time or its
			// identity tells it apart.
			newer := strings.Repeat("n", 200)
			switch tt.change {
			case "rewritten":
				writeSized(t, target, 200, 'n')
			case "swapped":
				incoming := filepath.Join(filepath.Dir(target), "incoming")
				writeSized(t, incoming, 200, 'n')
				if err := os.Rename(incoming, target); err != nil {
					t.Fatal(err)
				}
			case "repointed":
				other := filepath.Join(dir, "elsewhere", "other.mp4")
				writeSized(t, other, 200, 'n')
				incoming := filepath.Join(dir, "incoming")
				if err := os.Symlink(other, incoming); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(incoming, src); err != nil {
					t.Fatal(err)
				}
			}

			_, err := finishInPlace(tmp, dest, src, read, nil)

			if pathExists(tmp) {
				t.Errorf("scratch file %s left behind", filepath.Base(tmp))
			}
			if tt.change == "" {
				if err != nil {
					t.Fatalf("finishInPlace: %v", err)
				}
				if got, _ := os.ReadFile(dest); string(got) != strings.Repeat("t", 100) {
					t.Errorf("%s holds %d bytes, want the 100-byte re-encode", tt.dest, len(got))
				}
				if fi, err := os.Lstat(dest); err != nil || !fi.Mode().IsRegular() {
					t.Errorf("%s should be the re-encode itself, a regular file (err %v)", tt.dest, err)
				}
				if tt.linked {
					if got, _ := os.ReadFile(target); string(got) != strings.Repeat("s", 200) {
						t.Error("the file a symlinked source points to is not fideo's to change")
					}
				}
				return
			}
			want := "kept " + tt.src + ": it changed during the encode"
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("err = %v, want one that says %q", err, want)
			}
			if got, _ := os.ReadFile(src); string(got) != newer {
				t.Errorf("%s was changed during the encode, and fideo changed it again: it holds %d bytes starting %q",
					tt.src, len(got), got[:min(len(got), 1)])
			}
			if tt.linked {
				if fi, err := os.Lstat(src); err != nil || fi.Mode()&os.ModeSymlink == 0 {
					t.Errorf("%s should still be a symlink (err %v)", tt.src, err)
				}
			}
			if dest != src && mayExist(dest) {
				t.Errorf("%s was placed from a source that changed during the encode", tt.dest)
			}
		})
	}
}
