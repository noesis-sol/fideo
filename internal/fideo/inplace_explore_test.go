//go:build formal

package fideo

// An --overwrite encode replaces what may be the user's only copy of a video.
// This check runs the real worker (processFile, createScratch, finishInPlace)
// on a real directory, with stand-ins for ffmpeg and ffprobe. It reruns each
// scenario once per file operation the worker makes, stopping fideo before
// that operation, and once more with that operation failing. After every run
// it tests what is left on disk against the properties in ipProperties.
//
// encode.go calls the os package directly, so the runs use a copy of encode.go
// in which each of those calls goes through ipfs (see ipInstrument), compiled in
// with `go test -overlay`. The working tree is never touched. Run it through
// the verify-in-place-replace skill (scripts/verify-inplace.sh).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

type ipProperty struct{ name, promise, harm string }

var ipProperties = []ipProperty{
	{"VideoSurvives",
		"Whatever happens to an --overwrite encode, the video is still on disk and complete: the original, or the finished re-encode at the destination.",
		"The user's only copy of a video is gone or cut short."},
	{"BystandersUntouched",
		"An --overwrite encode changes no file but its source, its destination and its own scratch file.",
		"An unrelated file is overwritten or deleted, for example through a link left at the scratch path."},
	{"NoStrayOutput",
		"Nothing half-written is left where a directory scan lists it as a video, and an encode that ends with no file operation failing leaves no scratch file.",
		"A truncated file is taken for a video: the next run offers it as a source and compresses it."},
	{"NotWiderThanSource",
		"The re-encode is never readable by anyone the source was not readable by, and the replaced file ends with the source's permissions.",
		"A private clip is readable by other users while it encodes, or a shared file comes back owner-only."},
	{"ReportMatchesDisk",
		"What the worker reports is what is on disk: done means the destination holds the complete re-encode (with a note, the untouched source), and an error or a cancel means the source is untouched.",
		"fideo says done over a missing file, or reports a failure after it has already replaced the source."},
	{"NewcomerSurvives",
		"A file that another program puts at an --overwrite --format destination during the encode, at a free name or in place of the file the user chose Overwrite for, or writes over that file, is still there, unchanged, when the worker ends: an Overwrite answer covers the file the prompt showed, as it was then.",
		"A video the user was never asked about is replaced, and the source is deleted as well."},
	{"ChangedSourceSurvives",
		"A source that another program writes over, or puts a new file in place of, during an --overwrite encode is left as that program left it: the encode replaces or removes the source only while it is still the file the encode read.",
		"A newer version of the video, saved by a sync client or an editor during the encode, is overwritten with a re-encode of the old one, or deleted."},
}

// ipScenario is one --overwrite encode of one file.
type ipScenario struct {
	name    string
	src     string      // the source's file name
	format  string      // --format, "" for none
	srcMode os.FileMode // the source's permissions
	encode  string      // what the stand-in ffmpeg does: "ok", "fail", or "hang" until the user cancels
	bigger  bool        // the re-encode is larger than the source
	destOld bool        // a different video already sits at the destination
	planted string      // what sits at the scratch path beforehand: "", "file" or "symlink"
	linked  bool        // the source is a symlink to a video in another directory
	agreed  bool        // the user chose Overwrite at the prompt for the file at the destination
	arrives bool        // another program writes a file at the destination once ffmpeg has started
	swaps   bool        // ...as a new file renamed over the destination, rather than written to it
	fs      string      // the filesystem refuses: "fat" hard links, "exfat" hard links and renameExclusive; "" neither
	// srcChanges is what another program does to the source (through a symlink,
	// to the file it points to) once ffmpeg has started: "rewritten" writes over
	// it, "swapped" renames a new file over it, "" leaves it alone.
	srcChanges string
}

// reaches lists what the untouched run of sc must get to for its runs to test
// what sc is about: past the probe to the scratch file and ffmpeg's start, and,
// unless ffmpeg is told to fail or is cancelled, on to finishInPlace. A run that
// stops short, as when a stand-in no longer fits the worker, would otherwise
// pass with nothing tested.
func (sc ipScenario) reaches() []string {
	if sc.encode == "ok" {
		return []string{"createScratch", ipFFmpegStarted, "finishInPlace"}
	}
	return []string{"createScratch", ipFFmpegStarted}
}

const ipFFmpegStarted = "ffmpeg's start"

var ipScenarios = []ipScenario{
	{name: "recompress a private clip", src: "clip.mp4", srcMode: 0o600, encode: "ok"},
	{name: "recompress a shared clip", src: "clip.mp4", srcMode: 0o644, encode: "ok"},
	{name: "the re-encode is no smaller", src: "clip.mp4", srcMode: 0o600, encode: "ok", bigger: true},
	{name: "ffmpeg fails", src: "clip.mp4", srcMode: 0o600, encode: "fail"},
	{name: "cancelled mid-encode", src: "clip.mp4", srcMode: 0o600, encode: "hang"},
	{name: "--format mp4 converts clip.mov", src: "clip.mov", format: "mp4", srcMode: 0o600, encode: "ok"},
	{name: "--format mp4, the re-encode is no smaller", src: "clip.mov", format: "mp4", srcMode: 0o644, encode: "ok", bigger: true},
	{name: "--format mp4 onto an existing clip.mp4", src: "clip.mov", format: "mp4", srcMode: 0o600, encode: "ok", destOld: true, agreed: true},
	{name: "--format mp4 onto an existing clip.mp4, ffmpeg fails", src: "clip.mov", format: "mp4", srcMode: 0o600, encode: "fail", destOld: true, agreed: true},
	{name: "--format mp4, a clip.mp4 arrives mid-encode", src: "clip.mov", format: "mp4", srcMode: 0o600, encode: "ok", arrives: true},
	{name: "--format mp4, a clip.mp4 arrives mid-encode, ffmpeg fails", src: "clip.mov", format: "mp4", srcMode: 0o600, encode: "fail", arrives: true},
	{name: "--format mp4 onto an agreed clip.mp4, rewritten mid-encode", src: "clip.mov", format: "mp4", srcMode: 0o600, encode: "ok", destOld: true, agreed: true, arrives: true},
	{name: "--format mp4 onto an agreed clip.mp4, swapped mid-encode", src: "clip.mov", format: "mp4", srcMode: 0o600, encode: "ok", destOld: true, agreed: true, arrives: true, swaps: true},
	{name: "--format mp4 with no hard links (FAT)", src: "clip.mov", format: "mp4", srcMode: 0o600, encode: "ok", fs: "fat"},
	{name: "--format mp4 with no hard links (FAT), a clip.mp4 arrives", src: "clip.mov", format: "mp4", srcMode: 0o600, encode: "ok", arrives: true, fs: "fat"},
	{name: "--format mp4 with no hard links nor exclusive rename (exFAT), a clip.mp4 arrives", src: "clip.mov", format: "mp4", srcMode: 0o600, encode: "ok", arrives: true, fs: "exfat"},
	{name: "--format mp4, cancelled mid-encode", src: "clip.mov", format: "mp4", srcMode: 0o600, encode: "hang"},
	{name: "--format mp4 on CLIP.MP4", src: "CLIP.MP4", format: "mp4", srcMode: 0o600, encode: "ok"},
	{name: "a crashed run's scratch file is in the way", src: "clip.mp4", srcMode: 0o600, encode: "ok", planted: "file"},
	{name: "a symlink to another video sits at the scratch path", src: "clip.mp4", srcMode: 0o600, encode: "ok", planted: "symlink"},
	{name: "the source is a symlink", src: "clip.mp4", srcMode: 0o600, encode: "ok", linked: true},
	{name: "the source is written over mid-encode", src: "clip.mp4", srcMode: 0o600, encode: "ok", srcChanges: "rewritten"},
	{name: "a new clip.mp4 replaces the source mid-encode", src: "clip.mp4", srcMode: 0o600, encode: "ok", srcChanges: "swapped"},
	{name: "--format mp4, clip.mov is written over mid-encode", src: "clip.mov", format: "mp4", srcMode: 0o600, encode: "ok", srcChanges: "rewritten"},
	{name: "--format mp4, a new clip.mov replaces the source mid-encode", src: "clip.mov", format: "mp4", srcMode: 0o600, encode: "ok", srcChanges: "swapped"},
	{name: "the source is a symlink, and the file it points to is written over mid-encode", src: "clip.mp4", srcMode: 0o600, encode: "ok", linked: true, srcChanges: "rewritten"},
}

// ---- the file operations of encode.go, as the runs see them ----

// ipRun is one run of the worker. Every file operation encode.go makes on a
// file in dir passes through it.
type ipRun struct {
	mu      sync.Mutex
	n       int // file operations so far
	crashAt int // fideo is killed before operation number crashAt; -1 for never
	failAt  int // operation number failAt fails; -1 for none
	fs      string
	// arrive, when set, is another program creating a file at the free
	// destination just before operation number arriveBefore.
	arriveBefore int
	arrive       func() (string, bool)
	crashed      bool
	steps        []string        // the run in the code's words
	reached      map[string]bool // each function a file operation was made from or through, and ipFFmpegStarted
}

func (r *ipRun) note(format string, args ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.steps = append(r.steps, fmt.Sprintf(format, args...))
}

func (r *ipRun) reach(milestone string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reached[milestone] = true
}

// ipRuns maps a run's directory to its ipRun.
var ipRuns sync.Map

var errIPKilled = errors.New("fideo was killed: nothing after this point happens")

// ipBefore is called ahead of each file operation. It returns nil to let the
// operation run. A run's operations all come from the worker's own goroutine,
// so being killed is that goroutine ending: its deferred calls still run, as
// they would not in a real kill, which is why every later operation is refused.
func ipBefore(path, call string) error {
	v, ok := ipRuns.Load(filepath.Dir(path))
	if !ok {
		return nil
	}
	r := v.(*ipRun)
	r.mu.Lock()
	if r.crashed {
		r.mu.Unlock()
		return errIPKilled
	}
	if r.arrive != nil && r.n == r.arriveBefore {
		if what, ok := r.arrive(); ok {
			r.steps = append(r.steps, what)
		}
		r.arrive = nil
	}
	where := ipCaller()
	for _, fn := range ipCallers() {
		r.reached[fn] = true
	}
	switch r.n {
	case r.crashAt:
		r.crashed = true
		r.steps = append(r.steps, fmt.Sprintf("fideo is killed here, before %s: %s", where, call))
		r.mu.Unlock()
		runtime.Goexit()
	case r.failAt:
		r.n++
		r.steps = append(r.steps, fmt.Sprintf("%s: %s FAILS with an input/output error", where, call))
		r.mu.Unlock()
		return &fs.PathError{Op: "inject", Path: path, Err: syscall.EIO}
	}
	r.n++
	r.steps = append(r.steps, where+": "+call)
	r.mu.Unlock()
	return nil
}

var ipClosure = regexp.MustCompile(`(\.func\d+)(\.\d+)*$`)

// ipCaller names the function in encode.go that made the file operation.
func ipCaller() string {
	pcs := make([]uintptr, 1)
	if runtime.Callers(4, pcs) == 0 {
		return "?"
	}
	f, _ := runtime.CallersFrames(pcs).Next()
	return fmt.Sprintf("%s (%s:%d)", ipFuncName(f.Function), filepath.Base(f.File), f.Line)
}

// ipCallers names every function on the stack of the file operation being made.
func ipCallers() []string {
	pcs := make([]uintptr, 32)
	frames := runtime.CallersFrames(pcs[:runtime.Callers(4, pcs)])
	var names []string
	for {
		f, more := frames.Next()
		names = append(names, ipFuncName(f.Function))
		if !more {
			return names
		}
	}
}

// ipFuncName shortens "fideo/internal/fideo.model.processFile.func1" to "processFile".
func ipFuncName(full string) string {
	name := full[strings.LastIndex(full, "/")+1:]
	name = ipClosure.ReplaceAllString(name[strings.Index(name, ".")+1:], "")
	return name[strings.LastIndex(name, ".")+1:]
}

// ipShim stands where encode.go has the os package. ipInstrument swaps
// os.Remove( for ipfs.Remove( and so on in the copy the runs are compiled from.
type ipShim struct{}

var ipfs ipShim

func (ipShim) Remove(name string) error {
	if err := ipBefore(name, fmt.Sprintf("os.Remove(%s)", filepath.Base(name))); err != nil {
		return err
	}
	return os.Remove(name)
}

func (ipShim) Rename(oldpath, newpath string) error {
	if err := ipBefore(newpath, fmt.Sprintf("os.Rename(%s, %s)", filepath.Base(oldpath), filepath.Base(newpath))); err != nil {
		return err
	}
	return os.Rename(oldpath, newpath)
}

func (ipShim) Stat(name string) (os.FileInfo, error) {
	if err := ipBefore(name, fmt.Sprintf("os.Stat(%s)", filepath.Base(name))); err != nil {
		return nil, err
	}
	return os.Stat(name)
}

func (ipShim) Lstat(name string) (os.FileInfo, error) {
	if err := ipBefore(name, fmt.Sprintf("os.Lstat(%s)", filepath.Base(name))); err != nil {
		return nil, err
	}
	return os.Lstat(name)
}

func (ipShim) Link(oldname, newname string) error {
	if err := ipBefore(newname, fmt.Sprintf("os.Link(%s, %s)", filepath.Base(oldname), filepath.Base(newname))); err != nil {
		return err
	}
	if ipFS(newname) != "" {
		return &os.LinkError{Op: "link", Old: oldname, New: newname, Err: syscall.ENOTSUP}
	}
	return os.Link(oldname, newname)
}

// RenameExclusive stands for renameExclusive, the platform's no-replace rename,
// which encode.go calls from renameNoReplace (see ipHelpers).
func (ipShim) RenameExclusive(oldpath, newpath string) error {
	if err := ipBefore(newpath, fmt.Sprintf("renameExclusive(%s, %s)", filepath.Base(oldpath), filepath.Base(newpath))); err != nil {
		return err
	}
	if ipFS(newpath) == "exfat" {
		return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: syscall.ENOTSUP}
	}
	return renameExclusive(oldpath, newpath)
}

// ipFS is the filesystem the run working in path's directory stands in for:
// one that refuses what ipScenario.fs says, as FAT and exFAT do on macOS.
func ipFS(path string) string {
	v, ok := ipRuns.Load(filepath.Dir(path))
	if !ok {
		return ""
	}
	return v.(*ipRun).fs
}

func (ipShim) Chmod(name string, mode os.FileMode) error {
	if err := ipBefore(name, fmt.Sprintf("os.Chmod(%s, %04o)", filepath.Base(name), mode)); err != nil {
		return err
	}
	return os.Chmod(name, mode)
}

func (ipShim) Chtimes(name string, atime, mtime time.Time) error {
	if err := ipBefore(name, fmt.Sprintf("os.Chtimes(%s)", filepath.Base(name))); err != nil {
		return err
	}
	return os.Chtimes(name, atime, mtime)
}

func (ipShim) OpenFile(name string, flag int, perm os.FileMode) (*os.File, error) {
	how := "open"
	if flag&os.O_CREATE != 0 {
		how = "create"
	}
	if flag&os.O_EXCL != 0 {
		how = "create, must not exist"
	}
	if err := ipBefore(name, fmt.Sprintf("os.OpenFile(%s, %s, %04o)", filepath.Base(name), how, perm)); err != nil {
		return nil, err
	}
	return os.OpenFile(name, flag, perm)
}

var ipOSCall = regexp.MustCompile(`\bos\.([A-Z]\w*)\(`)

// ipIntercepted are the os calls ipShim has a method for.
var ipIntercepted = map[string]bool{"Remove": true, "Rename": true, "Link": true, "Stat": true, "Lstat": true, "Chmod": true, "Chtimes": true, "OpenFile": true}

// ipReadOnly are the os calls in encode.go that the runs leave alone: SameFile
// compares two results of Stat, and ReadFile reads /sys for --hw.
var ipReadOnly = map[string]bool{"SameFile": true, "ReadFile": true}

// ipHelpers are the functions defined outside encode.go, one per platform,
// that change files for it, with the ipShim method each call is routed to.
var ipHelpers = map[string]string{"renameExclusive": "RenameExclusive"}

var ipHelperCall = regexp.MustCompile(`\b(renameExclusive)\(`)

// ipInstrument returns encode.go's source with each file operation routed
// through ipfs. Lines keep their numbers. An os call it does not know stops
// the check: someone has to decide whether the runs must see it.
func ipInstrument(src string) (string, error) {
	var unknown []string
	out := ipOSCall.ReplaceAllStringFunc(src, func(call string) string {
		name := call[len("os.") : len(call)-1]
		if ipIntercepted[name] {
			return "ipfs." + name + "("
		}
		if !ipReadOnly[name] {
			unknown = append(unknown, "os."+name)
		}
		return call
	})
	if len(unknown) > 0 {
		return "", fmt.Errorf("encode.go calls %s, which the in-place check does not intercept: give ipShim a method for it, or add it to ipReadOnly if it changes no file",
			strings.Join(unknown, ", "))
	}
	return ipHelperCall.ReplaceAllStringFunc(out, func(call string) string {
		return "ipfs." + ipHelpers[call[:len(call)-1]] + "("
	}), nil
}

var ipChangesFiles = regexp.MustCompile(`\bos\.(Remove|RemoveAll|Rename|WriteFile|Create|CreateTemp|OpenFile|Truncate|Chmod|Chown|Lchown|Chtimes|Link|Symlink|Mkdir|MkdirAll|MkdirTemp)\(|\brenameExclusive\(`)

// ipOtherFilesChangeNothing fails when a source file other than encode.go has
// begun to change files: the runs intercept encode.go only.
func ipOtherFilesChangeNothing(t *testing.T) {
	t.Helper()
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		// rename_*.go define renameExclusive, per platform; encode.go's calls of
		// it are routed through ipfs (ipHelpers).
		if name == "encode.go" || strings.HasPrefix(name, "rename_") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if call := ipChangesFiles.FindString(string(src)); call != "" {
			t.Fatalf("%s calls %s...): the in-place check intercepts file operations in encode.go only. If an --overwrite encode can reach this call, instrument %s too (ipChild); if it cannot, list the file as checked here",
				name, call, name)
		}
	}
}

// ---- one run ----

// ipWorld is the directory a run works in, and what was in it at the start.
type ipWorld struct {
	sc       ipScenario
	dir      string
	src      string // the path the worker is given
	orig     string // the file holding the original: src, or what a linked src points to
	dest     string
	srcBytes []byte
	enc      []byte            // the complete re-encode, as the stand-in ffmpeg writes it
	others   map[string]ipFile // every other file, by path
	arrived  bool              // the newcomer was written at dest during the encode
	// srcNew is what another program puts in the source with sc.srcChanges: the
	// same size and first line as srcBytes, so the stand-in ffmpeg does the same
	// whichever it reads. srcChanged says it was put there.
	srcNew     []byte
	srcChanged bool
}

// srcNow is what the source holds unless fideo changed it: the original, or
// what another program put there during the encode.
func (w *ipWorld) srcNow() []byte {
	if w.srcChanged {
		return w.srcNew
	}
	return w.srcBytes
}

// changeSource stands in for another program changing the source while ffmpeg
// runs, as sc.srcChanges says. A linked source is changed where its symlink
// points. It is not a file operation of fideo's, so the run does not count it.
func (w *ipWorld) changeSource(t *testing.T) string {
	name := filepath.Base(w.orig)
	if w.sc.srcChanges == "swapped" {
		incoming := filepath.Join(filepath.Dir(w.orig), "incoming")
		ipWrite(t, incoming, w.srcNew, w.sc.srcMode)
		if err := os.Rename(incoming, w.orig); err != nil {
			t.Errorf("swapping in a new source: %v", err)
		}
		w.srcChanged = true
		return "another program puts a new " + name + " in place of the source"
	}
	// Written in place without truncating it first: the first line never changes,
	// so the stand-in ffmpeg cannot read a half-written one.
	f, err := os.OpenFile(w.orig, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt(w.srcNew, 0); err != nil {
		t.Errorf("writing over the source: %v", err)
	}
	f.Close()
	w.srcChanged = true
	return "another program writes over " + name
}

// ipNewcomer is what another program writes at the destination mid-encode.
var ipNewcomer = ipFile{[]byte("a video another program put at the destination during the encode"), 0o644}

// arrive stands in for another program writing a file at the destination while
// ffmpeg runs: over what is there, or with sc.swaps as a new file renamed over
// it. It is not a file operation of fideo's, so the run does not count it.
func (w *ipWorld) arrive(t *testing.T) string {
	at, what := w.dest, "another program writes "+filepath.Base(w.dest)
	if w.sc.swaps {
		at, what = filepath.Join(w.dir, "incoming"), "another program puts a new "+filepath.Base(w.dest)+" in place of the one there"
	}
	ipWrite(t, at, ipNewcomer.bytes, ipNewcomer.mode)
	if at != w.dest {
		if err := os.Rename(at, w.dest); err != nil {
			t.Errorf("swapping in the newcomer: %v", err)
		}
	}
	w.others[w.dest] = ipNewcomer
	w.arrived = true
	return what
}

// arriveIfFree stands in for another program creating a file at the
// destination only if nothing is there. It writes nothing, and reports false,
// when the destination is taken.
func (w *ipWorld) arriveIfFree(t *testing.T) (string, bool) {
	f, err := os.OpenFile(w.dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, ipNewcomer.mode)
	if err != nil {
		return "", false
	}
	if _, err := f.Write(ipNewcomer.bytes); err != nil {
		t.Errorf("writing the newcomer: %v", err)
	}
	f.Close()
	if err := os.Chmod(w.dest, ipNewcomer.mode); err != nil {
		t.Errorf("writing the newcomer: %v", err)
	}
	w.others[w.dest] = ipNewcomer
	w.arrived = true
	return "another program creates " + filepath.Base(w.dest) + ", free at this moment", true
}

type ipFile struct {
	bytes []byte
	mode  os.FileMode
}

const (
	ipSourceSize  = 400
	ipSmallEncode = 100
	ipBigEncode   = 900
)

// ipStubs are the stand-ins for ffprobe and ffmpeg. The source's first line
// tells ffmpeg what to do: "ok N" writes N bytes and exits 0, "fail N" writes
// half and exits 1, "hang N" writes half and waits to be killed. Like ffmpeg
// -y, it truncates the output file it is given and keeps that file's mode.
var ipStubs = map[string]string{
	"ffprobe": `#!/bin/sh
printf '{"streams": [{"index": 0, "codec_type": "video", "codec_name": "h264", "width": 64, "height": 64, "duration": "1.000000"}], "format": {"bit_rate": "1000", "duration": "1.000000"}}\n'
`,
	"ffmpeg": `#!/bin/sh
prev=
for a in "$@"; do
	if [ "$prev" = "-i" ]; then in=$a; fi
	prev=$a
done
out=$prev
IFS=' ' read -r mode n < "$in"
case "$mode" in
ok) head -c "$n" /dev/zero | tr '\000' E > "$out" ;;
fail) head -c "$((n / 2))" /dev/zero | tr '\000' E > "$out"; echo "stand-in: encoder error" >&2; exit 1 ;;
hang) head -c "$((n / 2))" /dev/zero | tr '\000' E > "$out"; exec sleep 60 ;;
*) echo "stand-in: source does not say what to do" >&2; exit 2 ;;
esac
`,
}

func ipWrite(t *testing.T, path string, b []byte, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, b, mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil { // WriteFile's mode is cut by the umask
		t.Fatal(err)
	}
}

// ipBuild lays out sc in dir and returns the model whose file 0 is the source.
func ipBuild(t *testing.T, sc ipScenario, dir string) (*ipWorld, model) {
	t.Helper()
	n := ipSmallEncode
	if sc.bigger {
		n = ipBigEncode
	}
	head := fmt.Sprintf("%s %d\n", sc.encode, n)
	w := &ipWorld{
		sc: sc, dir: dir,
		src:      filepath.Join(dir, sc.src),
		srcBytes: []byte(head + strings.Repeat("S", ipSourceSize-len(head))),
		srcNew:   []byte(head + strings.Repeat("N", ipSourceSize-len(head))),
		enc:      bytes.Repeat([]byte("E"), n),
		others:   map[string]ipFile{},
	}
	w.orig = w.src
	if sc.linked {
		w.orig = filepath.Join(dir, "elsewhere", "real"+filepath.Ext(sc.src))
		if err := os.Mkdir(filepath.Dir(w.orig), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	ipWrite(t, w.orig, w.srcBytes, sc.srcMode)
	if sc.srcChanges != "" {
		// Written well before the encode, as a video usually is, so that writing
		// over it moves its modification time whatever the clock's grain.
		long := time.Now().Add(-time.Hour)
		if err := os.Chtimes(w.orig, long, long); err != nil {
			t.Fatal(err)
		}
	}
	if sc.linked {
		if err := os.Symlink(w.orig, w.src); err != nil {
			t.Fatal(err)
		}
	}
	other := filepath.Join(dir, "other.mp4")
	w.others[other] = ipFile{[]byte("another video, which this encode has no business with"), 0o644}

	cfg := testConfig()
	cfg.maxConcurrent = 1
	cfg.inPlace = true
	cfg.outputFormat = sc.format
	m := newModel([]videoFile{{path: w.src, name: sc.src, selected: true}})
	m.config = cfg
	m.videoService = newVideoService(cfg)
	m.files[0].outPath = m.resolveOutputPath(0) // as fillSlots does
	w.dest = m.files[0].outPath

	if sc.destOld {
		w.others[w.dest] = ipFile{[]byte("a different video that was already at the destination"), 0o640}
	}
	for path, f := range w.others {
		ipWrite(t, path, f.bytes, f.mode)
	}
	if sc.agreed {
		// The file at the destination, as fillSlots looks it up when it raises the
		// prompt and startFile hands it to the worker on Overwrite.
		fi, err := os.Lstat(w.dest)
		if err != nil {
			t.Fatal(err)
		}
		m.files[0].overwriteAgreed = fi
	}
	scratch := tempOutputPath(w.dest, w.src)
	switch sc.planted {
	case "file":
		ipWrite(t, scratch, []byte("left by a run that crashed"), 0o644)
	case "symlink":
		if err := os.Symlink(other, scratch); err != nil {
			t.Fatal(err)
		}
	}
	return w, m
}

type ipResult struct {
	sc      ipScenario
	steps   []string
	ops     int
	disk    []string
	broken  map[string]string // property -> what was found
	crashAt int
	failAt  int
	reached map[string]bool
	report  string // what the worker reported, in words
}

// ipExecute runs sc once in a fresh directory under base. With arriveBefore
// at 0 or more, the newcomer of an arrives scenario is created just before that
// file operation, if the destination is free then, instead of at ffmpeg's start.
func ipExecute(t *testing.T, sc ipScenario, base string, crashAt, failAt, arriveBefore int) ipResult {
	t.Helper()
	dir, err := os.MkdirTemp(base, "run")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	w, m := ipBuild(t, sc, dir)

	r := &ipRun{crashAt: crashAt, failAt: failAt, fs: sc.fs, arriveBefore: -1, reached: map[string]bool{}}
	if sc.arrives && arriveBefore >= 0 {
		r.arriveBefore = arriveBefore
		r.arrive = func() (string, bool) { return w.arriveIfFree(t) }
	}
	ipRuns.Store(dir, r)
	defer ipRuns.Delete(dir)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var mu sync.Mutex
	var report tea.Msg
	m.videoService.send = func(msg tea.Msg) {
		switch msg := msg.(type) {
		case processingStartMsg:
			r.reach(ipFFmpegStarted)
			r.note("ffmpeg (a stand-in) has started, writing the scratch file")
			if sc.arrives && arriveBefore < 0 {
				r.note("%s", w.arrive(t))
			}
			if sc.srcChanges != "" {
				r.note("%s", w.changeSource(t))
			}
			if sc.encode == "hang" {
				r.note("the user cancels")
				cancel()
			}
		case doneMsg, errorMsg, cancelMsg:
			mu.Lock()
			report = msg
			mu.Unlock()
			r.note("the worker reports %s", ipReportText(msg))
		}
	}
	if cmd := m.processFile(0, ctx, cancel, 1); cmd != nil {
		t.Fatalf("processFile refused the file: %v", cmd())
	}
	if !m.videoService.waitWorkers(30 * time.Second) {
		t.Fatalf("%s: the worker did not end. So far:\n  %s", sc.name, strings.Join(r.steps, "\n  "))
	}

	r.mu.Lock()
	res := ipResult{sc: sc, steps: slices.Clone(r.steps), ops: r.n, crashAt: crashAt, failAt: failAt, reached: r.reached}
	crashed := r.crashed
	r.mu.Unlock()
	mu.Lock()
	res.report = ipReportText(report)
	mu.Unlock()
	if !crashed && (crashAt >= 0 && crashAt < res.ops) {
		t.Fatalf("%s: operation %d was to be the kill point and was not", sc.name, crashAt)
	}
	res.disk = w.describe(t)
	res.broken = w.check(t, report, crashed, failAt >= 0 && failAt < res.ops)
	return res
}

func ipReportText(msg tea.Msg) string {
	switch msg := msg.(type) {
	case doneMsg:
		if msg.note != "" {
			return "done, with the note: " + msg.note
		}
		return "done"
	case errorMsg:
		return fmt.Sprintf("an error: %v", msg.err)
	case cancelMsg:
		return "cancelled"
	}
	return "nothing"
}

func ipRead(path string) []byte {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	return b
}

func ipAllE(b []byte) bool {
	return len(b) > 0 && len(bytes.Trim(b, "E")) == 0
}

// what says in words what a file's content is.
func (w *ipWorld) what(path string) string {
	fi, err := os.Lstat(path)
	if err != nil {
		return "missing"
	}
	link := ""
	if fi.Mode()&os.ModeSymlink != 0 {
		link = "a symlink to "
		if fi, err = os.Stat(path); err != nil {
			return "a symlink to nothing"
		}
	}
	b := ipRead(path)
	content := "something else"
	switch other, known := w.others[path]; {
	case bytes.Equal(b, w.srcBytes):
		content = "the original"
	case bytes.Equal(b, w.srcNew):
		content = "the source as another program left it"
	case bytes.Equal(b, w.enc):
		content = "the complete re-encode"
	case ipAllE(b):
		content = fmt.Sprintf("a partial re-encode (%d of %d bytes)", len(b), len(w.enc))
	case len(b) == 0:
		content = "an empty file"
	case bytes.Equal(b, ipNewcomer.bytes):
		content = "the file that arrived during the encode"
	case known && bytes.Equal(b, other.bytes):
		content = "what it held at the start"
	case strings.HasPrefix(string(b), "another video"):
		content = "other.mp4's content"
	case strings.HasPrefix(string(b), "left by"):
		content = "the crashed run's leftover"
	}
	return fmt.Sprintf("%s%s, mode %04o", link, content, fi.Mode().Perm())
}

func (w *ipWorld) names(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(w.dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() {
			names = append(names, e.Name())
		}
	}
	return names
}

func (w *ipWorld) describe(t *testing.T) []string {
	t.Helper()
	var lines []string
	for _, name := range w.names(t) {
		lines = append(lines, fmt.Sprintf("%s: %s", name, w.what(filepath.Join(w.dir, name))))
	}
	if w.sc.linked {
		lines = append(lines, fmt.Sprintf("elsewhere/%s: %s", filepath.Base(w.orig), w.what(w.orig)))
	}
	return lines
}

// check tests the directory against ipProperties once the worker has ended.
// faulted says that a file operation was made to fail in this run.
func (w *ipWorld) check(t *testing.T, report tea.Msg, crashed, faulted bool) map[string]string {
	t.Helper()
	broken := map[string]string{}
	fail := func(property, format string, args ...any) {
		if _, seen := broken[property]; !seen {
			broken[property] = fmt.Sprintf(format, args...)
		}
	}
	srcName, destName := filepath.Base(w.src), filepath.Base(w.dest)
	// The original is what the source holds unless fideo changed it: a version
	// another program put there during the encode stands in for the one it replaced.
	original := bytes.Equal(ipRead(w.orig), w.srcNow())
	replaced := bytes.Equal(ipRead(w.dest), w.enc)

	if !original && !replaced {
		fail("VideoSurvives", "neither the original nor a complete re-encode is left: %s is %s, and %s is %s",
			srcName, w.what(w.src), destName, w.what(w.dest))
	}

	if w.arrived && !bytes.Equal(ipRead(w.dest), ipNewcomer.bytes) {
		fail("NewcomerSurvives", "%s arrived during the encode and is now %s", destName, w.what(w.dest))
	}

	// Read through the source's name, so a linked source must still lead to
	// the file that was changed.
	if w.srcChanged && !bytes.Equal(ipRead(w.src), w.srcNew) {
		fail("ChangedSourceSurvives", "%s was changed by another program during the encode, and is now %s", srcName, w.what(w.src))
	}

	for path, f := range w.others {
		if path == w.dest && replaced {
			continue // the consented replacement
		}
		fi, err := os.Lstat(path)
		if err != nil || !bytes.Equal(ipRead(path), f.bytes) || fi.Mode().Perm() != f.mode {
			fail("BystandersUntouched", "%s was changed: it is now %s", filepath.Base(path), w.what(path))
		}
	}

	for _, v := range findVideos(w.dir) {
		path := filepath.Join(w.dir, v.name)
		b := ipRead(path)
		if bytes.Equal(b, w.srcNow()) || bytes.Equal(b, w.enc) || bytes.Equal(b, w.others[path].bytes) && w.others[path].bytes != nil {
			continue
		}
		fail("NoStrayOutput", "a directory scan lists %s, which is %s", v.name, w.what(path))
	}
	own := map[string]bool{srcName: true, destName: true, "other.mp4": true}
	for _, name := range w.names(t) {
		path := filepath.Join(w.dir, name)
		fi, err := os.Lstat(path)
		if err != nil {
			t.Fatal(err)
		}
		if !own[name] && !crashed && !faulted {
			fail("NoStrayOutput", "%s was left behind (%s) by a run in which no file operation failed", name, w.what(path))
		}
		// A regular file that is empty or all re-encode bytes was written for this encode.
		if b := ipRead(path); fi.Mode().IsRegular() && (len(b) == 0 || ipAllE(b)) {
			if wider := fi.Mode().Perm() &^ w.sc.srcMode; wider != 0 {
				fail("NotWiderThanSource", "%s is %s, and the source's mode was %04o", name, w.what(path), w.sc.srcMode)
			}
		}
	}

	if crashed {
		return broken
	}
	switch msg := report.(type) {
	case doneMsg:
		switch {
		case msg.note != "" && !original:
			fail("ReportMatchesDisk", "done with the note %q, but %s is %s", msg.note, srcName, w.what(w.src))
		case msg.note == "" && !replaced:
			fail("ReportMatchesDisk", "done, but %s is %s", destName, w.what(w.dest))
		case msg.note == "":
			if fi, err := os.Lstat(w.dest); err == nil && fi.Mode().Perm() != w.sc.srcMode {
				fail("NotWiderThanSource", "the replaced %s has mode %04o, and the source's mode was %04o", destName, fi.Mode().Perm(), w.sc.srcMode)
			}
		}
	case errorMsg, cancelMsg:
		if !original {
			fail("ReportMatchesDisk", "the worker reported %s, but %s is %s", ipReportText(msg), srcName, w.what(w.src))
		}
	default:
		fail("ReportMatchesDisk", "the worker ended without reporting done, an error or a cancel")
	}
	return broken
}

// ipExplore runs sc with no interference, then killed before each file
// operation, then with each operation failing, then with each operation failing
// and a kill before each operation after it.
func ipExplore(t *testing.T, sc ipScenario) []ipResult {
	t.Helper()
	base := t.TempDir()
	clean := ipExecute(t, sc, base, -1, -1, -1)
	if clean.ops == 0 {
		t.Fatal("the worker made no file operation the run could see: encode.go was compiled without ipInstrument. Run scripts/verify-inplace.sh")
	}
	for _, milestone := range sc.reaches() {
		if !clean.reached[milestone] {
			t.Fatalf("NOT REACHED: the untouched run of %q never got to %s, so its runs test nothing past where it stopped. It made %d file operations and reported %s. If it stopped at the probe, bring the stand-in ffprobe in ipStubs in line with probeMetadata; if at ffmpeg, the stand-in ffmpeg in line with ffmpegArgs. The run:\n%s",
				sc.name, milestone, clean.ops, clean.report, ipNumbered(clean.steps))
		}
	}
	results := []ipResult{clean}
	for k := 0; k < clean.ops; k++ {
		results = append(results, ipExecute(t, sc, base, k, -1, -1))
	}
	for j := 0; j < clean.ops; j++ {
		failed := ipExecute(t, sc, base, -1, j, -1)
		results = append(results, failed)
		for k := j + 1; k < failed.ops; k++ {
			results = append(results, ipExecute(t, sc, base, k, j, -1))
		}
	}
	// A file can arrive at a free destination at any moment, so it is also made
	// to arrive just before each file operation in turn, until a run ends before
	// it. Not at an agreed destination: a file swapped in between placeOutput's
	// lookup and its rename is replaced. Nor on exFAT: a file arriving between
	// renameNoReplace's look and its rename is replaced. Those two windows are
	// open, so these runs would only show them again.
	if sc.arrives && !sc.agreed && sc.fs != "exfat" {
		for k := 0; ; k++ {
			res := ipExecute(t, sc, base, -1, -1, k)
			results = append(results, res)
			if k >= res.ops {
				break
			}
		}
	}
	return results
}

// TestInPlaceRuns is the check itself. It needs encode.go compiled through
// ipInstrument, which TestInPlaceExplore arranges.
func TestInPlaceRuns(t *testing.T) {
	if os.Getenv("FIDEO_INPLACE_INNER") == "" {
		t.Skip("run scripts/verify-inplace.sh")
	}
	if runtime.GOOS == "windows" {
		t.Skip("the stand-ins for ffmpeg and ffprobe are shell scripts")
	}
	stubs := t.TempDir()
	for name, script := range ipStubs {
		if err := os.WriteFile(filepath.Join(stubs, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	path := os.Getenv("PATH")
	os.Setenv("PATH", stubs+string(os.PathListSeparator)+"/usr/bin"+string(os.PathListSeparator)+"/bin")
	defer os.Setenv("PATH", path)

	began := time.Now()
	all := make([][]ipResult, len(ipScenarios))
	t.Run("runs", func(t *testing.T) {
		for i, sc := range ipScenarios {
			t.Run(sc.name, func(t *testing.T) {
				t.Parallel()
				all[i] = ipExplore(t, sc)
			})
		}
	})
	if t.Failed() {
		return
	}

	runs := 0
	for i, results := range all {
		runs += len(results)
		t.Logf("%-52s %2d file operations, %3d runs", ipScenarios[i].name+":", results[0].ops, len(results))
	}
	t.Logf("%d runs in %s: each scenario untouched, killed before each file operation, with each operation failing, and both, and a file arriving at a free destination before each operation", runs, time.Since(began).Round(time.Millisecond))

	for _, p := range ipProperties {
		var worst *ipResult
		where := map[string]int{}
		for _, results := range all {
			for i := range results {
				res := &results[i]
				if _, hit := res.broken[p.name]; !hit {
					continue
				}
				where[res.sc.name]++
				if worst == nil || len(res.steps) < len(worst.steps) {
					worst = res
				}
			}
		}
		if worst == nil {
			continue
		}
		var also []string
		for name, n := range where {
			also = append(also, fmt.Sprintf("%s (%d)", name, n))
			t.Logf("BROKEN-IN %s | %s", p.name, name)
		}
		sort.Strings(also)
		t.Errorf("BROKEN %s\n  promise: %s\n  harm:    %s\n  found:   %s\n  scenario: %s\n  shortest way there (%d steps):\n%s\n  left on disk:\n%s\n  runs that break it, by scenario: %s",
			p.name, p.promise, p.harm, worst.broken[p.name], worst.sc.name, len(worst.steps),
			ipNumbered(worst.steps), ipIndented(worst.disk), strings.Join(also, "; "))
	}
	for _, results := range all {
		for _, res := range results {
			for name := range res.broken {
				if !slices.ContainsFunc(ipProperties, func(p ipProperty) bool { return p.name == name }) {
					t.Fatalf("BROKEN %s, which ipProperties does not describe", name)
				}
			}
		}
	}
}

func ipNumbered(steps []string) string {
	var b strings.Builder
	for i, s := range steps {
		fmt.Fprintf(&b, "    %2d. %s\n", i+1, s)
	}
	return strings.TrimRight(b.String(), "\n")
}

func ipIndented(lines []string) string {
	return "      " + strings.Join(lines, "\n      ")
}

// ---- compiling the runs ----

var ipBrokenLine = regexp.MustCompile(`BROKEN-IN (\w+) \| (.+)`)

// ipChild compiles the package with encode.go passed through mutate (nil for
// the code as it is) and then ipInstrument, runs TestInPlaceRuns in it, and
// returns the output and, for each property reported broken, the scenarios it
// broke in.
func ipChild(t *testing.T, mutate func(src string) (string, error)) (string, map[string]map[string]bool) {
	t.Helper()
	path, err := filepath.Abs("encode.go")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw)
	if mutate != nil {
		if src, err = mutate(src); err != nil {
			t.Fatal(err)
		}
	}
	if src, err = ipInstrument(src); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	copyPath := filepath.Join(dir, "encode.go")
	if err := os.WriteFile(copyPath, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	overlay, err := json.Marshal(map[string]map[string]string{"Replace": {path: copyPath}})
	if err != nil {
		t.Fatal(err)
	}
	overlayFile := filepath.Join(dir, "overlay.json")
	if err := os.WriteFile(overlayFile, overlay, 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "test", "-tags=formal", "-count=1", "-v", "-overlay", overlayFile, "-run", "^TestInPlaceRuns$", ".")
	cmd.Env = append(os.Environ(), "FIDEO_INPLACE_INNER=1", "FIDEO_INPLACE_MUTANTS=")
	out, err := cmd.CombinedOutput()
	broken := map[string]map[string]bool{}
	for _, m := range ipBrokenLine.FindAllStringSubmatch(string(out), -1) {
		if broken[m[1]] == nil {
			broken[m[1]] = map[string]bool{}
		}
		broken[m[1]][strings.TrimSpace(m[2])] = true
	}
	if err != nil && len(broken) == 0 {
		t.Fatalf("the in-place runs did not complete: %v\n%s", err, out)
	}
	return string(out), broken
}

var ipTestNoise = regexp.MustCompile(`(?m)^\s*(=== |--- |PASS|FAIL|ok\s|exit status|\S+\.go:\d+: BROKEN-IN ).*\n?`)

// TestInPlaceExplore is what scripts/verify-inplace.sh runs.
func TestInPlaceExplore(t *testing.T) {
	if os.Getenv("FIDEO_INPLACE_INNER") != "" {
		t.Skip("this is the run TestInPlaceExplore started")
	}
	ipOtherFilesChangeNothing(t)
	out, broken := ipChild(t, nil)
	t.Log("\n" + strings.TrimRight(ipTestNoise.ReplaceAllString(out, ""), "\n"))
	if len(broken) > 0 {
		names := make([]string, 0, len(broken))
		for name := range broken {
			names = append(names, name)
		}
		sort.Strings(names)
		t.Errorf("broken: %s", strings.Join(names, ", "))
	}
}
