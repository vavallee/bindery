package api

// The batch import side of "Match all" (#4200): adding the book a confirmed
// proposal names, and removing it again when nothing was imported into it.

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"

	"github.com/vavallee/bindery/internal/models"
)

// proposedAdd is the outcome of adding one proposed book.
type proposedAdd struct {
	res  addBookResult
	book *models.Book
	msg  string
}

// addForProposal validates a proposal row's path and adds its book, once per
// proposed record. Nothing is added for a path that cannot be imported.
func (h *ManualImportHandler) addForProposal(ctx context.Context, it BatchImportItem, added map[string]*proposedAdd) (string, *models.Book, string) {
	if h.match == nil {
		return "", nil, "adding books is not available"
	}
	if it.Format == "" {
		return "", nil, "format is required for a proposed book"
	}
	path, _, msg := h.resolveImportPath(ctx, it.Path)
	if path == "" {
		return "", nil, msg
	}
	if status, msg := checkImportFile(path, it.Format); status != 0 {
		return "", nil, msg
	}
	id := strings.TrimSpace(it.Proposal.ForeignBookID)
	a := added[id]
	if a == nil {
		a = &proposedAdd{}
		added[id] = a
		// The add finishes even if the page is closed, so it is never left
		// half done.
		addCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), proposedAddTimeout)
		defer cancel()
		res, err := h.match.books.addProposedBook(addCtx, addBookParams{
			ForeignBookID:   id,
			ForeignAuthorID: strings.TrimSpace(it.Proposal.ForeignAuthorID),
			AuthorName:      strings.TrimSpace(it.Proposal.AuthorName),
			MediaType:       it.Format,
		})
		var inLibrary *bookInLibraryError
		switch {
		case errors.As(err, &inLibrary):
			a.book = inLibrary.Book
		case err != nil:
			a.msg = proposalAddMessage(id, err)
		default:
			a.res, a.book = res, res.Book
		}
	}
	return path, a.book, a.msg
}

// proposalAddMessage is the row's error for a proposed book that could not be
// added, without relaying a provider's or the database's own words.
func proposalAddMessage(foreignID string, err error) string {
	slog.Warn("manual import: could not add a proposed book", "foreignBookId", foreignID, "error", err)
	var lookup *addBookLookupError
	if errors.As(err, &lookup) {
		return upstreamErrorMessage(lookup.Err)
	}
	for _, r := range addBookErrorResponses {
		if errors.Is(err, r.err) {
			return r.body
		}
	}
	return "could not add the book"
}

// undoFailedProposals removes each book added for this batch whose imports all
// failed, or never ran. A download handed off or held keeps its book.
func (h *ManualImportHandler) undoFailedProposals(ctx context.Context, added map[string]*proposedAdd, downloads []*models.Download) {
	ctx = context.WithoutCancel(ctx)
	for _, a := range added {
		if a.res.Book == nil {
			continue
		}
		failed := true
		for _, dl := range downloads {
			if dl.BookID == nil || *dl.BookID != a.res.Book.ID {
				continue
			}
			now, err := h.downloads.GetByGUID(ctx, dl.GUID)
			if err != nil || now == nil || (now.Status != models.StateImportFailed && now.Status != models.StateImportBlocked) {
				failed = false
			}
		}
		if failed {
			h.removeIfUnused(ctx, a, downloads)
		}
	}
}

// removeIfUnused removes a proposal's book unless a download other than this
// batch's own, still live, points at it: another request is importing into it.
func (h *ManualImportHandler) removeIfUnused(ctx context.Context, a *proposedAdd, own []*models.Download) {
	h.proposedMu.Lock()
	defer h.proposedMu.Unlock()
	all, err := h.downloads.List(ctx)
	if err != nil {
		slog.Warn("manual import: could not check for other imports; keeping the proposed book", "bookID", a.res.Book.ID, "error", err)
		return
	}
	for _, d := range all {
		if d.BookID == nil || *d.BookID != a.res.Book.ID ||
			d.Status == models.StateImportFailed || d.Status == models.StateImportBlocked ||
			slices.ContainsFunc(own, func(o *models.Download) bool { return o.ID == d.ID }) {
			continue
		}
		return
	}
	h.match.books.removeProposedBook(ctx, a.res)
}
