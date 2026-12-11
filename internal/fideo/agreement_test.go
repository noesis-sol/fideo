package fideo

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// promptOverA is a one-file batch over a.mp4, on disk, whose out_a.mp4 is
// already taken, stopped on the overwrite prompt for out_a.mp4.
func promptOverA(t *testing.T) (model, *ctxLauncher, string, string) {
	t.Helper()
	m, l := promptModel(t, 1, []string{"a.mp4"}, 0)
	src, out := m.files[0].path, getOutputPath(m.files[0].path, "")
	if err := os.WriteFile(src, []byte("the source"), 0o644); err != nil {
		t.Fatal(err)
	}
	m, _ = raisePrompt(t, m)
	return m, l, src, out
}

// TestOverwriteRefusesOutputLinkedToSourceMeanwhile pins fideo-3qq (3): an
// out_ name turned into a link to its source while the prompt is up is refused
// like one that was linked from the start, not started on the Overwrite answer
// given for the file that was there before.
func TestOverwriteRefusesOutputLinkedToSourceMeanwhile(t *testing.T) {
	m, l, src, out := promptOverA(t)
	if err := os.Remove(out); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(src, out); err != nil {
		t.Skipf("no hard links here: %v", err)
	}

	m, _ = choose(t, m, 0)

	if len(l.started) != 0 {
		t.Fatalf("a.mp4 was started over out_a.mp4, which is now a.mp4 itself")
	}
	if m.files[0].status != statusError || m.files[0].err == nil || !strings.Contains(m.files[0].err.Error(), "are one file (linked)") {
		t.Errorf("a.mp4 is %v (%v), want it refused as linked to its output", m.files[0].status, m.files[0].err)
	}
	if b, _ := os.ReadFile(src); string(b) != "the source" {
		t.Error("the source was changed")
	}
}

// TestOverwriteAsksAgainAfterOutputSwapped pins fideo-3qq (2): an Overwrite
// answer covers the file the prompt was raised for. If another file has taken
// its name since, nothing starts and the prompt is raised again, for the new
// file.
func TestOverwriteAsksAgainAfterOutputSwapped(t *testing.T) {
	m, l, _, out := promptOverA(t)
	incoming := filepath.Join(filepath.Dir(out), "incoming")
	if err := os.WriteFile(incoming, []byte("another out_a.mp4"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(incoming, out); err != nil {
		t.Fatal(err)
	}

	m, _ = choose(t, m, 0)

	if len(l.started) != 0 {
		t.Fatal("a.mp4 was started over an out_a.mp4 nobody was asked about")
	}
	if !m.showOverwritePrompt || m.currentIdx != 0 || m.pendingOutputFile != out {
		t.Errorf("want the prompt raised again for out_a.mp4; prompt %v for file %d, %s",
			m.showOverwritePrompt, m.currentIdx, filepath.Base(m.pendingOutputFile))
	}

	m, _ = choose(t, m, 0)
	if len(l.started) != 1 {
		t.Error("Overwrite on the prompt for the new out_a.mp4 should start a.mp4")
	}
}

// TestOverwriteStartsWhenPromptedFileHasGone: the file the prompt asked about
// is removed before the answer, so a.mp4 starts with nothing to replace.
func TestOverwriteStartsWhenPromptedFileHasGone(t *testing.T) {
	m, l, _, out := promptOverA(t)
	if err := os.Remove(out); err != nil {
		t.Fatal(err)
	}

	m, _ = choose(t, m, 0)

	if len(l.started) != 1 || m.showOverwritePrompt {
		t.Fatalf("a.mp4 should start, its output name now free (started %v, prompt %v)", l.started, m.showOverwritePrompt)
	}
	if m.files[0].overwriteAgreed != nil {
		t.Error("nothing is at out_a.mp4, so the encode must not be free to replace what arrives there")
	}
}
