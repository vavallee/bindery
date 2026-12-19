package importer

import (
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// downloadArtifactExts are download-client receipt and repair files that ride
// along in a completed job folder but have no business in the library: the
// queued .nzb itself, PAR2 repair volumes, and scene checksum/description
// sidecars (#1542). Directory placements (hardlink, copy, move) skip them so
// a usenet job's receipts never land next to the imported media. Deliberately
// NOT included: .nfo, cover art, .cue, booklets — files some users want kept.
var downloadArtifactExts = map[string]bool{
	".nzb": true, ".par2": true, ".sfv": true, ".srr": true, ".srs": true, ".diz": true,
	// Left in a usenet job folder once its ZIP files were extracted (#4131).
	zipExtractedMarker: true,
}

// isDownloadArtifact reports whether name has a download-artifact extension
// (case-insensitive). PAR2 volumes like "x.vol01+02.par2" resolve to ".par2"
// via filepath.Ext, so they are covered without special-casing.
func isDownloadArtifact(name string) bool {
	return isReceiptOrRepairFile(name) || isArchivePart(name)
}

// archiveVolumeRe matches the volumes of a RAR set: "x.rar", which covers the
// RAR 5 "x.part1.rar" naming, and the RAR 4 overflow volumes "x.r00" to
// "x.r99", then "x.s00" onwards. It also matches a ZIP ("x.zip") and a 7z
// ("x.7z", and the split "x.7z.001") archive (#4131). ".cbz" and ".epub" are
// book files and do not match.
var archiveVolumeRe = regexp.MustCompile(`(?i)\.(rar|[rs][0-9]{2}|zip|7z(\.[0-9]{3})?)$`)

// archiveKind names the archive format of a volume's file name: "ZIP", "7z" or
// "RAR".
func archiveKind(name string) string {
	lower := strings.ToLower(name)
	switch {
	case strings.HasSuffix(lower, ".zip"):
		return "ZIP"
	case strings.HasSuffix(lower, ".7z") || strings.Contains(lower, ".7z."):
		return "7z"
	}
	return "RAR"
}

// archiveWaitMessage is what a download that holds only an archive says it is
// waiting for. A RAR or 7z set needs an unpacker; a ZIP is extracted by Bindery
// itself when it may, so note says why it still is one (extraction is off, the
// download is not a usenet one, and so on) and what the extraction did.
func archiveWaitMessage(archive, dir, note string) string {
	base := filepath.Base(archive)
	var msg string
	switch archiveKind(base) {
	case "ZIP":
		msg = fmt.Sprintf("waiting for %s to be extracted: this download holds only an archive (ZIP).", base)
	case "7z":
		msg = fmt.Sprintf("waiting for %s to be extracted: this download holds only an archive (7z), and Bindery does not unpack archives.", base)
	default:
		msg = fmt.Sprintf("waiting for %s to be extracted: this download holds only an archive, and Bindery does not unpack archives.", base)
	}
	if note != "" {
		msg += " " + note
	}
	return msg + fmt.Sprintf(" An unpacker such as unpackerr has to extract it into %q; the import runs once the files are there.", dir)
}

// isArchivePart reports whether name is a volume of a RAR set, or a ZIP or 7z
// archive. Bindery does not unpack RAR or 7z (#3203, #4131): a release packed as one
// waits for an unpacker
// such as unpackerr to extract it into the download's folder, and once it has,
// the volumes are kept out of the library by copy and hardlink placements, like
// the other download artifacts, and stay with the client. A move of a whole
// folder carries them along instead (a moved torrent cannot seed anyway), and a
// per-file move leaves them in the download folder. The name is all it looks
// at; no archive is opened.
func isArchivePart(name string) bool {
	return archiveVolumeRe.MatchString(name)
}

// archiveAwaitingExtraction reports the first volume of the RAR set under dir
// when dir holds one and no book file yet: a release packed as an archive
// that nothing has extracted. Empty when dir holds a book file, no archive,
// or cannot be read. It stops at the first book file it finds.
//
// An ebook file under MinPlausibleEbookBytes does not count as a book file: a
// notes or link .txt shipped beside the volumes would otherwise end the wait,
// and the import would be blocked as tiny before an unpacker ran (#3232). The
// size comes from the walk's own directory entry, so no path is statted again.
//
// The first volume is the one an unpacker opens: "x.rar" in the RAR 4 naming,
// "x.part1.rar" in RAR 5. Both are the first ".rar" in walk order (".part1."
// sorts before ".part10."); ".r00" sorts before ".rar", so a ".rar" volume
// wins over an earlier ".rNN" one.
func archiveAwaitingExtraction(dir string) string {
	archive, firstRar := "", ""
	errBookFound := errors.New("book file found")
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil
		}
		if IsBookFile(path) {
			// An entry whose size cannot be read counts as a book, as before.
			if info, infoErr := d.Info(); infoErr != nil || !TooSmallToBeABook(path, info.Size()) {
				return errBookFound
			}
			return nil
		}
		if isArchivePart(d.Name()) {
			if archive == "" {
				archive = path
			}
			if firstRar == "" && strings.EqualFold(filepath.Ext(d.Name()), ".rar") {
				firstRar = path
			}
		}
		return nil
	})
	if errors.Is(err, errBookFound) {
		return ""
	}
	if firstRar != "" {
		return firstRar
	}
	return archive
}

// isReceiptOrRepairFile reports whether name has one of the receipt or repair
// extensions in downloadArtifactExts. Unlike isDownloadArtifact it does not
// count archive volumes: copy and hardlink placements keep those out of the
// library, but a move takes the folder whole, so a sweep of it must never
// delete them.
func isReceiptOrRepairFile(name string) bool {
	return downloadArtifactExts[strings.ToLower(filepath.Ext(name))]
}

// removeDownloadArtifacts deletes receipt and repair files (not archive
// volumes, see isReceiptOrRepairFile) anywhere under dir. Used after the download move's
// same-filesystem rename fast path, which moves the job folder wholesale (a
// rename cannot filter); the copy-based paths skip the receipt and repair files
// at placement time instead. Archive volumes are never removed. Best-effort: a receipt that cannot be removed is not worth
// failing an otherwise-successful import over.
func removeDownloadArtifacts(dir string) {
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.Type().IsRegular() && isReceiptOrRepairFile(d.Name()) {
			if rmErr := os.Remove(path); rmErr != nil {
				slog.Warn("could not remove download artifact from imported folder", "path", path, "error", rmErr)
			}
		}
		return nil
	})
}
