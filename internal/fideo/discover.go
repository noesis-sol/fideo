package fideo

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"
)

var videoExtensions = map[string]bool{
	".mp4":  true,
	".mov":  true,
	".avi":  true,
	".mkv":  true,
	".m4v":  true,
	".webm": true,
}

// fileStatus is a file's lifecycle state within a batch. statusPending is the
// zero value, so a freshly discovered videoFile starts unprocessed.
type fileStatus int

const (
	statusPending    fileStatus = iota // not yet started
	statusProcessing                   // ffmpeg running
	statusDone                         // finished successfully
	statusError                        // failed
)

type videoFile struct {
	path     string
	name     string
	selected bool
	explicit bool       // named on the command line, not found by a scan or pattern
	status   fileStatus // lifecycle state (statusPending is the zero value)
	progress float64
	info     string
	outInfo  string
	outPath  string // resolved, collision-free output path (assigned when queued)
	note     string // why a done file has no fresh output (e.g. original kept)
	err      error  // Error for this specific file

	// overwriteAgreed is the file at outPath that the Overwrite answer which
	// started the running encode was about, so the encode may replace that file
	// and no other; nil when no such answer started it (set by startFile).
	overwriteAgreed os.FileInfo

	// claim is outPath and the source as fillSlots looked them up when it
	// assigned outPath, so later files are named without looking every claim up
	// again. It describes outPath only while claim.path equals outPath.
	claim *dest
}

// safeArgPath guards a relative path against being misread by ffmpeg/ffprobe.
// Both tools take a leading "-" as an option (ffprobe reads its input as a
// positional argument, unlike ffmpeg's -i), and both parse a "NAME:" prefix made
// only of URL-scheme characters ([A-Za-z0-9+.-]) as a protocol, so "12:30.mp4"
// fails with "Protocol not found". A relative path that begins with "-" or whose
// first element contains ":" is prefixed with "./": the "/" ends the would-be
// scheme, so the tool opens it as a plain file. Absolute paths, paths with a
// volume name (Windows), and every other relative path are returned unchanged.
func safeArgPath(p string) string {
	if p == "" || filepath.IsAbs(p) || filepath.VolumeName(p) != "" {
		return p
	}
	first, _, _ := strings.Cut(filepath.ToSlash(p), "/")
	if !strings.HasPrefix(p, "-") && !strings.Contains(first, ":") {
		return p
	}
	return "." + string(filepath.Separator) + p
}

func findVideos(dir string) []videoFile {
	var files []videoFile

	if dir == "" {
		return files
	}
	dir, err := physicalDir(dir)
	if err != nil {
		return files
	}

	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return files
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		return files
	}

	exts := videoExtSpellings(entries)
	isEntry := func(name string) bool { return isFileEntry(filepath.Join(dir, name)) }
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}

		name := entry.Name()
		ext := strings.ToLower(filepath.Ext(name))
		if !videoExtensions[ext] {
			continue
		}

		// Skip hidden files: macOS AppleDouble "._clip.mov" sidecars (left on
		// exFAT camera cards and SMB shares, never a playable video) and the
		// scratch temps a crashed in-place encode may have left behind.
		if isHidden(name) || strings.Contains(name, tempOutputMarker) {
			continue
		}

		// Skip fideo's own outputs, but only if a corresponding source exists.
		if isOwnOutput(name, exts, isEntry) {
			continue
		}

		files = append(files, videoFile{
			path: safeArgPath(filepath.Join(dir, name)),
			name: name,
		})
	}
	return files
}

// isHidden reports whether a file name is a dotfile, which a directory scan
// skips the way a shell's "*" does.
func isHidden(name string) bool {
	return strings.HasPrefix(name, ".")
}

// videoExtSpellings returns the extensions of the video files among entries,
// spelled as written (e.g. {".mov", ".MP4"}).
func videoExtSpellings(entries []os.DirEntry) map[string]bool {
	exts := make(map[string]bool)
	for _, entry := range entries {
		ext := filepath.Ext(entry.Name())
		if !entry.IsDir() && videoExtensions[strings.ToLower(ext)] {
			exts[ext] = true
		}
	}
	return exts
}

// isFileEntry reports whether the filesystem reaches an entry other than a
// directory at p. A dangling symlink is still an entry.
func isFileEntry(p string) bool {
	info, err := os.Lstat(p)
	return err == nil && !info.IsDir()
}

// isOwnOutput reports whether name is an output fideo would write for a video
// beside it: out_<stem>.<ext> (getOutputPath), or one resolveOutputPath
// disambiguated within a batch, out_<stem>_<srcext>.<ext> or out_<stem>-<n>.<ext>.
// An out_ file whose source is gone is not one, so it can still be listed and
// compressed.
//
// exts holds the directory's video extension spellings (videoExtSpellings) and
// isEntry reports whether the directory has a non-directory entry the
// filesystem reaches by a name (isFileEntry in production). The source is
// looked up by name rather than matched by spelling: a case-insensitive
// filesystem reaches A.mov as a.mov, so out_a.mp4 is its output there, while a
// case-sensitive one keeps them apart.
func isOwnOutput(name string, exts map[string]bool, isEntry func(name string) bool) bool {
	rest, ok := strings.CutPrefix(name, outputPrefix)
	if !ok {
		return false
	}
	// hasSource reports whether a video named stem plus an extension is there;
	// a non-empty srcExt (lowercase) restricts the extension to it.
	hasSource := func(stem, srcExt string) bool {
		for ext := range exts {
			if (srcExt == "" || strings.ToLower(ext) == srcExt) && isEntry(stem+ext) {
				return true
			}
		}
		return false
	}
	stem := strings.TrimSuffix(rest, filepath.Ext(rest))
	if hasSource(stem, "") {
		return true
	}
	if i := strings.LastIndex(stem, "_"); i >= 0 {
		if srcExt := "." + stem[i+1:]; videoExtensions[srcExt] && hasSource(stem[:i], srcExt) {
			return true
		}
	}
	if i := strings.LastIndex(stem, "-"); i >= 0 && isCounter(stem[i+1:]) {
		return hasSource(stem[:i], "")
	}
	return false
}

// isCounter reports whether s is a positive decimal counter, as
// resolveOutputPath appends ("1", "2", ...).
func isCounter(s string) bool {
	if s == "" || s[0] == '0' {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func collectVideosFromPattern(pattern string) ([]videoFile, error) {
	matches, err := filepath.Glob(physicalPattern(pattern))
	if err != nil {
		return nil, fmt.Errorf("error expanding pattern: %w", err)
	}
	if len(matches) == 0 {
		return nil, fmt.Errorf("no files or directories match pattern: %s", pattern)
	}

	var allFiles []videoFile
	for _, match := range matches {
		// Like a shell, "*" doesn't reach dotfiles (AppleDouble "._clip.mov"
		// sidecars, .Trashes): only a pattern whose last element starts with "."
		// does.
		if isHidden(filepath.Base(match)) && !isHidden(filepath.Base(pattern)) {
			continue
		}
		info, err := os.Stat(match)
		if err != nil {
			continue
		}

		if info.IsDir() {
			allFiles = append(allFiles, findVideos(match)...)
			continue
		}

		ext := strings.ToLower(filepath.Ext(match))
		if !videoExtensions[ext] {
			continue
		}
		absPath, err := filepath.Abs(match)
		if err != nil {
			continue
		}
		allFiles = append(allFiles, videoFile{
			path: absPath,
			name: filepath.Base(match),
		})
	}

	if len(allFiles) == 0 {
		return nil, fmt.Errorf("no video files found matching pattern: %s", pattern)
	}
	return allFiles, nil
}

// physicalDir returns dir spelled so that cleaning it as text (filepath.Clean,
// Join, Dir, Abs) still names the directory the operating system resolves dir
// to. Cleaning drops "x/.." as text, but when x is a symlink the system goes to
// the parent of x's target, so a dir with a ".." element is made absolute and
// has its symlinks resolved (filepath.EvalSymlinks). Any other dir is returned
// as it is: dropping "." elements and doubled separators changes nothing.
func physicalDir(dir string) (string, error) {
	if !slices.Contains(strings.FieldsFunc(dir, isSeparator), "..") {
		return dir, nil
	}
	// Abs would clean the working directory and dir together, so a leading ".."
	// would undo a symlink in the working directory's own path.
	if !filepath.IsAbs(dir) && filepath.VolumeName(dir) == "" && !os.IsPathSeparator(dir[0]) {
		wd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		dir = wd + string(filepath.Separator) + dir
	}
	return filepath.EvalSymlinks(dir)
}

// physicalPattern applies physicalDir to the elements of pattern before its
// first glob metacharacter, which filepath.Glob joins each match onto as text.
// A directory that cannot be resolved is left as it is: Glob, which opens it as
// the system does, then matches nothing in it.
func physicalPattern(pattern string) string {
	literal := pattern[:strings.IndexAny(pattern+"*", "*?[")]
	cut := strings.LastIndexFunc(literal, isSeparator)
	if cut < 0 {
		return pattern
	}
	dir, err := physicalDir(pattern[:cut+1])
	if err != nil || dir == pattern[:cut+1] {
		return pattern
	}
	return filepath.Join(dir, pattern[cut+1:])
}

func isSeparator(r rune) bool {
	return r < utf8.RuneSelf && os.IsPathSeparator(uint8(r))
}
