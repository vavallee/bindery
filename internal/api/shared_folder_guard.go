package api

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/vavallee/bindery/internal/importer"
)

// sharedFolderReason says why dir cannot be removed as one book's folder, or ""
// when it can. A book_files row may name a folder, and deleting the book then
// removes what is in it. That is right for a book folder and wrong for a folder
// shared with other books, which older versions could register (an author
// folder adopted from a loose Author/Title.m4b, a series folder of single file
// audiobooks, #4516). Nothing in such a row says which of the files are this
// book's, so a delete leaves them all and the DB row goes. A stranded file is
// recoverable and a deleted one is not.
//
// A folder is shared when:
//   - it is, or contains, a library root;
//   - the audio directly in it that no other book tracks is several books:
//     album tags that differ, or, when the tags do not settle it, file names
//     whose track stems differ (importer.AudioFilesAreOneBook). One album on
//     every file means one book however the chapters are named;
//   - it holds two or more non-disc subfolders that each hold a book nobody
//     else tracks, and no other book's tracked file below it says it is a
//     deliberate box set (a series folder of book folders);
//   - it sits directly under a library root, where the standard layout puts
//     the author, and a subfolder holds another book's tracked file, an ebook
//     container, or audio of another album than the loose audio.
//
// Failure directions. Untagged named chapters directly in a folder, with no
// album tag on any file, read as several books and the delete leaves them
// (a stranded file, recoverable). Untagged audio in a single subfolder of an
// author folder, with nothing else to show it is another book, is not seen and
// goes with the folder (the deleted book's row named that folder).
//
// Extras folders (a PDF or text file) and disc folders never count.
// Folders deeper down may hold one nested book folder, and a box set keeps its
// nested books that another book tracks through the ownership guard.
func sharedFolderReason(ctx context.Context, roots *LibraryRoots, dir string, ownedByOther func(string) bool) string {
	dir = filepath.Clean(dir)
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved // the configured roots are symlink resolved too
	}
	configured := roots.Configured(ctx)
	firstLevel := false
	for _, r := range configured {
		r = filepath.Clean(r)
		if r == "" || r == "." {
			continue
		}
		if dir == r {
			return "it is a library root"
		}
		if strings.HasPrefix(r, dir+string(filepath.Separator)) {
			return "it contains the library root " + r
		}
		if filepath.Dir(dir) == r {
			firstLevel = true
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	var audio []string
	for _, e := range entries {
		if !e.IsDir() && importer.IsAudioTagFile(e.Name()) && !isOwned(ownedByOther, filepath.Join(dir, e.Name())) {
			audio = append(audio, filepath.Join(dir, e.Name()))
		}
	}
	if len(audio) > 1 {
		same, differ := importer.AudioAlbumVerdict(audio)
		switch {
		case differ:
			return "it holds the audio of several books (their album tags differ)"
		case same:
			// One album on every file: the files are one book's chapters,
			// whatever they are called.
		case !importer.AudioFilesAreOneBook(audio):
			return "it holds the audio of several books"
		}
	}
	// Subfolders that hold a book of their own. A disc folder is a part of this
	// book, and a folder with only a PDF or text file is an extras folder.
	var bookDirs []string
	ownedBelow, ebookBelow := false, false
	var below []string
	for _, e := range entries {
		if !e.IsDir() || importer.IsDiscFolderName(e.Name()) {
			continue
		}
		sub := filepath.Join(dir, e.Name())
		unowned, owned, ebook, subAudio := scanSubfolder(sub, ownedByOther)
		ownedBelow = ownedBelow || owned
		if unowned {
			bookDirs = append(bookDirs, sub)
			ebookBelow = ebookBelow || ebook
			below = append(below, subAudio...)
		}
	}
	if len(bookDirs) > 1 && !ownedBelow {
		return "it holds several book folders"
	}
	if firstLevel {
		// Directly under a root the standard layout puts the author, so another
		// book below it, tracked, an ebook, or audio of another album, makes it
		// an author folder.
		if ownedBelow {
			return "it is an author folder holding other books"
		}
		if len(bookDirs) > 0 && ebookBelow {
			return "it is an author folder holding other books"
		}
		if len(bookDirs) > 0 && len(audio) > 0 {
			if _, differ := importer.AudioAlbumVerdict(append(append([]string{}, audio[:1]...), below...)); differ {
				return "it is an author folder holding other books"
			}
		}
	}
	return ""
}

// scanSubfolder walks dir, skipping disc folders, and reports whether it holds
// a book file nobody else owns (unowned), one another book tracks (owned),
// whether an unowned ebook container is among them, and the unowned audio.
func scanSubfolder(dir string, ownedByOther func(string) bool) (unowned, owned, ebook bool, audio []string) {
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() || !importer.IsBookUnitFile(d.Name()) {
			return nil
		}
		if isOwned(ownedByOther, p) {
			owned = true
			return nil
		}
		unowned = true
		if importer.IsAudioTagFile(d.Name()) {
			audio = append(audio, p)
		} else {
			ebook = true
		}
		return nil
	})
	return
}

// isOwned reports whether another book tracks p. A file another book tracks is
// kept by the ownership guard and so does not make the folder shared in the
// sense that matters here: the delete only reaches what nobody else owns.
func isOwned(ownedByOther func(string) bool, p string) bool {
	return ownedByOther != nil && ownedByOther(p)
}
