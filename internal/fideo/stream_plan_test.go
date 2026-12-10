package fideo

import (
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// TestSubtitleRules pins which source subtitle codec each output container can
// hold, and how. The table was measured with ffmpeg 9: MP4/MOV/M4V take only
// mov_text, WebM only WebVTT, AVI none; Matroska takes text and bitmap
// subtitles as they are but not mov_text, which it gets as SubRip. A bitmap
// subtitle cannot be converted to text.
func TestSubtitleRules(t *testing.T) {
	const no = "-"
	codecs := []string{"subrip", "ass", "mov_text", "webvtt", "hdmv_pgs_subtitle", "dvd_subtitle", "dvb_subtitle", "eia_608"}
	want := map[string][]string{
		"mp4":  {"mov_text", "mov_text", "mov_text", "mov_text", no, no, no, no},
		"mov":  {"mov_text", "mov_text", "mov_text", "mov_text", no, no, no, no},
		"m4v":  {"mov_text", "mov_text", "mov_text", "mov_text", no, no, no, no},
		"webm": {"webvtt", "webvtt", "webvtt", "webvtt", no, no, no, no},
		"mkv":  {"copy", "copy", "srt", "copy", "copy", "copy", "copy", no},
		"avi":  {no, no, no, no, no, no, no, no},
	}
	for container, wants := range want {
		p := profileFor(container)
		for i, codec := range codecs {
			got := no
			if p.subtitle != nil {
				if enc, ok := p.subtitle(codec); ok {
					got = enc
				}
			}
			if got != wants[i] {
				t.Errorf("%s subtitle rule for %s = %s, want %s", container, codec, got, wants[i])
			}
		}
	}
}

// TestFFmpegArgsOneOfEachUnchanged checks a source with one video and one audio
// stream gets the arguments it got before streams were counted: no -map, so
// ffmpeg's own selection takes the two, as the tests pinning those lists
// expect. Cover art and data tracks never reach the stream list.
func TestFFmpegArgsOneOfEachUnchanged(t *testing.T) {
	for _, out := range []string{"out.mp4", "out.mkv", "out.webm", "out.avi"} {
		for _, hw := range []bool{false, true} {
			cfg := testConfig()
			cfg.hwAccel = hw
			cfg.hwEncoder = "h264_videotoolbox"
			vs := newVideoService(cfg)
			bare := videoMetadata{codec: "h264", height: "1080"}
			oneEach := bare
			oneEach.streams = []sourceStream{{0, videoStream, "h264"}, {1, audioStream, "aac"}}
			want := vs.ffmpegArgs("in.mov", out, bare, 2)
			if got := vs.ffmpegArgs("in.mov", out, oneEach, 2); !slices.Equal(got, want) {
				t.Errorf("%s (hw %v): one video and one audio stream changed the arguments (-want +got):\n%s", out, hw, cmp.Diff(want, got))
			}
			if slices.Contains(want, "-map") {
				t.Errorf("%s (hw %v): arguments for one video and one audio stream carry -map: %v", out, hw, want)
			}
		}
	}
}

// TestFFmpegArgsCarryEveryStream pins the whole argument list for sources with
// more streams than ffmpeg's own selection takes: each is mapped by its index,
// in source order; the video, audio and filter arguments are the ones a lone
// stream gets (they apply to every stream of their kind, the WebM aformat
// included); each subtitle gets its own codec, numbered among the subtitles
// that are carried.
func TestFFmpegArgsCarryEveryStream(t *testing.T) {
	v, a, s := videoStream, audioStream, subtitleStream
	tests := []struct {
		name    string
		out     string
		hw      bool
		streams []sourceStream
		want    []string
	}{
		{
			"two audio tracks into mkv", "out.mkv", false,
			[]sourceStream{{0, v, "h264"}, {1, a, "aac"}, {2, a, "ac3"}},
			[]string{"-i", "in.mkv", "-map", "0:0", "-map", "0:1", "-map", "0:2",
				"-c:v", "libx264", "-preset", "medium", "-crf", "28", "-threads", "4",
				"-vf", scaleFilter("1080"), "-pix_fmt", "yuv420p", "-c:a", "aac", "-b:a", "96k",
				"-progress", "pipe:1", "-loglevel", "error", "-y", "out.mkv"},
		},
		{
			"two audio tracks into webm share one aformat", "out.webm", false,
			[]sourceStream{{0, v, "h264"}, {1, a, "aac"}, {2, a, "ac3"}},
			[]string{"-i", "in.mkv", "-map", "0:0", "-map", "0:1", "-map", "0:2",
				"-c:v", "libvpx-vp9", "-crf", "28", "-b:v", "0", "-row-mt", "1", "-threads", "4",
				"-vf", scaleFilter("1080"), "-pix_fmt", "yuv420p",
				"-af", "aformat=channel_layouts=" + opusLayouts, "-c:a", "libopus", "-b:a", "96k",
				"-progress", "pipe:1", "-loglevel", "error", "-y", "out.webm"},
		},
		{
			"second video stream and hardware encoder into mp4", "out.mp4", true,
			[]sourceStream{{0, v, "h264"}, {1, v, "h264"}, {2, a, "aac"}},
			[]string{"-i", "in.mkv", "-map", "0:0", "-map", "0:1", "-map", "0:2",
				"-c:v", "h264_videotoolbox", "-q:v", "60",
				"-vf", scaleFilter("1080"), "-pix_fmt", "yuv420p", "-c:a", "aac", "-b:a", "96k",
				"-movflags", "+faststart", "-progress", "pipe:1", "-loglevel", "error", "-y", "out.mp4"},
		},
		{
			"bitmap subtitle left out of mp4, text one converted", "out.mp4", false,
			[]sourceStream{{0, v, "h264"}, {1, s, "hdmv_pgs_subtitle"}, {2, s, "subrip"}, {3, a, "aac"}, {5, a, "aac"}},
			[]string{"-i", "in.mkv", "-map", "0:0", "-map", "0:2", "-c:s:0", "mov_text", "-map", "0:3", "-map", "0:5",
				"-c:v", "libx264", "-preset", "medium", "-crf", "28", "-threads", "4",
				"-vf", scaleFilter("1080"), "-pix_fmt", "yuv420p", "-c:a", "aac", "-b:a", "96k",
				"-movflags", "+faststart", "-progress", "pipe:1", "-loglevel", "error", "-y", "out.mp4"},
		},
		{
			"one subtitle is mapped even with one audio track", "out.mkv", false,
			[]sourceStream{{0, v, "h264"}, {1, a, "aac"}, {2, s, "mov_text"}, {3, s, "hdmv_pgs_subtitle"}},
			[]string{"-i", "in.mkv", "-map", "0:0", "-map", "0:1", "-map", "0:2", "-c:s:0", "srt", "-map", "0:3", "-c:s:1", "copy",
				"-c:v", "libx264", "-preset", "medium", "-crf", "28", "-threads", "4",
				"-vf", scaleFilter("1080"), "-pix_fmt", "yuv420p", "-c:a", "aac", "-b:a", "96k",
				"-progress", "pipe:1", "-loglevel", "error", "-y", "out.mkv"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := testConfig()
			cfg.maxConcurrent = 1
			cfg.hwAccel = tt.hw
			cfg.hwEncoder = "h264_videotoolbox"
			cfg.hwQuality = "60"
			meta := videoMetadata{codec: "h264", height: "1080", streams: tt.streams}
			got := newVideoService(cfg).ffmpegArgs("in.mkv", tt.out, meta, 1)
			got = withThreads(got, "4")
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("ffmpegArgs mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

// withThreads replaces the host-dependent -threads value so a pinned list holds
// on any machine.
func withThreads(args []string, n string) []string {
	out := slices.Clone(args)
	for i := 0; i+1 < len(out); i++ {
		if out[i] == "-threads" {
			out[i+1] = n
		}
	}
	return out
}

// TestDropNote pins what a row says about streams the output cannot hold, and
// that it says nothing when every stream is carried.
func TestDropNote(t *testing.T) {
	v, a, s := videoStream, audioStream, subtitleStream
	meta := videoMetadata{streams: []sourceStream{
		{0, v, "h264"}, {1, a, "aac"}, {2, a, "aac"}, {3, s, "subrip"}, {4, s, "hdmv_pgs_subtitle"}, {5, s, "dvd_subtitle"},
	}}
	tests := map[string]string{
		"film.mkv":     "",
		"out_film.mp4": "mp4 cannot hold subtitle track 2 (hdmv_pgs_subtitle), subtitle track 3 (dvd_subtitle)",
		"film.webm":    "webm cannot hold subtitle track 2 (hdmv_pgs_subtitle), subtitle track 3 (dvd_subtitle)",
		"film.avi":     "avi cannot hold subtitle track 1 (subrip), subtitle track 2 (hdmv_pgs_subtitle), subtitle track 3 (dvd_subtitle)",
	}
	for dest, want := range tests {
		if got := dropNote(meta, dest); got != want {
			t.Errorf("dropNote(%s) = %q, want %q", dest, got, want)
		}
	}
	if got := dropNote(videoMetadata{}, "out.mp4"); got != "" {
		t.Errorf("dropNote with no streams = %q, want none", got)
	}
}
