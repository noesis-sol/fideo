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
	// Without a prompt the encode is launched with no agreement, so placeOutput
	// (finishInPlace for --overwrite) refuses to replace the file and keeps it:
	// what the user sees is an error for a file nobody else touched.
	{name: "fillSlots never prompts", breaks: "ReportMatchesDisk", file: "handlers.go",
		old: "if clobbersOtherFile(m.files[i]) {",
		new: "if false && clobbersOtherFile(m.files[i]) {"},
	{name: "only out_ files are asked about, never an --overwrite destination", breaks: "ReportMatchesDisk", file: "handlers.go",
		old: "return mayExist(f.outPath) && !sameFile(f.outPath, f.path)",
		new: "return mayExist(f.outPath) && !sameFile(f.outPath, f.path) && len(filepath.Base(f.outPath)) >= len(outputPrefix) && filepath.Base(f.outPath)[:len(outputPrefix)] == outputPrefix"},
	{name: "markInPlaceCollisions refuses nothing", breaks: "EveryVideoKept", file: "handlers.go",
		old: "if a != b {",
		new: "if false && a != b {"},
	{name: "mayBeOne compares destinations as text", breaks: "EveryVideoKept", file: "dests.go",
		old: "case d.path == b.path:",
		new: "case strings.EqualFold(d.path, b.path):\n\t\tcase true:\n\t\t\tcontinue"},
	{name: "resolveOutputPath compares outputs as text", breaks: "OneWriterPerFile", file: "encode.go",
		old: "m.look.mayBeOne(&dest{path: p, file: m.look.file(p)}, claimed, func(int) { found = true })",
		new: "for _, c := range claimed { found = found || strings.EqualFold(p, c.path) }"},
	{name: "mayBeOne never asks the source, so names not on disk are one only when spelled alike", breaks: "EveryVideoKept", file: "dests.go",
		old: "case d.src == nil:",
		new: "case true:"},
	// The per-file lookups: each answers for many pairs, so one wrong answer
	// must show.
	{name: "shape.source looks the source up under the destination's extension", breaks: "EveryVideoKept", file: "dests.go",
		old: "rest[:cut]+s.ext), true",
		new: "rest[:cut]+filepath.Ext(name)), true"},
	{name: "fillSlots records a claim without its source", breaks: "OneWriterPerFile", file: "handlers.go",
		old: "m.files[i].claim = m.look.dest(m.files[i].outPath, m.files[i].path)",
		new: "m.files[i].claim = m.look.dest(m.files[i].outPath, m.files[i].outPath)"},
	// fideo-6mk: an agreed overwrite is a rename, so the file a claim was looked
	// up as is gone from its name once the encode ends.
	{name: "a claim's earlier lookup is taken to describe the file at its name now", breaks: "OneWriterPerFile", file: "handlers.go",
		old: "m.files[i].claim.kept = true",
		new: "m.files[i].claim.kept = false"},
	// The placement: an Overwrite answer reaches placeOutput (through
	// startFile and videoFile.overwriteAgreed), and placeOutput replaces only
	// the file the user agreed to, as it was then. processFile's own lines are
	// copied by hand into dsState.place, so a break there does not show here.
	{name: "placeOutput writes over whatever is at the destination", breaks: "AskBeforeOverwrite", file: "encode.go",
		old: "return renameNoReplace(tmp, dest)",
		new: "return os.Rename(tmp, dest)"},
	{name: "placeOutput takes the agreement without looking at the destination again", breaks: "AskBeforeOverwrite", file: "encode.go",
		old: "if fi, err := os.Lstat(dest); err == nil && unchanged(fi, agreed) {",
		new: "if true {"},
	{name: "an Overwrite answer launches the encode without the agreement", breaks: "ReportMatchesDisk", file: "handlers.go",
		old: "cmds = append(cmds, m.startFile(confirmed, m.promptedFile))",
		new: "cmds = append(cmds, m.startFile(confirmed, nil))"},
	{name: "createModelFromPaths keeps a row for every path", breaks: "RowPerNamedFile", file: "app.go",
		old: "return info != nil && seen != nil && os.SameFile(seen, info)",
		new: "return false"},
	{name: "collectVideosFromArg cleans a named file's directory as text", breaks: "RowPerNamedFile", file: "app.go",
		old: "dir, err := physicalDir(arg[:len(arg)-len(name)])",
		new: "dir, err := arg[:len(arg)-len(name)], error(nil)"},
}

var dsNewLine = regexp.MustCompile(`BROKEN-NEW (\w+)(.*)`)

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
			fresh := map[string]string{}
			for _, m := range dsNewLine.FindAllStringSubmatch(out, -1) {
				fresh[m[1]] = m[1] + m[2]
				t.Logf("newly broken: %s%s", m[1], m[2])
			}
			switch {
			case fresh[mu.breaks] != "":
				t.Logf("caught: %s", mu.breaks)
			case strings.Contains(out, "BROKEN "+mu.breaks):
				t.Logf("NOT SHOWN: %s breaks only in batches where the code as it stands already breaks it (an open finding), so this mutant proves nothing yet", mu.breaks)
			default:
				t.Errorf("SURVIVED: the sweep did not report %s", mu.breaks)
			}
		})
	}
}
