//go:build formal

package fideo

// The mutant run shows that each property in dsProperties can fail. Every
// mutant is a small break of the code a property guards, applied to a copy of
// the source file that `go test -overlay` compiles in place of the real one,
// so the working tree is never touched. The sweep must then report the property
// broken in a batch where the code as it stands does not break it.

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

type dsMutant struct {
	name   string
	breaks string // the property that must be reported broken
	file   string
	old    string // must occur exactly once in file
	new    string
}

var dsMutants = []dsMutant{
	{name: "resolveOutputPath ignores other files' claims", breaks: "OneWriterPerFile", file: "encode.go",
		old: "if j != idx && m.files[j].outPath != \"\" {",
		new: "if false && j != idx && m.files[j].outPath != \"\" {"},
	{name: "fillSlots never prompts", breaks: "AskBeforeOverwrite", file: "handlers.go",
		old: "if clobbersOtherFile(m.files[i]) {",
		new: "if false && clobbersOtherFile(m.files[i]) {"},
	{name: "only out_ files are asked about, never an --overwrite destination", breaks: "AskBeforeOverwrite", file: "handlers.go",
		old: "return pathExists(f.outPath) && !sameFile(f.outPath, f.path)",
		new: "return pathExists(f.outPath) && !sameFile(f.outPath, f.path) && strings.HasPrefix(filepath.Base(f.outPath), outputPrefix)"},
	{name: "markInPlaceCollisions refuses nothing", breaks: "EveryVideoKept", file: "handlers.go",
		old: "if sameDestination(dests[i], dests[j], m.files[i].path) {",
		new: "if false && sameDestination(dests[i], dests[j], m.files[i].path) {"},
	{name: "markInPlaceCollisions groups files by source, so no two destinations are ever compared", breaks: "EveryVideoKept", file: "handlers.go",
		old: "\t\tkey := strings.ToLower(dests[i])\n",
		new: "\t\tkey := m.files[i].path\n"},
}

var dsNewLine = regexp.MustCompile(`BROKEN-NEW (\w+)`)

// dsChild runs TestDestinationsExplore in a child `go test`, with overlay (a
// -overlay file, or "" for the code as it is) and the extra environment, and
// returns its output.
func dsChild(t *testing.T, overlay string, env ...string) string {
	t.Helper()
	args := []string{"test", "-tags=formal", "-count=1", "-v", "-run", "^TestDestinationsExplore$"}
	if overlay != "" {
		args = append(args, "-overlay", overlay)
	}
	cmd := exec.Command("go", append(args, ".")...)
	cmd.Env = append(os.Environ(), append(env, "FIDEO_DEST_MUTANTS=")...)
	out, err := cmd.CombinedOutput()
	if err != nil && !strings.Contains(string(out), "BROKEN ") {
		t.Fatalf("the sweep did not run: %v\n%s", err, out)
	}
	return string(out)
}

// TestDestinationsMutants needs FIDEO_DEST_MUTANTS=1
// (scripts/verify-destinations.sh mutants): it compiles the package once per
// mutant. The mutants run one after another, as the sweep already uses every
// core and the filesystem does not create files any faster in parallel.
func TestDestinationsMutants(t *testing.T) {
	if os.Getenv("FIDEO_DEST_MUTANTS") == "" {
		t.Skip("run scripts/verify-destinations.sh mutants")
	}
	for _, p := range dsProperties {
		covered := false
		for _, mu := range dsMutants {
			covered = covered || mu.breaks == p.name
		}
		if !covered {
			t.Errorf("no mutant shows %s failing", p.name)
		}
	}
	// A batch in which the code as it stands already breaks a property is an
	// open finding: there a mutant shows nothing more.
	baseline := filepath.Join(t.TempDir(), "baseline")
	open := dsChild(t, "", "FIDEO_DEST_RECORD="+baseline)
	if _, err := os.Stat(baseline); err != nil {
		t.Fatalf("the sweep of the code as it stands left no record: %v\n%s", err, open)
	}
	for _, mu := range dsMutants {
		t.Run(mu.name, func(t *testing.T) {
			path, err := filepath.Abs(mu.file)
			if err != nil {
				t.Fatal(err)
			}
			src, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if n := strings.Count(string(src), mu.old); n != 1 {
				t.Fatalf("%s holds the code this mutant changes %d times, want once: the code moved on, so rewrite the mutant to break it as it is now\n%s",
					mu.file, n, mu.old)
			}
			dir := t.TempDir()
			mutated := filepath.Join(dir, mu.file)
			if err := os.WriteFile(mutated, []byte(strings.Replace(string(src), mu.old, mu.new, 1)), 0o644); err != nil {
				t.Fatal(err)
			}
			overlay, err := json.Marshal(map[string]map[string]string{"Replace": {path: mutated}})
			if err != nil {
				t.Fatal(err)
			}
			overlayFile := filepath.Join(dir, "overlay.json")
			if err := os.WriteFile(overlayFile, overlay, 0o644); err != nil {
				t.Fatal(err)
			}
			out := dsChild(t, overlayFile, "FIDEO_DEST_BASELINE="+baseline)
			fresh := map[string]bool{}
			for _, m := range dsNewLine.FindAllStringSubmatch(out, -1) {
				fresh[m[1]] = true
			}
			switch {
			case fresh[mu.breaks]:
				t.Logf("caught: %s", mu.breaks)
			case strings.Contains(out, "BROKEN "+mu.breaks):
				t.Logf("NOT SHOWN: %s breaks only in batches where the code as it stands already breaks it (an open finding), so this mutant proves nothing yet", mu.breaks)
			default:
				t.Errorf("SURVIVED: the sweep did not report %s", mu.breaks)
			}
		})
	}
}
