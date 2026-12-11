package fideo

import (
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// lookup is how the destination checks ask the filesystem about a path. Its
// zero value asks the os package; a test sets stand-ins, for example to count
// the lookups.
type lookup struct {
	stat, lstat func(string) (os.FileInfo, error)
}

// file is what os.Stat says of p, the file it names: nil if it could not be
// looked up.
func (l lookup) file(p string) os.FileInfo {
	stat := l.stat
	if stat == nil {
		stat = os.Stat
	}
	if info, err := stat(p); err == nil {
		return info
	}
	return nil
}

// entry is what os.Lstat says of p, the directory entry itself even when it is a
// symlink: nil if it could not be looked up.
func (l lookup) entry(p string) os.FileInfo {
	lstat := l.lstat
	if lstat == nil {
		lstat = os.Lstat
	}
	if info, err := lstat(p); err == nil {
		return info
	}
	return nil
}

// dest is a destination, with what the filesystem said about it and about the
// source it is named after when it was looked up.
type dest struct {
	path string
	file os.FileInfo // os.Stat of path; nil if it could not be looked up
	// shape is how path's name is made from the source's (getOutputPath,
	// inPlaceDest), and src is os.Lstat of the source: nil if it could not be
	// looked up, or if path is not named after it.
	shape shape
	src   os.FileInfo
	// kept says file was looked up when a claim was made (fillSlots), not now.
	// The claim's encode may have put its output at path since, a new file by
	// that name, so file tells what may be the same file and never what is a
	// different one.
	kept bool
}

// shape is how a destination's name is made from its source's: prefix, the
// source's stem, then tail. ext is the source's extension.
type shape struct{ prefix, tail, ext string }

// dest looks up path and src, the source it is named after, in path's
// directory: two lookups.
func (l lookup) dest(path, src string) *dest {
	d := &dest{path: path, file: l.file(path)}
	stem := strings.TrimSuffix(filepath.Base(src), filepath.Ext(src))
	name := filepath.Base(path)
	prefix := ""
	if strings.HasPrefix(name, outputPrefix+stem) {
		prefix = outputPrefix
	}
	if strings.HasPrefix(name, prefix+stem) {
		d.shape = shape{prefix, name[len(prefix+stem):], filepath.Ext(src)}
		d.src = l.entry(src)
	}
	return d
}

// source returns the path of the source that name, if it had shape s, would be
// named after: what is left of name once s's prefix and tail are taken off,
// with s's extension, in name's directory. The tail is matched ignoring case
// (strings.EqualFold), rune by rune, so it is cut off as many runes as it has,
// whatever their length in bytes: the Kelvin sign is three bytes and matches k.
func (s shape) source(name string) (string, bool) {
	rest, ok := strings.CutPrefix(filepath.Base(name), s.prefix)
	if !ok {
		return "", false
	}
	cut := len(rest)
	for range utf8.RuneCountInString(s.tail) {
		_, size := utf8.DecodeLastRuneInString(rest[:cut])
		if size == 0 {
			return "", false
		}
		cut -= size
	}
	if !strings.EqualFold(rest[cut:], s.tail) {
		return "", false
	}
	return filepath.Join(filepath.Dir(name), rest[:cut]+s.ext), true
}

// mayBeOne calls mark with the index of each of ds that may be one file with b.
// Which names are one file is the filesystem's to say: case, the two Unicode
// forms of a letter, ß and SS, and a directory reached through a symlink or by
// an absolute and a relative path all spell one file differently. Text decides
// only that one spelling is one file. When b and d are both on disk and could be
// looked up, os.SameFile answers, except that a kept lookup of d says "different"
// of a file that may no longer be at d's name, which is no answer. Nor is a
// lookup that fails. Otherwise d's source is asked, as it is on disk: b and d
// are one name exactly when b's name has d's shape and the source it would be
// named after (shape.source) is d's source's own directory entry. A tail that
// differs only in case is taken to match, which at worst gives an out_ file a
// longer name than it needed.
//
// It looks b up once for each shape among ds, not once for each of ds, and
// compares each answer with the sources of ds in memory (os.SameFile on two
// infos makes no system call): a batch's checks cost lookups per file, not per
// pair.
func (l lookup) mayBeOne(b *dest, ds []*dest, mark func(int)) {
	type asked struct {
		shape shape
		src   os.FileInfo
	}
	var memo []asked
	sourceOf := func(s shape) os.FileInfo {
		for _, a := range memo {
			if a.shape == s {
				return a.src
			}
		}
		var src os.FileInfo
		if p, ok := s.source(b.path); ok {
			src = l.entry(p)
		}
		memo = append(memo, asked{s, src})
		return src
	}
	for i, d := range ds {
		switch {
		case d.path == b.path:
		case d.file != nil && b.file != nil && os.SameFile(d.file, b.file):
		case d.file != nil && b.file != nil && !d.kept:
			continue // both on disk and looked up now: the filesystem has answered
		case d.src == nil:
			continue
		default:
			if src := sourceOf(d.shape); src == nil || !os.SameFile(src, d.src) {
				continue
			}
		}
		mark(i)
	}
}
