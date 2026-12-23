package importer

import (
	"context"

	"github.com/vavallee/bindery/internal/models"
)

// uploadedEPUBKey marks a context as carrying a browser upload. Its value is
// true when the staged file must be copied straight into the library, false
// when external mode hands it to a drop folder like any other import.
type uploadedEPUBKey struct{}

// BookHasEbook reports whether the book already has an ebook file on disk. The
// upload handler calls it before reading the request body, so a refusal costs
// no upload.
func (s *Scanner) BookHasEbook(ctx context.Context, book *models.Book) bool {
	return s.alreadyImportedFormat(ctx, book, models.MediaTypeEbook)
}

// ImportUploadedEPUB places a user's staged EPUB for one book. It returns
// false when another import has already filled the ebook slot.
//
// In external mode with an ebook drop folder the file is handed off to that
// folder like a Manual Import, and the download is left in StateImportExternal
// for the library scan to reconcile. In every other mode the staged file is
// copied straight into the library: a staged temporary file cannot be linked
// across devices or moved, and without a drop folder there is nowhere else to
// hand it to.
func (s *Scanner) ImportUploadedEPUB(ctx context.Context, dl *models.Download, path string) bool {
	defer s.lockManualBook(dl)()
	if s.isBookAlreadyImported(ctx, dl, models.MediaTypeEbook) {
		return false
	}
	handOff := s.configuredImportModeFor(ctx, models.MediaTypeEbook) == "external" &&
		s.dropFolderFor(ctx, models.MediaTypeEbook) != ""
	ctx = context.WithValue(withManualImport(ctx), uploadedEPUBKey{}, !handOff)
	s.tryImportInternal(ctx, dl, path, "", "", models.MediaTypeEbook, nil, nil)
	return true
}

// uploadImportMode returns the mode a browser upload imports with. A staged
// upload is temporary and explicitly targets one book, so unless it is being
// handed to an external drop folder it is copied directly: the staged file is
// never moved or linked across devices.
func uploadImportMode(ctx context.Context, configured string) string {
	if copyUpload, _ := ctx.Value(uploadedEPUBKey{}).(bool); copyUpload {
		return "copy"
	}
	return configured
}

// markUploadProvenance records on an import history payload that the file came
// from a browser upload.
func markUploadProvenance(ctx context.Context, data map[string]any) {
	if ctx.Value(uploadedEPUBKey{}) != nil {
		data["importMethod"] = "browser-upload"
	}
}

// isBrowserUpload reports whether ctx carries a browser upload.
func isBrowserUpload(ctx context.Context) bool {
	return ctx.Value(uploadedEPUBKey{}) != nil
}

// uploadDropLinkMode returns the placement a browser upload uses in a drop
// folder. The staged file is created private (mode 0600) and deleted when the
// request ends, so it is always copied: a hardlink would keep the private mode
// and an ingesting tool running as another user could not read the file.
func uploadDropLinkMode(ctx context.Context, configured string) string {
	if isBrowserUpload(ctx) {
		return "copy"
	}
	return configured
}

// uploadSkipsPairGating reports whether a browser upload bypasses pair gating
// (#942). An admin chose this one file, and holding it for a sibling would
// leave nothing to hold once the staged file is deleted at request end. When
// the sibling format is already held, though, the upload goes through the gate:
// it drops now and releases the sibling with it, so the pair still lands
// together.
func (s *Scanner) uploadSkipsPairGating(ctx context.Context, dl *models.Download, book *models.Book, format string) bool {
	return isBrowserUpload(ctx) && s.findHeldSibling(ctx, book.ID, dl.ID, siblingFormatOf(format)) == nil
}
