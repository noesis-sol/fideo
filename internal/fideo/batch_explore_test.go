//go:build formal

package fideo

// Exhaustive check of the batch state machine (handlers.go).
//
// The UI half is the real code: every step below is one call to model.Update,
// which Bubble Tea runs one at a time on its event loop, so one call is one
// indivisible step. The other half is a stand-in for the processFile worker
// (encode.go), plugged in through model.launch: it starts nothing and only
// decides which message the worker hands to the UI next. program.Send blocks
// until the event loop takes the message, so a worker has at most one message
// in transit and "the worker sends, the UI handles" is one step too.
//
// From the picker, the explorer tries every key the batch reacts to, every
// message a running worker may send next, and promptSettle passing, in every
// order, until no new state turns up. Each state is checked against the
// properties in exProperties. Run it through the verify-batch-state-machine
// skill (scripts/verify-batch.sh).

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
)

// exProperty is one promise the batch makes, in plain words.
type exProperty struct {
	name    string
	promise string
	harm    string
}

var exProperties = []exProperty{
	{"OneWorkerPerFile",
		"A file never has two encodes running at once.",
		"Two ffmpeg processes write one output; with --overwrite a half-written file can replace the source."},
	{"AtMostMaxConcurrent",
		"No more encodes run at once than maxConcurrent allows.",
		"Jobs thrash the CPU, and a hardware encoder runs out of sessions and fails files."},
	{"SlotsMatchWorkers",
		"m.cancels holds exactly the running encodes, each under the cancel func that stops it.",
		"An encode that c, ctrl+c and quitting cannot stop, or a slot that never frees."},
	{"AskBeforeOverwrite",
		"An encode starts over an existing file other than its own source only on an Overwrite answer given after the prompt had shown that file's name for promptSettle.",
		"A video the user was never asked about is destroyed."},
	{"NeverWritesItsSource",
		"Outside --overwrite an encode never starts whose destination is its own source (an out_ name linked to it).",
		"ffmpeg truncates the file it is reading: the source is destroyed and its row reads done."},
	{"DistinctOutputs",
		"Two running encodes never write the same destination.",
		"One output clobbers the other; with --overwrite a source is lost."},
	{"IdleMeansNoWorker",
		"While the UI is idle (m.processing is false) no encode is running.",
		"q quits, or enter starts a second batch, on top of a live encode."},
	{"NeverStuck",
		"The UI is never left processing with no encode running and no prompt shown.",
		"The app ignores q, c and ctrl+c for good; the user has to kill it."},
	{"RowsMatchWorkers",
		"A row is marked processing only while its encode runs, and processingCount is the number of rows marked processing.",
		"A file stuck as processing can never be started again in this session; a wrong count misreports the header and stops the spinner while an encode runs."},
	{"DoneMeansDone",
		"The batch is declared done only when no encode is running and no selected file is left unstarted.",
		"The footer says \"All done!\" for files that were never encoded."},
	{"DisplayOnly",
		"The messages and model fields the explorer leaves out (resize, spinner tick, progress and info messages; the cursor, the header counts, the done flag, the rows' display text, and the prompt's fields once it is closed) change nothing the batch decides on.",
		"The explorer merges states that differ only in them, so its result would not cover the difference."},
}

// exScenario is one bounded world to explore.
type exScenario struct {
	name          string
	sources       []string          // the picker's rows, in order; none selected at the start
	existing      []string          // other files already on disk
	links         map[string]string // name: a hard link to that source
	maxConcurrent int
	inPlace       bool   // --overwrite
	format        string // --format

	dir  string
	base model
}

func exScenarios() []*exScenario {
	return []*exScenario{
		{name: "two prompts", sources: []string{"a.mp4", "b.mp4"},
			existing: []string{"out_a.mp4", "out_b.mp4"}, maxConcurrent: 2},
		{name: "shared stem, 2 slots", sources: []string{"a.mp4", "a.mov", "b.mp4"},
			existing: []string{"out_a.mp4", "out_b.mp4"}, maxConcurrent: 2, format: "mp4"},
		{name: "shared stem, 1 slot", sources: []string{"a.mp4", "a.mov", "b.mp4"},
			existing: []string{"out_a.mp4", "out_b.mp4"}, maxConcurrent: 1, format: "mp4"},
		{name: "out_ name linked to its source", sources: []string{"a.mp4", "b.mp4"},
			existing: []string{"out_b.mp4"}, links: map[string]string{"out_a.mp4": "a.mp4"}, maxConcurrent: 1},
		{name: "--overwrite --format mp4", sources: []string{"a.mov", "a.mp4", "b.mov"},
			existing: []string{"b.mp4"}, maxConcurrent: 2, inPlace: true, format: "mp4"},
	}
}

// prepare writes the scenario's files into a fresh directory and builds the
// picker model every exploration starts from.
func (sc *exScenario) prepare(t *testing.T) {
	t.Helper()
	sc.dir = t.TempDir()
	files := make([]videoFile, len(sc.sources))
	for i, name := range sc.sources {
		files[i] = videoFile{path: filepath.Join(sc.dir, name), name: name}
	}
	for _, name := range append(slices.Clone(sc.sources), sc.existing...) {
		if err := os.WriteFile(filepath.Join(sc.dir, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for name, src := range sc.links {
		if err := os.Link(filepath.Join(sc.dir, src), filepath.Join(sc.dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	sc.base = newModel(files)
	sc.base.config.maxConcurrent = sc.maxConcurrent
	sc.base.config.inPlace = sc.inPlace
	sc.base.config.outputFormat = sc.format
}

// exWorker is a running processFile worker: the file it encodes, the context
// startFile gave it, and how far it got.
type exWorker struct {
	idx      int
	ctx      context.Context
	encoding bool   // has sent processingStartMsg
	out      string // the destination it will write
	stop     context.CancelFunc
}

func bit(v bool) byte {
	if v {
		return 1
	}
	return 0
}

// exState is the UI model plus everything outside it.
type exState struct {
	sc      *exScenario
	m       model
	workers []*exWorker
	quit    bool

	// now is what the model's clock reads. Only the settle event moves it.
	now time.Time
	// read is the output path of the prompt on screen once it has been there for
	// promptSettle: the prompt the user has had time to read. "" while the prompt
	// is newer than that, or there is none. The explorer keeps it by watching the
	// prompt change, not from m.promptRaisedAt, so it does not lean on the code
	// it checks.
	read string
	// consent is read at the moment the user chose Overwrite, while that key
	// press is being handled; "" otherwise.
	consent string
	// twin marks a perturbed copy, which keeps the done flag perturb gave it.
	twin   bool
	broken map[string]string // property name -> what went wrong
}

func (sc *exScenario) initial() *exState {
	s := &exState{sc: sc, now: time.Unix(0, 0), broken: map[string]string{}}
	s.m = sc.base
	s.m.files = slices.Clone(sc.base.files)
	s.m.cancels = map[int]context.CancelFunc{}
	s.m.launch = s.launch
	s.m.clock = s.clock
	return s
}

func (s *exState) clock() time.Time { return s.now }

// prompt identifies what the overwrite prompt shows, or is zero when it is down.
func (s *exState) prompt() (p struct {
	up   bool
	path string
	idx  int
}) {
	if s.m.showOverwritePrompt {
		p.up, p.path, p.idx = true, s.m.pendingOutputFile, s.m.currentIdx
	}
	return p
}

// clone copies the state so one event can be tried without touching it. Each
// running worker gets a fresh context, registered under its file in m.cancels:
// that wiring is what verifySlots confirmed on the original before it was cloned.
func (s *exState) clone() *exState {
	c := &exState{sc: s.sc, quit: s.quit, now: s.now, read: s.read, broken: map[string]string{}}
	c.m = s.m
	c.m.files = slices.Clone(s.m.files)
	c.m.cancels = make(map[int]context.CancelFunc, len(s.m.cancels))
	for idx, cancel := range s.m.cancels {
		c.m.cancels[idx] = cancel
	}
	c.m.launch = c.launch
	c.m.clock = c.clock
	for _, w := range s.workers {
		ctx, cancel := context.WithCancel(context.Background())
		copied := &exWorker{idx: w.idx, ctx: ctx, encoding: w.encoding, out: w.out, stop: cancel}
		if w.ctx.Err() != nil {
			copied.stop()
		}
		if _, registered := s.m.cancels[w.idx]; registered {
			c.m.cancels[w.idx] = copied.stop
		}
		c.workers = append(c.workers, copied)
	}
	return c
}

func (s *exState) fail(property, format string, args ...any) {
	if _, ok := s.broken[property]; !ok {
		s.broken[property] = fmt.Sprintf(format, args...)
	}
}

func (s *exState) worker(idx int) *exWorker {
	for _, w := range s.workers {
		if w.idx == idx {
			return w
		}
	}
	return nil
}

func (s *exState) name(idx int) string {
	if idx < 0 || idx >= len(s.sc.sources) {
		return fmt.Sprintf("file %d", idx)
	}
	return s.sc.sources[idx]
}

// launch stands in for processFile through model.launch. startFile has just
// registered the file's cancel func; the worker is running from here on.
func (s *exState) launch(m model, idx int, ctx context.Context, _ context.CancelFunc, _ int) tea.Cmd {
	f := m.files[idx]
	if f.outPath == "" {
		f.outPath = m.resolveOutputPath(idx) // processFile's own fallback
	}
	if s.worker(idx) != nil {
		s.fail("OneWorkerPerFile", "a second encode of %s started while the first was still running", f.name)
	}
	for _, w := range s.workers {
		if strings.EqualFold(w.out, f.outPath) {
			s.fail("DistinctOutputs", "%s and %s both write %s", s.name(w.idx), f.name, filepath.Base(f.outPath))
		}
	}
	if !s.sc.inPlace && sameFile(f.outPath, f.path) {
		s.fail("NeverWritesItsSource", "%s started writing %s, which is %s itself", f.name, filepath.Base(f.outPath), f.name)
	}
	if clobbersOtherFile(f) && s.consent != f.outPath {
		s.fail("AskBeforeOverwrite", "%s started over the existing %s without an Overwrite answer to a prompt the user had time to read",
			f.name, filepath.Base(f.outPath))
	}
	if f.overwriteAgreed != nil && s.consent != f.outPath {
		s.fail("AskBeforeOverwrite", "%s started free to replace whatever is at %s without an Overwrite answer to a prompt the user had time to read",
			f.name, filepath.Base(f.outPath))
	}
	s.workers = append(s.workers, &exWorker{idx: idx, ctx: ctx, out: f.outPath})
	if len(s.workers) > s.sc.maxConcurrent {
		s.fail("AtMostMaxConcurrent", "%d encodes running with maxConcurrent %d", len(s.workers), s.sc.maxConcurrent)
	}
	return nil
}

// exEvent is one thing that can happen next.
type exEvent struct {
	key    string // a key press, when non-empty
	toggle bool   // or the user walks the cursor to row worker and presses space
	worker int    // otherwise the file whose worker sends send…
	send   string // …"start", "done", "error" or "cancel"
	settle bool   // or promptSettle passes with the prompt on screen
}

// exKeys are the keys the batch reacts to. j/k, esc and the paging keys are
// aliases or pure navigation. Space is the toggle event: it reads the cursor,
// which the fingerprint leaves out, so the event first walks the cursor to its
// row with real home/down presses. Down and up matter on the overwrite prompt,
// where they move its cursor.
var exKeys = []string{"enter", "c", "ctrl+c", "q", "a", "down", "up"}

func exKeyMsg(k string) tea.KeyMsg {
	switch k {
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "ctrl+c":
		return tea.KeyMsg{Type: tea.KeyCtrlC}
	}
	return key(k)
}

func (sc *exScenario) events() []exEvent {
	var evs []exEvent
	for _, k := range exKeys {
		evs = append(evs, exEvent{key: k})
	}
	for idx := range sc.sources {
		evs = append(evs, exEvent{toggle: true, worker: idx})
		for _, send := range []string{"start", "done", "error", "cancel"} {
			evs = append(evs, exEvent{worker: idx, send: send})
		}
	}
	return append(evs, exEvent{settle: true})
}

// enabled reports whether ev can happen in this state.
func (s *exState) enabled(ev exEvent) bool {
	switch {
	case s.quit:
		return false
	case ev.toggle:
		// On the prompt, home and down would move its cursor instead.
		return !s.m.showOverwritePrompt
	case ev.key != "":
		return true
	case ev.settle:
		// Time passing matters only to a prompt that has not settled yet.
		return s.m.showOverwritePrompt &&
			(s.read != s.m.pendingOutputFile || s.now.Sub(s.m.promptRaisedAt) < promptSettle)
	}
	w := s.worker(ev.worker)
	if w == nil {
		return false
	}
	switch ev.send {
	case "start":
		// cmd.Start succeeded; the send can still be in transit when c is pressed.
		return !w.encoding
	case "done":
		// ffmpeg exited cleanly, which it can do just before a cancel reaches it.
		// processFile always sends its start first, but a start that arrives
		// after c is dropped, so the batch must take a done for a file it never
		// counted as running. The stand-in also sends done with no start at all,
		// so the batch is checked against a worker that skips it (fideo-8mv).
		return true
	case "cancel":
		// The worker reports a cancel only once it has seen its context cancelled.
		return w.ctx.Err() != nil
	}
	// "error": probe, scratch file, ffmpeg or finishInPlace failed. The worker
	// chose errorMsg over cancelMsg before the blocking send, so it can arrive
	// after a cancel too.
	return true
}

// step applies ev, which must be enabled, then checks the resulting state.
func (s *exState) step(t *testing.T, ev exEvent) {
	before := s.prompt()
	switch {
	case ev.settle:
		s.now = s.now.Add(promptSettle)
	case ev.toggle:
		s.run(t, s.update(key("home")))
		for i := 0; i < ev.worker; i++ {
			s.run(t, s.update(key("down")))
		}
		s.run(t, s.update(key("space")))
	case ev.key != "":
		if ev.key == "enter" && s.m.showOverwritePrompt && s.m.overwriteCursor == 0 {
			s.consent = s.read
		}
		s.run(t, s.update(exKeyMsg(ev.key)))
		s.consent = ""
	case ev.send == "start":
		s.worker(ev.worker).encoding = true
		s.update(processingStartMsg{idx: ev.worker}) // the command is the spinner's tick
	default:
		w := s.worker(ev.worker)
		s.workers = slices.DeleteFunc(s.workers, func(o *exWorker) bool { return o == w })
		var msg tea.Msg
		switch ev.send {
		case "done":
			msg = doneMsg{idx: ev.worker}
		case "error":
			msg = errorMsg{idx: ev.worker, err: errors.New("ffmpeg failed")}
		case "cancel":
			msg = cancelMsg{idx: ev.worker}
		}
		s.run(t, s.update(msg))
	}
	switch after := s.prompt(); {
	case after != before:
		s.read = "" // a prompt the user has not had time to read, or none
	case ev.settle:
		s.read = after.path
	}
	s.check()
}

// update hands msg to the real Update. The done flag is cleared first, so the
// check below sees every time a handler declares the batch done, not only the
// first; the perturbed twin shows that no handler reads the flag.
func (s *exState) update(msg tea.Msg) tea.Cmd {
	if !s.twin {
		s.m.done = false
	}
	next, cmd := s.m.Update(msg)
	s.m = next.(model)
	if s.m.done && !s.twin {
		if len(s.workers) > 0 {
			s.fail("DoneMeansDone", "declared done while %s is still encoding", s.name(s.workers[0].idx))
		}
		for _, f := range s.m.files {
			if f.selected && f.status == statusPending {
				s.fail("DoneMeansDone", "declared done with %s selected and never started", f.name)
			}
		}
	}
	return cmd
}

// run executes a command a handler returned: tea.Quit ends the program, and
// anything else is news to the explorer.
func (s *exState) run(t *testing.T, cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	result := make(chan tea.Msg, 1)
	go func() { result <- cmd() }()
	var msg tea.Msg
	select {
	case msg = <-result:
	case <-time.After(5 * time.Second):
		t.Fatalf("a handler returned a command that did not finish; teach exState.run about it")
	}
	switch msg := msg.(type) {
	case nil:
	case tea.QuitMsg:
		s.quit = true
	case tea.BatchMsg:
		for _, c := range msg {
			s.run(t, c)
		}
	default:
		t.Fatalf("a handler's command produced %T; teach exState.run and exScenario.events about it", msg)
	}
}

// check tests the properties that can be read off a state.
func (s *exState) check() {
	for _, w := range s.workers {
		if _, ok := s.m.cancels[w.idx]; !ok {
			s.fail("SlotsMatchWorkers", "%s is encoding with no cancel func in m.cancels", s.name(w.idx))
		}
	}
	for idx := range s.m.cancels {
		if s.worker(idx) == nil {
			s.fail("SlotsMatchWorkers", "m.cancels still holds %s, whose encode has ended", s.name(idx))
		}
	}
	if !s.m.processing && len(s.workers) > 0 {
		s.fail("IdleMeansNoWorker", "the UI is idle while %s is still encoding", s.name(s.workers[0].idx))
	}
	if s.m.processing && !s.quit && len(s.workers) == 0 && !s.m.showOverwritePrompt {
		s.fail("NeverStuck", "the UI is processing with nothing running and no prompt")
	}
	rows := 0
	for i, f := range s.m.files {
		if f.status != statusProcessing {
			continue
		}
		rows++
		if s.worker(i) == nil {
			s.fail("RowsMatchWorkers", "%s is marked processing with no encode running", f.name)
		}
	}
	if s.m.processingCount != rows {
		s.fail("RowsMatchWorkers", "processingCount is %d with %d rows marked processing", s.m.processingCount, rows)
	}
}

// verifyDisplayOnly hands the UI the messages the explorer leaves out (a
// resize, a spinner tick, and each worker's progress and info messages) and
// confirms they change nothing the batch decides on. It alters the state.
func (s *exState) verifyDisplayOnly() {
	before := s.fingerprint()
	s.update(tea.WindowSizeMsg{Width: 100, Height: 30})
	s.update(spinner.TickMsg{}) // the command is the next tick
	for _, w := range s.workers {
		s.update(videoInfoMsg{idx: w.idx, info: "1920x1080 h264"})
		s.update(progressMsg{idx: w.idx, progress: 0.5})
		s.update(outputInfoMsg{idx: w.idx, info: "1280x720 h264"})
	}
	if s.fingerprint() != before {
		s.fail("DisplayOnly", "a resize, tick, progress or info message changed the batch state")
	}
}

// perturb changes every field the fingerprint leaves out: the ones sorted as
// "display" or "walked" below (bar the screen size and the two components), and
// the prompt's own fields in the states where the fingerprint ignores them.
// The search takes each step from a perturbed twin as well and expects the same
// fingerprint, so a handler that starts deciding on one of them is caught.
func (s *exState) perturb() {
	s.twin = true
	n := len(s.m.files)
	s.m.cursor = (s.m.cursor + 1) % n
	s.m.totalToProcess += 5
	s.m.completedCount += 3
	s.m.done = !s.m.done
	s.m.err = errors.New("perturbed")
	for i := range s.m.files {
		f := &s.m.files[i]
		f.progress, f.info, f.outInfo, f.note, f.err = 0.25, "perturbed", "perturbed", "perturbed", errors.New("perturbed")
		f.overwriteAgreed = exToggle(f.overwriteAgreed, s.sc.dir) // startFile sets it afresh for each launch
		f.claim = nil                                             // a kept lookup: without it claimOf looks the claim up again
	}
	if !s.m.showOverwritePrompt {
		s.m.overwriteCursor = (s.m.overwriteCursor + 1) % 3
		s.m.pendingOutputFile = "perturbed"
		s.m.promptedFile = exToggle(s.m.promptedFile, s.sc.dir)
		s.m.currentIdx = (s.m.currentIdx + 1) % n
		s.m.promptRaisedAt = s.m.promptRaisedAt.Add(-time.Hour)
	}
}

// verifySlots calls each registered cancel func and confirms it stops its own
// file's worker and no other. Calling them all is also what Run does once the
// program has ended (app.go), so this covers quitting from any state. It
// destroys the state.
func (s *exState) verifySlots() {
	idxs := make([]int, 0, len(s.m.cancels))
	for idx := range s.m.cancels {
		idxs = append(idxs, idx)
	}
	sort.Ints(idxs)
	for _, idx := range idxs {
		var others []*exWorker
		for _, w := range s.workers {
			if w.idx != idx && w.ctx.Err() == nil {
				others = append(others, w)
			}
		}
		s.m.cancels[idx]()
		if w := s.worker(idx); w != nil && w.ctx.Err() == nil {
			s.fail("SlotsMatchWorkers", "the cancel func registered for %s does not stop its encode", s.name(idx))
		}
		for _, w := range others {
			if w.ctx.Err() != nil {
				s.fail("SlotsMatchWorkers", "the cancel func registered for %s stopped %s", s.name(idx), s.name(w.idx))
			}
		}
	}
	for _, w := range s.workers {
		if w.ctx.Err() == nil {
			s.fail("SlotsMatchWorkers", "cancelling everything in m.cancels left %s encoding", s.name(w.idx))
		}
	}
}

// exModelFields and exFileFields sort every field of model and videoFile into
// "state" (in the fingerprint), "fixed" (set by the scenario, never changed by a
// handler), "display" (no handler decides on it) or "walked" (the cursor, which
// the toggle event sets before space reads it). TestBatchExploreFields fails
// when a field is missing here, so a new field cannot be left out of the
// fingerprint unnoticed: two states that differ only in it would be merged.
// perturb must change every "display" and "walked" field it can.
var exModelFields = map[string]string{
	"files": "state", "cursor": "walked", "offset": "display", "width": "display", "height": "display",
	"processing": "state", "processingCount": "state", "totalToProcess": "display", "completedCount": "display",
	"done": "display", "userCancelled": "state",
	"showOverwritePrompt": "state", "overwriteCursor": "state", "pendingOutputFile": "state", "currentIdx": "state",
	"promptRaisedAt": "state", "promptedFile": "state",
	"progressBar": "display", "spinner": "display", "cancels": "state",
	"config": "fixed", "videoService": "fixed", "launch": "fixed", "clock": "fixed", "look": "fixed", "err": "display",
}

var exFileFields = map[string]string{
	"path": "fixed", "name": "fixed", "selected": "state", "explicit": "fixed", "status": "state",
	"progress": "display", "info": "display", "outInfo": "display", "outPath": "state",
	"note": "display", "err": "display", "overwriteAgreed": "display", "claim": "display",
}

// fingerprint is the state reduced to what the batch decides on. Two states
// with one fingerprint behave the same from here on. The prompt's own fields
// count only while the prompt is up: nothing reads them otherwise, which
// perturb puts to the test. Of promptRaisedAt only "has promptSettle passed
// since" counts.
func (s *exState) fingerprint() string {
	m := &s.m
	b := make([]byte, 0, 96)
	b = append(b, bit(m.processing), bit(m.userCancelled), bit(m.showOverwritePrompt))
	b = strconv.AppendInt(b, int64(m.processingCount), 10)
	cursor, current, shown, settled, looked := 0, 0, "", false, false
	if m.showOverwritePrompt {
		cursor, current, shown = m.overwriteCursor, m.currentIdx, m.pendingOutputFile
		settled = s.now.Sub(m.promptRaisedAt) >= promptSettle
		looked = m.promptedFile != nil // the directory does not change, so only whether the lookup worked
	}
	b = append(b, '|', byte(cursor), byte(current), bit(settled), bit(looked))
	b = append(b, shown...)
	b = append(b, '|')
	b = append(b, s.read...)
	for i := range m.files {
		f := &m.files[i]
		_, slot := m.cancels[i]
		b = append(b, '|', bit(f.selected), byte(f.status), bit(slot))
		b = append(b, f.outPath...)
		for _, w := range s.workers {
			if w.idx == i {
				b = append(b, '>', bit(w.encoding), bit(w.ctx.Err() != nil))
				b = append(b, w.out...)
			}
		}
	}
	return string(b)
}

// exNode is a state the search has reached: the event that led to it from its
// parent, and the state itself until it has been expanded.
type exNode struct {
	parent int
	ev     exEvent
	state  *exState
}

type exResult struct {
	states, steps int
	broken        map[string][]exEvent // property -> shortest run of events that breaks it
	detail        map[string]string
}

// exMaxStates stops a search that is not closing, such as one where a counter
// in the model grows without bound.
const exMaxStates = 2_000_000

// explore visits every state reachable from the picker, breadth first, so the
// run of events recorded for a broken property is a shortest one. stopAt, when
// set, ends the search as soon as that property breaks.
func (sc *exScenario) explore(t *testing.T, stopAt string) exResult {
	t.Helper()
	res := exResult{broken: map[string][]exEvent{}, detail: map[string]string{}}
	var nodes []exNode
	seen := map[string]bool{}
	path := func(n int) []exEvent {
		var evs []exEvent
		for ; nodes[n].parent >= 0; n = nodes[n].parent {
			evs = append(evs, nodes[n].ev)
		}
		slices.Reverse(evs)
		return evs
	}
	record := func(s *exState, n int, last *exEvent) {
		for property, detail := range s.broken {
			if _, known := res.broken[property]; known {
				continue
			}
			evs := path(n)
			if last != nil {
				evs = append(evs, *last)
			}
			res.broken[property], res.detail[property] = evs, detail
		}
	}
	// admit stores a newly reached state, then runs the checks that spoil it on
	// the original while a clone waits to be expanded.
	admit := func(s *exState, parent int, ev exEvent) {
		seen[s.fingerprint()] = true
		nodes = append(nodes, exNode{parent: parent, ev: ev, state: s.clone()})
		s.verifyDisplayOnly()
		s.verifySlots()
		record(s, len(nodes)-1, nil)
	}

	root := sc.initial()
	root.check()
	admit(root, -1, exEvent{})
	events := sc.events()
	for head := 0; head < len(nodes); head++ {
		if _, hit := res.broken[stopAt]; hit {
			break
		}
		if len(nodes) > exMaxStates {
			t.Fatalf("%s: more than %d states and still growing; a counter in the model may be unbounded", sc.name, exMaxStates)
		}
		cur := nodes[head].state
		nodes[head].state = nil
		for _, ev := range events {
			if !cur.enabled(ev) {
				continue
			}
			next := cur.clone()
			next.step(t, ev)
			res.steps++
			twin := cur.clone()
			twin.perturb()
			twin.step(t, ev)
			if twin.fingerprint() != next.fingerprint() || twin.quit != next.quit {
				next.fail("DisplayOnly", "the step came out differently after changing only fields the fingerprint leaves out")
			}
			if next.quit {
				// The program has ended: Run cancels what is left in m.cancels.
				next.verifySlots()
				record(next, head, &ev)
				continue
			}
			record(next, head, &ev)
			if !seen[next.fingerprint()] {
				admit(next, head, ev)
			}
		}
	}
	res.states = len(nodes)
	return res
}

func (ev exEvent) describe(s *exState) string {
	switch {
	case ev.toggle:
		return fmt.Sprintf("the user moves to %s and presses space", s.name(ev.worker))
	case ev.key != "":
		on := "the picker"
		if s.m.showOverwritePrompt {
			on = fmt.Sprintf("the overwrite prompt for %s (option %d of Overwrite/Skip/Cancel all)",
				filepath.Base(s.m.pendingOutputFile), s.m.overwriteCursor+1)
			if s.read != s.m.pendingOutputFile {
				on += ", which went up less than promptSettle ago"
			}
		}
		return fmt.Sprintf("the user presses %s on %s", ev.key, on)
	case ev.settle:
		return fmt.Sprintf("promptSettle passes with the prompt for %s on screen", filepath.Base(s.m.pendingOutputFile))
	}
	msg := map[string]string{"start": "processingStartMsg", "done": "doneMsg", "error": "errorMsg", "cancel": "cancelMsg"}[ev.send]
	return fmt.Sprintf("the worker for %s sends %s", s.name(ev.worker), msg)
}

// summary is the state in a line, for the story of a broken property.
func (s *exState) summary() string {
	var parts []string
	if s.quit {
		parts = append(parts, "program has quit")
	} else if s.m.processing {
		parts = append(parts, "processing")
	} else {
		parts = append(parts, "idle")
	}
	if s.m.done {
		parts = append(parts, "done")
	}
	if s.m.userCancelled {
		parts = append(parts, "userCancelled")
	}
	if s.m.showOverwritePrompt {
		age := "just raised"
		if s.read == s.m.pendingOutputFile {
			age = "readable"
		}
		parts = append(parts, fmt.Sprintf("prompt: %s (%s)", filepath.Base(s.m.pendingOutputFile), age))
	}
	var running []string
	for _, w := range s.workers {
		stage := "starting"
		if w.encoding {
			stage = "encoding"
		}
		if w.ctx.Err() != nil {
			stage += ", cancelled"
		}
		running = append(running, fmt.Sprintf("%s -> %s (%s)", s.name(w.idx), filepath.Base(w.out), stage))
	}
	if len(running) > 0 {
		parts = append(parts, "running: "+strings.Join(running, "; "))
	}
	var rows []string
	for _, f := range s.m.files {
		mark := " "
		if f.selected {
			mark = "x"
		}
		rows = append(rows, fmt.Sprintf("[%s] %s %s", mark, f.name,
			[]string{"pending", "processing", "done", "error"}[f.status]))
	}
	parts = append(parts, strings.Join(rows, ", "))
	return strings.Join(parts, " | ")
}

// story replays evs from the picker and tells each step in the code's words.
func (sc *exScenario) story(t *testing.T, evs []exEvent) string {
	var b strings.Builder
	s := sc.initial()
	fmt.Fprintf(&b, "      start: %s\n", s.summary())
	for i, ev := range evs {
		what := ev.describe(s)
		s.step(t, ev)
		fmt.Fprintf(&b, "  %2d. %s\n      now: %s\n", i+1, what, s.summary())
	}
	return b.String()
}

// TestBatchExplore checks every property in every scenario. FIDEO_BATCH_STOP_AT
// names a property to stop at as soon as it breaks; the mutant run sets it.
func TestBatchExplore(t *testing.T) {
	stopAt := os.Getenv("FIDEO_BATCH_STOP_AT")
	for _, sc := range exScenarios() {
		t.Run(sc.name, func(t *testing.T) {
			t.Parallel()
			sc.prepare(t)
			began := time.Now()
			res := sc.explore(t, stopAt)
			t.Logf("%d states, %d steps in %s; rows %v, existing files %v, links %v, maxConcurrent %d",
				res.states, res.steps, time.Since(began).Round(time.Millisecond), sc.sources, sc.existing, sc.links, sc.maxConcurrent)
			for _, p := range exProperties {
				evs, hit := res.broken[p.name]
				if !hit {
					continue
				}
				t.Errorf("BROKEN %s\n  promise: %s\n  harm:    %s\n  found:   %s\n  shortest way there (%d steps):\n%s",
					p.name, p.promise, p.harm, res.detail[p.name], len(evs), sc.story(t, evs))
			}
			for name := range res.broken {
				if !slices.ContainsFunc(exProperties, func(p exProperty) bool { return p.name == name }) {
					t.Errorf("BROKEN %s, which exProperties does not describe", name)
				}
			}
		})
	}
}

// TestBatchExploreFields keeps the fingerprint in step with the model: every
// field of model and videoFile must be sorted into state, fixed or display.
func TestBatchExploreFields(t *testing.T) {
	for _, tt := range []struct {
		typ    reflect.Type
		sorted map[string]string
	}{
		{reflect.TypeOf(model{}), exModelFields},
		{reflect.TypeOf(videoFile{}), exFileFields},
	} {
		have := map[string]bool{}
		for i := 0; i < tt.typ.NumField(); i++ {
			name := tt.typ.Field(i).Name
			have[name] = true
			if _, ok := tt.sorted[name]; !ok {
				t.Errorf("%s.%s is new to the explorer: add it to the fingerprint if a handler's decision reads it, then sort it in batch_explore_test.go",
					tt.typ.Name(), name)
			}
		}
		for name := range tt.sorted {
			if !have[name] {
				t.Errorf("%s.%s no longer exists: remove it from batch_explore_test.go", tt.typ.Name(), name)
			}
		}
	}
}

// exToggle swaps a looked-up file for nil and nil for one (dir's own entry), so
// perturb changes the field whichever it holds.
func exToggle(fi os.FileInfo, dir string) os.FileInfo {
	if fi != nil {
		return nil
	}
	fi, _ = os.Lstat(dir)
	return fi
}
