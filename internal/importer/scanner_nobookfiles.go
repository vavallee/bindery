package importer

import (
	"context"
	"log/slog"

	"github.com/vavallee/bindery/internal/models"
)

// blockTorrentWithoutBookFiles blocks a download whose client lists its files
// and none is a book or audio file, such as a release packed as a RAR, and
// reports whether it did. Every discovery in tryImportInternal reads an empty
// list as no list and walks downloadPath; unless that is the torrent's own
// folder it is the client's save path, shared with other downloads, so the
// walk imported their books as this one. A Transmission download path is
// always the shared save path.
func (s *Scanner) blockTorrentWithoutBookFiles(ctx context.Context, dl *models.Download, downloadPath string, explicitFiles []string) bool {
	if explicitFiles == nil || len(explicitFiles) > 0 || isTorrentOwnFolder(ctx) || isManualImport(ctx) {
		return false
	}
	slog.Warn("import: the download client lists no book or audio file for this torrent; its shared download folder is not searched",
		"title", dl.Title, "path", downloadPath)
	// importPending cannot go straight to blocked.
	s.updateDownloadStatus(ctx, dl.ID, models.StateImporting)
	s.failImport(ctx, dl, models.StateImportBlocked,
		"no book files in this torrent: the download client lists no book or audio file in it, as when a release is packed as an archive. Bindery imports only the files the client lists for a torrent, so nothing was imported. Extract the book and use manual import, or grab another release.")
	return true
}
