//go:build formal

package fideo

// The mutant run shows that each property in ipProperties can fail. Every
// mutant is a small break of encode.go: a removed cleanup, a reordered step, a
// wrong path. It is applied to the copy of encode.go that ipChild compiles, so
// the working tree is never touched. The in-place runs must then report the
// property broken in a scenario where the code as it stands does not break it.

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
)

type ipMutant struct {
	name   string
	breaks string // the property that must be reported broken
	old    string // must occur exactly once in encode.go
	new    string
}

const ipPlaceStep = "\tif dest == src || sameFile(dest, src) {\n\t\terr = os.Rename(tmp, dest)\n\t} else {\n\t\terr = placeOutput(tmp, dest, agreed)\n\t}"

const ipPlaceFailed = "\t\treturn \"\", fmt.Errorf(\"failed to replace original: %w\", err)\n\t}\n\t// Asked after the rename"

const ipFailedEncodeCleanup = "\t\t\t_ = os.Remove(output)\n\t\t\tvs.send(errorMsg{idx: idx, err: errors.New(errMsg)})"

var ipMutants = []ipMutant{
	{name: "finishInPlace drops the source before the re-encode is in place", breaks: "VideoSurvives",
		old: ipPlaceStep,
		new: "\tif dest != src {\n\t\t_ = os.Remove(src)\n\t}\n" + ipPlaceStep},
	{name: "a failed encode removes the source, not the scratch file", breaks: "VideoSurvives",
		old: ipFailedEncodeCleanup,
		new: strings.Replace(ipFailedEncodeCleanup, "os.Remove(output)", "os.Remove(path)", 1)},
	{name: "createScratch writes through whatever is at the scratch path", breaks: "BystandersUntouched",
		old: "\tif err := os.Remove(tmp); err != nil && !errors.Is(err, fs.ErrNotExist) {\n\t\treturn err\n\t}\n\tf, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)",
		new: "\t_ = fs.ErrNotExist\n\tf, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE, perm)"},
	{name: "a failed encode removes the destination, not the scratch file", breaks: "BystandersUntouched",
		old: ipFailedEncodeCleanup,
		new: strings.Replace(ipFailedEncodeCleanup, "os.Remove(output)", "os.Remove(finalDest)", 1)},
	{name: "a cancelled encode leaves its scratch file", breaks: "NoStrayOutput",
		old: "\t\t\tif ctx.Err() != nil {\n\t\t\t\t_ = os.Remove(output)\n\t\t\t\tvs.send(cancelMsg{idx: idx})\n\t\t\t\treturn\n\t\t\t}",
		new: "\t\t\tif ctx.Err() != nil {\n\t\t\t\tvs.send(cancelMsg{idx: idx})\n\t\t\t\treturn\n\t\t\t}"},
	{name: "the scratch file is named like a video", breaks: "NoStrayOutput",
		old: "return filepath.Join(dir, \".\"+stem+\".\"+srcTag+tempOutputMarker+ext)",
		new: "return filepath.Join(dir, stem+\"-\"+srcTag+\"-new\"+ext)"},
	{name: "createScratch makes the scratch file world-readable", breaks: "NotWiderThanSource",
		old: "perm = 0o600",
		new: "perm = 0o644"},
	{name: "copyFileAttrs does not restore the source's mode", breaks: "NotWiderThanSource",
		old: "\tif err := os.Chmod(dst, si.Mode().Perm()); err != nil {\n\t\treturn err\n\t}\n",
		new: ""},
	{name: "finishInPlace reads a failed lookup after the swap as a different file", breaks: "VideoSurvives",
		old: "\tif distinctFiles(dest, src) {\n\t\t_ = os.Remove(src)",
		new: "\tif !sameFile(dest, src) {\n\t\t_ = os.Remove(src)"},
	{name: "an encode that could not be swapped in is reported done", breaks: "ReportMatchesDisk",
		old: ipPlaceFailed,
		new: strings.Replace(ipPlaceFailed, "return \"\", fmt.Errorf(\"failed to replace original: %w\", err)", "return \"\", nil", 1)},
	{name: "finishInPlace renames over a destination nobody agreed to replace", breaks: "NewcomerSurvives",
		old: "\tif dest == src || sameFile(dest, src) {\n\t\terr = os.Rename(tmp, dest)",
		new: "\tif true {\n\t\terr = os.Rename(tmp, dest)"},
	{name: "renameNoReplace renames without looking when the link is refused", breaks: "NewcomerSurvives",
		old: "\tif _, err := os.Lstat(dest); !errors.Is(err, fs.ErrNotExist) {",
		new: "\tif _, err := os.Lstat(dest); false && !errors.Is(err, fs.ErrNotExist) {"},
	{name: "renameNoReplace looks, then renames, where links are refused, though the exclusive rename works", breaks: "NewcomerSurvives",
		old: "\tif err := renameExclusive(tmp, dest); !errors.Is(err, errors.ErrUnsupported) {\n\t\treturn err\n\t}\n",
		new: ""},
	{name: "an Overwrite answer covers whatever holds the destination's name", breaks: "NewcomerSurvives",
		old: "err == nil && unchanged(fi, agreed)",
		new: "err == nil && fi != nil"},
	{name: "an Overwrite answer covers the file however it was written over", breaks: "NewcomerSurvives",
		old: "return os.SameFile(now, shown) && now.Size() == shown.Size() && now.ModTime().Equal(shown.ModTime())",
		new: "return os.SameFile(now, shown)"},
	{name: "finishInPlace replaces or removes the source however it changed", breaks: "ChangedSourceSurvives",
		old: "\tif !read.still(src) {",
		new: "\tif false && !read.still(src) {"},
	{name: "the source is looked up again once ffmpeg has started", breaks: "ChangedSourceSurvives",
		old: "\t\tvs.send(processingStartMsg{idx: idx})\n\n",
		new: "\t\tvs.send(processingStartMsg{idx: idx})\n\t\tif inPlace {\n\t\t\tread, _ = lookSource(path)\n\t\t}\n\n"},
	{name: "a symlinked source counts as unchanged while the symlink is", breaks: "ChangedSourceSurvives",
		old: "unchanged(now.entry, read.entry) && unchanged(now.file, read.file)",
		new: "unchanged(now.entry, read.entry)"},
}

// TestInPlaceMutants needs FIDEO_INPLACE_MUTANTS=1 (scripts/verify-inplace.sh
// mutants): it compiles the package once per mutant.
func TestInPlaceMutants(t *testing.T) {
	if os.Getenv("FIDEO_INPLACE_MUTANTS") == "" {
		t.Skip("run scripts/verify-inplace.sh mutants")
	}
	for _, p := range ipProperties {
		covered := false
		for _, mu := range ipMutants {
			covered = covered || mu.breaks == p.name
		}
		if !covered {
			t.Errorf("no mutant shows %s failing", p.name)
		}
	}
	// A scenario in which the code as it stands already breaks a property is an
	// open finding: there a mutant shows nothing more.
	_, open := ipChild(t, nil)
	for _, mu := range ipMutants {
		t.Run(mu.name, func(t *testing.T) {
			t.Parallel()
			_, broken := ipChild(t, func(src string) (string, error) {
				if n := strings.Count(src, mu.old); n != 1 {
					return "", fmt.Errorf("encode.go holds the code this mutant changes %d times, want once: the code moved on, so rewrite the mutant to break it as it is now\n%s", n, mu.old)
				}
				return strings.Replace(src, mu.old, mu.new, 1), nil
			})
			var fresh []string
			for scenario := range broken[mu.breaks] {
				if !open[mu.breaks][scenario] {
					fresh = append(fresh, scenario)
				}
			}
			sort.Strings(fresh)
			switch {
			case len(fresh) > 0:
				t.Logf("caught: %s, in: %s", mu.breaks, strings.Join(fresh, "; "))
			case len(broken[mu.breaks]) > 0:
				t.Logf("NOT SHOWN: %s breaks only where the code as it stands already breaks it (an open finding), so this mutant proves nothing yet", mu.breaks)
			default:
				t.Errorf("SURVIVED: the in-place runs did not report %s", mu.breaks)
			}
		})
	}
}
