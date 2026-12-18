package importer

import (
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

// AudioAlbumVerdict reads the album tag of each audio file. Audiobook rips set
// it to the book's title on every file of the book, so it separates one book's
// named chapters ("Prologue.mp3", "The Road.mp3") from several books' single
// file audiobooks. same is true when every file carries the same album, and
// differ when at least two files carry different albums. When any file has no
// readable album and the readable ones agree, neither is true: the tags say
// nothing and the caller decides from the file names.
func AudioAlbumVerdict(paths []string) (same, differ bool) {
	albums := make(map[string]bool)
	tagged := 0
	for _, p := range paths {
		tags, err := ReadAudioTags(p)
		if err != nil {
			continue
		}
		if a := normalizeTitle(tags.Album); a != "" {
			albums[a] = true
			tagged++
		}
	}
	switch {
	case len(albums) > 1:
		return false, true
	case len(albums) == 1 && tagged == len(paths):
		return true, false
	}
	return false, false
}

// IsBookUnitFile reports whether name could be a book of its own: an audio
// file, or an ebook container. A PDF, text or comic archive beside a book is a
// supplement and does not count.
func IsBookUnitFile(name string) bool {
	return IsBookFile(name) && !supplementClassExts[strings.ToLower(filepath.Ext(name))]
}
