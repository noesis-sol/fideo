package fideo

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// videoService encapsulates video processing operations.
type videoService struct {
	config compressionConfig
	// workers tracks the per-file worker goroutines so Run() can wait for their
	// cleanup (partial-output removal) after the UI has closed; see waitWorkers.
	workers sync.WaitGroup
	// send delivers a worker's messages to the UI. It defaults to the package
	// program's Send; a test swaps in a collector to run processFile without a
	// running Bubble Tea program.
	send func(tea.Msg)
}

func newVideoService(config compressionConfig) *videoService {
	// program is only set once Run() has built the model, so resolve it per call.
	return &videoService{config: config, send: func(msg tea.Msg) { program.Send(msg) }}
}

// workerDrainTimeout bounds how long Run() waits for workers after the UI
// closes. ffmpeg dies within milliseconds of its context being cancelled, so
// this only matters if something is wedged — the wait must never hold a quit.
const workerDrainTimeout = 3 * time.Second

// waitWorkers blocks until every worker goroutine has exited, or timeout
// elapses, and reports which. A worker removes its truncated out_ file or
// scratch temp only after ffmpeg has died, so a process that exited the moment
// the UI closed would leave those partial files behind on every SIGINT/SIGTERM
// or ctrl+c-from-the-overwrite-prompt quit.
func (vs *videoService) waitWorkers(timeout time.Duration) bool {
	done := make(chan struct{})
	go func() {
		vs.workers.Wait()
		close(done)
	}()
	select {
	case <-done:
		return true
	case <-time.After(timeout):
		return false
	}
}

// timeRegex extracts the microsecond timestamp from ffmpeg's -progress output.
// Modern ffmpeg emits out_time_us; older builds emit only out_time_ms, which —
// despite its name — is a historical mislabel that also carries microseconds.
// Matching either keeps the progress bar working on the older ffmpeg that many
// Linux distros ship; both keys are interpreted as microseconds.
var timeRegex = regexp.MustCompile(`out_time_(?:us|ms)=(\d+)`)

// getOutputPath returns the output path for a given input file.
// If outputFormat is non-empty, the extension is replaced with the target format.
func getOutputPath(inputPath, outputFormat string) string {
	dir := filepath.Dir(inputPath)
	base := filepath.Base(inputPath)
	if outputFormat != "" {
		ext := filepath.Ext(base)
		base = strings.TrimSuffix(base, ext) + "." + outputFormat
	}
	return filepath.Join(dir, outputPrefix+base)
}

// tempOutputMarker tags the scratch file every encode writes, so findVideos can
// ignore any that a crash leaves behind.
const tempOutputMarker = ".fideo-tmp"

// inPlaceDest returns the final destination for an in-place (--overwrite) encode:
// the source file itself, with its extension swapped to outputFormat only when an
// explicit --format was given. A plain --overwrite leaves outputFormat empty so
// the file is recompressed in its own container rather than silently converted to
// a different one (which would also delete the original under a new name).
// When the source's extension already names outputFormat in another case
// (CLIP.MP4 under --format mp4) its own spelling is kept: on a case-sensitive
// filesystem CLIP.mp4 is a different file, so swapping the case would leave the
// source unreplaced or clobber an unrelated file.
func inPlaceDest(inputPath, outputFormat string) string {
	ext := filepath.Ext(inputPath)
	if outputFormat == "" || strings.EqualFold(ext, "."+outputFormat) {
		return inputPath
	}
	return strings.TrimSuffix(inputPath, ext) + "." + outputFormat
}

// tempOutputPath returns a hidden, batch-unique scratch path next to dest. Every
// encode writes here and is put at dest only on success: ffmpeg can't read and
// write the same file, and must never open a name the user can see. The source's
// container is folded into the name so two inputs resolving to the same dest
// (e.g. a.mov and a.mp4 both under --format mp4) don't collide on one temp;
// dest's extension is preserved so ffmpeg still infers the right muxer from the
// filename.
func tempOutputPath(dest, source string) string {
	dir := filepath.Dir(dest)
	ext := filepath.Ext(dest)
	stem := strings.TrimSuffix(filepath.Base(dest), ext)
	srcTag := containerOf(source)
	if srcTag == "" {
		srcTag = "src"
	}
	return filepath.Join(dir, "."+stem+"."+srcTag+tempOutputMarker+ext)
}

// createScratch creates the scratch file tmp, empty and with mode perm (cut by
// the umask), before ffmpeg starts. An in-place encode passes 0o600: left to
// ffmpeg the file would be created with the default umask (typically 0644), so a
// private 0600 source's re-encoded contents would be readable by other users for
// the whole encode, until finishInPlace gives it the source's mode. ffmpeg -y
// truncates the file but keeps its mode. Any stale file at tmp (a crashed run's
// leftover, or a planted symlink) is removed first and the new one created
// exclusively, so ffmpeg never writes through a file it did not get from here.
func createScratch(tmp string, perm os.FileMode) error {
	if err := os.Remove(tmp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	return f.Close()
}

// finishInPlace completes an in-place encode once ffmpeg has written tmp: it
// renames tmp over dest and, when a format change moved the file to a new name
// (clip.mov -> clip.mp4), removes the original src so it is replaced rather than
// duplicated. A recompression in the same container (dest is src) that came out
// no smaller than the source is not worth the generation loss, so tmp is
// discarded, src is kept untouched, and the returned note says why. A format
// conversion is applied whatever its size: the user asked for the new container.
//
// read is src as it was looked up before ffmpeg read it. src is replaced or
// removed only while it is still that file: one another program wrote over or
// put in its place during the encode is left alone, nothing is placed, and the
// error says so.
//
// agreed is the file at dest the user chose Overwrite for at the prompt (nil
// for none). A conversion replaces only that file (see placeOutput): anything
// else at dest arrived during the encode and nobody agreed to replace it, so it
// is left alone, as is src, and the error says so.
func finishInPlace(tmp, dest, src string, read sourceLook, agreed os.FileInfo) (note string, err error) {
	if sameFile(dest, src) {
		ti, terr := os.Stat(tmp)
		si, serr := os.Stat(src)
		if terr == nil && serr == nil && ti.Size() >= si.Size() {
			_ = os.Remove(tmp)
			return fmt.Sprintf("kept original: re-encode (%s) was not smaller than source (%s)",
				formatFileSize(ti.Size()), formatFileSize(si.Size())), nil
		}
	}
	if err := copyFileAttrs(src, tmp); err != nil {
		_ = os.Remove(tmp)
		return "", fmt.Errorf("failed to replace original: %w", err)
	}
	// A source that changed between this look and the rename or removal below
	// is still replaced or removed: no call compares and renames in one step.
	if !read.still(src) {
		_ = os.Remove(tmp)
		return "", fmt.Errorf("kept %s: it changed during the encode, and was left alone", filepath.Base(src))
	}
	// dest == src compares names on purpose: a plain --overwrite lands on the
	// source's own name, and must not depend on a lookup. A dest that is another
	// name of the source (a link to it) is the source too, which --overwrite
	// already agreed to replace.
	if dest == src || sameFile(dest, src) {
		err = os.Rename(tmp, dest)
	} else {
		err = placeOutput(tmp, dest, agreed)
	}
	if err != nil {
		_ = os.Remove(tmp)
		if errors.Is(err, fs.ErrExist) {
			return "", fmt.Errorf("kept %s: %s appeared during the encode, and was left alone",
				filepath.Base(src), filepath.Base(dest))
		}
		return "", fmt.Errorf("failed to replace original: %w", err)
	}
	// Asked after the rename, of the filesystem: dest and src can be one file
	// under two spellings, and then src is the re-encode just written. A lookup
	// that fails leaves src in place, as a duplicate at worst.
	if distinctFiles(dest, src) {
		_ = os.Remove(src)
	}
	return "", nil
}

// placeOutput moves the finished scratch file tmp to dest. It replaces what is
// at dest only while that is agreed, the entry the user chose Overwrite for at
// the prompt, as it was then (unchanged): the answer was about that file, not
// about whatever holds its name when the encode ends. Otherwise dest must be
// free (renameNoReplace), and the error matches fs.ErrExist when it is not.
// Between the lookup of dest and the rename, another file put at dest is
// replaced.
func placeOutput(tmp, dest string, agreed os.FileInfo) error {
	if agreed != nil {
		if fi, err := os.Lstat(dest); err == nil && unchanged(fi, agreed) {
			return os.Rename(tmp, dest)
		}
	}
	return renameNoReplace(tmp, dest)
}

// unchanged reports whether now, an entry looked up again, is the file that
// shown describes, with the size and modification time it had then. A file
// another program wrote over in place keeps its identity but not its time, and
// one created after the shown file was removed can be given its inode number.
func unchanged(now, shown os.FileInfo) bool {
	return os.SameFile(now, shown) && now.Size() == shown.Size() && now.ModTime().Equal(shown.ModTime())
}

// sourceLook is an in-place encode's source as it was before ffmpeg read it:
// the entry at its name (os.Lstat) and the file that entry names (os.Stat).
// The two differ only for a symlink, which is replaced or removed as itself
// while ffmpeg reads the file it points to, so both must be unchanged.
type sourceLook struct{ entry, file os.FileInfo }

func lookSource(p string) (sourceLook, error) {
	entry, err := os.Lstat(p)
	if err != nil {
		return sourceLook{}, err
	}
	file, err := os.Stat(p)
	if err != nil {
		return sourceLook{}, err
	}
	return sourceLook{entry, file}, nil
}

// still reports whether p is still the source read describes. A lookup that
// fails is not an answer: it reports false, and the source is kept.
func (read sourceLook) still(p string) bool {
	now, err := lookSource(p)
	return err == nil && unchanged(now.entry, read.entry) && unchanged(now.file, read.file)
}

// renameNoReplace moves tmp to dest only while nothing is at dest, and fails
// with an error matching fs.ErrExist otherwise. A hard link fails when its name
// is taken, so os.Link checks and claims dest in one step; tmp, now a second
// name of the same file, is then removed. Filesystems without hard links (FAT,
// exFAT, some network shares) refuse the link: there the platform's no-replace
// rename (renameExclusive) checks and moves in one step. Where that is refused
// too (exFAT on macOS), dest is looked up first and then renamed onto, and a
// file that arrives between the two is replaced. A lookup that fails is not
// taken to mean dest is free.
func renameNoReplace(tmp, dest string) error {
	err := os.Link(tmp, dest)
	if err == nil {
		_ = os.Remove(tmp) // a hidden scratch name left behind is ignored by scans
		return nil
	}
	if errors.Is(err, fs.ErrExist) {
		return err
	}
	if err := renameExclusive(tmp, dest); !errors.Is(err, errors.ErrUnsupported) {
		return err
	}
	if _, err := os.Lstat(dest); !errors.Is(err, fs.ErrNotExist) {
		if err == nil {
			err = fs.ErrExist
		}
		return &fs.PathError{Op: "rename", Path: dest, Err: err}
	}
	return os.Rename(tmp, dest)
}

// copyFileAttrs gives dst the permission bits and access/modification times of
// src. The rename in finishInPlace swaps in the scratch file createScratch made
// owner-only, so without this a 0644 source would come back as 0600 and any
// source would lose its original mtime. The mode is required — failing to restrict it would
// widen access — while the times are best-effort, as some filesystems refuse
// them.
func copyFileAttrs(src, dst string) error {
	si, err := os.Stat(src)
	if err != nil {
		return err
	}
	if err := os.Chmod(dst, si.Mode().Perm()); err != nil {
		return err
	}
	_ = os.Chtimes(dst, accessTime(si), si.ModTime())
	return nil
}

// pathExists reports whether a file or directory is known to exist at p. False
// also means "could not tell", so it must not be negated to mean "absent": use
// mayExist for that.
func pathExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// mayExist reports whether something may be at p: only a lookup that says it
// does not exist rules it out. A dangling symlink is still an entry there.
func mayExist(p string) bool {
	_, err := os.Lstat(p)
	return !errors.Is(err, fs.ErrNotExist)
}

// sameFile reports whether a and b are known to name the same existing file. It
// asks the filesystem (os.SameFile) rather than comparing spellings: paths that
// differ only in case are one file on macOS/Windows but two on a case-sensitive
// filesystem (the Linux default), so no string comparison is right on both.
// False also means "could not tell", so it must not be negated to mean
// "different": use distinctFiles for that.
func sameFile(a, b string) bool {
	ai, err := os.Stat(a)
	if err != nil {
		return false
	}
	bi, err := os.Stat(b)
	if err != nil {
		return false
	}
	return os.SameFile(ai, bi)
}

// distinctFiles reports whether a and b are known to name two separate existing
// files. It is false when either cannot be looked up.
func distinctFiles(a, b string) bool {
	ai, err := os.Stat(a)
	if err != nil {
		return false
	}
	bi, err := os.Stat(b)
	if err != nil {
		return false
	}
	return !os.SameFile(ai, bi)
}

// resolveOutputPath returns the output path for file idx, disambiguated so that
// no two inputs in the batch map to the same output. Distinct sources that share
// a stem (e.g. a.mp4 and a.mov both -> out_a.mp4 under --format mp4) would
// otherwise have concurrent ffmpeg workers write — and on cancel delete — the
// same file. The first claimant keeps the natural name; later ones fold in the
// source extension (out_a_mov.mp4), then a numeric suffix if still taken.
func (m model) resolveOutputPath(idx int) string {
	// In-place mode targets the source file itself (no out_ prefix, no
	// disambiguation): each source is unique and the user opted into replacing it.
	if m.config.inPlace {
		return inPlaceDest(m.files[idx].path, m.config.outputFormat)
	}
	base := getOutputPath(m.files[idx].path, m.config.outputFormat)
	// A name is taken when it may be one file with another file's output, which
	// only the filesystem can say (mayBeOne): A.mp4 and a.mov share out_a.mp4 on
	// a case-insensitive filesystem, and so do two sources named through two
	// spellings of one directory.
	claimed := make([]*dest, 0, len(m.files))
	for j := range m.files {
		if j != idx && m.files[j].outPath != "" {
			claimed = append(claimed, m.look.claimOf(&m.files[j]))
		}
	}
	taken := func(p string) bool {
		found := false
		m.look.mayBeOne(&dest{path: p, file: m.look.file(p)}, claimed, func(int) { found = true })
		return found
	}
	if !taken(base) {
		return base
	}
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	if srcExt := containerOf(m.files[idx].path); srcExt != "" {
		if cand := stem + "_" + srcExt + ext; !taken(cand) {
			return cand
		}
	}
	for n := 1; ; n++ {
		if cand := fmt.Sprintf("%s-%d%s", stem, n, ext); !taken(cand) {
			return cand
		}
	}
}

// claimOf returns f's claim on its outPath as fillSlots looked it up when it
// made the claim, or, for a claim made another way, looked up now.
func (l lookup) claimOf(f *videoFile) *dest {
	if f.claim != nil && f.claim.path == f.outPath {
		return f.claim
	}
	return l.dest(f.outPath, f.path)
}

// containerOf returns the lowercased container extension of a path (e.g. "mp4").
func containerOf(outputPath string) string {
	return strings.ToLower(strings.TrimPrefix(filepath.Ext(outputPath), "."))
}

// outputPixFmt is the pixel format every encode asks for (see ffmpegArgs).
const outputPixFmt = "yuv420p"

// ffmpegArgs assembles the full ffmpeg argument list for one encode. It is a
// pure function of its inputs (no exec, no process), so the command can be
// unit-tested in isolation; buildFFmpegCommand only wraps it in an *exec.Cmd.
func (vs *videoService) ffmpegArgs(inputPath, outputPath string, meta videoMetadata, jobs int) []string {
	p := profileFor(containerOf(outputPath))

	// Software encoders split the cores across the encodes that actually run
	// side by side (jobs), not the configured ceiling: a lone file on a 16-core
	// machine would otherwise be held to NumCPU/maxConcurrent threads while the
	// rest of the CPU idles.
	threads := autoThreadsPerJob(concurrentJobs(vs.config.maxConcurrent, jobs))

	// Hardware-accelerated decode flags must precede -i to apply to the input.
	args := decodeArgs(meta, runtime.GOOS)
	args = append(args, "-i", safeArgPath(inputPath))
	args = append(args, planStreams(meta.streams, p).args...)
	args = append(args, p.video(vs.config, threads)...)
	args = append(args, "-vf", scaleFilter(vs.config.resolution))
	// Force 8-bit 4:2:0 output. Left to the source's pixel format, a 10-bit HDR
	// phone clip or a 4:2:2 ProRes/screen recording makes libx264 emit High 10 /
	// High 4:2:2 profiles that QuickTime, browsers, and hardware decoders often
	// refuse; yuv420p is what every H.264/VP9 decoder handles. Hardware encoders
	// that want nv12 (h264_qsv lists nv12 but not yuv420p) accept it too: ffmpeg
	// auto-selects the encoder's closest format and converts on the way in.
	// probeArgs asks for the same format, so --hw only picks an encoder that
	// takes this request.
	args = append(args, "-pix_fmt", outputPixFmt)
	args = append(args, p.audio(vs.config)...)
	args = append(args, p.muxFlags...)
	args = append(args, "-progress", "pipe:1", "-loglevel", "error", "-y", safeArgPath(outputPath))
	return args
}

// scaleFilter caps the video's SHORT side at res (the --size preset), so a
// portrait phone clip (1080x1920) keeps its full width at the 1080 default
// instead of being squeezed to 608x1080 as a height cap would. A square or
// landscape source caps its height; a portrait one caps its width. Neither is
// upscaled (min(res,...)), short of the 1-pixel floor below.
//
// Both dimensions come out even: the -2 token rounds the derived side, and
// 2*trunc(.../2) rounds the capped side down to the nearest even value (off by at
// most one pixel). Without that, an odd source dimension passes straight through
// when no downscale happens (e.g. a 640x405 source at the 1080 cap) and
// libx264/yuv420p aborts with "height not divisible by 2". The max(2,...) floor
// covers a 1-pixel short side: rounding it down gives 0, which the scale filter
// reads as "keep the input size", so the odd 1 would pass through; it is raised
// to 2 instead (the one case that upscales). The values are quoted so the commas
// inside if()/min() aren't read as filtergraph separators.
func scaleFilter(res string) string {
	w := "if(gte(iw,ih),-2,max(2,2*trunc(min(" + res + ",iw)/2)))"
	h := "if(gte(iw,ih),max(2,2*trunc(min(" + res + ",ih)/2)),-2)"
	return "scale=w='" + w + "':h='" + h + "'"
}

func (vs *videoService) buildFFmpegCommand(ctx context.Context, inputPath, outputPath string, meta videoMetadata, jobs int) *exec.Cmd {
	return exec.CommandContext(ctx, "ffmpeg", vs.ffmpegArgs(inputPath, outputPath, meta, jobs)...)
}

// heavyDecodeCodecs are modern codecs whose software decode is CPU-expensive
// enough that offloading to a hardware decoder is worthwhile. Lightweight
// sources (e.g. H.264 at 1080p) decode cheaply, so we leave them on software
// to avoid the setup cost and quirks of the hardware path.
var heavyDecodeCodecs = map[string]bool{
	"av1":  true,
	"hevc": true,
	"h265": true,
	"vp9":  true,
}

// decodeArgs returns hardware-accelerated decode flags to place before -i.
//
// Added selectively in two senses: (1) only for heavy sources — 1440p+ or a
// modern codec — where software decode actually dominates CPU time; and (2) the
// accelerator is chosen per platform so the tool still builds and runs on any
// POSIX system. macOS uses VideoToolbox; elsewhere we let ffmpeg auto-select an
// available accelerator. Hardware decode is best-effort: if the device can't
// decode this codec (or none exists), ffmpeg falls back to software on its own,
// so this never turns a working encode into a failing one.
// goos is passed in (rather than read from runtime.GOOS here) so every platform
// branch is unit-testable on a single host; callers pass runtime.GOOS.
func decodeArgs(meta videoMetadata, goos string) []string {
	height, _ := strconv.Atoi(meta.height)
	heavy := height >= 1440 || heavyDecodeCodecs[strings.ToLower(meta.codec)]
	if !heavy {
		return nil
	}

	switch goos {
	case "darwin":
		return []string{"-hwaccel", "videotoolbox"}
	default:
		return []string{"-hwaccel", "auto"}
	}
}

// hwEncoderCandidates lists the H.264 hardware encoders we try, per platform, in
// preference order. VAAPI is intentionally omitted: it requires uploading frames
// to the GPU (format=nv12,hwupload + scale_vaapi), which is incompatible with our
// software scale filter and would need a separate filter pipeline.
func hwEncoderCandidates(goos string) []string {
	if goos == "darwin" {
		return []string{"h264_videotoolbox"}
	}
	// NVIDIA, then Intel QuickSync, then AMD AMF.
	return []string{"h264_nvenc", "h264_qsv", "h264_amf"}
}

// hwResolver holds what resolveHWEncoder consults about the host: its OS, the
// ffmpeg encoder listing, the probe-encode, the lavfi harness check and the GPU
// device probe. They are fields — rather than direct runtime.GOOS reads and
// ffmpeg execs — so the encoder choice can be unit-tested with stand-ins.
type hwResolver struct {
	goos        string
	encoders    func() (string, error)
	probe       func(codec string) probeResult
	lavfiUsable func() bool
	devices     deviceProbe
}

// hostHWResolver resolves against the real ffmpeg and the running system.
func hostHWResolver() hwResolver {
	return hwResolver{
		goos:        runtime.GOOS,
		encoders:    listFFmpegEncoders,
		probe:       probeEncode,
		lavfiUsable: lavfiProbeUsable,
		devices:     hostDeviceProbe(),
	}
}

// listFFmpegEncoders returns ffmpeg's encoder listing (ffmpeg -encoders).
func listFFmpegEncoders() (string, error) {
	out, err := exec.Command("ffmpeg", "-hide_banner", "-encoders").Output()
	return string(out), err
}

// resolveHWEncoder picks a platform-appropriate hardware encoder on this host;
// see hwResolver.resolve.
func resolveHWEncoder() (string, error) {
	return hostHWResolver().resolve()
}

// resolve picks a platform-appropriate hardware encoder. It first narrows the
// candidates to those ffmpeg was compiled with, then prefers one whose matching
// GPU device is actually present — so a build that bundles e.g. h264_nvenc on a
// non-NVIDIA machine doesn't shadow the GPU that's really there. If the device
// probe finds no match (or can't see device nodes, e.g. inside a container), it
// falls back to the first compiled-in encoder and lets ffmpeg surface any device
// error per file rather than guessing wrong here.
func (r hwResolver) resolve() (string, error) {
	compiled, err := r.compiledCandidates()
	if err != nil {
		return "", err
	}

	// A compiled-in encoder plus a matching GPU node is necessary but NOT
	// sufficient: h264_amf is listed and the AMD vendor ID matches even on a
	// Mesa-only system with no AMF runtime, and an Intel render node doesn't
	// imply a working QSV stack. So device presence is only a preference hint for
	// ordering; the gate is a best-effort probe-encode that tries to initialize
	// the encoder. We return the first candidate that encodes a few frames
	// without error, so a wrong guess can't make every real file fail.
	ordered := orderByDevicePresence(compiled, r.devices)
	for _, enc := range ordered {
		switch r.probe(enc) {
		case probeOK:
			return enc, nil
		case probeTimedOut:
			// Inconclusive: a cold/slow GPU init and a wedged driver both hit the
			// deadline, and we can't tell them apart. Don't reject (that would
			// wrongly downgrade a working-but-slow encoder to software) and don't
			// keep probing (that would let several wedged candidates stack up
			// timeouts and freeze startup). Use this device-present candidate and
			// let any genuine failure surface per file.
			return enc, nil
		}
		// probeFailed: encoder cleanly unavailable (fast error) — try the next.
	}
	// Every candidate cleanly failed. If the probe harness itself is unusable (a
	// stripped ffmpeg without the lavfi color source), the probes false-negative
	// every encoder — so don't force software. Fall back to the device-presence
	// heuristic (ordered[0]) and let any real per-file error surface.
	if !r.lavfiUsable() {
		return ordered[0], nil
	}
	return "", fmt.Errorf("hardware encoder(s) %s are in this ffmpeg build but none could be initialized on this system", strings.Join(compiled, ", "))
}

// compiledCandidates returns the platform's candidate encoders that ffmpeg's
// encoder listing includes, in preference order, or an error when the listing
// can't be read or names none of them.
func (r hwResolver) compiledCandidates() ([]string, error) {
	candidates := hwEncoderCandidates(r.goos)
	available, err := r.encoders()
	if err != nil {
		return nil, fmt.Errorf("could not query ffmpeg encoders: %w", err)
	}

	var compiled []string
	for _, enc := range candidates {
		if strings.Contains(available, enc) {
			compiled = append(compiled, enc)
		}
	}
	if len(compiled) == 0 {
		return nil, fmt.Errorf("no hardware H.264 encoder available in this ffmpeg build (looked for: %s)", strings.Join(candidates, ", "))
	}
	return compiled, nil
}

// orderByDevicePresence puts encoders whose backing GPU node is detectable
// first, preserving relative order, so on a multi-GPU box we probe the encoder
// matching the GPU that's actually present before the rest.
func orderByDevicePresence(encoders []string, probe deviceProbe) []string {
	var present, absent []string
	for _, enc := range encoders {
		if probe.available(enc) {
			present = append(present, enc)
		} else {
			absent = append(absent, enc)
		}
	}
	return append(present, absent...)
}

// probeResult is the outcome of a synthetic probe-encode. A clean failure
// (encoder genuinely unavailable) is treated very differently from a timeout
// (slow cold init or a wedged driver — indistinguishable within the deadline),
// so the caller can reject the former but optimistically use the latter.
type probeResult int

const (
	probeOK probeResult = iota
	probeFailed
	probeTimedOut
)

// hwProbeTimeout bounds each synthetic probe-encode. resolveHWEncoder runs
// before the TUI is drawn, so without a deadline a GPU driver that wedges during
// encoder init would hang startup with a blank terminal. A healthy encoder
// passes this 64x64/0.1s probe in well under a second; a genuinely unavailable
// one errors out fast — so only a slow/wedged init reaches the deadline.
const hwProbeTimeout = 6 * time.Second

// probeEncode runs a tiny synthetic encode with the given video codec and
// reports whether ffmpeg exited cleanly, failed fast, or hit the deadline.
func probeEncode(codec string) probeResult {
	ctx, cancel := context.WithTimeout(context.Background(), hwProbeTimeout)
	defer cancel()
	err := exec.CommandContext(ctx, "ffmpeg", probeArgs(codec)...).Run()
	if err == nil {
		return probeOK
	}
	if ctx.Err() == context.DeadlineExceeded {
		return probeTimedOut
	}
	return probeFailed
}

// probeArgs is the ffmpeg command line of a probe-encode. It requests the same
// output pixel format as a real encode (ffmpegArgs), so an encoder that would
// reject that request fails here, at startup, and --hw falls back to software
// instead of every file failing on it.
func probeArgs(codec string) []string {
	return []string{"-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "color=c=black:s=64x64:d=0.1",
		"-c:v", codec, "-pix_fmt", outputPixFmt, "-f", "null", "-"}
}

// lavfiProbeUsable reports whether the probe harness itself works — i.e. ffmpeg
// has the lavfi input + color source. rawvideo is always compiled in, so a
// failure here means lavfi/color is missing rather than any encoder being
// broken; callers use this to avoid false-negating every hardware encoder.
func lavfiProbeUsable() bool {
	return probeEncode("rawvideo") == probeOK
}

// deviceProbe locates the GPU device nodes that back each hardware encoder. The
// target OS and a filesystem root are fields — rather than direct runtime.GOOS
// and absolute /dev, /sys reads — so the Linux probe logic can be unit-tested
// against a synthetic device tree on any host. A zero root ("") means the real
// filesystem root.
type deviceProbe struct {
	goos string
	root string
}

// hostDeviceProbe probes the real running system.
func hostDeviceProbe() deviceProbe {
	return deviceProbe{goos: runtime.GOOS}
}

// rooted prepends the probe's filesystem root to an absolute device/sysfs path.
// Glob metacharacters in p are preserved (filepath.Join treats them literally).
func (d deviceProbe) rooted(p string) string {
	if d.root == "" {
		return p
	}
	return filepath.Join(d.root, p)
}

// available reports whether the GPU backing the given encoder is present. Device
// nodes are only probeable on Linux; elsewhere (Windows, macOS) we can't cheaply
// tell, so we assume available and rely on ffmpeg to error if not.
func (d deviceProbe) available(encoder string) bool {
	if d.goos != "linux" {
		return true
	}
	switch encoder {
	case "h264_nvenc":
		// NVIDIA driver exposes /dev/nvidia0, /dev/nvidia1, …
		matches, _ := filepath.Glob(d.rooted("/dev/nvidia[0-9]*"))
		return len(matches) > 0
	case "h264_qsv":
		return d.drmVendorPresent("0x8086") // Intel
	case "h264_amf":
		return d.drmVendorPresent("0x1002") // AMD
	}
	return true
}

// drmVendorPresent reports whether any DRM render node (/dev/dri/renderD*) is
// backed by a GPU with the given PCI vendor ID (read from sysfs). Used to tell
// Intel (QSV) and AMD (AMF) render nodes apart, since the node path alone doesn't
// identify the vendor.
func (d deviceProbe) drmVendorPresent(vendorID string) bool {
	nodes, _ := filepath.Glob(d.rooted("/dev/dri/renderD*"))
	for _, node := range nodes {
		name := filepath.Base(node) // e.g. renderD128
		data, err := os.ReadFile(d.rooted("/sys/class/drm/" + name + "/device/vendor"))
		if err != nil {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(string(data)), vendorID) {
			return true
		}
	}
	return false
}

// hwEncoderArgs returns the video-codec arguments for the resolved hardware
// encoder. Each encoder exposes a different quality knob: VideoToolbox uses -q:v
// (0-100, higher = better); NVENC/QSV/AMF use a CRF-like quantizer (0-51, lower =
// better), for which we reuse the software CRF value. NVENC also needs -b:v 0:
// its VBR mode otherwise keeps ffmpeg's 2M default as the average-bitrate target,
// so -cq would be capped by that bitrate rather than acting as constant quality.
func hwEncoderArgs(c compressionConfig) []string {
	switch c.hwEncoder {
	case "h264_nvenc":
		return []string{"-c:v", "h264_nvenc", "-rc", "vbr", "-cq", c.crf, "-b:v", "0"}
	case "h264_qsv":
		return []string{"-c:v", "h264_qsv", "-global_quality", c.crf}
	case "h264_amf":
		return []string{"-c:v", "h264_amf", "-rc", "cqp", "-qp_i", c.crf, "-qp_p", c.crf, "-qp_b", c.crf}
	default: // h264_videotoolbox
		return []string{"-c:v", "h264_videotoolbox", "-q:v", c.hwQuality}
	}
}

// containerProfile captures everything container-specific about an encode in one
// place: which video/audio codec arguments the container accepts, any muxer
// flags it needs, and whether a hardware H.264 encoder is usable for it.
// Consolidating these here keeps per-container decisions from scattering across
// the codec helpers, the command builder, and CLI validation.
type containerProfile struct {
	video    func(c compressionConfig, threads int) []string
	audio    func(c compressionConfig) []string
	muxFlags []string
	allowsHW bool
	// subtitles maps each source subtitle codec this container can hold to the
	// codec argument that carries it ("copy" keeps it as it is). A codec with no
	// entry cannot go in.
	subtitles map[string]string
	// attachments says the container holds attachment streams (Matroska only).
	attachments bool
}

// profileFor returns the encoding profile for a container extension. Unknown
// containers fall back to the H.264/AAC family (same as mkv), the
// broadest-compatibility default.
func profileFor(container string) containerProfile {
	switch container {
	case "webm":
		// WebM only accepts VP8/VP9/AV1 video + Vorbis/Opus audio, so H.264
		// (including the h264_videotoolbox HW encoder) is never usable here.
		return containerProfile{video: vp9Video, audio: opusAudio, allowsHW: false, subtitles: textAs("webvtt", nil)}
	case "mp4", "mov", "m4v":
		// +faststart moves the moov atom to the front for progressive playback;
		// it is only valid for the ISO-BMFF (MP4/MOV) family.
		var keep map[string]string
		if container == "mov" {
			// Closed captions stay closed captions: the mov muxer writes a
			// QuickTime caption track (c608), which the mp4 one refuses.
			keep = map[string]string{"eia_608": "copy"}
		}
		return containerProfile{
			video: h264Video, audio: aacAudio,
			muxFlags: []string{"-movflags", "+faststart"}, allowsHW: true,
			subtitles: textAs("mov_text", keep),
		}
	case "mkv":
		return containerProfile{video: h264Video, audio: aacAudio, allowsHW: true, subtitles: matroskaSubtitles, attachments: true}
	case "avi":
		return containerProfile{video: h264Video, audio: aacAudio, allowsHW: true, subtitles: map[string]string{"xsub": "copy"}}
	default: // any unknown container: no subtitle stream ffmpeg can write
		return containerProfile{video: h264Video, audio: aacAudio, allowsHW: true}
	}
}

// textSubtitleCodecs are the subtitle codecs ffmpeg decodes to text, so it can
// convert them to the text format of each container: the closed captions
// (eia_608) and the formats of subtitle files included. Bitmap subtitles
// (hdmv_pgs_subtitle, dvd_subtitle, dvb_subtitle, xsub) are pictures and cannot
// become text; ttml, dvb_teletext, hdmv_text_subtitle, arib_caption and ivtv_vbi
// have no decoder in ffmpeg, so they cannot be converted at all.
var textSubtitleCodecs = []string{
	"subrip", "ass", "ssa", "mov_text", "webvtt", "text", "eia_608",
	"jacosub", "microdvd", "mpl2", "pjs", "realtext", "sami", "stl", "subviewer", "subviewer1", "vplayer",
}

// textAs is the subtitle table of a container whose text format is codec
// (mov_text for MP4/MOV, webvtt for WebM, SubRip for Matroska): every text
// subtitle is converted to it, and keep overrides that for the codecs it names.
func textAs(codec string, keep map[string]string) map[string]string {
	table := map[string]string{}
	for _, source := range textSubtitleCodecs {
		table[source] = codec
	}
	maps.Copy(table, keep)
	return table
}

// matroskaSubtitles carries the text and bitmap subtitles the Matroska muxer
// takes as they are, converts other text subtitles to SubRip, and an XSUB
// bitmap (from a DivX AVI), which it cannot take, to a DVD one.
var matroskaSubtitles = textAs("srt", map[string]string{
	"subrip": "copy", "ass": "copy", "ssa": "copy", "webvtt": "copy",
	"hdmv_pgs_subtitle": "copy", "dvd_subtitle": "copy", "dvb_subtitle": "copy",
	"xsub": "dvd_subtitle",
})

// streamPlan is how one encode treats the source's streams: the arguments that
// select and encode them, and a description of each one the output container
// cannot hold.
type streamPlan struct {
	args    []string
	dropped []string
}

// planStreams carries every stream in streams into a container with profile p.
// Each video and audio stream is encoded the way a lone one would be (-c:v,
// -vf, -c:a and -af apply to every stream of their kind); each subtitle is
// carried as p.subtitles says, or dropped when p cannot hold it. Attachments
// are copied where p holds them and otherwise left out unreported: they are
// the fonts of ASS subtitles, whose styling a container without attachments
// cannot keep anyway. A source with at most one video and one audio stream, no
// subtitle and no attachment to carry gets no arguments: ffmpeg's own selection
// then takes exactly those two, and leaves out cover art, data tracks and
// attachments the same way.
func planStreams(streams []sourceStream, p containerProfile) streamPlan {
	count := map[streamKind]int{}
	for _, st := range streams {
		count[st.kind]++
	}
	attachments := p.attachments && count[attachmentStream] > 0
	if count[videoStream] <= 1 && count[audioStream] <= 1 && count[subtitleStream] == 0 && !attachments {
		return streamPlan{}
	}
	var plan streamPlan
	subtitles, carried := 0, 0
	for _, st := range streams {
		mapArg := []string{"-map", "0:" + strconv.Itoa(st.index)}
		if st.kind == attachmentStream && !attachments {
			continue
		}
		if st.kind != subtitleStream {
			plan.args = append(plan.args, mapArg...)
			continue
		}
		subtitles++
		codec, ok := p.subtitles[st.codec]
		if !ok {
			plan.dropped = append(plan.dropped, fmt.Sprintf("subtitle track %d (%s)", subtitles, st.codec))
			continue
		}
		plan.args = append(plan.args, mapArg...)
		plan.args = append(plan.args, "-c:s:"+strconv.Itoa(carried), codec)
		carried++
	}
	return plan
}

// h264Video returns the H.264 video arguments, preferring the resolved hardware
// encoder when hardware acceleration is enabled. Software encoding is capped at
// threads CPU threads (the batch's per-job budget) so concurrent ffmpegs don't
// thrash; HW encoders skip the cap since they offload to the media engine.
func h264Video(c compressionConfig, threads int) []string {
	if c.hwAccel {
		return hwEncoderArgs(c)
	}
	return []string{
		"-c:v", c.codec, "-preset", c.preset, "-crf", c.crf,
		"-threads", strconv.Itoa(threads),
	}
}

// vp9Video returns libvpx-vp9 arguments in constant-quality mode (-b:v 0 hands
// rate control to -crf). row-mt plus the per-job thread cap keep concurrent
// software encodes from thrashing.
func vp9Video(c compressionConfig, threads int) []string {
	return []string{
		"-c:v", "libvpx-vp9", "-crf", c.crf, "-b:v", "0", "-row-mt", "1",
		"-threads", strconv.Itoa(threads),
	}
}

func aacAudio(c compressionConfig) []string {
	return []string{"-c:a", "aac", "-b:a", c.audioBitrate}
}

// opusLayouts are the channel layouts libopus accepts: the Vorbis layouts it
// maps (mapping family -1/1). Common AC3/DTS 5.1 in MKV is 5.1(side), which
// libopus refuses ("Invalid channel layout 5.1(side)"), so the aformat filter
// remaps any other layout onto the nearest of these — side channels onto back
// ones for 5.1(side), a downmix for layouts with no same-sized match. A source
// already in one of these layouts, or with no audio at all, passes untouched.
const opusLayouts = "mono|stereo|3.0|quad|5.0|5.1|6.1|7.1"

func opusAudio(c compressionConfig) []string {
	return []string{
		"-af", "aformat=channel_layouts=" + opusLayouts,
		"-c:a", "libopus", "-b:a", c.audioBitrate,
	}
}

// streamProgress reads ffmpeg's -progress stream on stdout and forwards percent
// updates for file idx through send. It coalesces to at most one message per
// whole percent: ffmpeg emits progress blocks many times a second, the UI only
// shows an integer percent over a 40-cell bar, and every forwarded message
// rebuilds the whole View across all concurrent files.
//
// Whatever happens, stdout is read to EOF: a pipe that stops being read fills
// up and blocks ffmpeg, so the encode would hang at its last reported percent.
// That is why lines come from bufio.Reader.ReadLine (an over-long line arrives
// as harmless fragments) rather than bufio.Scanner, which gives up — and stops
// reading — at its token limit; and why the no-duration case (no percent is
// computable; the spinner conveys activity instead) still drains the pipe.
func streamProgress(stdout io.Reader, idx int, duration float64, send func(tea.Msg)) {
	defer func() { _, _ = io.Copy(io.Discard, stdout) }()
	if duration <= 0 {
		return
	}
	br := bufio.NewReaderSize(stdout, 64<<10)
	lastPct := -1
	for {
		line, _, err := br.ReadLine()
		if err != nil {
			return
		}
		matches := timeRegex.FindSubmatch(line)
		if len(matches) <= 1 {
			continue
		}
		timeUs, err := strconv.ParseInt(string(matches[1]), 10, 64)
		if err != nil {
			continue
		}
		prog := float64(timeUs) / 1_000_000 / duration
		if prog > 1 {
			prog = 1
		}
		pct := int(prog * 100)
		if pct == lastPct {
			continue
		}
		lastPct = pct
		send(progressMsg{idx: idx, progress: prog})
	}
}

// stderrHeadBytes and stderrTailBytes bound how much of ffmpeg's stderr is
// retained for the error report. The pipe itself is always drained to EOF (a
// full pipe would block ffmpeg); only what is kept is capped. Both ends are
// kept: under -loglevel error ffmpeg prints the cause first ("Invalid channel
// layout 5.1(side)…") and a generic consequence last ("Nothing was written into
// output file…", "Error opening output files: …"), but a late fatal error
// (disk full) can follow earlier non-fatal ones, so the last line still counts.
const (
	stderrHeadBytes = 4 << 10
	stderrTailBytes = 64 << 10
)

// tailWriter retains the last keep bytes written through it.
type tailWriter struct {
	keep int
	buf  []byte
}

func (w *tailWriter) Write(p []byte) (int, error) {
	if len(p) >= w.keep {
		w.buf = append(w.buf[:0], p[len(p)-w.keep:]...)
		return len(p), nil
	}
	if drop := len(w.buf) + len(p) - w.keep; drop > 0 {
		w.buf = append(w.buf[:0], w.buf[drop:]...)
	}
	w.buf = append(w.buf, p...)
	return len(p), nil
}

// stderrLog retains the first stderrHeadBytes and the last stderrTailBytes of
// ffmpeg's stderr, so both its first and its last error line survive.
type stderrLog struct {
	head []byte
	tail tailWriter
}

func (l *stderrLog) Write(p []byte) (int, error) {
	if room := stderrHeadBytes - len(l.head); room > 0 {
		l.head = append(l.head, p[:min(room, len(p))]...)
	}
	return l.tail.Write(p)
}

// drainStderr reads ffmpeg's stderr to EOF — keeping the pipe from filling and
// blocking ffmpeg — and returns the error detail for a failed encode (see
// errorDetail). It deliberately avoids bufio.Scanner: one line longer than the
// scanner's limit would make it stop reading, and the stalled pipe would then
// hang the encode.
func drainStderr(stderr io.Reader) string {
	l := &stderrLog{tail: tailWriter{keep: stderrTailBytes}}
	_, _ = io.Copy(l, stderr)
	return errorDetail(string(l.head), string(l.tail.buf))
}

// logAddrRegex matches the context address ffmpeg prints in a log prefix
// ("[libopus @ 0xbd6ca0700]"): noise to a reader, and it eats row width.
var logAddrRegex = regexp.MustCompile(` @ 0x[0-9a-fA-F]+`)

// errorDetail picks the lines of ffmpeg's stderr that explain a failure: the
// first error line of head, which names the cause, followed by the last of tail
// when it differs. The cause leads, so it is what a width-truncated error row
// keeps. "" if stderr was empty.
func errorDetail(head, tail string) string {
	first := logAddrRegex.ReplaceAllString(firstLine(head), "")
	last := logAddrRegex.ReplaceAllString(lastLine(tail), "")
	switch {
	case first == "":
		return last
	case last == "":
		return first
	case strings.HasPrefix(last, first):
		// One line, or a first line longer than the head that tail kept whole.
		return last
	}
	return first + " … " + last
}

// firstLine returns the first non-blank line of s, trimmed ("" if none).
func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(line)
}

// dropNote says which of the source's streams the container of dest cannot
// hold, or "" when every one is carried.
func dropNote(meta videoMetadata, dest string) string {
	container := containerOf(dest)
	dropped := planStreams(meta.streams, profileFor(container)).dropped
	if len(dropped) == 0 {
		return ""
	}
	return container + " cannot hold " + strings.Join(dropped, ", ")
}

// processFile spawns a worker goroutine that probes the input, runs ffmpeg, and
// streams progress/done/error/cancel messages back to the Bubble Tea program.
// The worker holds no reference to the model — only the snapshotted path,
// resolved output path, videoService, and the caller-owned cancel context. jobs
// is how many encodes run side by side from this point in the batch; it sizes
// the software encoder's thread budget.
//
// processFile is a read-only value-receiver method: the caller is responsible
// for creating the cancel context and registering it in m.cancels before
// invocation. This keeps state mutation out of a Cmd-returning method.
func (m model) processFile(idx int, ctx context.Context, cancel context.CancelFunc, jobs int) tea.Cmd {
	if idx < 0 || idx >= len(m.files) {
		cancel()
		return func() tea.Msg {
			return errorMsg{idx: idx, err: fmt.Errorf("invalid file index: %d", idx)}
		}
	}

	path := m.files[idx].path
	finalDest := m.files[idx].outPath
	if finalDest == "" {
		// Fallback: resolve directly if the slot filler didn't pre-assign one.
		finalDest = m.resolveOutputPath(idx)
	}

	// Every encode writes a scratch file and is put at its destination only after
	// a clean encode. In place, ffmpeg cannot read and write one file. An out_
	// file that ffmpeg -y wrote directly would truncate a file that appeared at
	// that name, or a link to the source put there, after the batch looked.
	inPlace := m.config.inPlace
	agreed := m.files[idx].overwriteAgreed
	output := tempOutputPath(finalDest, path)
	vs := m.videoService

	vs.workers.Add(1)
	go func() {
		defer vs.workers.Done()
		defer cancel()

		// reportFailure routes an early (pre-Wait) failure. If the context is
		// already cancelled, the user aborted during the probe/start window, so
		// emit a clean cancelMsg (matching the post-Wait path) instead of marking
		// the file as a hard error with a confusing "context canceled" message.
		// The scratch file is removed on any failure, since createScratch makes
		// it before ffmpeg starts.
		reportFailure := func(err error) {
			_ = os.Remove(output)
			if ctx.Err() != nil {
				vs.send(cancelMsg{idx: idx})
				return
			}
			vs.send(errorMsg{idx: idx, err: err})
		}

		// In place, the source as it is before the probe and ffmpeg read it:
		// finishInPlace replaces or removes it only while it is still this file.
		var read sourceLook
		if inPlace {
			var err error
			if read, err = lookSource(path); err != nil {
				reportFailure(fmt.Errorf("failed to look up source: %w", err))
				return
			}
		}

		meta, err := vs.probeMetadata(ctx, path)
		if err != nil {
			reportFailure(fmt.Errorf("failed to probe video: %w", err))
			return
		}
		vs.send(videoInfoMsg{idx: idx, info: vs.formatVideoInfo(path, meta)})

		// A stream the output container cannot hold would be lost. Replacing the
		// original would lose it for good, so the original is kept; an out_ copy
		// goes ahead without it and its row says so. The start goes first because
		// the batch counts a file as running from its processingStartMsg.
		var leftOut string
		if dropped := dropNote(meta, finalDest); dropped != "" {
			if inPlace {
				vs.send(processingStartMsg{idx: idx})
				vs.send(doneMsg{idx: idx, note: "kept original: " + dropped})
				return
			}
			leftOut = "left out: " + dropped
		}

		// An out_ file gets the mode ffmpeg would have given it.
		var perm os.FileMode = 0o666
		if inPlace {
			perm = 0o600
		}
		if err := createScratch(output, perm); err != nil {
			reportFailure(fmt.Errorf("failed to create scratch file: %w", err))
			return
		}
		cmd := vs.buildFFmpegCommand(ctx, path, output, meta, jobs)

		stdout, err := cmd.StdoutPipe()
		if err != nil {
			reportFailure(fmt.Errorf("failed to create stdout pipe: %w", err))
			return
		}
		stderr, err := cmd.StderrPipe()
		if err != nil {
			reportFailure(fmt.Errorf("failed to create stderr pipe: %w", err))
			return
		}

		if err := cmd.Start(); err != nil {
			reportFailure(fmt.Errorf("failed to start ffmpeg: %w", err))
			return
		}

		vs.send(processingStartMsg{idx: idx})

		progressDone := make(chan struct{})
		go func() {
			defer close(progressDone)
			streamProgress(stdout, idx, meta.duration, vs.send)
		}()

		var stderrDetail string
		stderrDone := make(chan struct{})
		go func() {
			defer close(stderrDone)
			stderrDetail = drainStderr(stderr)
		}()

		// Both pipes must reach EOF before Wait: Wait closes the parent's read
		// ends the moment the process exits, so calling it while a reader is still
		// mid-read can drop the tail of stderr — the very line that explains a
		// failure (os/exec documents this ordering). EOF arrives when ffmpeg exits
		// or is killed on cancel, so waiting for the readers first cannot deadlock.
		<-progressDone
		<-stderrDone
		waitErr := cmd.Wait()

		if waitErr != nil {
			// Context cancellation = user cancel. Best-effort cleanup of the
			// partial output; a cleanup failure must not be reported as a
			// processing error, since the user explicitly asked to cancel.
			// In-place runs remove the scratch temp here, never the source.
			if ctx.Err() != nil {
				_ = os.Remove(output)
				vs.send(cancelMsg{idx: idx})
				return
			}

			errMsg := fmt.Sprintf("ffmpeg failed: %v", waitErr)
			if stderrDetail != "" {
				errMsg = fmt.Sprintf("%s: %s", errMsg, stderrDetail)
			}
			// A mid-encode failure (encoder error, disk full, …) leaves ffmpeg's
			// partially-written output behind; discard it so a corrupt file isn't
			// left next to the source (the cancel branch above does the same).
			// Never the source: output is always the scratch file.
			_ = os.Remove(output)
			vs.send(errorMsg{idx: idx, err: errors.New(errMsg)})
			return
		}

		// In-place: atomically swap the freshly encoded temp over the destination
		// (dropping a source a format change left under its old name) — or keep
		// the source when recompressing it didn't make it smaller.
		if inPlace {
			note, err := finishInPlace(output, finalDest, path, read, agreed)
			if err != nil {
				vs.send(errorMsg{idx: idx, err: err})
				return
			}
			if note != "" {
				// No Out: line — the output is the untouched source, already shown as In:.
				vs.send(doneMsg{idx: idx, note: note})
				return
			}
		} else if err := placeOutput(output, finalDest, agreed); err != nil {
			_ = os.Remove(output)
			if errors.Is(err, fs.ErrExist) {
				err = fmt.Errorf("%s appeared during the encode, and was left alone", filepath.Base(finalDest))
			} else {
				err = fmt.Errorf("failed to write %s: %w", filepath.Base(finalDest), err)
			}
			vs.send(errorMsg{idx: idx, err: err})
			return
		}

		vs.send(outputInfoMsg{idx: idx, info: vs.getVideoInfo(ctx, finalDest)})
		vs.send(doneMsg{idx: idx, note: leftOut})
	}()

	return nil
}
