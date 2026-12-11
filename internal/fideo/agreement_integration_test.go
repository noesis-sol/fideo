//go:build integration

package fideo

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// batchWorker readies m to run the real worker through the batch under cfg,
// and returns the worker whose messages collect reads. Prompts settle at once.
func batchWorker(m *model, cfg compressionConfig) *worker {
	m.config = cfg
	m.videoService = newVideoService(cfg)
	m.clock = patientClock()
	w := &worker{vs: m.videoService, ch: make(chan tea.Msg, 1024)}
	w.vs.send = func(msg tea.Msg) { w.ch <- msg }
	return w
}

// onFirstProgress returns a collect hook that calls act once, when the encode
// first reports progress: ffmpeg is running and has opened its output.
func onFirstProgress(act func()) (func(tea.Msg), *bool) {
	done := false
	return func(msg tea.Msg) {
		if _, ok := msg.(progressMsg); ok && !done {
			done = true
			act()
		}
	}, &done
}

func noScratchLeft(t *testing.T, dir string) {
	t.Helper()
	for _, name := range dirNames(t, dir) {
		if strings.Contains(name, tempOutputMarker) {
			t.Errorf("scratch file %s left behind", name)
		}
	}
}

// TestAgreedConversionLeavesSwappedDestinationAlone pins fideo-3qq (2): an
// Overwrite answer covers the clip.mp4 the prompt was about. Another program
// that puts a different clip.mp4 in its place during the encode keeps it, and
// clip.mov is kept.
func TestAgreedConversionLeavesSwappedDestinationAlone(t *testing.T) {
	requireBinaries(t, "ffmpeg", "ffprobe")
	dir := t.TempDir()
	src := filepath.Join(dir, "clip.mov")
	makeLongClip(t, src)
	before := readFile(t, src)
	dest := filepath.Join(dir, "clip.mp4")
	if err := os.WriteFile(dest, []byte("the clip.mp4 the prompt asked about"), 0o644); err != nil {
		t.Fatal(err)
	}
	const swapped = "another clip.mp4, put in place of the first while clip.mov was encoding"

	cfg := workerTestConfig()
	cfg.preset = "veryslow" // keep the encode running past its first progress report
	cfg.resolution = "720"
	cfg.inPlace = true
	cfg.outputFormat = "mp4"
	m := newModel([]videoFile{{path: src, name: "clip.mov", selected: true}})
	w := batchWorker(&m, cfg)
	m, _ = raisePrompt(t, m)
	m, _ = choose(t, m, 0)

	hook, swappedIn := onFirstProgress(func() {
		tmp := filepath.Join(dir, "incoming")
		if err := os.WriteFile(tmp, []byte(swapped), 0o644); err != nil {
			t.Error(err)
		}
		if err := os.Rename(tmp, dest); err != nil {
			t.Error(err)
		}
	})
	msgs := w.collect(t, hook)
	if !*swappedIn {
		t.Fatalf("the encode ended before clip.mp4 could be swapped; messages %#v", msgs)
	}

	if got, _ := os.ReadFile(dest); string(got) != swapped {
		t.Errorf("the clip.mp4 swapped in during the encode was replaced (now %d bytes)", len(got))
	}
	if got, _ := os.ReadFile(src); string(got) != string(before) {
		t.Error("clip.mov must be kept as it was")
	}
	if text := errorText(t, msgs[len(msgs)-1]); !strings.Contains(text, "clip.mp4 appeared during the encode") {
		t.Errorf("error %q, want one saying clip.mp4 appeared during the encode", text)
	}
	noScratchLeft(t, dir)
}

// TestOutputArrivingMidEncodeIsLeftAlone pins fideo-3qq (3): without
// --overwrite, an out_ file that another program writes after the batch found
// the name free is not truncated or replaced by the encode.
func TestOutputArrivingMidEncodeIsLeftAlone(t *testing.T) {
	requireBinaries(t, "ffmpeg", "ffprobe")
	dir := t.TempDir()
	src := filepath.Join(dir, "clip.mp4")
	makeLongClip(t, src)
	before := readFile(t, src)
	out := filepath.Join(dir, "out_clip.mp4")
	const other = "an out_clip.mp4 another program wrote while clip.mp4 was encoding"

	cfg := workerTestConfig()
	cfg.preset = "veryslow"
	cfg.resolution = "720"
	m := newModel([]videoFile{{path: src, name: "clip.mp4", selected: true}})
	w := batchWorker(&m, cfg)
	if m, _ = m.dispatch(key("enter")); m.showOverwritePrompt || len(m.cancels) != 1 {
		t.Fatalf("enter should start clip.mp4 with no prompt (prompt %v, running %d)", m.showOverwritePrompt, len(m.cancels))
	}

	hook, arrived := onFirstProgress(func() {
		if err := os.WriteFile(out, []byte(other), 0o644); err != nil {
			t.Error(err)
		}
	})
	msgs := w.collect(t, hook)
	if !*arrived {
		t.Fatalf("the encode ended before out_clip.mp4 could arrive; messages %#v", msgs)
	}

	if got, _ := os.ReadFile(out); string(got) != other {
		t.Errorf("out_clip.mp4 arrived during the encode and was overwritten (now %d bytes)", len(got))
	}
	if got, _ := os.ReadFile(src); string(got) != string(before) {
		t.Error("clip.mp4 must be left as it was")
	}
	if text := errorText(t, msgs[len(msgs)-1]); !strings.Contains(text, "out_clip.mp4 appeared during the encode") {
		t.Errorf("error %q, want one saying out_clip.mp4 appeared during the encode", text)
	}
	noScratchLeft(t, dir)
}
