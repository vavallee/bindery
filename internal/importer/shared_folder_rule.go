package importer

import (
	"context"
	"path/filepath"
	"strings"
)

// AudioFilesAreOneBook reports whether audio files that sit in one folder are
// the parts of a single audiobook. They are when their names, with the track
// numbers and labels removed (audioTrackStem), agree: "Alpha - Part 01.mp3",
// "Alpha CD2.mp3" and a bare "03.mp3" are one book, "Alpha.m4b" and "Beta.m4b"
// are two. A series folder of single file audiobooks (Author/Series/One.m4b,
// Two.m4b) is the case this exists for: the folder holds several books, so it
// stands for none of them.
//
// Known limit: names that differ only by a number ("Saga 1.m4b", "Saga 2.m4b")
// or that all start with their number ("01 - Foo.m4b", "02 - Bar.m4b") share
// an empty or equal stem and read as parts of one book, as they did before.
func AudioFilesAreOneBook(paths []string) bool {
	stem := ""
	for _, p := range paths {
		s := audioTrackStem(p)
		if s == "" {
			continue
		}
		if stem == "" {
			stem = s
		} else if s != stem {
			return false
		}
	}
	return true
}

// AudioFolderIsBook reports whether folder may be recorded as one audiobook's
// path, given the audio files known to be directly in it (or in its disc
// folders) and the library root it sits under ("" when unknown).
//
// A folder is a book only when its audio is the parts of one book. A folder
// directly under a root is an author folder in the standard layout, so a lone
// loose file there is that author's file, never a book folder: it needs at
// least two files that are parts of one book (Title/01.mp3, 02.mp3).
func AudioFolderIsBook(folder string, members []string, root string) bool {
	if root != "" && filepath.Clean(filepath.Dir(folder)) == filepath.Clean(root) && len(members) < 2 {
		return false
	}
	return AudioFilesAreOneBook(members)
}

// audioByFolder lists the audio files of each folder, keyed by the folder's
// path with separators cleaned. Used to ask AudioFilesAreOneBook of a folder
// the scan has walked.
func audioByFolder(files []string, isAudio func(string) bool) map[string][]string {
	out := make(map[string][]string)
	for _, f := range files {
		if !isAudio(f) {
			continue
		}
		dir := filepath.Clean(filepath.Dir(f))
		out[dir] = append(out[dir], f)
	}
	return out
}

// IsSingleFileContainer reports whether name is an audio container that holds
// a whole book in one file (.m4b, .m4a). A chapter per file book is mp3, flac,
// ogg or opus, so two of these in one folder are two books.
func IsSingleFileContainer(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".m4b", ".m4a":
		return true
	}
	return false
}

// AudioAlbumVerdict reads the album tag of each audio file, stopping at the
// second distinct album or when ctx ends. Audiobook rips set it to the book's
// title on every file of the book. same is true when every file carries the
// same album (returned as album, normalised), differ when two files carry
// different albums. When any file has no readable album and the readable ones
// agree, neither is true.
//
// An album that is shared says little: a series name or the author's name is
// the album of every book in it. Callers must not read same as proof of one
// book without other evidence.
func AudioAlbumVerdict(ctx context.Context, paths []string) (same, differ bool, album string) {
	tagged := 0
	for _, p := range paths {
		if ctx.Err() != nil {
			return false, false, ""
		}
		tags, err := ReadAudioTags(p)
		if err != nil {
			continue
		}
		a := normalizeTitle(tags.Album)
		if a == "" {
			continue
		}
		if album != "" && a != album {
			return false, true, ""
		}
		album = a
		tagged++
	}
	if album != "" && tagged == len(paths) {
		return true, false, album
	}
	return false, false, ""
}

// NormalizeAlbum is the form AudioAlbumVerdict returns an album in, for
// comparing it with a folder name.
func NormalizeAlbum(s string) string { return normalizeTitle(s) }

// IsBookUnitFile reports whether name could be a book of its own: an audio
// file, or an ebook container. A PDF, text or comic archive beside a book is a
// supplement and does not count.
func IsBookUnitFile(name string) bool {
	return IsBookFile(name) && !supplementClassExts[strings.ToLower(filepath.Ext(name))]
}

// SingleFileContainersAreParts reports whether several .m4b or .m4a files are
// the labelled parts of one book ("Road - Part 1.m4b", "Road - Part 2.m4b"):
// one shared stem, and a part, disc, cd or chapter label on every name. Bare
// numbers ("Saga 1.m4b", "Saga 2.m4b") are not labels, since a numbered series
// is named the same way.
func SingleFileContainersAreParts(paths []string) bool {
	stem := ""
	for _, p := range paths {
		name := trackWordGlueRe.ReplaceAllString(strings.TrimSuffix(filepath.Base(p), filepath.Ext(p)), "$1 $2")
		if !trackWordRe.MatchString(name) {
			return false
		}
		s := audioTrackStem(p)
		if s == "" || (stem != "" && s != stem) {
			return false
		}
		stem = s
	}
	return true
}
