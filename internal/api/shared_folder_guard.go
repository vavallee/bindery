package api

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"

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
		if reason := severalBooksInAudio(ctx, dir, audio, firstLevel); reason != "" {
			return reason
		}
	}
	// Subfolders that hold a book of their own. A disc or part folder is a part
	// of this book, and a folder with only a PDF or text file is an extras
	// folder.
	var bookDirs []string
	ownedBelow, ebookBelow := false, false
	for _, e := range entries {
		if !e.IsDir() || importer.IsDiscFolderName(e.Name()) {
			continue
		}
		sub := filepath.Join(dir, e.Name())
		unowned, owned, ebook := scanSubfolder(sub, ownedByOther)
		ownedBelow = ownedBelow || owned
		if unowned {
			bookDirs = append(bookDirs, sub)
			ebookBelow = ebookBelow || ebook
		}
	}
	if len(bookDirs) > 1 && !ownedBelow {
		return "it holds several book folders"
	}
	if len(bookDirs) > 0 && len(audio) > 0 {
		// Audio loose in the folder and a book in a subfolder: a book folder
		// does not hold both, an author or series folder does. This is the
		// shape adopting a loose Author/Title.m4b used to register.
		return "it holds loose audio and a book in a subfolder"
	}
	if firstLevel && len(bookDirs) > 0 && (ownedBelow || ebookBelow) {
		// Directly under a root the standard layout puts the author.
		return "it is an author folder holding other books"
	}
	return ""
}

// severalBooksInAudio decides whether two or more audio files directly in dir
// are several books. When unsure it says yes, because a wrong yes strands
// files the user can adopt and a wrong no deletes another book's files.
//
//   - Two or more single file containers (.m4b, .m4a) are several books,
//     whatever their tags say, because each is a whole book. A book split into
//     "Part 1" and "Part 2" m4b files cannot be told from a titled series
//     ("Saga - Part 1", "Dune Part 1"), so it is kept too.
//   - Different album tags are several books.
//   - One album on every file is one book only when the file names also agree
//     (importer.AudioFilesAreOneBook): the same stem once track numbers and
//     labels are removed. A shared album alone proves nothing, because a
//     series name or an author name is the album of every book in it. Named
//     chapters with no numbers ("Prologue.mp3", "The Road.mp3") are therefore
//     kept. Even then, an album equal to the name of the author level folder
//     (directly under a root) or of the folder above is an author or series
//     tag, and means several books. Residual gap: numbered files sharing a
//     stem and an album that matches neither folder name ("Saga 1.mp3",
//     "Saga 2.mp3", album "Saga", in a folder named otherwise) are removed.
//   - Without a shared album the names decide: stems that differ are several
//     books.
func severalBooksInAudio(ctx context.Context, dir string, audio []string, firstLevel bool) string {
	containers := 0
	for _, p := range audio {
		if importer.IsSingleFileContainer(p) {
			containers++
		}
	}
	if containers > 1 {
		return "it holds several single file audiobooks"
	}
	same, differ, album := verdictFor(ctx, dir, audio)
	switch {
	case differ:
		return "it holds the audio of several books (their album tags differ)"
	case same:
		if !importer.AudioFilesAreOneBook(audio) {
			return "its files share an album but have the names of different books"
		}
		if firstLevel && album == importer.NormalizeAlbum(filepath.Base(dir)) ||
			album == importer.NormalizeAlbum(filepath.Base(filepath.Dir(dir))) {
			return "its files carry the album of an author or series folder"
		}
		return ""
	case !importer.AudioFilesAreOneBook(audio):
		return "it holds the audio of several books"
	}
	return ""
}

// scanSubfolder walks dir, skipping disc folders, and reports whether it holds
// a book file nobody else owns (unowned), one another book tracks (owned),
// and whether an unowned ebook container is among them.
func scanSubfolder(dir string, ownedByOther func(string) bool) (unowned, owned, ebook bool) {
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
		if !importer.IsAudioTagFile(d.Name()) {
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

// folderVerdicts caches the album verdict of folders for the length of one bulk
// delete, so removing 300 books of one author does not read the same tags 300
// times. Only the tag reading is cached, never the decision, which depends on
// rows the bulk delete is removing.
type folderVerdicts struct {
	mu sync.Mutex
	m  map[string]albumVerdict
}

type albumVerdict struct {
	same, differ bool
	album        string
}

type folderVerdictsKey struct{}

// withFolderVerdicts returns ctx carrying a verdict cache.
func withFolderVerdicts(ctx context.Context) context.Context {
	return context.WithValue(ctx, folderVerdictsKey{}, &folderVerdicts{m: make(map[string]albumVerdict)})
}

func verdictFor(ctx context.Context, dir string, audio []string) (same, differ bool, album string) {
	c, _ := ctx.Value(folderVerdictsKey{}).(*folderVerdicts)
	// Keyed by the files read, not just the folder: a file another book owns
	// is left out of the set, and the set changes as a bulk delete goes on.
	key := dir + "\x00" + strings.Join(audio, "\x00")
	if c != nil {
		c.mu.Lock()
		v, ok := c.m[key]
		c.mu.Unlock()
		if ok {
			return v.same, v.differ, v.album
		}
	}
	same, differ, album = importer.AudioAlbumVerdict(ctx, audio)
	if c != nil && ctx.Err() == nil {
		c.mu.Lock()
		c.m[key] = albumVerdict{same, differ, album}
		c.mu.Unlock()
	}
	return
}
