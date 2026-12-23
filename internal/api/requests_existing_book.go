package api

// What approving a request does when the book is already in the catalogue.

import (
	"context"
	"errors"

	"github.com/vavallee/bindery/internal/models"
)

// existingBookOutcome is what approving a request does to a book that is
// already in the library.
type existingBookOutcome int

const (
	// outcomeCovered: every requested format is on disk or monitored, so the
	// request is resolved and the book is not touched, whoever owns it.
	outcomeCovered existingBookOutcome = iota
	// outcomeWiden: a format is missing and the approver may add it.
	outcomeWiden
	// outcomeRefused: a format is missing but the acting account may not
	// change the book under tenancy (another account's, or a shared one for
	// anyone but an admin), so it is not widened.
	outcomeRefused
)

// existingBookPlan decides the outcome for an approval of a request for
// mediaType (already resolved to a concrete format) by the account acting in
// ctx. It is the one rule shared by the approval and the queue badge, so the
// badge cannot claim what approve then refuses.
func (h *RequestHandler) existingBookPlan(ctx context.Context, book *models.Book, mediaType string) (outcome existingBookOutcome, missingEbook, missingAudio bool) {
	return existingBookOutcomeFor(ctx, book, mediaType)
}

// existingBookOutcomeFor is existingBookPlan without the handler, so the
// search stamp can ask the same question the request and approval do.
func existingBookOutcomeFor(ctx context.Context, book *models.Book, mediaType string) (outcome existingBookOutcome, missingEbook, missingAudio bool) {
	missingEbook, missingAudio = missingRequestFormats(book, mediaType)
	switch {
	case !missingEbook && !missingAudio:
		return outcomeCovered, false, false
	case bookHeldFromActor(ctx, book):
		return outcomeRefused, missingEbook, missingAudio
	default:
		return outcomeWiden, missingEbook, missingAudio
	}
}

// errBookHeldElsewhere is an approval that needs a format added to a book the
// acting account may not change.
var errBookHeldElsewhere = errors.New("book held by another account")

const (
	bookHeldElsewhereMessage = "This book is in the library under an account this approval cannot change and does not have the requested format, so only an admin can approve the request."
	bookChangedMessage       = "This book changed while the request was being approved. Try approving again."
)

// approveExistingBook handles an approval whose book is already in the
// library. It returns the search run id, if one started, and the sentence the
// approver is told. When every requested format is covered nothing is written
// and the request is simply resolved. Otherwise the existing row is widened to
// the union of the formats it monitors or owns and the ones asked for, through
// the same monitor and search step addBookCore ends with. The save is
// conditional on the row being unchanged since it was read; on a lost race the
// book is read again and the decision made once more, one time.
func (h *RequestHandler) approveExistingBook(ctx context.Context, book *models.Book, mediaType string, searchOnAdd bool) (runID, notice string, err error) {
	for attempt := 0; ; attempt++ {
		outcome, missingEbook, missingAudio := h.existingBookPlan(ctx, book, mediaType)
		switch outcome {
		case outcomeCovered:
			// Covered by monitoring is not covered by a file (#3961). When
			// the approver asked for a search and a requested format is
			// monitored but not on disk, search for it now, whatever the
			// author's monitored flag says: the approval is an explicit act
			// on this one book, as in the Add dialog. The row is not written.
			// A book the acting account may not change is left alone, as it
			// is for a widen.
			if searchOnAdd && coveredButNotOnDisk(book, mediaType) && !bookHeldFromActor(ctx, book) {
				runID := h.adder.searchExistingBookCore(ctx, book)
				return runID, "This book was already in the library and monitored for the requested format, so a search was started and the request is resolved.", nil
			}
			return "", "This book was already in the library with the requested format, so nothing was added and the request is resolved.", nil
		case outcomeRefused:
			return "", "", errBookHeldElsewhere
		}
		res, err := h.adder.monitorExistingBookCore(ctx, book, widenedMediaType(book, mediaType), searchOnAdd)
		if errors.Is(err, errBookChangedMeanwhile) && attempt == 0 {
			fresh, gerr := h.books.GetByForeignID(ctx, book.ForeignID)
			if gerr != nil {
				return "", "", gerr
			}
			if fresh == nil {
				return "", "", errBookChangedMeanwhile
			}
			*book = *fresh
			continue
		}
		if err != nil {
			return "", "", err
		}
		added := models.MediaTypeEbook
		switch {
		case missingEbook && missingAudio:
			added = "ebook and audiobook"
		case missingAudio:
			added = models.MediaTypeAudiobook
		}
		return res.SearchRunID, "This book was already in the library, so the " + added + " is now monitored on the existing book.", nil
	}
}

// widenedMediaType is the media type an approval gives the book: the union of
// the formats it really monitors, the formats it has files for, and the ones
// the request asked for. A configured media type on an unmonitored or skipped
// book is not a format anyone is acquiring, so it is not carried over.
func widenedMediaType(b *models.Book, requested string) string {
	reqEbook, reqAudio := requestedFormats(requested)
	monEbook, monAudio := monitoredFormats(b)
	ownEbook, ownAudio := ownedFormats(b)
	ebook, audio := reqEbook || monEbook || ownEbook, reqAudio || monAudio || ownAudio
	switch {
	case ebook && audio:
		return models.MediaTypeBoth
	case audio:
		return models.MediaTypeAudiobook
	default:
		return models.MediaTypeEbook
	}
}
