//go:build integration

package fideo

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// TestOverwriteLeavesSourceReplacedMidEncode runs fideo-2yt end to end with the
// real worker and ffmpeg: under a plain --overwrite, a new clip.mp4 that
// another program puts in place of the source while it is encoding is left as
// that program left it, no scratch file is left, and the row's error says why.
func TestOverwriteLeavesSourceReplacedMidEncode(t *testing.T) {
	requireBinaries(t, "ffmpeg", "ffprobe")
	dir := t.TempDir()
	src := filepath.Join(dir, "clip.mp4")
	makeLongClip(t, src)
	before, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	// Larger than the source, so the re-encode is smaller and would replace it.
	newer := append(before, []byte("a newer version, saved while clip.mp4 was encoding")...)

	cfg := workerTestConfig()
	cfg.preset = "veryslow" // keep the encode running past its first progress report
	cfg.resolution = "720"
	cfg.inPlace = true

	w := startWorker(t, cfg, src)
	swapped := false
	msgs := w.collect(t, func(msg tea.Msg) {
		if _, ok := msg.(progressMsg); ok && !swapped {
			swapped = true
			incoming := filepath.Join(dir, "incoming")
			if err := os.WriteFile(incoming, newer, 0o644); err != nil {
				t.Error(err)
			}
			if err := os.Rename(incoming, src); err != nil {
				t.Error(err)
			}
		}
	})
	if !swapped {
		t.Fatalf("the encode ended before the source could be replaced; messages %#v", msgs)
	}

	if got, _ := os.ReadFile(src); string(got) != string(newer) {
		t.Errorf("clip.mp4 was replaced during the encode and fideo changed it again (now %d bytes, the newer version is %d)", len(got), len(newer))
	}
	e, ok := msgs[len(msgs)-1].(errorMsg)
	if !ok || !strings.Contains(e.err.Error(), "kept clip.mp4: it changed during the encode") {
		t.Errorf("final message %#v, want an error saying clip.mp4 changed during the encode", msgs[len(msgs)-1])
	}
	dirNames(t, dir) // fails on a scratch file left behind
}
