//go:build formal

package fideo

// Which file an encode writes is decided from file names: createModelFromPaths,
// resolveOutputPath, inPlaceDest, tempOutputPath, markInPlaceCollisions,
// mayBeOne (dests.go) and the overwrite prompt's clobbersOtherFile. This check lays
// out every small directory drawn from dsNames (shared stems, case variants,
// names that look like fideo's own outputs, one name in two Unicode forms, ß and
// SS) on the real filesystem, names its videos on a command line in one spelling
// or in several (relative, through a symlinked directory, after a ".." that
// follows a symlink, one video twice), runs a batch over them through the real
// handlers, and tests where the encodes wrote against the properties in
// dsProperties.
//
// The worker is a stand-in plugged in through model.launch. As processFile
// does, once the handler that launched it has returned it makes the scratch
// file with the real createScratch and writes a marked file there where ffmpeg
// would, and when the encode ends it puts that file at the destination with the
// real placeOutput, or for --overwrite the real finishInPlace. In some batches
// another program writes a file at each destination while its encode runs. Run
// it through the verify-output-destinations skill (scripts/verify-destinations.sh).

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

type dsProperty struct{ name, promise, harm string }

var dsProperties = []dsProperty{
	{"OneWriterPerFile",
		"No two encodes of a batch write the same file: not an output, not a scratch file, not an --overwrite destination.",
		"One encode's video overwrites another's. With --overwrite a source is replaced by a different video."},
	{"AskBeforeOverwrite",
		"A file that was there before the batch, other than an encode's own source, is written over only after the prompt named it and the user chose Overwrite. A file another program writes at a destination while its encode runs is never written over.",
		"A video nobody was asked about is destroyed."},
	{"ReportMatchesDisk",
		"An encode ends in an error only when another program wrote at its destination while it ran, and it reports done only when its destination holds its output (with --overwrite and a note, when its source was kept).",
		"fideo drops the user's Overwrite answer, or refuses a file nobody else touched, and reports a failure; or it reports done for an output that is not there."},
	{"EveryVideoKept",
		"With --overwrite, every selected video is still on disk complete when the batch ends: its original, or its own re-encode. Two sources that share a destination are both refused.",
		"A video is replaced by another video's re-encode and is gone."},
	{"RowPerNamedFile",
		"Each video the command line names is one row, and each row's path is that video, however the command line spells it.",
		"One video is encoded twice, or fideo encodes (with --overwrite, replaces) a file the user never named."},
}

const (
	dsNFC = "é"  // é as one code point
	dsNFD = "é" // é as e plus a combining accent
)

// dsNames is what a directory is drawn from. Each name is there for a reason:
// a shared stem, a case variant, a name that looks like the suffix
// resolveOutputPath adds, a name that looks like an output, one stem in the
// two forms Unicode allows, which some filesystems treat as one name, and ß and
// SS, which a case-insensitive filesystem may treat as one name although
// strings.ToLower keeps them apart.
var dsNames = []string{
	"a.mp4", "a.mov", "a.mkv", "a.MP4", "A.mov",
	"a_mov.mp4",
	"out_a.mp4", "out_a_mov.mp4",
	dsNFC + ".mp4", dsNFC + ".mov", dsNFD + ".mov", dsNFD + ".mkv",
	"ß.mov", "SS.mkv",
}

// dsShow spells a name so that the two forms of é can be told apart.
func dsShow(name string) string {
	name = strings.ReplaceAll(name, dsNFC, "é[one code point]")
	return strings.ReplaceAll(name, dsNFD, "é[e + accent]")
}

// dsBatch is one batch: a directory, how the command line spells its videos, a
// selection, the flags, and how the user answers every overwrite prompt.
type dsBatch struct {
	names     []string // the directory's videos, in row order
	mixed     bool     // spelled as dsWork.spell says; otherwise each by its absolute path
	selected  []bool
	format    string // --format, "" for none
	inPlace   bool   // --overwrite
	slots     int    // maxConcurrent
	overwrite bool   // the user answers Overwrite to every prompt; otherwise Skip
	arrive    bool   // another program writes a file at each destination, other than a source, while its encode runs
}

func (b dsBatch) key() string {
	return fmt.Sprintf("%q mixed=%v %v format=%q inPlace=%v slots=%d overwrite=%v arrive=%v", b.names, b.mixed, b.selected, b.format, b.inPlace, b.slots, b.overwrite, b.arrive)
}

// dsWork is a directory of videos and the other ways a command line can reach
// it: a relative path, a symlink to it, and a symlink to a directory inside it,
// after which ".." is the directory itself, while cleaning the path as text
// gives the directory around the link.
type dsWork struct {
	dir  string // absolute, as t.TempDir spells it
	rel  string // dir, relative to the working directory
	link string // a symlink to dir
	up   string // a symlink to dir/sub
}

// newDsWork makes root/v, root/link -> v and root/up -> v/sub. root is
// rel, relative to the working directory.
func newDsWork(root, rel string) (dsWork, error) {
	w := dsWork{dir: filepath.Join(root, "v"), rel: filepath.Join(rel, "v"), link: filepath.Join(root, "link"), up: filepath.Join(root, "up")}
	if err := os.MkdirAll(filepath.Join(w.dir, "sub"), 0o755); err != nil {
		return w, err
	}
	if err := os.Symlink("v", w.link); err != nil {
		return w, err
	}
	return w, os.Symlink(filepath.Join("v", "sub"), w.up)
}

// args are the command-line arguments that name names. In one spelling each is
// its absolute path. Mixed, the rows are named in turn relative, through the
// symlink to the directory, and after up/.., and the first is named again by
// its absolute path.
func (w dsWork) args(names []string, mixed bool) []string {
	var args []string
	sep := string(filepath.Separator)
	for k, name := range names {
		switch {
		case !mixed:
			args = append(args, filepath.Join(w.dir, name))
		case k%3 == 0:
			args = append(args, filepath.Join(w.rel, name))
		case k%3 == 1:
			args = append(args, filepath.Join(w.link, name))
		default:
			args = append(args, w.up+sep+".."+sep+name) // not Join, which would clean it
		}
	}
	if mixed {
		args = append(args, filepath.Join(w.dir, names[0]))
	}
	return args
}

func (b dsBatch) describe() string {
	var rows []string
	for i, name := range b.names {
		mark := " "
		if b.selected[i] {
			mark = "x"
		}
		rows = append(rows, fmt.Sprintf("[%s] %s", mark, dsShow(name)))
	}
	flags := "no flags"
	switch {
	case b.inPlace && b.format != "":
		flags = "--overwrite --format " + b.format
	case b.inPlace:
		flags = "--overwrite"
	case b.format != "":
		flags = "--format " + b.format
	}
	answer := "Skip"
	if b.overwrite {
		answer = "Overwrite"
	}
	spelling := "each named by its absolute path"
	if b.mixed {
		spelling = "named relative, through a symlink to the directory, after a symlink and .., in turn, and the first again by its absolute path"
	}
	others := ""
	if b.arrive {
		others = " | another program writes at each destination while its encode runs"
	}
	return fmt.Sprintf("%s | %s | %s | %d at a time | the user answers %s to every prompt%s", strings.Join(rows, ", "), spelling, flags, b.slots, answer, others)
}

// dsEncode is one encode the stand-in worker has started.
type dsEncode struct {
	idx     int
	src     string
	dest    string      // the output file, or the --overwrite destination
	scratch string      // where ffmpeg writes (tempOutputPath)
	agreed  os.FileInfo // the file an Overwrite answer launched it to replace (videoFile.overwriteAgreed)
	read    sourceLook  // --overwrite: the source as the worker looked it up when it started (lookSource)
}

// dsState is a batch in progress.
type dsState struct {
	b        dsBatch
	dir      string
	paths    []string
	now      time.Time
	launched []dsEncode // started by the handler that is still running; nothing written yet
	inflight []dsEncode // writing
	started  map[int]dsEncode
	asked    map[int]bool // directory file k was named by a prompt that got Overwrite
	arrived  map[int]bool // another program wrote at encode k's destination while it ran
	prompts  int
	steps    []string
	broken   map[string]string
}

func (st *dsState) clock() time.Time { return st.now }

func (st *dsState) fail(property, format string, args ...any) {
	if _, seen := st.broken[property]; !seen {
		st.broken[property] = fmt.Sprintf(format, args...)
	}
}

func (st *dsState) note(format string, args ...any) {
	st.steps = append(st.steps, fmt.Sprintf(format, args...))
}

// dsOriginal and dsEncode are what the files hold: every file in the directory
// starts with content of its own, and each encode writes content of its own,
// so what a file holds says which video it is. An encode is shorter than an
// original, as finishInPlace keeps a source its re-encode does not shrink.
func dsOriginal(name string) []byte {
	head := "original of " + name + " "
	return []byte(head + strings.Repeat("o", 200-len(head)))
}

func dsEncodeOf(name string) []byte { return []byte("encode of " + name) }

// dsNewcomerOf is what another program writes at the destination of the encode
// of name. Its size is not an original's, so a file written over in place is
// not unchanged.
func dsNewcomerOf(name string) []byte {
	return []byte("written by another program at the destination of " + name)
}

func (st *dsState) show(path string) string { return dsShow(filepath.Base(path)) }

// dsHeld is what a file holds: nothing (it is missing), the original of
// directory file k, the encode of directory file k, what another program wrote
// at the destination of directory file k's encode, or something else.
type dsHeld struct {
	kind string // "missing", "original", "encode", "newcomer" or "other"
	k    int
}

// held reads the file at path once. It goes by content, never by name: whether
// two names are one file is for the filesystem to say.
func (st *dsState) held(path string) dsHeld {
	b, err := os.ReadFile(path)
	if err != nil {
		return dsHeld{kind: "missing"}
	}
	for k := range st.b.names {
		switch {
		case bytes.Equal(b, dsOriginal(st.b.names[k])):
			return dsHeld{"original", k}
		case bytes.Equal(b, dsEncodeOf(st.b.names[k])):
			return dsHeld{"encode", k}
		case bytes.Equal(b, dsNewcomerOf(st.b.names[k])):
			return dsHeld{"newcomer", k}
		}
	}
	return dsHeld{kind: "other"}
}

func (st *dsState) say(h dsHeld) string {
	switch h.kind {
	case "original":
		return "the original of " + dsShow(st.b.names[h.k])
	case "encode":
		return "the encode of " + dsShow(st.b.names[h.k])
	case "newcomer":
		return "what another program wrote at the destination of " + dsShow(st.b.names[h.k])
	case "missing":
		return "missing"
	}
	return "something else"
}

// what says in words which video the file at path holds.
func (st *dsState) what(path string) string { return st.say(st.held(path)) }

// launch stands in for processFile's first lines: it only takes note of the
// encode. The real worker runs ffprobe and then ffmpeg in a goroutine of its
// own, so no file of its appears until long after the handler that launched it
// has returned. A handler that starts two files therefore never sees the first
// one's output on disk when it decides about the second.
func (st *dsState) launch(m model, idx int, _ context.Context, _ context.CancelFunc, _ int) tea.Cmd {
	e := dsEncode{idx: idx, src: m.files[idx].path, dest: m.files[idx].outPath, agreed: m.files[idx].overwriteAgreed}
	if e.dest == "" {
		e.dest = m.resolveOutputPath(idx) // processFile's fallback
	}
	e.scratch = tempOutputPath(e.dest, e.src)
	if st.b.inPlace {
		st.note("fideo starts %s, to replace %s through the scratch file %s", st.show(e.src), st.show(e.dest), st.show(e.scratch))
	} else {
		st.note("fideo starts %s, to write %s through the scratch file %s", st.show(e.src), st.show(e.dest), st.show(e.scratch))
	}
	st.launched = append(st.launched, e)
	st.started[idx] = e
	return nil
}

// write stands in for processFile up to the point ffmpeg is writing: the
// scratch file is made (createScratch, owner-only with --overwrite) and the
// encode goes there. Nothing is written at the destination until the encode
// ends (finish). In a batch where others write, another program then writes
// at the destination.
func (st *dsState) write(e dsEncode) {
	switch at := st.held(e.scratch); {
	case at.kind == "original":
		st.fail("AskBeforeOverwrite", "%s's scratch file is %s, which createScratch removes", st.show(e.src), dsShow(st.b.names[at.k]))
	case at.kind == "encode" && at.k != e.idx:
		st.fail("OneWriterPerFile", "%s's encode writes %s, which the encode of %s is writing or has written",
			st.show(e.src), st.show(e.scratch), dsShow(st.b.names[at.k]))
	}
	var perm os.FileMode = 0o666
	if st.b.inPlace {
		perm = 0o600
		// processFile's first step in place. A failed look leaves it empty, and
		// finishInPlace then keeps the source and reports an error.
		e.read, _ = lookSource(e.src)
	}
	if err := createScratch(e.scratch, perm); err != nil {
		panic(fmt.Sprintf("createScratch(%s): %v", e.scratch, err))
	}
	if err := os.WriteFile(e.scratch, dsEncodeOf(st.b.names[e.idx]), 0o644); err != nil {
		panic(fmt.Sprintf("writing %s: %v", e.scratch, err))
	}
	st.inflight = append(st.inflight, e)
	if st.b.arrive {
		st.arrive(e)
	}
}

// arrive stands in for another program writing at e's destination while e
// encodes: it creates the file where the name is free and writes over the file
// there otherwise, which is then no longer the file a prompt showed. Never at
// e's own source: a source that changes during its encode is the in-place
// check's question (verify-in-place-replace).
func (st *dsState) arrive(e dsEncode) {
	if at := st.held(e.dest); at.kind == "original" && at.k == e.idx {
		return
	}
	if err := os.WriteFile(e.dest, dsNewcomerOf(st.b.names[e.idx]), 0o644); err != nil {
		panic(fmt.Sprintf("writing %s: %v", e.dest, err))
	}
	st.arrived[e.idx] = true
	st.note("another program writes %s while %s encodes", st.show(e.dest), st.show(e.src))
}

// update hands msg to the real Update, then lets the encodes it launched
// begin to write.
func (st *dsState) update(m model, msg tea.Msg) model {
	next, _ := m.Update(msg) // the commands are the spinner's tick and tea.Quit
	for _, e := range st.launched {
		st.write(e)
	}
	st.launched = nil
	return next.(model)
}

// finish stands in for the rest of processFile, from the end of the encode, and
// returns what it reports. It tests what putting the scratch file at the
// destination did there, and the report against it.
func (st *dsState) finish(e dsEncode) tea.Msg {
	if at := st.held(e.scratch); at.kind != "encode" || at.k != e.idx {
		st.fail("OneWriterPerFile", "%s's encode finishes and the file it wrote, %s, now holds %s",
			st.show(e.src), st.show(e.scratch), st.say(at))
	}
	before := st.held(e.dest)
	if before.kind == "encode" && before.k != e.idx {
		st.fail("OneWriterPerFile", "%s's encode is to be put at %s, which the encode of %s has already been put at",
			st.show(e.src), st.show(e.dest), dsShow(st.b.names[before.k]))
	}
	report := st.place(e)
	st.judge(e, before, report)
	return report
}

// judge tests what placing e did to its destination, which held before, and
// what e reported.
func (st *dsState) judge(e dsEncode, before dsHeld, report tea.Msg) {
	after := st.held(e.dest)
	if after != before {
		switch {
		case before.kind == "original" && before.k != e.idx && !st.asked[before.k]:
			st.fail("AskBeforeOverwrite", "%s's encode is put over %s, which was there before the batch, and no prompt got Overwrite for it",
				st.show(e.src), st.show(e.dest))
		case before.kind == "newcomer":
			st.fail("AskBeforeOverwrite", "%s's encode is put over %s, which another program wrote while it encoded",
				st.show(e.src), st.show(e.dest))
		}
	}
	switch r := report.(type) {
	case errorMsg:
		if !st.arrived[e.idx] {
			st.fail("ReportMatchesDisk", "%s's encode ends in the error %q, and nothing but fideo wrote at %s",
				st.show(e.src), r.err, st.show(e.dest))
		}
	case doneMsg:
		if r.note == "" && (after.kind != "encode" || after.k != e.idx) {
			st.fail("ReportMatchesDisk", "%s's encode is reported done, and %s is %s",
				st.show(e.src), st.show(e.dest), st.say(after))
		}
	}
}

// place stands in for processFile from the end of the encode: the scratch
// file goes to the destination, and what processFile reports comes back.
func (st *dsState) place(e dsEncode) tea.Msg {
	if !st.b.inPlace {
		if err := placeOutput(e.scratch, e.dest, e.agreed); err != nil {
			_ = os.Remove(e.scratch)
			if errors.Is(err, fs.ErrExist) {
				err = fmt.Errorf("%s appeared during the encode, and was left alone", filepath.Base(e.dest))
			} else {
				err = fmt.Errorf("failed to write %s: %w", filepath.Base(e.dest), err)
			}
			st.note("the encode of %s finishes; placeOutput refuses: %v", st.show(e.src), err)
			return errorMsg{idx: e.idx, err: err}
		}
		st.note("the encode of %s finishes; placeOutput puts it at %s", st.show(e.src), st.show(e.dest))
		return doneMsg{idx: e.idx}
	}
	note, err := finishInPlace(e.scratch, e.dest, e.src, e.read, e.agreed)
	if err != nil {
		st.note("the encode of %s finishes; finishInPlace refuses: %v", st.show(e.src), err)
		return errorMsg{idx: e.idx, err: err}
	}
	if note != "" {
		st.note("the encode of %s finishes; finishInPlace keeps the file at %s (%s)", st.show(e.src), st.show(e.dest), note)
	} else {
		st.note("the encode of %s finishes; finishInPlace renames it over %s", st.show(e.src), st.show(e.dest))
	}
	return doneMsg{idx: e.idx, note: note}
}

type dsResult struct {
	b       dsBatch
	prompts int
	steps   []string
	disk    []string
	broken  map[string]string
}

// dsLayout makes dir hold exactly names, each with its original content, and
// reports whether the filesystem keeps them as that many separate files. A
// case-insensitive filesystem does not keep a.mp4 and A.mp4 apart, and one that
// normalises Unicode does not keep the two forms of é apart. It changes only
// what a previous batch left different, as creating files is what takes time.
func dsLayout(dir string, names []string) (separate bool, err error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false, err
	}
	kept := 0
	for _, e := range entries {
		if e.IsDir() {
			continue // dsWork's sub, which no batch lists
		}
		if slices.Contains(names, e.Name()) {
			kept++
			continue
		}
		if err := os.Remove(filepath.Join(dir, e.Name())); err != nil {
			return false, err
		}
	}
	for _, name := range names {
		path := filepath.Join(dir, name)
		if b, err := os.ReadFile(path); err == nil && bytes.Equal(b, dsOriginal(name)) {
			continue
		}
		if err := os.WriteFile(path, dsOriginal(name), 0o644); err != nil {
			return false, err
		}
		kept = -1 // something was written: count again
	}
	if kept == len(names) {
		return true, nil
	}
	if entries, err = os.ReadDir(dir); err != nil {
		return false, err
	}
	files := slices.DeleteFunc(entries, func(e os.DirEntry) bool { return e.IsDir() })
	return len(files) == len(names), nil
}

// dsRun lays b out in dir and runs it: enter, an answer to each prompt once it
// has been up for promptSettle, and each encode finishing in the order they
// started, with as many running side by side as the slots allow.
func dsRun(b dsBatch, w dsWork) (res dsResult, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("%s: %v", b.describe(), r)
		}
	}()
	dir := w.dir
	if separate, err := dsLayout(dir, b.names); err != nil || !separate {
		return res, fmt.Errorf("%s: laying out the directory: separate=%v, %v", b.describe(), separate, err)
	}
	st := &dsState{b: b, dir: dir, now: time.Unix(0, 0), started: map[int]dsEncode{}, asked: map[int]bool{}, arrived: map[int]bool{}, broken: map[string]string{}}
	for _, name := range b.names {
		st.paths = append(st.paths, filepath.Join(dir, name))
	}
	cfg := testConfig()
	cfg.maxConcurrent = b.slots
	cfg.inPlace = b.inPlace
	cfg.outputFormat = b.format
	m, ok := st.rows(w.args(b.names, b.mixed))
	if !ok {
		return dsResult{b: b, steps: st.steps, broken: st.broken}, nil
	}
	for k := range m.files {
		m.files[k].selected = b.selected[k] // createModelFromPaths selects every named file
	}
	m.config = cfg
	m.videoService = newVideoService(cfg)
	m.launch = st.launch
	m.clock = st.clock

	st.note("the user presses enter")
	m = st.update(m, tea.KeyMsg{Type: tea.KeyEnter})
	for k, f := range m.files {
		if f.status == statusError {
			st.note("fideo refuses %s: its --overwrite destination is shared", dsShow(b.names[k]))
		}
	}
	for step := 0; ; step++ {
		if step > 50 {
			return res, fmt.Errorf("%s: the batch did not end\n  %s", b.describe(), strings.Join(st.steps, "\n  "))
		}
		if m.showOverwritePrompt {
			st.prompts++
			st.now = st.now.Add(promptSettle)
			named := m.pendingOutputFile
			if !b.overwrite {
				st.note("the prompt asks about %s; the user chooses Skip", st.show(named))
				m = st.update(st.update(m, key("down")), tea.KeyMsg{Type: tea.KeyEnter})
				continue
			}
			at := st.held(named)
			st.note("the prompt asks about %s (%s); the user chooses Overwrite", st.show(named), st.say(at))
			if at.kind == "original" {
				st.asked[at.k] = true
			}
			m = st.update(m, tea.KeyMsg{Type: tea.KeyEnter})
			continue
		}
		if len(st.inflight) == 0 {
			break
		}
		e := st.inflight[0]
		st.inflight = st.inflight[1:]
		report := st.finish(e)
		m = st.update(st.update(m, processingStartMsg{idx: e.idx}), report)
	}
	if m.processing {
		return res, fmt.Errorf("%s: no encode is running and the batch is still processing", b.describe())
	}
	st.check()

	res = dsResult{b: b, prompts: st.prompts, steps: st.steps, broken: st.broken}
	if len(st.broken) == 0 {
		return res, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return res, err
	}
	for _, e := range entries {
		res.disk = append(res.disk, fmt.Sprintf("%s: %s", dsShow(e.Name()), st.what(filepath.Join(dir, e.Name()))))
	}
	return res, nil
}

// rows builds the model from args as Run does, and checks that its rows are the
// directory's videos in order, each once.
func (st *dsState) rows(args []string) (model, bool) {
	st.note("the user runs fideo %s", strings.Join(args, " "))
	m, err := createModelFromPaths(args)
	if err != nil {
		st.fail("RowPerNamedFile", "fideo refuses the command line: %v", err)
		return m, false
	}
	if len(m.files) != len(st.b.names) {
		st.fail("RowPerNamedFile", "%d videos are named and fideo lists %d rows", len(st.b.names), len(m.files))
		return m, false
	}
	for k, f := range m.files {
		if at := st.held(f.path); at.kind != "original" || at.k != k {
			st.fail("RowPerNamedFile", "the row for %s has the path %s, which is %s", dsShow(st.b.names[k]), f.path, st.say(at))
			return m, false
		}
	}
	return m, true
}

// check tests the directory once the batch has ended.
func (st *dsState) check() {
	for k, name := range st.b.names {
		at := st.held(st.paths[k])
		if at.kind == "original" && at.k == k || at.kind == "newcomer" {
			continue // another program wrote a newcomer, and judge tested what fideo did to it
		}
		e, started := st.started[k]
		switch {
		case st.b.inPlace && st.b.selected[k]:
			dest := "it was never started"
			if started {
				there := st.held(e.dest)
				if there.kind == "encode" && there.k == k {
					continue
				}
				dest = fmt.Sprintf("its destination %s is %s", st.show(e.dest), st.say(there))
			}
			st.fail("EveryVideoKept", "the video in %s is gone: %s is %s, and %s", dsShow(name), dsShow(name), st.say(at), dest)
		case !st.asked[k]:
			st.fail("AskBeforeOverwrite", "%s was there before the batch and is now %s, and no prompt got Overwrite for it", dsShow(name), st.say(at))
		}
	}
}

// dsDirectories returns every directory of one to three of dsNames, each in
// both row orders.
func dsDirectories() [][]string {
	n := len(dsNames)
	var dirs [][]string
	both := func(set ...string) {
		back := slices.Clone(set)
		slices.Reverse(back)
		dirs = append(dirs, set, back)
	}
	for i := 0; i < n; i++ {
		dirs = append(dirs, []string{dsNames[i]})
		for j := i + 1; j < n; j++ {
			both(dsNames[i], dsNames[j])
			for k := j + 1; k < n; k++ {
				both(dsNames[i], dsNames[j], dsNames[k])
			}
		}
	}
	return dirs
}

// dsBatches returns every batch over names: each selection, with and without
// --format mp4, with and without --overwrite, in one spelling and mixed, one at
// a time and all at once.
// A directory of three has at least two selected: one selected file writes one
// destination, so a second bystander adds nothing a directory of two lacks.
// Each batch in one spelling is run again with another program writing at
// each destination while its encode runs, except where every destination is its
// source (a plain --overwrite). What that tests is how an encode is put at its
// destination, which the spelling does not change. The answer to prompts is
// left to dsExplore.
func dsBatches(names []string) []dsBatch {
	var batches []dsBatch
	for mask := 1; mask < 1<<len(names); mask++ {
		selected := make([]bool, len(names))
		count := 0
		for k := range names {
			if selected[k] = mask&(1<<k) != 0; selected[k] {
				count++
			}
		}
		if len(names) == 3 && count < 2 {
			continue
		}
		for _, format := range []string{"", "mp4"} {
			for _, inPlace := range []bool{false, true} {
				for _, mixed := range []bool{false, true} {
					for _, arrive := range []bool{false, true} {
						if arrive && (mixed || inPlace && format == "") {
							continue
						}
						batches = append(batches, dsBatch{names: names, mixed: mixed, selected: selected, format: format, inPlace: inPlace, slots: 1, arrive: arrive})
						if count > 1 {
							batches = append(batches, dsBatch{names: names, mixed: mixed, selected: selected, format: format, inPlace: inPlace, slots: count, arrive: arrive})
						}
					}
				}
			}
		}
	}
	return batches
}

type dsOutcome struct {
	runs     int // batches in which only fideo writes
	arrivals int // batches in which another program writes at each destination
	dirs     int
	skipped  int // directories the filesystem cannot hold as that many files
	failures []dsResult
}

// dsExplore runs every batch, answering Overwrite to every prompt and, where a
// prompt came up, again answering Skip. A batch where another program writes
// is not run again with Skip: a skipped file is never started, so every encode
// that is goes to a name that was free, and a file written at a free name is
// tested in the run with Overwrite as well.
func dsExplore(t *testing.T) dsOutcome {
	t.Helper()
	dirs := dsDirectories()
	var (
		out   dsOutcome
		mu    sync.Mutex
		next  atomic.Int64
		wg    sync.WaitGroup
		fatal error
	)
	stop := func(err error) {
		mu.Lock()
		defer mu.Unlock()
		if fatal == nil {
			fatal = err
		}
	}
	for n := range runtime.GOMAXPROCS(0) {
		// One directory per worker, which dsLayout resets, under the working
		// directory, so that it can be named relative.
		rel := fmt.Sprintf("w%d", n)
		root, err := filepath.Abs(rel)
		if err != nil {
			t.Fatal(err)
		}
		work, err := newDsWork(root, rel)
		if err != nil {
			t.Fatal(err)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				i := int(next.Add(1)) - 1
				if i >= len(dirs) {
					return
				}
				ok, err := dsLayout(work.dir, dirs[i])
				if err != nil {
					stop(err)
					return
				}
				mu.Lock()
				if ok {
					out.dirs++
				} else {
					out.skipped++
				}
				mu.Unlock()
				if !ok {
					continue
				}
				for _, b := range dsBatches(dirs[i]) {
					for _, overwrite := range []bool{true, false} {
						b.overwrite = overwrite
						res, err := dsRun(b, work)
						if err != nil {
							stop(err)
							return
						}
						mu.Lock()
						if b.arrive {
							out.arrivals++
						} else {
							out.runs++
						}
						if len(res.broken) > 0 {
							out.failures = append(out.failures, res)
						}
						mu.Unlock()
						if res.prompts == 0 || b.arrive {
							break // with no prompt, Skip is the same run
						}
					}
				}
			}
		}()
	}
	wg.Wait()
	if fatal != nil {
		t.Fatal(fatal)
	}
	sort.Slice(out.failures, func(i, j int) bool {
		a, b := out.failures[i], out.failures[j]
		if len(a.b.names) != len(b.b.names) {
			return len(a.b.names) < len(b.b.names)
		}
		if len(a.steps) != len(b.steps) {
			return len(a.steps) < len(b.steps)
		}
		return a.b.key() < b.b.key()
	})
	return out
}

func dsBit(b bool) int {
	if b {
		return 1
	}
	return 0
}

// dsFilesystem says how the filesystem under the test's directory treats names.
func dsFilesystem(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	cases, err := dsLayout(dir, []string{"a", "A"})
	if err != nil {
		t.Fatal(err)
	}
	forms, err := dsLayout(dir, []string{dsNFC, dsNFD})
	if err != nil {
		t.Fatal(err)
	}
	kind := map[bool]string{true: "keeps a and A apart", false: "treats a and A as one name"}[cases]
	return kind + ", and " + map[bool]string{true: "keeps the two Unicode forms of é apart", false: "treats the two Unicode forms of é as one name"}[forms]
}

// TestDestinationsExplore is what scripts/verify-destinations.sh runs.
//
// FIDEO_DEST_RECORD names a file to write the broken batches to, and
// FIDEO_DEST_BASELINE a file of them to compare with: a property broken in a
// batch the baseline does not hold is reported as BROKEN-NEW. The mutant run
// uses both.
func TestDestinationsExplore(t *testing.T) {
	began := time.Now()
	t.Chdir(t.TempDir()) // where dsExplore puts its directories, so that they can be named relative
	out := dsExplore(t)
	t.Logf("%d batches over %d directories of 1 to 3 videos, and %d more with another program writing at each destination, in %s; %d directories left out, as this filesystem does not hold their names as separate files",
		out.runs, out.dirs, out.arrivals, time.Since(began).Round(time.Millisecond), out.skipped)
	t.Logf("this filesystem %s", dsFilesystem(t))

	baseline := map[string]bool{}
	if file := os.Getenv("FIDEO_DEST_BASELINE"); file != "" {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(string(raw), "\n") {
			baseline[line] = true
		}
	}
	var record []string
	for _, p := range dsProperties {
		var first *dsResult
		count, fresh := 0, 0
		var freshIn [2][2]int // fresh batches by [inPlace][arrive]
		for i := range out.failures {
			res := &out.failures[i]
			if _, hit := res.broken[p.name]; !hit {
				continue
			}
			count++
			line := p.name + "\t" + res.b.key()
			record = append(record, line)
			if !baseline[line] {
				fresh++
				freshIn[dsBit(res.b.inPlace)][dsBit(res.b.arrive)]++
			}
			if first == nil {
				first = res
			}
		}
		if first == nil {
			continue
		}
		if fresh > 0 && len(baseline) > 0 {
			t.Logf("BROKEN-NEW %s in %d out_ batches (%d with another program writing) and %d --overwrite batches (%d with another program writing)",
				p.name, freshIn[0][0]+freshIn[0][1], freshIn[0][1], freshIn[1][0]+freshIn[1][1], freshIn[1][1])
		}
		// The same break reads differently with and without --overwrite, so show
		// the smallest batch of the other kind as well.
		other := ""
		for i := range out.failures {
			res := &out.failures[i]
			if _, hit := res.broken[p.name]; hit && res.b.inPlace != first.b.inPlace {
				other = fmt.Sprintf("\n  and %s:\n    found: %s\n    batch: %s\n    left on disk:\n  %s",
					map[bool]string{true: "with --overwrite", false: "without --overwrite"}[res.b.inPlace],
					res.broken[p.name], res.b.describe(), strings.ReplaceAll(ipIndented(res.disk), "\n", "\n  "))
				break
			}
		}
		t.Errorf("BROKEN %s\n  promise: %s\n  harm:    %s\n  found:   %s\n  batch:   %s\n  smallest batch that breaks it (%d steps):\n%s\n  left on disk:\n%s%s\n  batches that break it: %d",
			p.name, p.promise, p.harm, first.broken[p.name], first.b.describe(), len(first.steps),
			ipNumbered(first.steps), ipIndented(first.disk), other, count)
	}
	for _, res := range out.failures {
		for name := range res.broken {
			if !slices.ContainsFunc(dsProperties, func(p dsProperty) bool { return p.name == name }) {
				t.Fatalf("BROKEN %s, which dsProperties does not describe", name)
			}
		}
	}
	if file := os.Getenv("FIDEO_DEST_RECORD"); file != "" {
		if err := os.WriteFile(file, []byte(strings.Join(record, "\n")), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
