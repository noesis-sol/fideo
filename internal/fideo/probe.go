package fideo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// videoMetadata holds the ffprobe-derived fields we display and use for progress,
// and the streams an encode must carry.
type videoMetadata struct {
	codec    string
	width    string
	height   string
	bitrate  string // raw bps as reported by ffprobe; may be "N/A" or empty
	duration float64
	// streams are the source's real video, audio and subtitle streams and its
	// attachments (the fonts of a Matroska file's ASS subtitles), in input order.
	// Data tracks and cover art are left out: an iPhone .mov carries several data
	// tracks that no output needs.
	streams []sourceStream
}

// streamKind is the kind of a stream an encode carries.
type streamKind int

const (
	videoStream streamKind = iota
	audioStream
	subtitleStream
	attachmentStream
)

// sourceStream is one stream of the source: its index in the input file, its
// kind and its codec as ffprobe names it.
type sourceStream struct {
	index int
	kind  streamKind
	codec string
}

// probeMetadata fetches codec, dimensions, bitrate, duration and the stream list
// in a single ffprobe invocation — spawn cost dominates ffprobe latency, so one
// call beats several parallel ones.
func (vs *videoService) probeMetadata(ctx context.Context, path string) (videoMetadata, error) {
	if path == "" {
		return videoMetadata{}, fmt.Errorf("path cannot be empty")
	}
	// Ask for duration on both the stream and the format: Matroska/WebM often
	// leave format=duration as "N/A", in which case the per-stream value is the
	// only one available. parseProbeOutput takes the first that parses.
	args := []string{
		"-v", "error",
		"-show_entries", "stream=index,codec_type,codec_name,width,height,duration:stream_disposition=attached_pic:format=bit_rate,duration",
		"-of", "json",
		safeArgPath(path),
	}
	// CommandContext (not Command) so a user cancel during the probe phase aborts
	// ffprobe immediately instead of leaving it running on a slow/large input.
	out, err := exec.CommandContext(ctx, "ffprobe", args...).Output()
	if err != nil {
		return videoMetadata{}, fmt.Errorf("ffprobe failed: %w", withStderr(err))
	}
	return parseProbeOutput(out)
}

// withStderr folds the captured stderr of a failed command into its error, so
// a probe failure reports ffprobe's own diagnosis ("Invalid data found when
// processing input") instead of a bare "exit status 1". Only the last line is
// kept: it is the decisive one, and the UI renders an error on a single row.
func withStderr(err error) error {
	var ee *exec.ExitError
	if !errors.As(err, &ee) || len(ee.Stderr) == 0 {
		return err
	}
	return fmt.Errorf("%w: %s", err, lastLine(string(ee.Stderr)))
}

// lastLine returns the final non-blank line of s, trimmed ("" if none).
func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// probeOutput is the part of ffprobe's JSON listing that probeMetadata asks for.
// A value ffprobe cannot tell (N/A) is left out of the listing.
type probeOutput struct {
	Streams []struct {
		Index       int    `json:"index"`
		CodecType   string `json:"codec_type"`
		CodecName   string `json:"codec_name"`
		Width       int    `json:"width"`
		Height      int    `json:"height"`
		Duration    string `json:"duration"`
		Disposition struct {
			AttachedPic int `json:"attached_pic"`
		} `json:"disposition"`
	} `json:"streams"`
	Format struct {
		BitRate  string `json:"bit_rate"`
		Duration string `json:"duration"`
	} `json:"format"`
}

// parseProbeOutput turns ffprobe's JSON listing into videoMetadata. The first
// video stream that is not cover art is the one displayed and sized. A source
// with no such stream — an audio-only .m4v/.mp4, say — is reported as an error
// here so the file is refused with a clear reason rather than handed to
// ffmpeg, which would fail on the scale filter with a cryptic message.
func parseProbeOutput(out []byte) (videoMetadata, error) {
	var probe probeOutput
	if err := json.Unmarshal(out, &probe); err != nil {
		return videoMetadata{}, fmt.Errorf("unreadable ffprobe output: %w", err)
	}
	meta := videoMetadata{bitrate: probe.Format.BitRate}
	if meta.bitrate == "" {
		meta.bitrate = "N/A"
	}
	videoDuration := ""
	for _, st := range probe.Streams {
		kind, counted := streamKinds[st.CodecType]
		if !counted || (kind == videoStream && st.Disposition.AttachedPic != 0) {
			continue
		}
		if kind == videoStream && meta.width == "" && st.Width > 0 && st.Height > 0 {
			meta.codec = st.CodecName
			meta.width = strconv.Itoa(st.Width)
			meta.height = strconv.Itoa(st.Height)
			videoDuration = st.Duration
		}
		meta.streams = append(meta.streams, sourceStream{index: st.Index, kind: kind, codec: st.CodecName})
	}
	if meta.width == "" {
		return meta, errors.New("no video stream found (audio-only or unreadable file)")
	}
	// Either duration can be missing (see probeMetadata); the first that parses
	// wins.
	for _, d := range []string{videoDuration, probe.Format.Duration} {
		if v, err := strconv.ParseFloat(d, 64); err == nil && v > 0 {
			meta.duration = v
			break
		}
	}
	return meta, nil
}

// streamKinds maps ffprobe's codec_type to the kinds an encode carries. Data
// streams have no entry.
var streamKinds = map[string]streamKind{
	"video":      videoStream,
	"audio":      audioStream,
	"subtitle":   subtitleStream,
	"attachment": attachmentStream,
}

// formatVideoInfo renders the user-facing one-line summary from probed metadata.
func (vs *videoService) formatVideoInfo(path string, meta videoMetadata) string {
	bitrate := meta.bitrate
	if br, err := strconv.ParseFloat(bitrate, 64); err == nil {
		bitrate = fmt.Sprintf("%.1f Mbps", br/1000000)
	}
	format := strings.ToUpper(strings.TrimPrefix(filepath.Ext(path), "."))
	size := "unknown size"
	if fi, err := os.Stat(path); err == nil {
		size = formatFileSize(fi.Size())
	}
	return fmt.Sprintf("%sx%s | %s (%s) | %s | %s", meta.width, meta.height, format, meta.codec, bitrate, size)
}

func (vs *videoService) getVideoInfo(ctx context.Context, path string) string {
	meta, err := vs.probeMetadata(ctx, path)
	if err != nil {
		return "unable to read video info"
	}

	return vs.formatVideoInfo(path, meta)
}

func formatFileSize(bytes int64) string {
	const unit = 1024
	if bytes < unit {
		return fmt.Sprintf("%d B", bytes)
	}
	div, exp := int64(unit), 0
	for n := bytes / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(bytes)/float64(div), "KMGTPE"[exp])
}
