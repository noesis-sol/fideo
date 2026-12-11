# Fideo - Video Compressor TUI

## Project Description

Fideo is a terminal user interface (TUI) application for compressing video files using ffmpeg. It provides an interactive interface for selecting videos — from the current directory, explicit paths, or shell globs — and compressing them with sensible defaults (H.264, 1080p, CRF 28), plus optional format, size, and hardware-encoder overrides.

## Language

**Go 1.27.0** (toolchain go1.27.1, from go.mod)

## Libraries Used

### Charm Ecosystem
- **github.com/charmbracelet/bubbletea** v1.3.10 - Elm-inspired TUI framework (main architecture)
- **github.com/charmbracelet/bubbles** v1.0.0 - Reusable TUI components (progress bar)
- **github.com/charmbracelet/lipgloss** v1.1.0 - Style definitions and terminal styling
- **github.com/charmbracelet/harmonica** v0.2.0 - Spring-based animations
- **github.com/charmbracelet/colorprofile** v0.4.3 - Color profile detection
- **github.com/charmbracelet/x/ansi** v0.11.8 - ANSI escape code utilities
- **github.com/charmbracelet/x/cellbuf** v0.0.15 - Terminal cell buffer
- **github.com/charmbracelet/x/term** v0.2.2 - Terminal utilities

### Other Dependencies
- **github.com/lucasb-eyer/go-colorful** v1.4.1 - Color manipulation and interpolation
- **golang.org/x/sys** v0.47.0 - The no-replace rename (`renameExclusive`):
  `renamex_np` with `RENAME_EXCL` on macOS, `renameat2` with `RENAME_NOREPLACE`
  on Linux, `MoveFileEx` on Windows
- Test only: **github.com/creack/pty** v1.1.24 (the TUI end-to-end tests) and
  **github.com/google/go-cmp** v0.7.0

## Key Features

- Interactive file selection with checkbox interface
- Real-time progress tracking with color-coded percentage display
- Gradient color progress indicator (cyan → green → orange → yellow)
- Video metadata display (resolution, codec, bitrate)
- Cancel rendering mid-process (press 'c' or ctrl+c)
- Scrolling viewport for long directories (PgUp/PgDn, Home/End, also while a
  batch runs): rows are clipped to the terminal height with "N more" markers,
  and names/detail lines are truncated to its width, so the frame never overflows
- Auto-compression with optimized ffmpeg settings
- Batch compression of multiple files with bounded concurrency
- One row per file: whether two command-line paths name one video is asked of
  the filesystem (`os.SameFile` in `createModelFromPaths`), so a video reached
  through a symlinked directory, by an absolute and a relative path, or (where
  the filesystem folds case) in another case is listed once. A path with a `..` element has its directory
  resolved first (`physicalDir`, `physicalPattern`), because cleaning `link/..`
  as text names a different directory than the system does. The last name is
  never resolved, so a source that is a symlink is still replaced as itself
- Every video, audio and subtitle stream is carried, not only the first video
  and audio, and an mkv output also keeps the source's attachments (the fonts
  of ASS subtitles). See Streams under ffmpeg Settings Used
- Output format conversion (mp4/mov/mkv/webm) and size presets (`--size`)
- Optional hardware-accelerated encoding (`--hw`: VideoToolbox/NVENC/QSV/AMF)
- In-place replacement (`--overwrite`): replace each source with its compressed
  result instead of writing an `out_`-prefixed copy
- A lone video named on the command line starts at once; one found by scanning
  a directory or matching a pattern is pre-selected but waits for enter
- Overwrite prompt (overwrite / skip / cancel) with collision-safe output naming.
  Enter answers it only once it has been up for `promptSettle` (400ms): enter
  also starts a batch and answers the previous prompt, so a double-tapped enter
  would otherwise overwrite a file whose prompt was never read. The answer is
  applied on the key press itself, which closes the prompt in the same step.
  An Overwrite answer covers only the file the prompt showed
  (`model.promptedFile`, looked up when the prompt went up). The answer starts
  the file only while that entry is unchanged (same file, size and modification
  time). If another file has taken the name since, the file was written over, or
  it is gone, `fillSlots` decides again: it asks about what is there now,
  refuses an `out_` name that has become a link to the source, or starts the
  encode when the name is free
- `--version` prints the version Go stamps from git at build time (the tag at a
  tagged commit, a pseudo-version past it, `+dirty` with uncommitted changes;
  `versionString` in version.go), so a release needs no `-ldflags` step
- Unknown `-`/`--` options are rejected with a hint; `--` ends option parsing so
  files whose names start with a dash can be named

## IMPORTANT: Build & Deploy Instructions for AI Agents

When making changes to this project, follow these steps:

### 1. Find the Binary Location

**ALWAYS** run this command first to find where the binary is installed:

```bash
which fideo
```

This will return the full path (e.g., `/Users/<username>/.local/bin/fideo`)

### 2. After Completing Any Task

**ALWAYS** compile and replace the binary at the location found in step 1. The
entry point lives under `./cmd/fideo`, so build that package (not `.`):

```bash
go build -o fideo ./cmd/fideo && mv fideo <FULL_PATH_FROM_WHICH_COMMAND>
```

For example:
```bash
go build -o fideo ./cmd/fideo && mv fideo /Users/michailmichailidis/.local/bin/fideo
```

### 3. Never Skip This Step

The user expects the binary to be updated after every code change. Do not ask permission - just do it as part of completing the task.

## Project Structure

The repo follows the `/cmd` + `/internal` split from the community
[golang-standards/project-layout](https://github.com/golang-standards/project-layout):
a thin executable under `cmd/`, all application code in a single private package
under `internal/` (so it can't be imported by other modules and tests keep
white-box access to unexported helpers).

```
fideo/
├── cmd/
│   └── fideo/
│       └── main.go      # Thin entry point: calls fideo.Run()
├── internal/
│   └── fideo/           # package fideo — all application code
│       ├── app.go       # Run() entry: CLI parsing, dep check, program bootstrap
│       ├── config.go    # compressionConfig, defaults, autoMaxConcurrent, validators
│       ├── discover.go  # videoFile + fileStatus enum, findVideos, collectVideosFromPattern
│       ├── probe.go     # videoMetadata + ffprobe (single-call) + formatVideoInfo
│       ├── encode.go    # videoService, buildFFmpegCommand, processFile worker, streamProgress/drainStderr
│       ├── dests.go     # lookup, dest, mayBeOne: which output and --overwrite destinations may be one file
│       ├── rename_*.go  # renameExclusive per OS (darwin, linux, windows, other): the no-replace rename
│       ├── atime_*.go   # accessTime per OS, for copyFileAttrs
│       ├── version.go   # versionString: the version Go stamps from git
│       ├── *_test.go    # unit tests beside the code (see Testing)
│       ├── model.go     # Bubble Tea model, msg types, Init, Update dispatch
│       ├── handlers.go  # handleX methods, fillSlots state machine, batchSettled predicate
│       ├── view.go      # View() + renderX helpers, lipgloss styles, gradient + precomputed percent tables
│       └── errorui.go   # Missing-ffmpeg installation help dialog
├── go.mod               # Go module dependencies
├── go.sum               # Dependency checksums
└── CLAUDE.md            # This file
```

Note: file references elsewhere in this doc (e.g. "encode.go", "config.go") now
live under `internal/fideo/`.

## Testing

Tests live beside the code in `internal/fideo` (white-box, `package fideo`).

- **Unit tests** — `go test ./...`. Pure and hermetic: they never exec ffmpeg.
  OS-specific logic is *injectable* rather than reading `runtime.GOOS` / the real
  filesystem inline, so every platform branch is covered on a single host:
  - `decodeArgs(meta, goos)` and `hwEncoderCandidates(goos)` take the target OS as
    a parameter (production callers pass `runtime.GOOS`); tests pass
    darwin/linux/windows.
  - `deviceProbe{goos, root}` points the Linux GPU-node probe at a synthetic
    `/dev` + `/sys` tree under a temp dir, so NVENC/QSV/AMF detection is tested
    without a real GPU or a Linux host.
  - `hwResolver{goos, encoders, probe, lavfiUsable, devices}` carries the
    `ffmpeg -encoders` listing, the probe-encode and the lavfi check that
    `--hw` resolution consults (`hostHWResolver()` in production), so the
    encoder choice is tested with stand-ins instead of a real ffmpeg.

  When adding OS- or filesystem-dependent behavior, thread the dependency in the
  same way instead of calling `runtime.GOOS` / `os` directly — keep it
  unit-testable on one machine.

  Likewise `streamProgress` takes its `send` func as a parameter, `parseProbeOutput`
  is split from the ffprobe exec, and `parseArgs` returns errors instead of
  exiting — so progress coalescing, probe parsing, and CLI parsing are all tested
  without a running program or a real ffmpeg.
  The `processFile` worker sends through `videoService.send` (defaulting to the
  package `program`'s Send), so a test swaps in a collector and runs the worker
  without a Bubble Tea program.
  `startFile` launches workers through `model.launch` (nil means `processFile`),
  so the batch handlers are driven with a fake launcher that starts nothing.
  The overwrite prompt's settle delay reads `model.clock` (nil means `time.Now`),
  so a test moves a `handClock` by hand instead of sleeping.
  The missing-ffmpeg dialog copies through a `clipboard` value (OS, PATH lookup,
  command constructor; `systemClipboard()` in production), so the tool chosen per
  OS is tested and a stand-in process takes the text instead of the real clipboard.
  `isOwnOutput(name, exts, isEntry)` takes its directory lookup as `isEntry`
  (`isFileEntry`, an `os.Lstat`, in production), so whether a scan skips an
  `out_` file is tested both for a filesystem that folds case, ß/SS and the two
  Unicode forms of é into one name and for one that keeps them apart.
  The destination checks (naming `out_` files, refusing two `--overwrite`
  sources with one destination) ask the filesystem through `model.look`, a
  `lookup` whose zero value calls `os.Stat` and `os.Lstat`. A test puts counting
  stand-ins there, so `dests_cost_test.go` pins that a batch costs a few lookups
  per file, not one per pair of files.

- **Integration tests** — `go test -tags=integration ./...`. Behind the
  `integration` build tag: they generate a tiny clip, run a real ffmpeg encode end
  to end, then ffprobe the result. Skipped automatically when ffmpeg/ffprobe are
  not on PATH, so the default `go test` stays hermetic.
  `hw_encode_integration_test.go` runs `--hw` on the host's own hardware encoder
  (skipped without one); on a GPU host, run it with
  `FIDEO_HW_ENCODER=h264_nvenc` (or `h264_qsv`, `h264_amf`) so it fails rather
  than skips when that encoder isn't the one chosen.
  `tui_e2e_test.go` builds `./cmd/fideo` and drives the TUI in a fixed-size
  pseudo-terminal (`github.com/creack/pty`): it waits on drawn text with a
  deadline, types keys, and checks the `out_` files and the exit code. It also
  sends a double enter at the overwrite prompt and checks that the next file's
  existing output is left alone.
  `tui_cancel_e2e_test.go` stops an encode mid-way with `c` or a signal and
  checks the cleanup: no partial output, no ffmpeg child, terminal restored.

- **Exhaustive batch check** — `scripts/verify-batch.sh`, behind the `formal`
  build tag and run by `scripts/check-full.sh`. Run it after any change to the
  batch handlers. The `verify-batch-state-machine` skill has the details.

- **Exhaustive `--overwrite` check** — `scripts/verify-inplace.sh`, behind the
  `formal` build tag and run by `scripts/check-full.sh`. Run it after any change
  to the in-place replacement in encode.go. The `verify-in-place-replace` skill
  has the details.

- **Exhaustive output-name check** — `scripts/verify-destinations.sh`, behind the
  `formal` build tag and run by `scripts/check-full.sh`. Run it after any change
  to how output paths are chosen, compared or put in place, or to how
  command-line paths become rows. Its result depends on the host filesystem. The
  `verify-output-destinations` skill has the details.

- **Local Linux reproduction** — `docker build -f Dockerfile.test -t fideo-test .`
  then `docker run --rm fideo-test`. Runs vet + unit + integration on Linux with
  a real ffmpeg, exercising the `GOOS=linux` paths. (Hardware encoders still need a
  real GPU; macOS/VideoToolbox can't run in a Linux container.)

- **CI** — `.github/workflows/ci.yml` runs the suite (including integration) on a
  matrix of `ubuntu-latest` and `macos-latest`, installing ffmpeg on each, so the
  darwin and linux paths run on their actual platforms.

## ffmpeg Settings Used

Defaults below; most are overridable via CLI flags (run with `--help`). The values
live in `defaultConfig` (config.go) and are assembled into ffmpeg arguments in
encode.go (`ffmpegArgs` / `profileFor`).

- Container: `mp4` (`--format mp4|mov|mkv|webm`)
- Video: H.264 / libx264, `-preset medium`, `-crf 28`
  - `--hw` substitutes a hardware H.264 encoder (VideoToolbox / NVENC / QSV / AMF)
    when one initializes successfully, falling back to software otherwise
  - `webm` output uses libvpx-vp9 (`-crf 28 -b:v 0`) since the container can't carry H.264
- Resolution: the *short* side is capped at 1080 and never upscaled
  (`scaleFilter`): a landscape or square source caps its height, a portrait one
  its width, so a 1080x1920 phone clip stays 1080x1920 rather than shrinking to
  608x1080. `--size sm|md|lg` selects 540 / 1080 / 2160. Both dimensions are
  forced even — `-2` rounds the derived side, and the `2*trunc(.../2)` wrapper
  rounds the capped side — so an odd-sized 4:2:0 source (where no downscale
  happens) can't reach libx264/yuv420p and abort with "height not divisible by 2".
  The capped side is floored at 2 (`max(2,...)`): a 1-pixel side would round to
  0, which the scale filter reads as "keep the input size", so a 64x1 source
  comes out 128x2 instead of failing.
- Pixel format: forced to `yuv420p` (8-bit 4:2:0) for every container, so 10-bit
  HDR phone clips, 4:2:2 ProRes, and 4:4:4 screen recordings don't yield High 10 /
  High 4:2:2 profiles that many players and hardware decoders refuse. No
  tone-mapping is done, so HDR sources come out SDR-flat.
- Audio: every audio track at AAC 96k (Opus 96k for webm). For webm an `aformat`
  filter (`opusLayouts`) maps each track's channel layout onto one libopus
  accepts, so a 5.1(side) AC3/DTS track from an MKV becomes 5.1 instead of
  failing to open the encoder ("Invalid channel layout 5.1(side)")
- Streams: the probe lists every stream in one ffprobe call (`-of json`), and
  `videoMetadata.streams` keeps the real video, audio, subtitle and attachment
  streams (no data tracks or cover art). A source with at most one video and
  one audio stream, no subtitle, and no attachment the output can hold gets no
  `-map`, the same arguments as before streams were counted. Any other source
  has each carried stream mapped by index (`planStreams`), and every video and
  audio stream is encoded the way a lone one is. Attachments (the fonts of ASS
  subtitles) are copied into mkv, the only container with
  `containerProfile.attachments`, and left out of the others without a note.
  Subtitles: `containerProfile.subtitles` maps each source codec the container
  can hold to the codec that carries it, built by `textAs` for the text formats
  ffmpeg can decode (`textSubtitleCodecs`, `eia_608` closed captions among
  them). mp4 and m4v take every text subtitle as `mov_text`. mov does the same
  but copies `eia_608` as a closed caption track. webm takes text as `webvtt`.
  mkv (`matroskaSubtitles`) copies subrip, ass, ssa, webvtt and the bitmap
  formats (PGS, DVD, DVB), converts other text (`mov_text`, `eia_608`) to srt,
  and converts an `xsub` bitmap to `dvd_subtitle`. avi takes only `xsub`, as it
  is. Unknown containers take none. A bitmap subtitle cannot become text, and
  ffmpeg cannot decode `ttml`, `dvb_teletext`, `hdmv_text_subtitle`,
  `arib_caption` or `ivtv_vbi`, so no container takes those. What the
  container cannot hold is handled in
  `processFile` (`dropNote`): under `--overwrite` the source is not encoded at
  all and its row is done with the note `kept original: mp4 cannot hold subtitle
  track 1 (hdmv_pgs_subtitle)`; an `out_` copy is made without that stream and
  its note reads `left out: …`
- Concurrency: software encodes are thread-capped per job so parallel jobs don't
  thrash. The budget is `NumCPU / jobs`, where `jobs` is what will actually run
  side by side — in-flight plus still-queued files, capped at `maxConcurrent`
  (`batchJobs` in handlers.go) — so a single file gets every core. Hardware runs
  cap at 2 concurrent jobs
- Output: written next to the source with an `out_` prefix, with collision-safe
  naming within a batch. With `--overwrite`, the source file is replaced in place
  instead. Every encode, an `out_` one too, has ffmpeg write a hidden
  `.…fideo-tmp` scratch file next to the destination, and only a clean encode
  is put at the destination: ffmpeg cannot read and write one file, and an
  `out_` file that ffmpeg wrote directly would truncate a file that appeared at
  that name after the batch looked. `createScratch` makes the scratch file before
  ffmpeg starts. In place it is owner-only (`0600`), so a private clip's
  re-encode is not readable by others mid-encode. For an `out_` file it is
  `0666` minus the umask, the mode ffmpeg would have given it.
  `placeOutput` puts the scratch file at the destination. It replaces what is
  there only while that is the file the user chose Overwrite for at the prompt,
  unchanged: `videoFile.overwriteAgreed` is the `os.FileInfo` the prompt showed
  (set by `startFile` for each launch, nil for a launch with no Overwrite
  answer), and `unchanged` compares file, size and modification time.
  Otherwise the name must still be free (`renameNoReplace`). It tries
  `os.Link` and then removes the scratch name. Where hard links are refused
  (FAT, exFAT, some network shares) it tries the platform's no-replace rename
  (`renameExclusive`, in the `rename_*.go` files). Where that is refused too
  (exFAT on macOS, a Linux kernel or filesystem without `RENAME_NOREPLACE`, any
  other OS) it looks with `os.Lstat` and then renames, which leaves a short
  window. A file another program put at the destination during the encode is
  left alone, and the row errors with `out_clip.mp4 appeared during the encode,
  and was left alone`; in place the source is kept too, with `kept clip.mov:
  clip.mp4 appeared during the encode, and was left alone`. In place
  (`finishInPlace`), a plain `--overwrite` or a destination that is another
  name of the source gets an atomic rename over it, and the original is
  removed if `--format` changed its extension. The worker looks the source up
  before anything reads it (`lookSource`: the entry, and the file a symlink
  names), and `finishInPlace` replaces or removes it only while both are
  unchanged (`sourceLook.still`). A source that another program wrote over or
  replaced during the encode is left as it is, nothing is placed, and the row
  errors with `kept clip.mov: it changed during the encode, and was left
  alone`. A source that cannot be looked up at the start errors with `failed
  to look up source: …`. Before the rename the scratch
  file takes the source's permission bits and access/modification times
  (`copyFileAttrs`), so a private `0600` clip isn't republished
  world-readable. When the destination is
  the source itself and the re-encode is no smaller than it, the scratch file is
  discarded and the original kept, with a note on its row (`finishInPlace`); a
  `--format` conversion is applied whatever its size. The original is also kept,
  unencoded, when the output container cannot hold one of its streams (see
  Streams above). A bare `--overwrite` keeps
  each file's own container; pair it with `--format` to also convert (a source
  whose extension already names the format in another case, e.g. `CLIP.MP4` under
  `--format mp4`, keeps its spelling, so it is replaced rather than duplicated on a
  case-sensitive filesystem). Whether a destination *is* the source is asked of the
  filesystem (`sameFile` / `os.SameFile`), never decided by comparing spellings.
  A lookup that fails is never taken as an answer: after the swap the source is
  removed only when it is known to be a separate file (`distinctFiles`), and a
  destination that cannot be looked up, or is a dangling symlink, gets the
  prompt like any existing file (`mayExist`). Outside `--overwrite`, a file whose
  `out_` destination is the source itself (a hard link, or a symlink either way)
  is refused in `fillSlots` with a per-file error and never prompted
  (`refuseOutputIsSource`): ffmpeg would truncate the file it reads, and no answer
  makes that safe. When every file of a batch is refused, `startProcessing` marks
  it done, so the footer reads "Done — some files had errors". The collision
  prompt is skipped when the destination *is* the source (the consented case), but
  an in-place `--format` conversion onto a *different*, pre-existing file still
  prompts before clobbering it. Two selected sources that would map to the same
  in-place destination (e.g. `clip.mov` and `clip.mp4` under `--format mp4`) are
  refused with a per-file error — there is no safe disambiguation in this mode —
  while the rest of the batch proceeds (`markInPlaceCollisions`). Whether two
  destinations are one file is the filesystem's to say, never the spelling's
  (`lookup.mayBeOne` in dests.go): case, the two Unicode forms of a letter, ß
  and SS, and a directory reached through a symlink or by an absolute and a
  relative path all spell one file differently. When both destinations are on
  disk and can be looked up, `os.SameFile` answers. Otherwise this
  destination's name is taken apart the way the other one was built from its
  source (`shape.source`), and `os.Lstat` says whether the name left is that
  source. The tail is matched rune by rune, so a Kelvin sign (three bytes)
  matches `k`. So `clip.MOV` / `clip.mov` collide only
  where the filesystem makes them one file, and a case-sensitive filesystem lets
  both through. `resolveOutputPath` asks the same question, so an `out_` name is
  taken when it may be one file with another file's output. Each destination is
  looked up once (`lookup.dest`; `fillSlots` keeps an `out_` claim's lookup on
  `videoFile.claim`), and `mayBeOne` asks once per name shape rather than once
  per other file, so a batch costs a few lookups per file, not one per pair.
  A kept lookup (`dest.kept`) is never read as "a different file": an agreed
  Overwrite renames the new output over the claimed name, so `mayBeOne` asks
  through the source instead.

## Rendering & Performance Notes

Bubble Tea calls `model.View()` after *every* message; the terminal write is
separately throttled to ~60fps and skipped when the frame is unchanged. Two rules
follow from that and are easy to regress:

- **Keep `View()` cheap.** It is split into `renderX` helpers, and the per-frame
  percentage readout indexes the precomputed `percentStyles` / `percentLabels`
  tables (one entry per whole percent) instead of blending a gradient color and
  allocating a `lipgloss.Style` on every frame. Don't move color math or style
  allocation back into the render path.
- **Coalesce progress at the source.** `streamProgress` (encode.go) forwards at
  most one `progressMsg` per whole percent. ffmpeg prints progress blocks many
  times a second, and every forwarded message rebuilds the entire View across all
  concurrent files — so gate on the displayed granularity, not raw ffmpeg output.
- **Keep `rowLines` in step with `renderFileRow`.** The viewport (view.go) decides
  which rows fit the terminal from `rowLines`, without rendering them, and relies
  on every name/detail line being truncated (`fit`) rather than wrapped. A detail
  line added to one and not the other, or an untruncated line, clips the frame.
  `TestRowLinesMatchesRender` pins this.

Per-file lifecycle state is the typed `fileStatus` enum (`statusPending` /
`statusProcessing` / `statusDone` / `statusError`), not strings; `statusPending`
is the zero value, so a freshly discovered file is unprocessed by default.

## Go Design Patterns

- **Prefer composition over inheritance—embed structs rather than building deep hierarchies**
```go
  // Good: composition via embedding
  type VideoCompressor struct {
      *FFmpegEncoder
      logger Logger
  }

  // Avoid: simulating inheritance through deep struct chains
```

- **Use interfaces at consumption sites, not declaration sites; accept interfaces, return concrete types**
```go
  // Good: interface defined where it's used
  type Encoder interface {
      Encode(input []byte) ([]byte, error)
  }

  func Compress(e Encoder, data []byte) ([]byte, error) {
      return e.Encode(data)
  }

  // The concrete type doesn't declare "implements Encoder"—it just does
```

- **Apply the functional options pattern for configurable constructors**
```go
  type Option func(*Compressor)

  func WithBitrate(b int) Option {
      return func(c *Compressor) { c.bitrate = b }
  }

  func WithCodec(codec string) Option {
      return func(c *Compressor) { c.codec = codec }
  }

  func NewCompressor(opts ...Option) *Compressor {
      c := &Compressor{bitrate: 1000, codec: "h264"} // defaults
      for _, opt := range opts {
          opt(c)
      }
      return c
  }

  // Usage: NewCompressor(WithBitrate(2000), WithCodec("hevc"))
```

- **Keep functions short and single-purpose; if a function exceeds 30 lines, it likely needs decomposition**
```go
  // Instead of one 100-line function:
  func ProcessVideo(path string) error {
      meta, err := extractMetadata(path)
      if err != nil {
          return err
      }
      normalized, err := normalizeAudio(path, meta)
      if err != nil {
          return err
      }
      return compress(normalized, meta)
  }
```

- **Use table-driven tests**
```go
  func TestBitrateCalculation(t *testing.T) {
      tests := []struct {
          name     string
          width    int
          height   int
          expected int
      }{
          {"SD", 640, 480, 1000},
          {"HD", 1920, 1080, 4000},
          {"4K", 3840, 2160, 12000},
      }

      for _, tt := range tests {
          t.Run(tt.name, func(t *testing.T) {
              got := CalculateBitrate(tt.width, tt.height)
              if got != tt.expected {
                  t.Errorf("got %d, want %d", got, tt.expected)
              }
          })
      }
  }
```

- **Avoid package-level state and `init()` functions; pass dependencies explicitly**
```go
  // Avoid
  var globalEncoder *Encoder

  func init() {
      globalEncoder = NewEncoder()
  }

  // Good: explicit dependency injection
  func NewService(encoder *Encoder, logger Logger) *Service {
      return &Service{encoder: encoder, logger: logger}
  }
```

- **When error handling becomes repetitive, extract a helper or use a scanner-style pattern**
```go
  type Pipeline struct {
      err error
  }

  func (p *Pipeline) Run(step func() error) {
      if p.err != nil {
          return // skip if already failed
      }
      p.err = step()
  }

  // Usage
  p := &Pipeline{}
  p.Run(func() error { return validateInput(path) })
  p.Run(func() error { return extractAudio(path) })
  p.Run(func() error { return compress(path) })
  if p.err != nil {
      return p.err
  }
```

- **Prefer channels for coordination and mutexes for state protection—don't mix metaphors**
```go
  // Channels for signaling/coordination
  done := make(chan struct{})
  go func() {
      processVideo()
      close(done)
  }()
  <-done

  // Mutex for protecting shared state
  type Stats struct {
      mu    sync.Mutex
      count int
  }

  func (s *Stats) Increment() {
      s.mu.Lock()
      s.count++
      s.mu.Unlock()
  }
```

- **Name interfaces by what they do with an -er suffix, not what they are**
```go
  // Good
  type Compressor interface {
      Compress(data []byte) ([]byte, error)
  }

  type ProgressReporter interface {
      Report(percent float64)
  }

  // Avoid
  type VideoInterface interface { ... }
  type CompressionManager interface { ... }
```

- **Keep the happy path unindented; handle errors and edge cases first with early returns**
```go
  // Good: happy path at left margin
  func Compress(path string) (*Result, error) {
      if path == "" {
          return nil, errors.New("empty path")
      }
      if !fileExists(path) {
          return nil, errors.New("file not found")
      }

      data, err := os.ReadFile(path)
      if err != nil {
          return nil, fmt.Errorf("reading file: %w", err)
      }

      return process(data), nil
  }

  // Avoid: deeply nested happy path
  func Compress(path string) (*Result, error) {
      if path != "" {
          if fileExists(path) {
              data, err := os.ReadFile(path)
              if err == nil {
                  return process(data), nil
              }
          }
      }
      return nil, errors.New("failed")
  }
```


<!-- BEGIN BEADS INTEGRATION v:1 profile:minimal hash:1105d646 -->
## Beads Issue Tracker

This project uses **bd (beads)** for issue tracking. Run `bd prime` to see full workflow context and commands.

### Quick Reference

```bash
bd ready              # Find available work
bd show <id>          # View issue details
bd update <id> --claim  # Claim work
bd close <id>         # Complete work
```

### Rules

- Use `bd` for ALL task tracking — do NOT use TodoWrite, TaskCreate, or markdown TODO lists
- Run `bd prime` for detailed command reference and session close protocol
- Use `bd remember` for persistent knowledge — do NOT use MEMORY.md files

**Architecture in one line:** issues live in a local Dolt DB; sync uses `refs/dolt/data` on your git remote; `.beads/issues.jsonl` is a passive export. See https://github.com/gastownhall/beads/blob/main/docs/core-concepts/sync-concepts.md for details and anti-patterns.

## Agent Context Profiles

The managed Beads block is task-tracking guidance, not permission to override repository, user, or orchestrator instructions.

- **Conservative (default)**: Use `bd` for task tracking. Do not run git commits, git pushes, or Dolt remote sync unless explicitly asked. At handoff, report changed files, validation, and suggested next commands.
- **Minimal**: Keep tool instruction files as pointers to `bd prime`; use the same conservative git policy unless active instructions say otherwise.
- **Team-maintainer**: Only when the repository explicitly opts in, agents may close beads, run quality gates, commit, and push as part of session close. A current "do not commit" or "do not push" instruction still wins.

## Session Completion

This protocol applies when ending a Beads implementation workflow. It is subordinate to explicit user, repository, and orchestrator instructions.

1. **File issues for remaining work** - Create beads for anything that needs follow-up
2. **Run quality gates** (if code changed) - Tests, linters, builds
3. **Update issue status** - Close finished work, update in-progress items
4. **Handle git/sync by active profile**:
   ```bash
   # Conservative/minimal/default: report status and proposed commands; wait for approval.
   git status

   # Team-maintainer opt-in only, unless current instructions forbid it:
   git pull --rebase
   git push
   git status
   ```
5. **Hand off** - Summarize changes, validation, issue status, and any blocked sync/commit/push step

**Critical rules:**
- Explicit user or orchestrator instructions override this Beads block.
- Do not commit or push without clear authority from the active profile or the current user request.
- If a required sync or push is blocked, stop and report the exact command and error.
<!-- END BEADS INTEGRATION -->
