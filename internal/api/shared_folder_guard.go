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
//   - the audio directly in it that no other book tracks is several books
//     (importer.AudioFilesAreOneBook);
//   - it sits directly under a library root, where the standard layout puts
//     the author, and holds another folder with book files that is not a disc
//     folder of this book.
//
// Folders deeper down may hold nested book folders (a box set), and those are
// still removed with the box set: the ownership guard keeps the ones another
// book tracks.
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
			audio = append(audio, e.Name())
		}
	}
	if !importer.AudioFilesAreOneBook(audio) {
		return "it holds the audio of several books"
	}
	if firstLevel {
		for _, e := range entries {
			if !e.IsDir() || importer.IsDiscFolderName(e.Name()) {
				continue
			}
			if holdsBookFile(filepath.Join(dir, e.Name()), ownedByOther) {
				return "it is an author folder holding other books"
			}
		}
	}
	return ""
}

// isOwned reports whether another book tracks p. A file another book tracks is
// kept by the ownership guard and so does not make the folder shared in the
// sense that matters here: the delete only reaches what nobody else owns.
func isOwned(ownedByOther func(string) bool, p string) bool {
	return ownedByOther != nil && ownedByOther(p)
}

// holdsBookFile reports whether a book file nobody else owns sits below dir.
func holdsBookFile(dir string, ownedByOther func(string) bool) bool {
	found := false
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || found {
			return filepath.SkipAll
		}
		if !d.IsDir() && importer.IsBookFile(d.Name()) && !isOwned(ownedByOther, p) {
			found = true
			return filepath.SkipAll
		}
		return nil
	})
	return found
}
