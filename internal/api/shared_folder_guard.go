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
// when it provably holds the files of one book only (#4555).
//
// A book_files row may name a folder, and deleting the book then removes what
// is in it. Older versions registered an author folder (adopted from a loose
// Author/Title.m4b) or a series folder of single file audiobooks as one book's
// folder, so that delete could take other books' files. A row cannot say which
// files in its folder are its book's, and tags and file names cannot tell a
// book split into tracks from several books ("Saga 1.mp3", "Saga 2.mp3"). So
// this rule reads neither. It keeps the folder unless the book files in it
// are, by count and place alone, one book:
//
//   - it is, or contains, a configured library root;
//   - it holds more than one audio file anywhere below it;
//   - it holds more than one ebook file anywhere below it;
//   - it holds both an audio file and an ebook whose names (without the
//     extension, ignoring case) differ;
//   - it holds book files directly in it and also in a subfolder;
//   - it holds book files in more than one subfolder;
//   - it cannot be read.
//
// The cost is stated, not hidden: a book of several audio files (numbered mp3
// tracks, disc folders) is kept too. Its own rows still go: a file the book
// tracks by path is removed through that row, and the folder row only leaves
// the files in place. A kept file can be adopted again, a deleted one cannot.
//
// Sidecars (cover art, .opf, .nfo) are not book files and never count.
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
		isAudio := importer.IsAudioFile(name) || importer.IsAudioTagFile(name)
		if !isAudio && !models.IsCalibreBookFilePath(name) {
			return nil
		}
		if isAudio {
			audio = append(audio, name)
		} else {
			ebooks = append(ebooks, name)
		}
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
	if len(audio) == 1 && len(ebooks) == 1 && !sameStem(audio[0], ebooks[0]) {
		return "it holds an audiobook and an ebook with different names"
	}
	return ""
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
