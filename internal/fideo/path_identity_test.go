package fideo

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// Which file a path names is the filesystem's to say: a directory reached
// through a symlink, an absolute and a relative path, two cases on a
// case-insensitive filesystem, ß and SS, and the two Unicode forms of é each
// spell one file two ways. These tests run on the real filesystem, so the cases
// that depend on how it treats names check its own answer (oneName).

const (
	nfcE = "\u00e9"  // é as one code point
	nfdE = "e\u0301" // é as e plus a combining accent
)

// oneName reports whether the filesystem under dir holds names x and y as one.
func oneName(t *testing.T, dir, x, y string) bool {
	t.Helper()
	probe := writeFiles(t, dir, ".probe-"+x)[0]
	defer os.Remove(probe)
	return pathExists(filepath.Join(dir, ".probe-"+y))
}

// symlinkedDir makes root/real and root/link -> real and returns both.
func symlinkedDir(t *testing.T) (real, link string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("needs a symlink to a directory")
	}
	root := t.TempDir()
	real, link = filepath.Join(root, "real"), filepath.Join(root, "link")
	if err := os.Mkdir(real, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("real", link); err != nil {
		t.Fatal(err)
	}
	return real, link
}

// spellingPair is two videos in one directory, named the way a case says, and
// whether the filesystem makes their destinations under --format mp4 one file.
type spellingPair struct {
	name  string
	setup func(t *testing.T) (a, b string, one bool)
}

func spellingPairs() []spellingPair {
	inDir := func(x, y string) func(t *testing.T) (string, string, bool) {
		return func(t *testing.T) (string, string, bool) {
			dir := t.TempDir()
			one := oneName(t, dir, x, y)
			paths := writeFiles(t, dir, x+".mov", y+".mkv")
			return paths[0], paths[1], one
		}
	}
	return []spellingPair{
		{"different stems", inDir("a", "b")},
		{"two cases", inDir("A", "a")},
		{"ß and SS", inDir("ß", "SS")},
		{"two Unicode forms", inDir(nfcE, nfdE)},
		{"a directory and a symlink to it", func(t *testing.T) (string, string, bool) {
			real, link := symlinkedDir(t)
			writeFiles(t, real, "clip.mov", "clip.mkv")
			return filepath.Join(real, "clip.mov"), filepath.Join(link, "clip.mkv"), true
		}},
		{"an absolute and a relative path", func(t *testing.T) (string, string, bool) {
			dir := t.TempDir()
			paths := writeFiles(t, dir, "clip.mov", "clip.mkv")
			t.Chdir(dir)
			return paths[0], "clip.mkv", true
		}},
	}
}

// TestResolveOutputPathAsksTheFilesystem: two encodes never get one out_ file,
// however their sources are spelled, and a pair the filesystem keeps apart keeps
// its natural names.
func TestResolveOutputPathAsksTheFilesystem(t *testing.T) {
	for _, tt := range spellingPairs() {
		t.Run(tt.name, func(t *testing.T) {
			a, b, one := tt.setup(t)
			m := model{config: compressionConfig{outputFormat: "mp4"}, files: []videoFile{{path: a}, {path: b}}}
			m.files[0].outPath = m.resolveOutputPath(0)
			writeFiles(t, filepath.Dir(m.files[0].outPath), filepath.Base(m.files[0].outPath))
			m.files[1].outPath = m.resolveOutputPath(1)
			first, second := m.files[0].outPath, m.files[1].outPath

			if sameFile(first, second) {
				t.Errorf("both encodes write one file: %q and %q", first, second)
			}
			if natural := getOutputPath(b, "mp4"); (second != natural) != one {
				t.Errorf("second output = %q, natural name %q; the filesystem makes the two one file: %v", second, natural, one)
			}
		})
	}
}

// TestMarkInPlaceCollisionsAsksTheFilesystem: under --overwrite --format mp4 two
// videos are refused exactly when the filesystem makes their destinations one.
func TestMarkInPlaceCollisionsAsksTheFilesystem(t *testing.T) {
	for _, tt := range spellingPairs() {
		t.Run(tt.name, func(t *testing.T) {
			a, b, one := tt.setup(t)
			m := collisionModel("mp4", a, b)
			m.markInPlaceCollisions()

			want := statusPending
			if one {
				want = statusError
			}
			for i, f := range m.files {
				if f.status != want {
					t.Errorf("file %d (%s): status %v, want %v (err: %v)", i, f.path, f.status, want, f.err)
				}
			}
		})
	}
}

// TestCreateModelFromPathsOneRowPerFile: a video named through several paths is
// one row, under the first name it was given.
func TestCreateModelFromPathsOneRowPerFile(t *testing.T) {
	tests := []struct {
		name  string
		setup func(t *testing.T) []string
	}{
		{"through a symlinked directory", func(t *testing.T) []string {
			real, link := symlinkedDir(t)
			writeFiles(t, real, "clip.mp4")
			return []string{filepath.Join(real, "clip.mp4"), filepath.Join(link, "clip.mp4")}
		}},
		{"a directory and a symlink to it", func(t *testing.T) []string {
			real, link := symlinkedDir(t)
			writeFiles(t, real, "clip.mp4")
			return []string{real, link}
		}},
		{"an absolute and a relative path", func(t *testing.T) []string {
			dir := t.TempDir()
			clip := writeFiles(t, dir, "clip.mp4")[0]
			t.Chdir(dir)
			return []string{"clip.mp4", clip}
		}},
		{"a pattern and a symlinked directory", func(t *testing.T) []string {
			real, link := symlinkedDir(t)
			writeFiles(t, real, "clip.mp4")
			return []string{filepath.Join(real, "*.mp4"), link}
		}},
		{"two Unicode forms", func(t *testing.T) []string {
			dir := t.TempDir()
			if !oneName(t, dir, nfcE, nfdE) {
				t.Skip("this filesystem keeps the two Unicode forms apart")
			}
			writeFiles(t, dir, nfcE+".mp4")
			return []string{filepath.Join(dir, nfcE+".mp4"), filepath.Join(dir, nfdE+".mp4")}
		}},
		{"two cases", func(t *testing.T) []string {
			dir := t.TempDir()
			if caseSensitiveDir(t, dir) {
				t.Skip("this filesystem keeps the two cases apart")
			}
			writeFiles(t, dir, "clip.mp4")
			return []string{filepath.Join(dir, "clip.mp4"), filepath.Join(dir, "CLIP.MP4")}
		}},
		{"a symlink and the file it points to", func(t *testing.T) []string {
			dir, _ := symlinkedDir(t)
			clip := writeFiles(t, dir, "clip.mp4")[0]
			if err := os.Symlink("clip.mp4", filepath.Join(dir, "link.mp4")); err != nil {
				t.Fatal(err)
			}
			return []string{filepath.Join(dir, "link.mp4"), clip}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			args := tt.setup(t)
			m, err := createModelFromPaths(args)
			if err != nil {
				t.Fatal(err)
			}
			if len(m.files) != 1 {
				t.Fatalf("%v gave %d rows, want 1: %+v", args, len(m.files), m.files)
			}
			if first, _ := collectVideosFromArg(args[0]); m.files[0].path != first[0].path {
				t.Errorf("row path %q, want the first argument's %q", m.files[0].path, first[0].path)
			}
		})
	}
}

// TestNamedPathIsTheFileTheSystemResolves: after a symlinked directory, ".."
// is the parent of the directory the link points to. Cleaning the path as text
// would name another file, here a bystander of the same name.
func TestNamedPathIsTheFileTheSystemResolves(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a symlink to a directory")
	}
	root := t.TempDir()
	here, q4 := filepath.Join(root, "here"), filepath.Join(root, "projects", "q4")
	for _, d := range []string{here, q4} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(q4, filepath.Join(here, "current")); err != nil {
		t.Fatal(err)
	}
	meant := writeFiles(t, filepath.Join(root, "projects"), "intro.mp4")[0]
	writeFiles(t, here, "intro.mp4") // what "here/current/../intro.mp4" is as text
	sep := string(filepath.Separator)

	rows := func(t *testing.T, arg string) []videoFile {
		t.Helper()
		m, err := createModelFromPaths([]string{arg})
		if err != nil {
			t.Fatal(err)
		}
		return m.files
	}
	tests := []struct {
		name string
		arg  string
	}{
		{"a named file", here + sep + "current" + sep + ".." + sep + "intro.mp4"},
		{"a named file, relative", "current" + sep + ".." + sep + "intro.mp4"},
		{"a directory", here + sep + "current" + sep + ".."},
		{"a pattern", here + sep + "current" + sep + ".." + sep + "*.mp4"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Chdir(here)
			files := rows(t, tt.arg)
			if len(files) != 1 || !sameFile(files[0].path, meant) {
				t.Errorf("%s lists %+v, want the one row %s", tt.arg, files, meant)
			}
		})
	}
}

// TestDuplicateRowNeverStartsTwice: one video named through a symlinked
// directory starts one encode, with and without --overwrite.
func TestDuplicateRowNeverStartsTwice(t *testing.T) {
	for _, inPlace := range []bool{false, true} {
		real, link := symlinkedDir(t)
		writeFiles(t, real, "clip.mp4")
		m, err := createModelFromPaths([]string{filepath.Join(real, "clip.mp4"), filepath.Join(link, "clip.mp4")})
		if err != nil {
			t.Fatal(err)
		}
		m.config = testConfig()
		m.config.inPlace = inPlace
		var started []int
		m.launch = func(_ model, idx int, _ context.Context, _ context.CancelFunc, _ int) tea.Cmd {
			started = append(started, idx)
			return nil
		}
		m.startProcessing()
		if len(started) != 1 {
			t.Errorf("--overwrite=%v: %d encodes started for one video", inPlace, len(started))
		}
	}
}
