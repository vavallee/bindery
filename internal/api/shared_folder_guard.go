package api

import (
	"context"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/vavallee/bindery/internal/importer"
	"github.com/vavallee/bindery/internal/models"
)

// sharedFolderReason says why dir cannot be removed as one book's folder, or ""
// when everything in it is one book's files (#4555).
//
// A book_files row may name a folder, and deleting the book then removes what
// is in it: every book file the book does not share with another row, and then
// every other file too (removeBookDirScoped pass 2). Older versions registered
// an author folder (adopted from a loose Author/Title.m4b) or a series folder
// of single file audiobooks as one book's folder, so that delete could take
// other books' files. A row cannot say which files in its folder are its
// book's, and tags and file names cannot tell a book in tracks from several
// books ("Saga 1.mp3", "Saga 2.mp3"). So this rule reads neither. It keeps the
// folder unless every file in it is accounted for as one book's:
//
//   - it is, or contains, a configured library root;
//   - it holds no book file at all, or more than one audio file, or more than
//     one ebook file, anywhere below it;
//   - it holds an audiobook and an ebook whose names (without the extension,
//     ignoring case) differ;
//   - it holds book files both directly in it and in a subfolder, or in more
//     than one subfolder;
//   - it holds any file that is not a book file and not one of this book's
//     sidecars (see isOwnSidecar), whatever its type: another book's cover, a
//     scan, an extensionless file, a book in a format Bindery does not track;
//   - it cannot be read.
//
// Anything uncertain means keep. The cost is stated, not hidden: a book of
// several audio files (numbered mp3 tracks, disc folders) is kept too, and so
// is a book with its epub and mobi, or with a booklet pdf. The book's own rows
// still go: a file the book tracks by path is removed through that row, and
// the folder row only leaves the files in place. A kept file can be adopted
// again, a deleted one cannot.
func sharedFolderReason(ctx context.Context, roots *LibraryRoots, dir string) string {
	dir = filepath.Clean(dir)
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved // the configured roots are symlink resolved too
	}
	for _, r := range roots.Configured(ctx) {
		r = filepath.Clean(r)
		if r == "" || r == "." {
			continue
		}
		if resolved, err := filepath.EvalSymlinks(r); err == nil {
			r = resolved
		}
		if dir == r {
			return "it is a library root"
		}
		if strings.HasPrefix(r, dir+string(filepath.Separator)) {
			return "it contains the library root " + r
		}
	}

	var audio, ebooks []string
	top := 0
	subdirs := map[string]struct{}{}
	stemsIn := map[string]map[string]struct{}{} // directory -> book file stems in it
	type otherFile struct{ dir, name string }
	var others []otherFile
	reason := ""
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			reason = "it cannot be read"
			return fs.SkipAll
		}
		if d.IsDir() {
			return nil
		}
		name := d.Name()
		if isJunkFile(name) {
			return nil
		}
		isAudio := isAudioName(name)
		if !isAudio && !models.IsCalibreBookFilePath(name) {
			others = append(others, otherFile{filepath.Dir(p), name})
			return nil
		}
		if isAudio {
			audio = append(audio, name)
		} else {
			ebooks = append(ebooks, name)
		}
		if stemsIn[filepath.Dir(p)] == nil {
			stemsIn[filepath.Dir(p)] = map[string]struct{}{}
		}
		stemsIn[filepath.Dir(p)][strings.ToLower(strings.TrimSuffix(name, filepath.Ext(name)))] = struct{}{}
		rel, relErr := filepath.Rel(dir, p)
		if relErr != nil {
			reason = "it cannot be read"
			return fs.SkipAll
		}
		if first, _, nested := strings.Cut(rel, string(filepath.Separator)); nested {
			subdirs[first] = struct{}{}
		} else {
			top++
		}
		switch {
		case len(audio) > 1:
			reason = "it holds more than one audio file"
		case len(ebooks) > 1:
			reason = "it holds more than one ebook file"
		case len(subdirs) > 1:
			reason = "it holds book files in several subfolders"
		case top > 0 && len(subdirs) > 0:
			reason = "it holds book files both directly and in a subfolder"
		}
		if reason != "" {
			return fs.SkipAll
		}
		return nil
	})
	if reason != "" {
		return reason
	}
	if len(audio)+len(ebooks) == 0 {
		return "it holds no book file"
	}
	if len(audio) == 1 && len(ebooks) == 1 && !sameStem(audio[0], ebooks[0]) {
		return "it holds an audiobook and an ebook with different names"
	}
	for _, o := range others {
		stems := stemsIn[o.dir]
		if o.dir == dir {
			// The registered folder's own sidecars may carry its name
			// ("Audio Only.cue" in "Audio Only") with the tracks in a disc folder.
			stems = map[string]struct{}{strings.ToLower(filepath.Base(dir)): {}}
			for k := range stemsIn[dir] {
				stems[k] = struct{}{}
			}
		}
		if !isOwnSidecar(o.name, stems, holdsBook(stemsIn, o.dir)) {
			return "it holds a file that is not a book file or this book's cover or metadata: " + o.name
		}
	}
	return ""
}

// audioNames is every audio extension the guard counts as a book file, wider
// than the set Bindery tracks: a file in one of these is somebody's audiobook,
// whether or not Bindery imports it.
var audioNames = map[string]bool{
	".mp3": true, ".m4a": true, ".m4b": true, ".m4p": true, ".mp4": true, ".aac": true,
	".flac": true, ".ogg": true, ".oga": true, ".opus": true, ".wma": true, ".wav": true,
	".wv": true, ".ape": true, ".mpc": true, ".mka": true, ".aiff": true, ".aif": true,
	".aifc": true, ".aax": true, ".aaxc": true, ".3gp": true, ".webm": true, ".mp2": true,
	".amr": true, ".dsf": true, ".dff": true, ".tta": true, ".spx": true, ".au": true,
	".caf": true, ".m4r": true, ".ac3": true, ".dts": true, ".weba": true, ".mogg": true,
}

func isAudioName(name string) bool {
	return audioNames[strings.ToLower(filepath.Ext(name))] || importer.IsAudioFile(name) || importer.IsAudioTagFile(name)
}

// isJunkFile reports operating system litter that is never a book's content:
// macOS AppleDouble files (._Title.m4b, written beside files on SMB and NFS
// shares), .DS_Store, Thumbs.db and desktop.ini. They do not count and do not
// keep a folder.
func isJunkFile(name string) bool {
	switch strings.ToLower(name) {
	case ".ds_store", "thumbs.db", "desktop.ini":
		return true
	}
	return strings.HasPrefix(name, "._")
}

// sidecarExts are the extensions of a file that may carry a book's name:
// artwork and metadata beside it. Only with the same stem as a book file in
// the same directory does one count as this book's.
var sidecarExts = map[string]bool{
	".jpg": true, ".jpeg": true, ".png": true, ".webp": true, ".gif": true,
	".nfo": true, ".cue": true, ".opf": true,
}

// sidecarNames are the fixed names Bindery and common tools use for a folder's
// cover and metadata (importer folderCoverNames and the OPF sidecar).
var sidecarNames = map[string]bool{
	"cover.jpg": true, "cover.jpeg": true, "cover.png": true,
	"folder.jpg": true, "folder.jpeg": true, "folder.png": true,
	"metadata.opf": true,
}

// holdsBook reports whether dir, or a folder below it, holds a counted book
// file. A cover is accounted for only on the way down to a book: a cover in a
// sibling folder with no book beside it or below it is not this book's.
func holdsBook(stemsIn map[string]map[string]struct{}, dir string) bool {
	for d := range stemsIn {
		if d == dir || strings.HasPrefix(d, dir+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// isOwnSidecar reports whether name, a file that is not a book file, is this
// book's cover or metadata: a fixed sidecar name in a folder that holds or
// leads to a book (onBookPath), or a sidecar extension with a stem in stems,
// the stems of the book files in the same directory.
func isOwnSidecar(name string, stems map[string]struct{}, onBookPath bool) bool {
	lower := strings.ToLower(name)
	if sidecarNames[lower] {
		return onBookPath
	}
	ext := filepath.Ext(lower)
	if !sidecarExts[ext] {
		return false
	}
	_, ok := stems[strings.TrimSuffix(lower, ext)]
	return ok
}

// sameStem reports whether two file names are equal once the extension is
// dropped and case is ignored.
func sameStem(a, b string) bool {
	return strings.EqualFold(strings.TrimSuffix(a, filepath.Ext(a)), strings.TrimSuffix(b, filepath.Ext(b)))
}

// sharedFolderGuard reports, and logs, that p is a directory the delete must
// leave alone (see sharedFolderReason). A path that is not a directory is never
// guarded here.
func sharedFolderGuard(ctx context.Context, roots *LibraryRoots, p string, logFields []any) bool {
	if info, err := os.Stat(p); err != nil || !info.IsDir() {
		return false
	}
	reason := sharedFolderReason(ctx, roots, p)
	if reason == "" {
		return false
	}
	fields := append([]any{"path", p, "operation", "book_file_delete", "reason", reason}, logFields...)
	slog.Warn("book delete: the book is deleted but its registered folder and every file in it stay on disk, because the folder may hold other books; they appear under Import, In your library after a scan, or delete them by hand on the host", fields...)
	return true
}
