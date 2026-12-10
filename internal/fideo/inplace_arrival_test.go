package fideo

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// TestFinishInPlaceLeavesAnArrivalAlone pins fideo-8lb: a --format conversion
// whose destination was free when the encode started must not replace a file
// that another program put there since. Only an Overwrite answer for the file
// at the destination lets the conversion replace it.
func TestFinishInPlaceLeavesAnArrivalAlone(t *testing.T) {
	tests := []struct {
		name     string
		atDest   bool // a file is at clip.mp4 when the encode finishes
		linked   bool // clip.mp4 is a hard link to clip.mov
		agreed   bool
		replaced bool // clip.mp4 ends as the re-encode and clip.mov is removed
	}{
		{"destination still free", false, false, false, true},
		{"a file arrived, not agreed", true, false, false, false},
		{"the agreed file is still there", true, false, true, true},
		{"agreed, and the file has gone", false, false, true, true},
		{"the destination is another name of the source", false, true, false, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			src := filepath.Join(dir, "clip.mov")
			dest := filepath.Join(dir, "clip.mp4")
			tmp := tempOutputPath(dest, src)
			writeSized(t, src, 200, 's')
			writeSized(t, tmp, 100, 't')
			if tt.atDest {
				writeSized(t, dest, 300, 'n')
			}
			if tt.linked {
				if err := os.Link(src, dest); err != nil {
					t.Skipf("no hard links here: %v", err)
				}
			}

			_, err := finishInPlace(tmp, dest, src, tt.agreed)

			if pathExists(tmp) {
				t.Errorf("scratch file %s left behind", filepath.Base(tmp))
			}
			got, _ := os.ReadFile(dest)
			if tt.replaced {
				if err != nil {
					t.Fatalf("finishInPlace: %v", err)
				}
				if string(got) != strings.Repeat("t", 100) {
					t.Errorf("clip.mp4 holds %d bytes, want the 100-byte re-encode", len(got))
				}
				if pathExists(src) {
					t.Error("the converted source should be removed")
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "clip.mp4 appeared during the encode") {
				t.Errorf("err = %v, want one that says clip.mp4 appeared during the encode", err)
			}
			if string(got) != strings.Repeat("n", 300) {
				t.Errorf("the file that arrived at clip.mp4 was changed: now %d bytes", len(got))
			}
			if b, _ := os.ReadFile(src); string(b) != strings.Repeat("s", 200) {
				t.Error("the source must be left as it was")
			}
		})
	}
}

// agreementLauncher stands in for processFile through model.launch and records,
// per launch, whether the worker was handed an Overwrite agreement.
type agreementLauncher struct{ agreed map[int]bool }

func (l *agreementLauncher) launch(m model, idx int, _ context.Context, _ context.CancelFunc, _ int) tea.Cmd {
	l.agreed[idx] = m.files[idx].overwriteAgreed
	return func() tea.Msg { return nil }
}

// TestOnlyAnOverwriteAnswerAgreesToReplace checks what the batch hands the
// worker: an encode started by Overwrite at the prompt may replace the file at
// its destination; one that needed no prompt may not, even when the same file
// was agreed for in an earlier, cancelled run.
func TestOnlyAnOverwriteAnswerAgreesToReplace(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.mov"), filepath.Join(dir, "b.mov")
	writeSized(t, filepath.Join(dir, "a.mp4"), 10, 'o') // a's destination is taken
	m := newModel([]videoFile{{path: a, name: "a.mov", selected: true}, {path: b, name: "b.mov", selected: true}})
	m.config.inPlace = true
	m.config.outputFormat = "mp4"
	m.config.maxConcurrent = 2
	l := &agreementLauncher{agreed: map[int]bool{}}
	m.launch = l.launch
	m.clock = patientClock()

	m, _ = raisePrompt(t, m)
	m, _ = choose(t, m, 0)
	if !l.agreed[0] {
		t.Error("a.mov was started by Overwrite, so it may replace a.mp4")
	}
	if agreed, started := l.agreed[1]; !started || agreed {
		t.Errorf("b.mov needed no prompt, so it must not be free to replace b.mp4 (started %v, agreed %v)", started, agreed)
	}

	// a.mp4 goes away and a's encode is cancelled; when b's slot frees, a is
	// started again with no prompt, and the earlier answer is not carried over.
	if err := os.Remove(filepath.Join(dir, "a.mp4")); err != nil {
		t.Fatal(err)
	}
	l.agreed = map[int]bool{}
	m, _ = m.dispatch(cancelMsg{idx: 0})
	m, _ = m.dispatch(doneMsg{idx: 1})
	if m.showOverwritePrompt {
		t.Fatal("a.mp4 is gone, so starting a.mov again should not prompt")
	}
	if agreed, started := l.agreed[0]; !started || agreed {
		t.Errorf("a.mov's second run needed no prompt, so it must not be free to replace a.mp4 (started %v, agreed %v)", started, agreed)
	}
}
