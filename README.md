# 🎬 Fideo - Video Compressor with Charm TUI

<div align="center">

![Gemini_Generated_Image_97rzu397rzu397rz](https://github.com/user-attachments/assets/f1a5f222-ae95-4653-ad2a-63efae30858b)


**A beautiful terminal interface for compressing video files with ffmpeg**

[![Go Version](https://img.shields.io/badge/Go-1.27.0-00ADD8?style=for-the-badge&logo=go)](https://go.dev/)
[![Built with Charm](https://img.shields.io/badge/Built%20with-Charm-FF69B4?style=for-the-badge)](https://charm.sh/)

</div>

---

## ✨ Features

- 🎯 **Interactive Selection** - Browse and select multiple videos with an intuitive checkbox interface
- 📊 **Real-time Progress** - Watch compression progress with a gradient color indicator (cyan → green → orange → yellow)
- 📹 **Video Metadata** - View resolution, codec, and bitrate for input and output files
- ⚠️ **Smart Overwrite Protection** - Beautiful prompt when output files already exist
- 🎨 **Color-coded Interface** - Easy-to-read status indicators and navigation hints
- ⚡ **Optimized Settings** - Pre-configured ffmpeg settings for best quality/size ratio
- 🖥️ **Hardware Acceleration, Everywhere** - One `--hw` flag taps your GPU's video engine on macOS, Linux, and Windows — VideoToolbox, NVENC, QuickSync, or AMF — and quietly falls back to software when there's nothing to accelerate
- 🧵 **Tuned to Your Machine** - Batch parallelism and per-job thread budgets scale to your CPU automatically, so encodes run fast without thrashing
- 🚫 **Cancel Anytime** - Press `c` or `Ctrl+C` to stop rendering mid-process

## 🖼️ Preview

```
🎬 Video Compressor

  ● MathPro-D Module 3_el.mp4
    ██████████████████████░░░░░░░░░░░░░░░░░░ 54%
    In:  1920x1080 | MP4 (h264) | 1.4 Mbps

Processing... (c or ctrl+c to cancel)
```

## 🚀 Quick Start

### Installation

```bash
# Clone the repository
git clone https://github.com/noesis-sol/fideo.git
cd fideo

# Build the binary (dependencies download automatically). Check out a release
# tag first (git checkout v1.1.0) to build that release; `fideo --version`
# reports the tag, or a pseudo-version past it, read from git at build time.
go build -o fideo ./cmd/fideo

# Move to your PATH (optional)
mv fideo ~/.local/bin/fideo
# or
sudo mv fideo /usr/local/bin/fideo
```

### Usage

```bash
# Compress videos in current directory
fideo

# Compress videos in a specific directory
fideo /path/to/videos

# Compress a specific video file
fideo video.mp4

# Use wildcards to select multiple files (always quote the pattern)
fideo '*.mp4'
fideo '/path/to/videos/*.mov'

# Convert to a specific format
fideo --format mkv video.mp4
fideo /path/to/videos --format mov

# Compress to a specific size
fideo --size sm video.mp4
fideo --size large /path/to/videos

# Show which version you have
fideo --version

# Let the GPU do the heavy lifting (auto-detects the right encoder)
fideo --hw video.mov
fideo --hw --size lg /path/to/videos
```

### Wildcard Patterns

Pass a glob pattern instead of a single path to select files across one or more
folders. The following metacharacters are supported:

| Pattern | Matches |
|---------|---------|
| `*` | Any sequence of characters within a single path segment (does **not** cross `/`) |
| `?` | Any single character |
| `[abc]` / `[a-z]` | One character from the set or range |

> **Quote your pattern** (`'...'`) so your shell passes it to fideo literally
> instead of expanding it first. fideo also accepts several paths, so a glob
> your shell expands still works, but then the shell's own rules apply (zsh, for
> one, stops with "no matches found" when nothing matches).

```bash
# Every .mov in the current directory
fideo '*.mov'

# Files like clip1.mp4, clip2.mp4, clipX.mp4 (single-character wildcard)
fideo 'clip?.mp4'

# Files starting with a, b, or c
fideo '[abc]*.mp4'
```

#### Finding the same file across subfolders

Glob matching is **not recursive** (there is no `**`), so you match one directory
level per `*/`. To compress a file that has the same name inside every subfolder
of a parent directory, put a `*` where the subfolder name goes:

```bash
# 'intro.mp4' inside every immediate subfolder of ./courses
#   courses/python/intro.mp4
#   courses/golang/intro.mp4
#   courses/rust/intro.mp4
fideo 'courses/*/intro.mp4'

# One level deeper (e.g. courses/python/week1/intro.mp4)
fideo 'courses/*/*/intro.mp4'
```

You can also point a wildcard at the subfolders themselves — each matched
directory is scanned (non-recursively) for supported videos:

```bash
# Compress every video sitting directly inside each subfolder of ./courses
fideo 'courses/*'
```

### Output Size

Control the output resolution with `--size`. It caps the shorter side, so a portrait
phone clip keeps its width at the cap instead of shrinking to fit it by height:

| Size | Aliases | Resolution |
|------|---------|------------|
| Small | `sm`, `small` | 540p |
| Medium | `md`, `medium` | 1080p (default) |
| Large | `lg`, `large` | 2160p |

```bash
fideo --size sm video.mp4
# Compresses to 540p (short side at most 540 pixels)

fideo --size large --format mkv video.mp4
# Compresses to 2160p as MKV
```

The other side is calculated to preserve the original aspect ratio, and a video
already smaller than the cap is never upscaled.

### Output Format

By default, output is MP4 (H.264 video, AAC audio) whatever the source container, so a WebM or MKV input isn't locked into its original, slower codecs. Every video and audio stream of the source is kept, and so is each subtitle track the container can hold (see [Streams and subtitles](#streams-and-subtitles)). Use `--format` to pick another container (the one exception is a bare `--overwrite`, which keeps each file's own container unless `--format` is also given):

| Format | Description |
|--------|-------------|
| `mp4`  | MPEG-4 Part 14 — most universal, great for sharing and web |
| `mov`  | QuickTime — ideal for Apple ecosystem and editing workflows |
| `mkv`  | Matroska — flexible container, supports virtually any codec |
| `webm` | WebM — VP9 video and Opus audio, for the web (not with `--hw`) |

```bash
fideo --format mp4 video.mov
# Produces: out_video.mp4
```

The flag works in any position and can be combined with directories, file paths, or wildcards.

### Streams and subtitles

Every video stream and every audio track is encoded (a film with a second
language track keeps it), and each subtitle track goes into the output in the
form its container takes:

| Output container | Subtitles |
|--------|-----------|
| `mp4`, `m4v` | Text subtitles and closed captions (EIA-608), as `mov_text` |
| `mov` | Text subtitles, as `mov_text`; closed captions stay closed captions |
| `webm` | Text subtitles and closed captions, as WebVTT |
| `mkv` | SRT, ASS/SSA and WebVTT as they are, and bitmap subtitles (Blu-ray PGS, DVD, DVB); other text subtitles and closed captions become SRT, and a DivX XSUB bitmap becomes a DVD subtitle |
| `avi` | DivX XSUB bitmaps only, as they are |

A bitmap subtitle cannot be turned into text, so an `mp4`, `mov` or `webm`
output cannot hold one. ffmpeg cannot read TTML, DVB teletext, HDMV text, ARIB
captions or IVTV VBI subtitles, so no output holds those. When the output
cannot hold a track:

- The `out_` copy is made without that track, and its row says `left out: …`.
- With `--overwrite`, the original is kept untouched and not encoded, and its
  row says `kept original: mp4 cannot hold subtitle track 1 (hdmv_pgs_subtitle)`.
  Keep the file's own container (a bare `--overwrite`) or use `--format mkv` to
  compress it.

Fonts attached to a Matroska file for its ASS subtitles are kept in an `mkv`
output. Other containers cannot hold them, so they are left out there without a
note: the subtitles lose their ASS styling in those containers anyway.

Cover art and data tracks (such as the ones an iPhone adds to a `.mov`) are
not carried.

## ⌨️ Controls

| Key | Action |
|-----|--------|
| `↑` / `↓` or `k` / `j` | Navigate through video list |
| `PgUp` / `PgDn`, `Home` / `End` (`g` / `G`) | Jump through long lists (works while a batch is running) |
| `Space` | Toggle selection of current video |
| `a` | Select all pending videos (again to deselect them); `Enter` starts |
| `Enter` | Start processing selected videos |
| `c` or `Ctrl+C` | Cancel current processing |
| `q` | Quit (when not processing) |

## 🎛️ Compression Settings

Fideo uses optimized ffmpeg settings for the best balance between quality and file size:

| Setting | Value | Description |
|---------|-------|-------------|
| **Codec** | H.264 (libx264) | Universal compatibility |
| **Preset** | medium | Balanced compression speed and efficiency |
| **CRF** | 28 | Quality level (lower = better quality) |
| **Resolution** | 1080p | Shorter side capped (`--size` flag: 540p / 1080p / 2160p) |
| **Audio Codec** | AAC (Opus for `webm`), every track | High compatibility |
| **Audio Bitrate** | 96k | Optimized for voice/music |
| **Output** | `out_{filename}` | Prefixed in same directory |

## ⚡ Hardware Acceleration & Cross-Platform Performance

Fideo runs the same everywhere — and gets faster the better your hardware is.
Add `--hw` and let your GPU's dedicated media engine carry the encode, typically
several times quicker than software x264:

```bash
fideo --hw video.mov
```

### 🎯 The right encoder, picked for you

No flags to memorize, no per-GPU setup. Fideo detects the best available
encoder for your platform and hardware:

| Platform | Encoders tried (in order) | Backend |
|----------|---------------------------|---------|
| 🍎 macOS (Intel & Apple Silicon) | `h264_videotoolbox` | Apple VideoToolbox |
| 🐧 Linux / 🪟 Windows | `h264_nvenc` → `h264_qsv` → `h264_amf` | NVIDIA NVENC · Intel QuickSync · AMD AMF |

And it's careful about it. Fideo only offers an encoder that your `ffmpeg`
build actually ships, prefers the one whose GPU is physically present (on Linux
it even inspects `/dev/nvidia*` and DRM render nodes by vendor), and runs a quick
probe-encode to confirm it really initializes. If nothing pans out, it **falls
back to software automatically** — a wrong guess can never make your batch fail.

### 🚀 Smart hardware decoding

Heavy inputs (1440p and up, or AV1 / HEVC / VP9) get GPU-accelerated decoding
too — VideoToolbox on macOS, auto-selected elsewhere. Lighter files stay on
software decode to skip the setup overhead, and the whole path is best-effort, so
a stream the GPU can't handle simply rolls back to software.

### 🧵 Concurrency that fits your CPU

Batch parallelism scales to your core count (~1 job per 4 cores, kept sensible at
2–4), and every ffmpeg job gets its own thread budget so simultaneous encodes
don't fight for the CPU. Hardware runs cap at 2 jobs at once — GPU media engines
are a small, fixed resource, and piling on only adds overhead.

### 🌍 Built to run anywhere

- Reads both modern (`out_time_us`) and older (`out_time_ms`) ffmpeg progress
  output, so the progress bar stays accurate even on the ffmpeg builds that
  older Linux distributions ship.
- Whether two output names are one file is asked of the filesystem, not read
  from the spelling. On macOS (APFS/HFS+), `out_A.mp4` and `out_a.mp4` are one
  file, and so are the two Unicode forms of `é`. On Windows the two cases are
  one file. Two videos never share one output either way. A case-sensitive
  Linux filesystem keeps such names apart, so each video keeps its natural name.
- A video named twice, for example through a symlinked folder and by its own
  path, is listed and encoded once.

## 📋 Requirements

- **Go** 1.27.0 or higher (to build from source)
- **ffmpeg** installed and available in PATH
- **ffprobe** (usually comes with ffmpeg)

### Installing ffmpeg

```bash
# macOS
brew install ffmpeg

# Ubuntu/Debian
sudo apt install ffmpeg

# Fedora
sudo dnf install ffmpeg

# Windows (with Chocolatey)
choco install ffmpeg
```

## 🔧 Development

### Project Structure

```
fideo/
├── cmd/fideo/main.go    # Entry point: calls fideo.Run()
├── internal/fideo/      # All application code and its tests
├── scripts/             # check-fast.sh, check-full.sh and the exhaustive checks
├── go.mod               # Go module dependencies
├── go.sum               # Dependency checksums
├── README.md            # This file
├── FEATURES.md          # Each feature and the tests that cover it
└── CLAUDE.md            # Development instructions
```

### Building from Source

```bash
# Build the binary (dependencies are automatically downloaded)
go build -o fideo ./cmd/fideo

# Or manually download dependencies first (optional)
go mod download
go build -o fideo ./cmd/fideo

# Run directly without installing
go run ./cmd/fideo

# Build and install in one command
go build -o fideo ./cmd/fideo && mv fideo ~/.local/bin/fideo
```

> **Note:** Go automatically downloads and caches dependencies during the build process. You don't need to run `go mod download` explicitly unless you want to pre-fetch dependencies.

## 🎯 Supported Video Formats

- `.mp4` - MPEG-4 Part 14
- `.mov` - QuickTime File Format
- `.avi` - Audio Video Interleave
- `.mkv` - Matroska Video
- `.m4v` - MPEG-4 Video

## 💡 Tips

- Output files are automatically prefixed with `out_` to avoid overwriting originals
- A directory scan skips hidden files (such as the `._` sidecars macOS leaves on camera cards and network shares) and fideo's own `out_` outputs whose source sits beside them, so running `fideo` again doesn't re-compress them
- If an output file already exists, you'll be prompted with options to overwrite, skip, or cancel. Overwrite covers the file the prompt showed: if another file takes its place, or it is written over, before the encode starts, fideo asks again; if that happens during the encode, the new file is left alone and the row says so
- Each encode is written to a hidden `.…fideo-tmp` file beside its output and moved to the output's name only when ffmpeg finishes cleanly, so a failed or cancelled encode leaves no partial file under that name
- A file whose `out_` name is linked to the file itself (a hard link or a symlink) is skipped with an error on its row: ffmpeg cannot write the file it is reading
- A file that another program creates at the output name while fideo encodes is left alone, and the row says why. With `--overwrite --format`, the original is kept too
- With `--overwrite`, a source that another program changes or replaces while fideo encodes it (a sync client, an editor saving) is left as that program left it, and the row says `kept clip.mp4: it changed during the encode, and was left alone`
- With `--overwrite`, a file whose re-encode comes out no smaller than the original is left untouched, and its row says so
- With `--overwrite`, a replaced file keeps the original's permissions and modification time
- The progress bar uses a color gradient that transitions from cyan (start) to yellow (complete)
- Processing can be cancelled at any time - partial output files are automatically cleaned up
- Select multiple files with `Space` and process them in batch with `Enter`

## 📝 License

This project is open source and available under your chosen license.

## 🎨 Built With

This project is built with the amazing [Charm](https://charm.sh/) ecosystem:

### Core Libraries

- **[Bubble Tea](https://github.com/charmbracelet/bubbletea)** `v1.3.10` - The Elm-inspired TUI framework that powers the entire application architecture
- **[Bubbles](https://github.com/charmbracelet/bubbles)** `v1.0.0` - Reusable TUI components (progress bars, spinners, etc.)
- **[Lip Gloss](https://github.com/charmbracelet/lipgloss)** `v1.1.0` - Style definitions and terminal styling for beautiful text rendering

### Supporting Libraries

- **[Harmonica](https://github.com/charmbracelet/harmonica)** `v0.2.0` - Spring-based animations for smooth transitions
- **[Color Profile](https://github.com/charmbracelet/colorprofile)** `v0.4.3` - Automatic terminal color profile detection
- **[Charm X - ANSI](https://github.com/charmbracelet/x/tree/main/ansi)** `v0.11.8` - ANSI escape code utilities
- **[Charm X - Cell Buffer](https://github.com/charmbracelet/x/tree/main/cellbuf)** `v0.0.15` - Terminal cell buffer management
- **[Charm X - Term](https://github.com/charmbracelet/x/tree/main/term)** `v0.2.2` - Terminal utilities and helpers

### Other Dependencies

- **[go-colorful](https://github.com/lucasb-eyer/go-colorful)** `v1.4.1` - Color manipulation and smooth gradient interpolation for the progress indicator
- **[x/sys](https://pkg.go.dev/golang.org/x/sys)** `v0.47.0` - The system calls behind a rename that never replaces a file that appeared at the output name (macOS, Linux, Windows)

## 🙏 Acknowledgments

Special thanks to the [Charm](https://charm.sh/) team for creating such beautiful and powerful TUI tools!

---

<div align="center">

Made with 💖 and [Charm](https://charm.sh/)

</div>
