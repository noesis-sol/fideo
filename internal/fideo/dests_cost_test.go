package fideo

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// countingLookup is the os package's lookups, counted.
func countingLookup(n *int) lookup {
	return lookup{
		stat:  func(p string) (os.FileInfo, error) { *n++; return os.Stat(p) },
		lstat: func(p string) (os.FileInfo, error) { *n++; return os.Lstat(p) },
	}
}

// costRows makes n videos in one directory, every one selected, as rows the
// way the command line makes them.
func costRows(t *testing.T, n int, ext string) []videoFile {
	t.Helper()
	dir := t.TempDir()
	for i := range n {
		writeFiles(t, dir, fmt.Sprintf("clip%04d%s", i, ext))
	}
	m, err := createModelFromPaths([]string{dir})
	if err != nil {
		t.Fatal(err)
	}
	for i := range m.files {
		m.files[i].selected = true
	}
	return m.files
}

// TestDestinationChecksCostLookupsPerFile pins fideo-k1f: starting a batch
// asks the filesystem a few questions per file, not one per pair of files. Put
// pair by pair, 300 files cost tens of thousands of lookups and 2000 froze the
// screen for 15 seconds. The bound is loose on purpose: it holds for any
// per-file scheme and fails for any per-pair one.
func TestDestinationChecksCostLookupsPerFile(t *testing.T) {
	const n = 300
	const perFile = 10
	launchNothing := func(model, int, context.Context, context.CancelFunc, int) tea.Cmd { return nil }

	t.Run("--overwrite --format mp4 refuses shared destinations", func(t *testing.T) {
		m := newModel(costRows(t, n, ".mov"))
		m.config = testConfig()
		m.config.inPlace, m.config.outputFormat = true, "mp4"
		lookups := 0
		m.look = countingLookup(&lookups)
		m.markInPlaceCollisions()
		for _, f := range m.files {
			if f.status != statusPending {
				t.Fatalf("%s was refused: %v", f.name, f.err)
			}
		}
		if lookups > perFile*n {
			t.Errorf("%d lookups for %d files, want at most %d", lookups, n, perFile*n)
		}
	})

	for _, rerun := range []bool{false, true} {
		t.Run(fmt.Sprintf("out_ names, earlier outputs on disk: %v", rerun), func(t *testing.T) {
			m := newModel(costRows(t, n, ".mov"))
			m.config = testConfig()
			m.config.outputFormat, m.config.maxConcurrent = "mp4", n
			m.launch = launchNothing
			if rerun {
				for _, f := range m.files {
					writeFiles(t, filepath.Dir(f.path), filepath.Base(getOutputPath(f.path, "mp4")))
				}
			}
			lookups := 0
			m.look = countingLookup(&lookups)
			named := 0
			for range n {
				next, _ := m.fillSlots(-1, nil)
				m = next
				named = 0
				for i, f := range m.files {
					if f.outPath != "" {
						named++
						if want := getOutputPath(f.path, "mp4"); f.outPath != want {
							t.Fatalf("file %d named %q, want %q", i, f.outPath, want)
						}
					}
				}
				if named == n {
					break
				}
				// An existing out_ file stops fillSlots at its prompt. Take the
				// prompted file out of the queue, keeping its claim, as an
				// Overwrite answer would, and go on naming the rest.
				if !m.showOverwritePrompt {
					t.Fatalf("fillSlots named %d of %d files and raised no prompt", named, n)
				}
				m.showOverwritePrompt = false
				m.files[m.currentIdx].status = statusDone
			}
			if named != n {
				t.Fatalf("named %d of %d files", named, n)
			}
			if lookups > perFile*n {
				t.Errorf("%d lookups for %d files, want at most %d", lookups, n, perFile*n)
			}
			t.Logf("%d lookups for %d files", lookups, n)
		})
	}
}
