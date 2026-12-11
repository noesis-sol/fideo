package fideo

import (
	"strings"
	"testing"
)

// A doneMsg for a file that was never counted as running must leave the
// running count alone, as an errorMsg or a cancelMsg does (fideo-8mv). It
// happens today when c is pressed while a worker's start is in transit: the
// start is dropped, and the worker can still finish cleanly.
func TestDoneForUnstartedFileKeepsCount(t *testing.T) {
	tests := []struct {
		name   string
		before []any // what reaches the batch before b's doneMsg
	}{
		{"start dropped after c", []any{key("c"), processingStartMsg{idx: 1}}},
		{"no start at all", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// a is encoding and counted; b is launched but not yet counted.
			m, _ := batchModel(t, 2, []string{"a.mp4", "b.mp4"}, 0)
			m.cancels[1] = func() {}
			for _, msg := range tt.before {
				m, _ = m.dispatch(msg)
			}

			m, _ = m.dispatch(doneMsg{idx: 1})

			if m.files[0].status != statusProcessing {
				t.Fatalf("a.mp4 is %v, want still processing", m.files[0].status)
			}
			if m.processingCount != 1 {
				t.Errorf("processingCount = %d, want 1: a.mp4 is still encoding", m.processingCount)
			}
			if header := m.View(); !strings.Contains(header, "Processing 1 of 2") {
				t.Errorf("header does not count a.mp4 as processing:\n%s", header)
			}
		})
	}
}
