//go:build integration

package fideo

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// TestConversionLeavesFileArrivingMidEncode runs fideo-8lb end to end with the
// real worker and ffmpeg: under --overwrite --format mp4, a clip.mp4 that
// another program writes while clip.mov is encoding is left alone, clip.mov is
// kept, no scratch file is left, and the row's error says why.
func TestConversionLeavesFileArrivingMidEncode(t *testing.T) {
	requireBinaries(t, "ffmpeg", "ffprobe")
	dir := t.TempDir()
	src := filepath.Join(dir, "clip.mov")
	makeLongClip(t, src)
	before, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(dir, "clip.mp4")
	const other = "another video, which arrived while clip.mov was encoding"

	cfg := workerTestConfig()
	cfg.preset = "veryslow" // keep the encode running past its first progress report
	cfg.resolution = "720"
	cfg.inPlace = true
	cfg.outputFormat = "mp4"

	w := startWorker(t, cfg, src)
	planted := false
	msgs := w.collect(t, func(msg tea.Msg) {
		if _, ok := msg.(progressMsg); ok && !planted {
			planted = true
			if err := os.WriteFile(dest, []byte(other), 0o644); err != nil {
				t.Error(err)
			}
		}
	})
	if !planted {
		t.Fatalf("the encode ended before anything could arrive; messages %#v", msgs)
	}

	if got, _ := os.ReadFile(dest); string(got) != other {
		t.Errorf("clip.mp4 arrived during the encode and was replaced (now %d bytes)", len(got))
	}
	if got, _ := os.ReadFile(src); string(got) != string(before) {
		t.Error("clip.mov must be kept as it was")
	}
	e, ok := msgs[len(msgs)-1].(errorMsg)
	if !ok || !strings.Contains(e.err.Error(), "clip.mp4 appeared during the encode") {
		t.Errorf("final message %#v, want an error saying clip.mp4 appeared during the encode", msgs[len(msgs)-1])
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.Contains(entry.Name(), tempOutputMarker) {
			t.Errorf("scratch file %s left behind", entry.Name())
		}
	}
}
