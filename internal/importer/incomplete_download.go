package importer

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/vavallee/bindery/internal/models"
)

// A torrent client can call a download complete while files it lists are not on
// disk (#4361): rdt-client can mark a torrent complete without fetching all of
// it, for one. The importer drops missing files from the list, so a part
// audiobook was imported and marked imported. Audio files are the parts of one
// book, so every one the client was asked to download has to be there. Ebook
// files in one download are alternative formats and are not held to this.

// torrentFile is the minimal shape resolveTorrentFiles consumes; it matches
// transmission.File / qbittorrent.File / deluge.File / rtorrent.File without taking a
// dependency on any of them. Each downloader's File type is converted to
// []torrentFile at the call site.
type torrentFile struct {
	Name string
	Size int64
	// Skipped means the client was told not to download the file.
	Skipped bool
}

// resolveTorrentFiles maps a downloader's per-torrent file list onto absolute
// Bindery-side book-file paths. For each file:
//
//  1. Join the client's save path with the file's relative name, producing
//     the path the download client sees on its filesystem.
//  2. Apply the download-client's PathRemap (and the global scanner remapper
//     when no client-level rule matches) so Bindery sees the file at its
//     local mount point. This is the same helper checkXxxDownloads already
//     uses for the per-torrent downloadPath, so a single shared rule covers
//     both the parent dir and the files inside it.
//  3. Filter to book files via IsBookFile to match what the legacy
//     filepath.Walk path produced.
//
// Files with empty or path-traversing names ("..", absolute paths) are
// rejected and logged at WARN; they shouldn't reach here from a sane client
// response and treating them as legitimate could resolve outside the
// download root.
//
// The Bindery-side absolute path is returned with filepath.Clean applied so
// downstream code (cleanupMovedSources, alreadyImportedPath) compares clean
// forms consistently.
func (s *Scanner) resolveTorrentFiles(client *models.DownloadClient, clientSavePath string, files []torrentFile) []string {
	return s.resolveTorrentFilesWithContentFallback(client, clientSavePath, "", files)
}

// dropDeselected removes from paths the files the client was told not to
// download that are not on this host: they are absent on purpose. skipped holds
// the paths of the deselected files.
//
// Priority is ignored when every listed file is deselected, since it then says
// nothing: rdt-client with AllDebrid reports priority 0 for files it did
// download. It is also ignored when nothing would be left, because an empty
// list makes the importer walk the download folder instead (#903).
func dropDeselected(paths, skipped []string, files []torrentFile) []string {
	if !slices.ContainsFunc(files, func(f torrentFile) bool { return !f.Skipped }) {
		return paths
	}
	kept := make([]string, 0, len(paths))
	for _, p := range paths {
		if !slices.Contains(skipped, p) || pathOnHost(p) {
			kept = append(kept, p)
		}
	}
	if len(kept) == 0 {
		return paths
	}
	return kept
}

// incompleteDownloadPrefix starts the message of a download held back because
// part of it is missing. It is how a later retry recognises its own message.
const incompleteDownloadPrefix = "incomplete download: "

// incompleteDownloadReason says why the download client's file list must not be
// imported yet, or "" when it may be. It holds the import only when some listed
// files are on this host and some audio files are not: with nothing on disk the
// ordinary missing path handling applies, including the already in library
// check (#769). A book that already has an audiobook is left to the importer's
// idempotency guard, which places nothing: that is how a move interrupted after
// placing the book gets closed out.
func (s *Scanner) incompleteDownloadReason(ctx context.Context, dl *models.Download, files []string) string {
	var audio, present int
	var missing []string
	for _, f := range files {
		onHost := pathOnHost(f)
		if onHost {
			present++
		}
		if models.IsAudioPath(f) {
			audio++
			if !onHost {
				missing = append(missing, f)
			}
		}
	}
	if len(missing) == 0 || present == 0 {
		return ""
	}
	if dl.BookID != nil {
		book, err := s.books.GetByID(ctx, *dl.BookID)
		if err == nil && book != nil && s.importedFormatPath(ctx, book, models.MediaTypeAudiobook) != "" {
			return ""
		}
	}
	return fmt.Sprintf("%s%d of %d audio files the download client lists are not on this host (first: %s). Nothing was imported. Bindery imports the book once they are all there: finish the download in the client, or set PathRemap on the download client if the paths differ. To import only the files you have, use manual import.",
		incompleteDownloadPrefix, len(missing), audio, missing[0])
}

// retryWorthwhile reports whether a failed import should be attempted again
// now. An incomplete download waits on the skip streak without spending retry
// attempts, except for one attempt that records why when the row does not say
// so yet (an earlier failure for another reason, or Retry import on the Queue
// page clearing the message).
func (s *Scanner) retryWorthwhile(ctx context.Context, dl *models.Download, downloadPath string, files []string) bool {
	if !importSourcePresent(downloadPath, files) {
		return false
	}
	return s.incompleteDownloadReason(ctx, dl, files) == "" || !strings.HasPrefix(dl.ErrorMessage, incompleteDownloadPrefix)
}

// skippedImportReason is the message a download is blocked with once its skip
// streak runs out.
func skippedImportReason(dl *models.Download, downloadPath string) string {
	if !strings.HasPrefix(dl.ErrorMessage, incompleteDownloadPrefix) {
		return importSourceGoneReason(downloadPath)
	}
	const waited = " Bindery stopped waiting after"
	reason, _, _ := strings.Cut(dl.ErrorMessage, waited)
	return fmt.Sprintf("%s%s %d checks. Use Retry import on the Queue page once the files are there, or grab another release from search.",
		reason, waited, importSkipLimit)
}
