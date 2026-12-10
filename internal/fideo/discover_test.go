package fideo

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// makeScanTree creates each named empty file (and each name ending in "/" as a
// directory) under dir.
func makeScanTree(t *testing.T, dir string, names ...string) {
	t.Helper()
	for _, name := range names {
		p := filepath.Join(dir, name)
		if name[len(name)-1] == '/' {
			if err := os.Mkdir(p, 0o755); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func foundNames(files []videoFile) []string {
	names := []string{}
	for _, f := range files {
		names = append(names, f.name)
	}
	return names
}

// TestFindVideosScanRules pins which entries of a directory findVideos lists:
// video extensions in any case, but not other files, subdirectories, or an
// out_ output whose source (under any video extension) sits beside it.
func TestFindVideosScanRules(t *testing.T) {
	tests := []struct {
		name  string
		files []string
		want  []string
	}{
		{"output skipped beside its source", []string{"clip.mp4", "out_clip.mp4"}, []string{"clip.mp4"}},
		{"converted output skipped beside its source", []string{"clip.mov", "out_clip.mp4"}, []string{"clip.mov"}},
		{"output kept with no source", []string{"out_x.mp4"}, []string{"out_x.mp4"}},
		{"upper and mixed case extensions", []string{"a.MP4", "b.Mov"}, []string{"a.MP4", "b.Mov"}},
		{"non-videos and subdirectories ignored", []string{"clip.mp4", "notes.txt", "sub/", "dir.mp4/"}, []string{"clip.mp4"}},
		{"empty directory", nil, []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			makeScanTree(t, dir, tt.files...)
			files := findVideos(dir)
			if got := foundNames(files); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("findVideos found %q, want %q", got, tt.want)
			}
			for _, f := range files {
				if want := filepath.Join(dir, f.name); f.path != want {
					t.Errorf("%s: path %q, want %q", f.name, f.path, want)
				}
				if f.selected || f.explicit || f.status != statusPending {
					t.Errorf("%s: got %+v, want an unselected, pending, scanned file", f.name, f)
				}
			}
		})
	}
}

// TestFindVideosOutputInAnotherCase: encoding A.mov with --format mp4 into an
// existing out_a.mp4 leaves that spelling. Where the filesystem takes a.mov
// for A.mov, out_a.mp4 is A.mov's output and a scan skips it; where it keeps
// the two apart (case-sensitive), out_a.mp4 has no source and is listed. The
// answer comes from the host filesystem, so the test asks it which one it is.
func TestFindVideosOutputInAnotherCase(t *testing.T) {
	dir := t.TempDir()
	makeScanTree(t, dir, "A.mov", "out_a.mp4")
	want := []string{"A.mov", "out_a.mp4"}
	if _, err := os.Lstat(filepath.Join(dir, "a.mov")); err == nil {
		want = []string{"A.mov"}
	}
	if got := foundNames(findVideos(dir)); !reflect.DeepEqual(got, want) {
		t.Errorf("findVideos found %q, want %q", got, want)
	}
}

// standInDir is a directory listing with the filesystem's name rule injected:
// same reports whether the filesystem reaches entry by name.
type standInDir struct {
	entries []string
	same    func(name, entry string) bool
}

func (d standInDir) isEntry(name string) bool {
	for _, e := range d.entries {
		if d.same(name, e) {
			return true
		}
	}
	return false
}

func (d standInDir) exts() map[string]bool {
	exts := make(map[string]bool)
	for _, e := range d.entries {
		if ext := filepath.Ext(e); videoExtensions[strings.ToLower(ext)] {
			exts[ext] = true
		}
	}
	return exts
}

// TestIsOwnOutputFollowsTheFilesystem: whether an out_ file belongs to a
// source is the filesystem's call. One that takes two spellings for one name
// (case, ß and SS, the composed and decomposed é) makes the out_ file the
// source's output; one that keeps them apart leaves it a video of its own.
func TestIsOwnOutputFollowsTheFilesystem(t *testing.T) {
	exact := func(a, b string) bool { return a == b }
	// Stand-ins for macOS's equivalences, written out per pair so that the
	// test, not fideo, decides which spellings are one name.
	oneOf := func(pairs ...[2]string) func(a, b string) bool {
		return func(a, b string) bool {
			if a == b {
				return true
			}
			for _, p := range pairs {
				if (a == p[0] && b == p[1]) || (a == p[1] && b == p[0]) {
					return true
				}
			}
			return false
		}
	}
	tests := []struct {
		name    string
		entries []string
		out     string
		same    func(a, b string) bool
		want    bool
	}{
		{"same spelling", []string{"a.mov"}, "out_a.mp4", exact, true},
		{"case-insensitive", []string{"A.mov"}, "out_a.mp4", oneOf([2]string{"a.mov", "A.mov"}), true},
		{"case-sensitive", []string{"A.mov"}, "out_a.mp4", exact, false},
		{"extension case, insensitive", []string{"A.MOV"}, "out_a.mp4", oneOf([2]string{"a.MOV", "A.MOV"}), true},
		{"disambiguated by source extension", []string{"A.MOV"}, "out_a_mov.mp4", oneOf([2]string{"a.MOV", "A.MOV"}), true},
		{"source extension mismatch", []string{"A.mkv"}, "out_a_mov.mp4", oneOf([2]string{"a.mkv", "A.mkv"}), false},
		{"counter, insensitive", []string{"A.mov"}, "out_a-1.mp4", oneOf([2]string{"a.mov", "A.mov"}), true},
		{"counter, sensitive", []string{"A.mov"}, "out_a-1.mp4", exact, false},
		{"sharp s one name", []string{"STRASSE.mov"}, "out_straße.mp4", oneOf([2]string{"straße.mov", "STRASSE.mov"}), true},
		{"sharp s two names", []string{"STRASSE.mov"}, "out_straße.mp4", exact, false},
		{"composed and decomposed e one name", []string{"café.mov"}, "out_café.mp4", oneOf([2]string{"café.mov", "café.mov"}), true},
		{"composed and decomposed e two names", []string{"café.mov"}, "out_café.mp4", exact, false},
		{"not an out_ name", []string{"A.mov"}, "a.mp4", oneOf([2]string{"a.mov", "A.mov"}), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := standInDir{entries: append(tt.entries, tt.out), same: tt.same}
			if got := isOwnOutput(tt.out, d.exts(), d.isEntry); got != tt.want {
				t.Errorf("isOwnOutput(%q) beside %q = %v, want %v", tt.out, tt.entries, got, tt.want)
			}
		})
	}
}

// TestFindVideosNotADirectory: a missing path, a regular file, or an empty
// path yields no files rather than an error.
func TestFindVideosNotADirectory(t *testing.T) {
	tests := []struct {
		name string
		path func(dir string) string
	}{
		{"missing path", func(dir string) string { return filepath.Join(dir, "nope") }},
		{"regular file", func(dir string) string { return filepath.Join(dir, "clip.mp4") }},
		{"empty path", func(string) string { return "" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			makeScanTree(t, dir, "clip.mp4")
			path := tt.path(dir)
			if files := findVideos(path); len(files) != 0 {
				t.Errorf("findVideos(%q) = %v, want no files", path, files)
			}
		})
	}
}

// TestFindVideosDashedNames: a file whose name starts with "-", found through
// the relative directory ".", gets a "./" prefix so ffmpeg can't read it as an
// option; found through a named subdirectory or an absolute directory, its path
// already starts with something else and is left as joined.
func TestFindVideosDashedNames(t *testing.T) {
	sep := string(filepath.Separator)
	tests := []struct {
		name string
		scan func(dir string) string // the directory handed to findVideos
		want func(dir string) string
	}{
		{"current directory", func(string) string { return "." },
			func(string) string { return "." + sep + "-clip.mp4" }},
		{"relative subdirectory", func(string) string { return "sub" },
			func(string) string { return "sub" + sep + "-clip.mp4" }},
		{"absolute directory", func(dir string) string { return filepath.Join(dir, "sub") },
			func(dir string) string { return filepath.Join(dir, "sub", "-clip.mp4") }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			makeScanTree(t, dir, "-clip.mp4", "sub/", "sub/-clip.mp4")
			t.Chdir(dir)
			scan, want := tt.scan(dir), tt.want(dir)
			files := findVideos(scan)
			if len(files) != 1 {
				t.Fatalf("findVideos(%q) = %v, want one file", scan, files)
			}
			if files[0].path != want || files[0].name != "-clip.mp4" {
				t.Errorf("got path %q name %q, want path %q name %q", files[0].path, files[0].name, want, "-clip.mp4")
			}
		})
	}
}

// TestSafeArgPathLeavesSafePathsAlone: only a relative path that begins with
// "-" (or names a protocol) is prefixed; an absolute path, even to a dashed
// name, and a relative path that doesn't begin with "-" are returned as given.
func TestSafeArgPathLeavesSafePathsAlone(t *testing.T) {
	sep := string(filepath.Separator)
	for _, p := range []string{
		filepath.Join(sep, "videos", "-clip.mp4"),
		filepath.Join(sep, "videos", "clip.mp4"),
		"clip.mp4",
		"clip-1.mp4",
		filepath.Join("sub", "-clip.mp4"),
		"." + sep + "-clip.mp4",
	} {
		if got := safeArgPath(p); got != p {
			t.Errorf("safeArgPath(%q) = %q, want it unchanged", p, got)
		}
	}
}
