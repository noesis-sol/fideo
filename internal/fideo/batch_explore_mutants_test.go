//go:build formal

package fideo

// The mutant run shows that each property in exProperties can fail. Every
// mutant is a small break of the code a property guards: a removed check or a
// counter swapped for another. It is applied to a copy of the source file,
// which `go test -overlay` compiles in place of the real one, so the working
// tree is never touched. The explorer must then report the property broken.

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

type exMutant struct {
	name   string
	breaks string // the property that must be reported broken
	file   string
	old    string // must occur exactly once in file
	new    string
}

var exMutants = []exMutant{
	{name: "fillSlots forgets a launched file is in flight", breaks: "OneWorkerPerFile", file: "handlers.go",
		old: "\t\tif _, inFlight := m.cancels[i]; inFlight {\n\t\t\tcontinue\n\t\t}\n\t\t// Gate capacity",
		new: "\t\t// Gate capacity"},
	{name: "fillSlots counts capacity on processingCount", breaks: "AtMostMaxConcurrent", file: "handlers.go",
		old: "if len(m.cancels) >= m.config.maxConcurrent {",
		new: "if m.processingCount >= m.config.maxConcurrent {"},
	{name: "a start under cancel releases the slot", breaks: "SlotsMatchWorkers", file: "handlers.go",
		old: "\t\tif cancel, ok := m.cancels[msg.idx]; ok {\n\t\t\tcancel()\n\t\t}\n\t\treturn m, nil",
		new: "\t\tif cancel, ok := m.cancels[msg.idx]; ok {\n\t\t\tcancel()\n\t\t}\n\t\tdelete(m.cancels, msg.idx)\n\t\treturn m, nil"},
	{name: "fillSlots never prompts", breaks: "AskBeforeOverwrite", file: "handlers.go",
		old: "if clobbersOtherFile(m.files[i]) {",
		new: "if false && clobbersOtherFile(m.files[i]) {"},
	{name: "fillSlots lets an out_ encode write its own source", breaks: "NeverWritesItsSource", file: "handlers.go",
		old: "if !m.config.inPlace && sameFile(m.files[i].outPath, m.files[i].path) {",
		new: "if false && !m.config.inPlace && sameFile(m.files[i].outPath, m.files[i].path) {"},
	{name: "every launch is free to replace what is at its destination", breaks: "AskBeforeOverwrite", file: "handlers.go",
		old: "m.files[idx].overwriteAgreed = agreed",
		new: "m.files[idx].overwriteAgreed = m.promptedFile"},
	{name: "the prompt takes enter the moment it is raised", breaks: "AskBeforeOverwrite", file: "handlers.go",
		old: "if m.now().Sub(m.promptRaisedAt) < promptSettle {",
		new: "if false && m.now().Sub(m.promptRaisedAt) < promptSettle {"},
	{name: "a new prompt keeps the last one's settle time", breaks: "AskBeforeOverwrite", file: "handlers.go",
		old: "\t\t\t\tm.currentIdx = i\n\t\t\t\tm.promptRaisedAt = m.now()\n",
		new: "\t\t\t\tm.currentIdx = i\n"},
	{name: "resolveOutputPath ignores other files' claims", breaks: "DistinctOutputs", file: "encode.go",
		old: "if j != idx && m.files[j].outPath != \"\" {",
		new: "if false && j != idx && m.files[j].outPath != \"\" {"},
	{name: "batchSettled counts on processingCount", breaks: "IdleMeansNoWorker", file: "handlers.go",
		old: "return len(m.cancels) == 0 &&",
		new: "return m.processingCount == 0 &&"},
	{name: "handleCancel never leaves processing", breaks: "NeverStuck", file: "handlers.go",
		old: "\tif m.batchSettled() {\n\t\tm.processing = false\n\t}\n\treturn m, nil\n}\n\nfunc (m model) handleKeyPress",
		new: "\treturn m, nil\n}\n\nfunc (m model) handleKeyPress"},
	{name: "handleCancel leaves the row processing", breaks: "RowsMatchWorkers", file: "handlers.go",
		old: "\tm.files[msg.idx].status = statusPending\n\tm.files[msg.idx].progress = 0",
		new: "\tm.files[msg.idx].progress = 0"},
	{name: "handleDone lowers the count for a file it never counted", breaks: "RowsMatchWorkers", file: "handlers.go",
		old: "wasProcessing := m.files[msg.idx].status == statusProcessing\n\tm.files[msg.idx].status = statusDone",
		new: "wasProcessing := true\n\tm.files[msg.idx].status = statusDone"},
	{name: "handleDone declares done after a cancel", breaks: "DoneMeansDone", file: "handlers.go",
		old: "\t\tif !m.userCancelled {\n\t\t\tm.done = true\n\t\t}\n\t}\n\treturn m, nil\n}\n\nfunc (m model) handleError",
		new: "\t\tm.done = true\n\t}\n\treturn m, nil\n}\n\nfunc (m model) handleError"},
	{name: "tryStartNextFile decides on a header count", breaks: "DisplayOnly", file: "handlers.go",
		old: "if m.showOverwritePrompt || m.userCancelled {\n\t\treturn m, nil\n\t}\n\tvar cmds []tea.Cmd\n\tm, cmds = m.fillSlots(-1, cmds)\n\tif len(cmds) > 0 {\n\t\treturn m, tea.Batch(cmds...)",
		new: "if m.showOverwritePrompt || m.userCancelled || m.completedCount >= 1 {\n\t\treturn m, nil\n\t}\n\tvar cmds []tea.Cmd\n\tm, cmds = m.fillSlots(-1, cmds)\n\tif len(cmds) > 0 {\n\t\treturn m, tea.Batch(cmds...)"},
}

var exBrokenLine = regexp.MustCompile(`BROKEN (\w+)`)

// exBrokenWith runs TestBatchExplore in a child `go test`, with overlay (a
// -overlay file, or "" for the code as it is), and returns the properties it
// reports broken. stopAt ends each scenario once that property has broken.
func exBrokenWith(t *testing.T, overlay, stopAt string) map[string]bool {
	t.Helper()
	args := []string{"test", "-tags=formal", "-count=1", "-run", "^TestBatchExplore$"}
	if overlay != "" {
		args = append(args, "-overlay", overlay)
	}
	cmd := exec.Command("go", append(args, ".")...)
	cmd.Env = append(os.Environ(), "FIDEO_BATCH_STOP_AT="+stopAt, "FIDEO_BATCH_MUTANTS=")
	out, err := cmd.CombinedOutput()
	broken := map[string]bool{}
	for _, m := range exBrokenLine.FindAllStringSubmatch(string(out), -1) {
		broken[m[1]] = true
	}
	if err != nil && len(broken) == 0 {
		t.Fatalf("the explorer did not run: %v\n%s", err, out)
	}
	return broken
}

// TestBatchExploreMutants needs FIDEO_BATCH_MUTANTS=1 (scripts/verify-batch.sh
// mutants): it compiles the package once per mutant.
func TestBatchExploreMutants(t *testing.T) {
	if os.Getenv("FIDEO_BATCH_MUTANTS") == "" {
		t.Skip("run scripts/verify-batch.sh mutants")
	}
	for _, p := range exProperties {
		if !slicesContainsMutantFor(p.name) {
			t.Errorf("no mutant shows %s failing", p.name)
		}
	}
	// A property the code as it stands already breaks is an open finding: a
	// mutant cannot show anything more about it until the finding is fixed.
	open := exBrokenWith(t, "", "")
	for _, mu := range exMutants {
		t.Run(mu.name, func(t *testing.T) {
			t.Parallel()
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
			switch broken := exBrokenWith(t, overlayFile, mu.breaks); {
			case open[mu.breaks]:
				t.Logf("NOT SHOWN: %s is already broken by the code as it stands (an open finding), so this mutant proves nothing yet", mu.breaks)
			case broken[mu.breaks]:
				t.Logf("caught: %s", mu.breaks)
			default:
				t.Errorf("SURVIVED: the explorer did not report %s (it reported %v)", mu.breaks, broken)
			}
		})
	}
}

func slicesContainsMutantFor(property string) bool {
	for _, mu := range exMutants {
		if mu.breaks == property {
			return true
		}
	}
	return false
}
