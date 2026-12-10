package fideo

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// TestOutputThatIsTheSourceIsRefused pins that outside --overwrite an encode
// never starts when its out_ name reaches the source through a link, in either
// direction: ffmpeg would truncate the file it reads. That file is refused, with
// no prompt (an Overwrite answer could not make it safe), while the rest of the
// batch proceeds. Under --overwrite the destination is the source by consent and
// the encode goes to a scratch file, so it still starts.
func TestOutputThatIsTheSourceIsRefused(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs hard links and symlinks")
	}
	tests := []struct {
		name    string
		inPlace bool
		link    func(src, out string) error
		refused bool
	}{
		{"out_ file is a hard link to the source", false,
			func(src, out string) error { return os.Link(src, out) }, true},
		{"out_ file is a symlink to the source", false,
			func(src, out string) error { return os.Symlink(filepath.Base(src), out) }, true},
		{"source is a symlink to its out_ file", false,
			func(src, out string) error {
				if err := os.Rename(src, out); err != nil {
					return err
				}
				return os.Symlink(filepath.Base(out), src)
			}, true},
		{"--overwrite, destination is the source", true,
			func(src, out string) error { return nil }, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			paths := writeFiles(t, dir, "clip.mp4", "other.mp4")
			if err := tt.link(paths[0], filepath.Join(dir, "out_clip.mp4")); err != nil {
				t.Fatal(err)
			}
			m, f := linkedBatch(tt.inPlace, paths...)

			m, _ = m.dispatch(key("enter"))

			if m.showOverwritePrompt {
				t.Fatalf("prompted about %s; want no prompt", filepath.Base(m.pendingOutputFile))
			}
			clip := m.files[0]
			started := map[int]bool{}
			for _, i := range f.started {
				started[i] = true
			}
			if tt.refused && (started[0] || clip.status != statusError || clip.err == nil) {
				t.Errorf("clip.mp4: started %v, status %v, err %v; want refused with an error", started[0], clip.status, clip.err)
			}
			if !tt.refused && !started[0] {
				t.Errorf("clip.mp4 did not start; want it encoded (status %v, err %v)", clip.status, clip.err)
			}
			if !started[1] {
				t.Errorf("other.mp4 did not start; want the rest of the batch to proceed")
			}
		})
	}
}

// TestLoneRefusedFileEndsTheBatch pins that a batch whose only file is refused
// ends as done, with the error on its row, instead of dropping back to the
// picker as though nothing had been asked.
func TestLoneRefusedFileEndsTheBatch(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs hard links")
	}
	dir := t.TempDir()
	src := writeFiles(t, dir, "clip.mp4")[0]
	if err := os.Link(src, filepath.Join(dir, "out_clip.mp4")); err != nil {
		t.Fatal(err)
	}
	m, f := linkedBatch(false, src)

	m, _ = m.dispatch(autoStartMsg{})

	if len(f.started) != 0 || m.processing || !m.done || m.files[0].status != statusError {
		t.Errorf("started %v, processing %v, done %v, status %v; want nothing started and a done batch with clip.mp4 in error",
			f.started, m.processing, m.done, m.files[0].status)
	}
}

// linkedBatch is a picker over paths, all selected, with room for every file
// to run at once, whose workers are recorded instead of launched.
func linkedBatch(inPlace bool, paths ...string) (model, *fakeLauncher) {
	files := make([]videoFile, len(paths))
	for i, p := range paths {
		files[i] = videoFile{path: p, name: filepath.Base(p), selected: true, explicit: true}
	}
	m := newModel(files)
	m.config.maxConcurrent = len(paths)
	m.config.inPlace = inPlace
	f := &fakeLauncher{}
	m.launch = f.launch
	return m, f
}
