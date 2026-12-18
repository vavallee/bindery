package importer

import "path/filepath"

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
