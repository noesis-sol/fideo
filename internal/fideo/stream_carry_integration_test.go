//go:build integration

package fideo

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// TestEveryStreamCarriedIntegration encodes a source with two video streams,
// two audio tracks (the second 5.1(side), which libopus refuses as it is) and a
// text subtitle into each container with the real ffmpeg, and counts what came
// out: every video and audio stream everywhere, the subtitle wherever the
// container holds one (all but AVI), and the second track still the second.
func TestEveryStreamCarriedIntegration(t *testing.T) {
	requireBinaries(t, "ffmpeg", "ffprobe")
	src := makeFilm(t, t.TempDir(), "film.mkv", false)

	for _, c := range []string{"mp4", "mov", "m4v", "mkv", "webm", "avi"} {
		t.Run(c, func(t *testing.T) {
			out := encodeClip(t, src, filepath.Join(t.TempDir(), "out."+c), "240")
			wantSubs := 1
			if c == "avi" {
				wantSubs = 0
			}
			got := streamTypes(t, out)
			want := map[string]int{"video": 2, "audio": 2, "subtitle": wantSubs}
			for kind, n := range want {
				if got[kind] != n {
					t.Errorf("%s holds %d %s streams, want %d (all: %v)", filepath.Base(out), got[kind], kind, n, got)
				}
			}
			if lang := secondTrackLanguage(t, out); c != "avi" && lang != "gre" { // AVI has no language tags
				t.Errorf("second audio track language = %q, want gre", lang)
			}
		})
	}
}

// TestOverwriteKeepsEveryStreamIntegration runs the worker under --overwrite on
// a Matroska film with two audio tracks and a subtitle: the replacement holds
// both tracks and the subtitle, and the worker reports a plain done.
func TestOverwriteKeepsEveryStreamIntegration(t *testing.T) {
	requireBinaries(t, "ffmpeg", "ffprobe")
	dir := t.TempDir()
	src := makeFilm(t, dir, "film.mkv", false)
	before := streamTypes(t, src)

	cfg := workerTestConfig()
	cfg.resolution = "240"
	cfg.inPlace = true
	msgs := runWorker(t, cfg, src)

	if d, ok := msgs[len(msgs)-1].(doneMsg); !ok || d.note != "" {
		t.Fatalf("last message = %#v, want a doneMsg with no note", msgs[len(msgs)-1])
	}
	if got := dirNames(t, dir); !slices.Equal(got, []string{"film.mkv"}) {
		t.Errorf("directory holds %v, want only film.mkv", got)
	}
	if after := streamTypes(t, src); !mapsEqual(after, before) {
		t.Errorf("film.mkv held %v before --overwrite and %v after", before, after)
	}
}

// TestUncarriableStreamIntegration converts a Matroska film with a Blu-ray
// (PGS) bitmap subtitle to mp4, which cannot hold one. Under --overwrite the
// original is kept byte for byte, nothing else is written, and the row says
// why. An out_ copy is made without the subtitle and its row says so. Kept in
// its own container, the subtitle is carried.
func TestUncarriableStreamIntegration(t *testing.T) {
	requireBinaries(t, "ffmpeg", "ffprobe")
	const reason = "mp4 cannot hold subtitle track 1 (hdmv_pgs_subtitle)"
	tests := []struct {
		name      string
		inPlace   bool
		format    string
		wantFiles []string
		wantNote  string
		wantSubs  map[string]int // streams of the file the batch leaves as the result
		result    string
	}{
		{"overwrite to mp4 keeps the original", true, "mp4", []string{"film.mkv"}, "kept original: " + reason,
			map[string]int{"video": 1, "audio": 1, "subtitle": 1}, "film.mkv"},
		{"out_ mp4 copy goes ahead without it", false, "mp4", []string{"film.mkv", "out_film.mp4"}, "left out: " + reason,
			map[string]int{"video": 1, "audio": 1}, "out_film.mp4"},
		{"overwrite in mkv carries it", true, "", []string{"film.mkv"}, "",
			map[string]int{"video": 1, "audio": 1, "subtitle": 1}, "film.mkv"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			src := makeFilm(t, dir, "film.mkv", true)
			original, err := os.ReadFile(src)
			if err != nil {
				t.Fatal(err)
			}

			cfg := workerTestConfig()
			cfg.resolution = "240"
			cfg.inPlace = tt.inPlace
			cfg.outputFormat = tt.format
			msgs := runWorker(t, cfg, src)

			d, ok := msgs[len(msgs)-1].(doneMsg)
			if !ok || d.note != tt.wantNote {
				t.Fatalf("last message = %#v, want a doneMsg with note %q", msgs[len(msgs)-1], tt.wantNote)
			}
			if got := dirNames(t, dir); !slices.Equal(got, tt.wantFiles) {
				t.Errorf("directory holds %v, want %v", got, tt.wantFiles)
			}
			if got := streamTypes(t, filepath.Join(dir, tt.result)); !mapsEqual(got, tt.wantSubs) {
				t.Errorf("%s holds %v, want %v", tt.result, got, tt.wantSubs)
			}
			if tt.wantNote == "" {
				return
			}
			if now, err := os.ReadFile(src); err != nil || !bytes.Equal(now, original) {
				t.Errorf("film.mkv changed (%d bytes before, %d now, err %v)", len(original), len(now), err)
			}
			if row := renderedRow(msgs); !strings.Contains(row, "Note: "+tt.wantNote) {
				t.Errorf("row does not say why:\n%s", row)
			}
		})
	}
}

// TestFontAttachmentIntegration runs the worker on a Matroska film whose ASS
// subtitle comes with its font as an attachment. Kept in Matroska, under
// --overwrite and as an out_ copy, the font is carried byte for byte. Converted
// to mp4, which cannot hold an attachment, the encode goes ahead without it:
// the ASS styling the font served becomes plain mov_text anyway.
func TestFontAttachmentIntegration(t *testing.T) {
	requireBinaries(t, "ffmpeg", "ffprobe")
	tests := []struct {
		name      string
		inPlace   bool
		format    string
		result    string
		wantFiles []string
		wantFonts bool
	}{
		{"overwrite in mkv keeps the font", true, "", "film.mkv", []string{"film.mkv"}, true},
		{"out_ mkv copy keeps the font", false, "", "out_film.mkv", []string{"film.mkv", "out_film.mkv"}, true},
		{"overwrite to mp4 goes ahead without it", true, "mp4", "film.mp4", []string{"film.mp4"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			src, font := makeFontFilm(t, dir)
			cfg := workerTestConfig()
			cfg.inPlace = tt.inPlace
			cfg.outputFormat = tt.format
			msgs := runWorker(t, cfg, src)

			if d, ok := msgs[len(msgs)-1].(doneMsg); !ok || d.note != "" {
				t.Fatalf("last message = %#v, want a doneMsg with no note", msgs[len(msgs)-1])
			}
			if got := dirNames(t, dir); !slices.Equal(got, tt.wantFiles) {
				t.Errorf("directory holds %v, want %v", got, tt.wantFiles)
			}
			result := filepath.Join(dir, tt.result)
			want := map[string]int{"video": 1, "audio": 1, "subtitle": 1}
			var wantFonts []string
			if tt.wantFonts {
				want["attachment"] = 1
				wantFonts = []string{font}
			}
			if got := streamTypes(t, result); !mapsEqual(got, want) {
				t.Errorf("%s holds %v, want %v", tt.result, got, want)
			}
			if got := attachments(t, result); !slices.Equal(got, wantFonts) {
				t.Errorf("%s attachments = %v, want %v", tt.result, got, wantFonts)
			}
		})
	}
}

// TestClosedCaptionsIntegration encodes a QuickTime film with an EIA-608
// closed caption track into each container with the real ffmpeg: mov keeps it
// as closed captions, the others get it as their text subtitle format, and in
// every one the caption still reads "hello". AVI cannot hold it. Under
// --overwrite the film is replaced with its captions, not kept unencoded.
func TestClosedCaptionsIntegration(t *testing.T) {
	requireBinaries(t, "ffmpeg", "ffprobe")
	src := makeCaptionedFilm(t, t.TempDir())
	want := map[string]string{"mp4": "mov_text", "mov": "eia_608", "m4v": "mov_text", "mkv": "subrip", "webm": "webvtt"}
	for c, codec := range want {
		t.Run(c, func(t *testing.T) {
			out := encodeClip(t, src, filepath.Join(t.TempDir(), "out."+c), "240")
			if got := subtitleCodecs(t, out); !slices.Equal(got, []string{codec}) {
				t.Errorf("%s subtitles = %v, want [%s]", filepath.Base(out), got, codec)
			}
			if text := subtitleText(t, out); !strings.Contains(text, "hello") {
				t.Errorf("%s caption reads %q, want hello", filepath.Base(out), text)
			}
		})
	}

	t.Run("overwrite", func(t *testing.T) {
		dir := t.TempDir()
		src := makeCaptionedFilm(t, dir)
		cfg := workerTestConfig()
		cfg.inPlace = true
		msgs := runWorker(t, cfg, src)
		if d, ok := msgs[len(msgs)-1].(doneMsg); !ok || d.note != "" {
			t.Fatalf("last message = %#v, want a doneMsg with no note", msgs[len(msgs)-1])
		}
		if got := subtitleCodecs(t, src); !slices.Equal(got, []string{"eia_608"}) {
			t.Errorf("film.mov subtitles after --overwrite = %v, want [eia_608]", got)
		}
	})
}

// TestXSubIntegration encodes a DivX AVI with an XSUB bitmap subtitle with the
// real ffmpeg: an AVI keeps it as it is, Matroska gets it as a DVD subtitle,
// and in both ffmpeg still decodes a shown picture from it.
func TestXSubIntegration(t *testing.T) {
	requireBinaries(t, "ffmpeg", "ffprobe")
	src := makeXSubFilm(t, t.TempDir())
	for c, codec := range map[string]string{"avi": "xsub", "mkv": "dvd_subtitle"} {
		t.Run(c, func(t *testing.T) {
			out := encodeClip(t, src, filepath.Join(t.TempDir(), "out."+c), "240")
			if got := subtitleCodecs(t, out); !slices.Equal(got, []string{codec}) {
				t.Errorf("%s subtitles = %v, want [%s]", filepath.Base(out), got, codec)
			}
			frames, err := exec.Command("ffprobe", "-v", "error", "-select_streams", "s:0",
				"-show_frames", "-of", "compact", out).Output()
			if err != nil {
				t.Fatalf("decoding the subtitle of %s failed: %v", filepath.Base(out), withStderr(err))
			}
			if !strings.Contains(string(frames), "num_rects=1") {
				t.Errorf("%s subtitle shows no picture; decoded frames:\n%s", filepath.Base(out), frames)
			}
		})
	}
}

// makeXSubFilm writes a 1s AVI at dir/film.avi with an MPEG-4 video and an XSUB
// subtitle. ffmpeg's XSUB encoder takes a DVD subtitle, not the PGS one
// writePGS makes, so the bitmap goes through DVD first.
func makeXSubFilm(t *testing.T, dir string) string {
	t.Helper()
	tmp := t.TempDir()
	sup, dvd := filepath.Join(tmp, "sub.sup"), filepath.Join(tmp, "dvd.mkv")
	writePGS(t, sup, 320, 240)
	path := filepath.Join(dir, "film.avi")
	for _, args := range [][]string{
		{"-f", "lavfi", "-i", "testsrc2=size=320x240:rate=15:duration=1", "-i", sup,
			"-map", "0", "-map", "1", "-c:v", "mpeg4", "-c:s", "dvd_subtitle", dvd},
		{"-i", dvd, "-map", "0", "-c:v", "copy", "-c:s", "xsub", path},
	} {
		gen := exec.Command("ffmpeg", append([]string{"-hide_banner", "-loglevel", "error", "-y"}, args...)...)
		if out, err := gen.CombinedOutput(); err != nil {
			t.Fatalf("generating film.avi failed: %v\n%s", err, out)
		}
	}
	return path
}

// makeCaptionedFilm writes a 2s lossless QuickTime film at dir/film.mov with
// one video, one audio track and an EIA-608 closed caption track that shows
// "hello" from 0.5s. ffmpeg has no EIA-608 encoder, so the caption bytes are
// written by hand as a Scenarist (SCC) file: resume caption loading, erase,
// a row preamble, the text with odd parity, end of caption; then erase.
func makeCaptionedFilm(t *testing.T, dir string) string {
	t.Helper()
	scc := filepath.Join(t.TempDir(), "cc.scc")
	captions := "Scenarist_SCC V1.0\n\n" +
		"00:00:00:15\t9420 9420 94ae 94ae 94d0 94d0 68e5 ecec ef80 942f 942f\n\n" +
		"00:00:01:15\t942c 942c\n\n"
	if err := os.WriteFile(scc, []byte(captions), 0o644); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "film.mov")
	gen := exec.Command("ffmpeg", "-hide_banner", "-loglevel", "error", "-y",
		"-f", "lavfi", "-i", "testsrc2=size=320x240:rate=15:duration=2",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=2", "-i", scc,
		"-map", "0", "-map", "1", "-map", "2",
		"-c:v", "libx264", "-preset", "ultrafast", "-qp", "0", "-pix_fmt", "yuv420p",
		"-c:a", "aac", "-c:s", "copy", path)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("generating film.mov failed: %v\n%s", err, out)
	}
	return path
}

// subtitleCodecs lists the codecs of path's subtitle streams, as ffprobe
// reports them.
func subtitleCodecs(t *testing.T, path string) []string {
	t.Helper()
	out, err := exec.Command("ffprobe", "-v", "error", "-select_streams", "s",
		"-show_entries", "stream=codec_name", "-of", "csv=p=0", path).Output()
	if err != nil {
		t.Fatalf("ffprobe %s failed: %v", filepath.Base(path), withStderr(err))
	}
	return strings.Fields(string(out))
}

// subtitleText decodes path's first subtitle stream to SubRip with ffmpeg and
// returns it.
func subtitleText(t *testing.T, path string) string {
	t.Helper()
	out, err := exec.Command("ffmpeg", "-v", "error", "-i", path, "-map", "0:s:0", "-f", "srt", "-").Output()
	if err != nil {
		t.Fatalf("decoding the subtitle of %s failed: %v", filepath.Base(path), withStderr(err))
	}
	return string(out)
}

// makeFontFilm writes a 1s lossless Matroska film at dir/film.mkv with one
// video, one audio track, an ASS subtitle and a font attachment, and returns
// its path and the attachment as attachments reports it.
func makeFontFilm(t *testing.T, dir string) (string, string) {
	t.Helper()
	tmp := t.TempDir()
	srt := filepath.Join(tmp, "sub.srt")
	if err := os.WriteFile(srt, []byte("1\n00:00:00,100 --> 00:00:00,900\nhello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	font := []byte("not a real font, but carried byte for byte all the same")
	fontPath := filepath.Join(tmp, "Fideo.ttf")
	if err := os.WriteFile(fontPath, font, 0o644); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "film.mkv")
	gen := exec.Command("ffmpeg", "-hide_banner", "-loglevel", "error", "-y",
		"-f", "lavfi", "-i", "testsrc2=size=320x240:rate=15:duration=1",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=1", "-i", srt,
		"-map", "0", "-map", "1", "-map", "2",
		"-c:v", "libx264", "-preset", "ultrafast", "-qp", "0", "-pix_fmt", "yuv420p",
		"-c:a", "aac", "-c:s", "ass",
		"-attach", fontPath, "-metadata:s:t", "mimetype=application/x-truetype-font", path)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("generating film.mkv failed: %v\n%s", err, out)
	}
	return path, fmt.Sprintf("Fideo.ttf %x", sha256.Sum256(font))
}

// attachments lists path's attachments as "filename sha256", as ffprobe
// reports them.
func attachments(t *testing.T, path string) []string {
	t.Helper()
	out, err := exec.Command("ffprobe", "-v", "error", "-select_streams", "t", "-show_data_hash", "SHA256",
		"-show_entries", "stream=extradata_hash:stream_tags=filename", "-of", "csv=p=0", path).Output()
	if err != nil {
		t.Fatalf("ffprobe %s failed: %v", filepath.Base(path), withStderr(err))
	}
	var got []string
	for _, line := range strings.Fields(string(out)) {
		hash, name, _ := strings.Cut(line, ",")
		got = append(got, name+" "+strings.TrimPrefix(hash, "SHA256:"))
	}
	return got
}

// makeFilm writes a 1s Matroska film at dir/name. With pgs it holds one video,
// one audio track and a PGS bitmap subtitle; otherwise two video streams, an
// English stereo AAC track, a Greek 5.1(side) AC3 track and a SubRip subtitle.
// The video is lossless, so a re-encode is smaller and --overwrite replaces it.
func makeFilm(t *testing.T, dir, name string, pgs bool) string {
	t.Helper()
	path := filepath.Join(dir, name)
	args := []string{"-hide_banner", "-loglevel", "error", "-y",
		"-f", "lavfi", "-i", "testsrc2=size=320x240:rate=15:duration=1",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=1"}
	if pgs {
		sup := filepath.Join(t.TempDir(), "sub.sup")
		writePGS(t, sup, 320, 240)
		args = append(args, "-i", sup, "-map", "0", "-map", "1", "-map", "2", "-c:s", "copy")
	} else {
		srt := filepath.Join(t.TempDir(), "sub.srt")
		if err := os.WriteFile(srt, []byte("1\n00:00:00,100 --> 00:00:00,900\nhello\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		args = append(args,
			"-f", "lavfi", "-i", "testsrc=size=160x120:rate=15:duration=1",
			"-f", "lavfi", "-i", "sine=frequency=880:duration=1,aformat=channel_layouts=5.1(side)",
			"-i", srt,
			"-map", "0", "-map", "2", "-map", "1", "-map", "3", "-map", "4",
			"-c:a:1", "ac3", "-c:s", "srt",
			"-metadata:s:a:0", "language=eng", "-metadata:s:a:1", "language=gre")
	}
	args = append(args, "-c:v", "libx264", "-preset", "ultrafast", "-qp", "0", "-pix_fmt", "yuv420p",
		"-c:a:0", "aac", path)
	if out, err := exec.Command("ffmpeg", args...).CombinedOutput(); err != nil {
		t.Fatalf("generating %s failed: %v\n%s", name, err, out)
	}
	return path
}

// writePGS writes a Blu-ray (PGS) subtitle stream for a w x h video at path: a
// 64x16 box shown from 0.2s to 0.8s. ffmpeg cannot turn text into a bitmap
// subtitle, so the segments are written here.
func writePGS(t *testing.T, path string, w, h int) {
	t.Helper()
	var b bytes.Buffer
	segment := func(pts uint32, kind byte, data []byte) {
		b.WriteString("PG")
		_ = binary.Write(&b, binary.BigEndian, []uint32{pts, 0})
		b.WriteByte(kind)
		_ = binary.Write(&b, binary.BigEndian, uint16(len(data)))
		b.Write(data)
	}
	be := func(v ...any) []byte {
		var d bytes.Buffer
		for _, x := range v {
			_ = binary.Write(&d, binary.BigEndian, x)
		}
		return d.Bytes()
	}
	window := be(uint8(1), uint8(0), uint16(10), uint16(10), uint16(64), uint16(16))
	// Shown: composition with one object, its palette and its run-length
	// lines (each line one run of 64 pixels of colour 1, then end of line).
	show := uint32(18000)
	segment(show, 0x16, be(uint16(w), uint16(h), uint8(0x10), uint16(0), uint8(0x80), uint8(0), uint8(0), uint8(1),
		uint16(0), uint8(0), uint8(0), uint16(10), uint16(10)))
	segment(show, 0x17, window)
	segment(show, 0x14, be(uint8(0), uint8(0), uint8(1), uint8(235), uint8(128), uint8(128), uint8(255)))
	rle := bytes.Repeat([]byte{0x00, 0xC0, 0x40, 0x01, 0x00, 0x00}, 16)
	n := len(rle) + 4
	segment(show, 0x15, append(be(uint16(0), uint8(0), uint8(0xC0), uint8(n>>16), uint16(n), uint16(64), uint16(16)), rle...))
	segment(show, 0x80, nil)
	// Cleared: a composition with no object.
	hide := uint32(72000)
	segment(hide, 0x16, be(uint16(w), uint16(h), uint8(0x10), uint16(1), uint8(0), uint8(0), uint8(0), uint8(0)))
	segment(hide, 0x17, window)
	segment(hide, 0x80, nil)
	if err := os.WriteFile(path, b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

// secondTrackLanguage returns the language tag of path's second audio track.
func secondTrackLanguage(t *testing.T, path string) string {
	t.Helper()
	out, err := exec.Command("ffprobe", "-v", "error", "-select_streams", "a:1",
		"-show_entries", "stream_tags=language", "-of", "csv=p=0", path).Output()
	if err != nil {
		t.Fatalf("ffprobe %s failed: %v", filepath.Base(path), withStderr(err))
	}
	return strings.TrimSpace(string(out))
}

// streamTypes counts path's streams by codec_type, as ffprobe reports them.
func streamTypes(t *testing.T, path string) map[string]int {
	t.Helper()
	out, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "stream=codec_type",
		"-of", "csv=p=0", path).Output()
	if err != nil {
		t.Fatalf("ffprobe %s failed: %v", filepath.Base(path), withStderr(err))
	}
	counts := map[string]int{}
	for _, kind := range strings.Fields(string(out)) {
		counts[kind]++
	}
	return counts
}

func mapsEqual(a, b map[string]int) bool {
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	for k, v := range b {
		if a[k] != v {
			return false
		}
	}
	return true
}

// renderedRow feeds a worker's messages to a one-file batch and returns file
// 0's row as drawn, styling stripped.
func renderedRow(msgs []tea.Msg) string {
	m := newModel([]videoFile{{name: "film.mkv", selected: true}})
	m.processing = true
	for _, msg := range msgs {
		m, _ = m.dispatch(msg)
	}
	var s strings.Builder
	m.renderFileRow(&s, 0, m.files[0])
	return ansi.Strip(s.String())
}
