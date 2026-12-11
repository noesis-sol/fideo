package fideo

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// foldingLookup looks paths up as a filesystem that folds case would: the last
// name is lowered first, so the files of a test are made in lower case and
// named in any case.
func foldingLookup() lookup {
	fold := func(p string) string {
		return filepath.Join(filepath.Dir(p), strings.ToLower(filepath.Base(p)))
	}
	return lookup{
		stat:  func(p string) (os.FileInfo, error) { return os.Stat(fold(p)) },
		lstat: func(p string) (os.FileInfo, error) { return os.Lstat(fold(p)) },
	}
}

// TestOutputNameAfterClaimWasReplaced pins fideo-6mk. a.MP4 claims out_a.mp4,
// which exists, and the user agrees to overwrite it. The encode then puts its
// output there by a rename: a new file under the old name. The lookup kept with
// the claim describes the file that was replaced, so it must not be read as
// "out_A.mp4 is some other file": A.mov would then be given a.MP4's fresh output
// as its own name, prompt for it, and replace it.
func TestOutputNameAfterClaimWasReplaced(t *testing.T) {
	tests := []struct {
		name     string
		replaced bool // the first encode has put its output at out_a.mp4
		second   string
		want     string
	}{
		{"claimed output replaced, name folds into it", true, "A.mov", "out_A_mov.mp4"},
		{"claimed output still the old file, name folds into it", false, "A.mov", "out_A_mov.mp4"},
		{"claimed output replaced, another video's name", true, "b.mov", "out_b.mp4"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFiles(t, dir, "a.mp4", "a.mov", "b.mov", "out_a.mp4")
			m := newModel([]videoFile{
				{name: "a.MP4", path: filepath.Join(dir, "a.MP4"), selected: true},
				{name: tt.second, path: filepath.Join(dir, tt.second), selected: true},
			})
			m.config = testConfig()
			m.config.outputFormat = "mp4"
			m.look = foldingLookup()

			// fillSlots names the first file and keeps its claim, then stops at
			// the prompt for the existing out_a.mp4.
			m, _ = m.fillSlots(-1, nil)
			if got, want := m.files[0].outPath, filepath.Join(dir, "out_a.mp4"); got != want || !m.showOverwritePrompt {
				t.Fatalf("first file named %q (prompt up: %v), want %q and a prompt", got, m.showOverwritePrompt, want)
			}
			if tt.replaced {
				fresh := filepath.Join(dir, ".fresh")
				writeFiles(t, dir, ".fresh")
				if err := os.Rename(fresh, filepath.Join(dir, "out_a.mp4")); err != nil {
					t.Fatal(err)
				}
			}

			if got := filepath.Base(m.resolveOutputPath(1)); got != tt.want {
				t.Errorf("%s named %s, want %s", tt.second, got, tt.want)
			}
		})
	}
}
