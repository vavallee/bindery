package api

// Removal requests: a requester asks for a book that is in the library to be
// taken out of it. The request waits in the same queue an add request waits
// in, and approving it deletes the book through BookHandler.deleteBookCore,
// the code DELETE /book/{id} runs.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/vavallee/bindery/internal/auth"
	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/models"
)

// SettingRequestsRemovalSelfService is "true" to let a removal request approve
// itself when the account asking is the one whose approved request brought
// the book into the library (it inserted the book row) and nobody else asked
// for it. Unset or anything else is off, so
// an upgrade changes nothing. Admin only to read and write: it is not on
// nonAdminReadableSettings and PUT /setting sits behind RequireAdmin.
const SettingRequestsRemovalSelfService = "requests.removal_self_service"

// SettingRequestsRemovalSelfServiceDeleteFiles is "true" to have a removal
// that approved itself delete the book's files as well as its record. Off,
// the files stay on disk. It does nothing unless
// SettingRequestsRemovalSelfService is on, and nothing to an admin's approval,
// where the admin chooses each time.
const SettingRequestsRemovalSelfServiceDeleteFiles = "requests.removal_self_service_delete_files"

// requestRemover is the part of BookHandler an approved removal needs: the
// delete DELETE /book/{id} runs, and nothing else. *BookHandler satisfies it.
// The requests handler holds no other way to delete anything.
type requestRemover interface {
	deleteBookCore(ctx context.Context, id int64, deleteFiles bool) (bookDeleteResult, error)
}

// WithRemover gives approvals of removal requests the book delete to run.
// Without it a removal request can be filed and declined but not approved.
func (h *RequestHandler) WithRemover(r requestRemover) *RequestHandler {
	h.remover = r
	return h
}

// removalPayload is what a removal request stores: the book row it names and
// the foreign id that row carried when the request was made. Approval acts
// only while both still describe one book.
type removalPayload struct {
	Kind      string `json:"kind"`
	ForeignID string `json:"foreignId"`
	BookID    int64  `json:"bookId"`
}

const (
	removalInvalidMessage = "This request's stored details are not valid. Decline it and ask for it again."
	removalGoneNotice     = "This book had already left the library, so nothing was removed and the request is resolved."
	removalKeptFiles      = "The book was removed from the library. Its files were left on disk."
	removalFilesUnknown   = "The book was removed from the library. Its file records could not be read, so any files it had are still on disk."
	removalHadNoFiles     = "The book was removed from the library. It had no files on disk."
	removalDeletedFiles   = "The book was removed from the library and its files were deleted."
	removalNoFiles        = "The book was removed from the library. It had no files on disk to delete."
	// removalChangedMessage refuses an approval whose book row is still there
	// under a different provider id (Fix Match, a rebind or a provider
	// mapping changed it). The row may or may not be the book the requester
	// meant, so nothing is deleted and the request stays pending.
	removalChangedMessage = "This book is still in the library, but it was matched to a different record since the request was made, so it may not be the book the requester meant. Nothing was removed. Decline the request; the requester can ask again for the book as it is now."
)

// removalNotice is the sentence an approver is told after a removal, from
// what the delete really did. Files that could not be deleted are counted,
// never passed over: the record is gone either way, and someone has to know
// the files are not. A path that was already gone from disk is neither
// "deleted" nor "left".
func removalNotice(deleteFiles bool, res bookDeleteResult) string {
	switch {
	case res.FilesUnknown:
		return removalFilesUnknown
	case !deleteFiles && res.FilesLeft > 0:
		return removalKeptFiles
	case !deleteFiles:
		return removalHadNoFiles
	case res.FilesKept > 0:
		return fmt.Sprintf("The book was removed from the library, but %d of its %d file paths could not be deleted and are still on disk. The log says why for each.",
			res.FilesKept, res.FilesKept+res.FilesRemoved+res.FilesMissing)
	case res.FilesRemoved == 0:
		return removalNoFiles
	default:
		return removalDeletedFiles
	}
}

// settingOn reports whether a boolean setting is stored as "true". An unset
// key, an unreadable one and any other value all answer false: what cannot be
// confirmed is not done.
func (h *RequestHandler) settingOn(ctx context.Context, key string) bool {
	if h.settings == nil {
		return false
	}
	s, err := h.settings.Get(ctx, key)
	if err != nil || s == nil {
		return false
	}
	return strings.TrimSpace(s.Value) == "true"
}

// CreateRemoval records a request to remove a book from the library.
// POST /requests/removal with exactly {"bookId": <id>}, the id the library
// projection (GET /requests/library) lists the book under.
//
// The book must be one the caller can see: any book with tenancy off, their
// own and shared ones with tenancy on, and never an excluded one, the same
// set the projection shows. Anything else is 404, whether or not the id
// exists. 409 when the caller already asked for this book to be removed, 429
// at the pending cap, which removal requests share with add requests.
//
// The answer is the request. It is pending unless the removal approved itself
// (see removalApprovesItself), in which case the book is already gone and the
// status is approved. The caller is not told why a request waits.
func (h *RequestHandler) CreateRemoval(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	owner := auth.UserIDFromContext(ctx)
	if owner == 0 {
		writeErr(w, http.StatusForbidden, "Sign in as a person to make a request.")
		return
	}
	var body struct {
		BookID int64 `json:"bookId"`
	}
	if err := decodeStrict(w, r, requestCreateMaxBody, false, &body); err != nil || body.BookID <= 0 {
		writeErr(w, http.StatusBadRequest, "A removal request takes only bookId.")
		return
	}
	book, err := h.books.GetByID(ctx, body.BookID)
	if err != nil {
		writeServerError(w, r, err)
		return
	}
	if book == nil || book.Excluded || !auth.CheckOwnership(ctx, book.OwnerUserID) {
		writeErr(w, http.StatusNotFound, "No book with that id is in the library.")
		return
	}

	existing, err := h.requests.GetForOwner(ctx, owner, models.RequestKindBookRemoval, book.ForeignID)
	if err != nil {
		writeServerError(w, r, err)
		return
	}
	if existing != nil {
		switch existing.Status {
		case models.RequestStatusPending, models.RequestStatusApproving:
			writeErr(w, http.StatusConflict, "You have already asked for this book to be removed. It is waiting for an admin.")
			return
		case models.RequestStatusDeclined:
			writeErr(w, http.StatusConflict, "You asked for this book to be removed before and it was declined.")
			return
		}
		// Approved earlier, and the book is in the library again: asking once
		// more reopens the row, which keeps the unique key intact.
	}

	limit := h.maxPendingPerUser(ctx)
	capReached := func() {
		writeErr(w, http.StatusTooManyRequests, fmt.Sprintf(
			"You have %d requests waiting for a decision, which is the limit. Wait for some to be decided before asking for more.", limit))
	}
	if pending, err := h.requests.CountPendingByOwner(ctx, owner); err != nil {
		writeServerError(w, r, err)
		return
	} else if pending >= limit {
		capReached()
		return
	}

	raw, err := json.Marshal(removalPayload{Kind: models.RequestKindBookRemoval, ForeignID: book.ForeignID, BookID: book.ID})
	if err != nil {
		writeServerError(w, r, err)
		return
	}
	req := models.LibraryRequest{
		OwnerUserID: owner,
		Kind:        models.RequestKindBookRemoval,
		ForeignID:   book.ForeignID,
		Title:       cleanRequestText(book.Title, requestTitleMaxRunes),
		PayloadJSON: string(raw),
	}
	if h.authors != nil {
		if a, aerr := h.authors.GetByID(ctx, book.AuthorID); aerr == nil && a != nil {
			req.AuthorName = cleanRequestText(a.Name, requestAuthorMaxRunes)
		}
	}

	if existing != nil {
		err = h.requests.Reopen(ctx, existing.ID, owner, "", "", req.PayloadJSON, "", nil, limit)
		if err == nil {
			var reopened *models.LibraryRequest
			if reopened, err = h.requests.GetByID(ctx, existing.ID); err == nil && reopened == nil {
				err = errors.New("reload reopened removal request: no row")
			} else if err == nil {
				req = *reopened
			}
		}
	} else {
		err = h.requests.Create(ctx, &req, limit)
	}
	switch {
	case errors.Is(err, db.ErrRequestCapReached):
		capReached()
		return
	case errors.Is(err, db.ErrRequestExists), errors.Is(err, db.ErrRequestNotPending):
		writeErr(w, http.StatusConflict, "You have already asked for this book to be removed.")
		return
	case err != nil:
		writeServerError(w, r, err)
		return
	}

	if done := h.selfServiceRemoval(ctx, req, book); done != nil {
		writeJSON(w, http.StatusCreated, toRequestResponse(*done, false))
		return
	}
	h.notifyCreated(ctx, req)
	writeJSON(w, http.StatusCreated, toRequestResponse(req, false))
}

// selfServiceRemoval approves a removal request just filed when the rules let
// it approve itself, and returns the approved row. It returns nil when the
// request is to wait for an admin: the rules say no, the day's automatic
// approvals are spent, or the removal failed. A failure is logged and leaves
// the request pending and unclaimed, so nothing the requester asked for is
// lost and an admin still sees it.
//
// The approval acts as the account that owns the request, with that account's
// role, and takes its claim from the same daily allowance automatic add
// approvals draw on (requests.max_pending_per_user), so one account cannot
// remove more books in a day without a person than it could add.
func (h *RequestHandler) selfServiceRemoval(ctx context.Context, req models.LibraryRequest, book *models.Book) *models.LibraryRequest {
	ownerCtx, ok := h.actingAs(ctx, req.OwnerUserID)
	if !ok {
		return nil
	}
	if ok, err := h.removalApprovesItself(ownerCtx, &req, book); err != nil {
		slog.Error("requests: self service removal check failed, leaving the request pending", "id", req.ID, "error", err)
		return nil
	} else if !ok {
		return nil
	}
	claimed, err := h.requests.ClaimAutoApprove(ctx, req.ID, req.OwnerUserID, startOfUTCDay(time.Now()), h.maxPendingPerUser(ctx))
	if errors.Is(err, db.ErrRequestAutoApproveQuota) {
		return nil
	}
	if err != nil || claimed == nil {
		slog.Error("requests: could not claim a removal request for self service, leaving it pending", "id", req.ID, "error", err)
		return nil
	}
	done, status, msg, err := h.runClaimedApproval(ownerCtx, claimed, approveBody{selfService: true})
	switch {
	case err != nil:
		slog.Error("requests: self service removal failed, leaving the request pending", "id", req.ID, "error", err)
	case msg != "":
		slog.Warn("requests: self service removal refused, leaving the request pending", "id", req.ID, "status", status, "reason", msg)
	}
	return done
}

// removalApprovesItself reports whether a removal request may be approved
// without an admin. ctx acts as the request's owner. Every one of these must
// hold, and a lookup that fails answers no:
//
//   - requests.removal_self_service is on;
//   - the owner's own approved book request brought this very book row into
//     the library (db.RequestRepo.OwnerRequestCreatedBook). A request that
//     widened or resolved against a book someone else added, a request from
//     before migration 147, and a request for an earlier copy of a book that
//     was deleted and added again all send the removal to an admin;
//   - no other account asked for the book (see
//     db.RequestRepo.OtherRequestersForRemovals), so one person cannot take
//     away what another is waiting for or reading;
//   - the owner may change the book under the rule DELETE /book/{id} applies
//     (auth.CheckWriteOwnership): with tenancy on, a shared book or another
//     account's book waits for an admin.
func (h *RequestHandler) removalApprovesItself(ctx context.Context, req *models.LibraryRequest, book *models.Book) (bool, error) {
	if !h.settingOn(ctx, SettingRequestsRemovalSelfService) {
		return false, nil
	}
	mine, err := h.requests.OwnerRequestCreatedBook(ctx, req.OwnerUserID, book.ID)
	if err != nil || !mine {
		return false, err
	}
	others, err := h.requests.OtherRequestersForRemovals(ctx, []int64{req.ID})
	if err != nil || len(others[req.ID]) > 0 {
		return false, err
	}
	return auth.CheckWriteOwnership(ctx, book.OwnerUserID), nil
}

// runRemoval is runApproval for a removal request whose claim the caller
// holds: it deletes the one book the request names and returns the sentence
// for the approver, or a status and sentence for a refusal, or an error.
//
// The book is the row the payload names, and only while that row still
// carries the foreign id the request was filed under. When the row is gone
// the book has left the library: nothing is deleted and the request is
// resolved. When the row is there under another foreign id it is refused
// with removalChangedMessage and the request stays pending, because saying
// "it left the library" about a book that is on the shelf would be false and
// would close the request with the book still there.
//
// deleteFiles comes from the admin's approve body. A removal approving itself
// (body.selfService) ignores the body, checks removalApprovesItself again now
// that it holds the claim, and takes the files choice from
// requests.removal_self_service_delete_files. Anyone else must be an admin.
func (h *RequestHandler) runRemoval(ctx context.Context, req *models.LibraryRequest, body approveBody) (notice string, status int, msg string, err error) {
	var p removalPayload
	if jerr := json.Unmarshal([]byte(req.PayloadJSON), &p); jerr != nil ||
		req.Kind != models.RequestKindBookRemoval || p.Kind != req.Kind || p.ForeignID != req.ForeignID || p.BookID <= 0 {
		return "", http.StatusUnprocessableEntity, removalInvalidMessage, nil
	}
	if h.remover == nil {
		return "", http.StatusServiceUnavailable, "Removing is not available right now.", nil
	}
	if !body.selfService && auth.UserRoleFromContext(ctx) != auth.RoleAdmin {
		return "", http.StatusForbidden, "Only an admin can approve a removal.", nil
	}
	book, err := h.books.GetByID(ctx, p.BookID)
	if err != nil {
		return "", 0, "", err
	}
	if book == nil {
		return removalGoneNotice, 0, "", nil
	}
	if book.ForeignID != req.ForeignID {
		return "", http.StatusConflict, removalChangedMessage, nil
	}
	deleteFiles := body.DeleteFiles != nil && *body.DeleteFiles
	if body.selfService {
		ok, cerr := h.removalApprovesItself(ctx, req, book)
		if cerr != nil {
			return "", 0, "", cerr
		}
		if !ok {
			return "", http.StatusConflict, "This removal needs an admin.", nil
		}
		deleteFiles = h.settingOn(ctx, SettingRequestsRemovalSelfServiceDeleteFiles)
	}
	// Once started the delete runs to the end, client or no client: stopping
	// between the files and the row leaves a book in the library whose files
	// are gone.
	res, err := h.remover.deleteBookCore(context.WithoutCancel(ctx), book.ID, deleteFiles)
	if err != nil {
		return "", 0, "", fmt.Errorf("remove book %d for request %d: %w", book.ID, req.ID, err)
	}
	slog.Info("requests: book removed by an approved removal request",
		"request_id", req.ID, "book_id", book.ID, "owner_user_id", req.OwnerUserID,
		"delete_files", deleteFiles, "files_removed", res.FilesRemoved, "files_kept", res.FilesKept,
		"self_service", body.selfService)
	return removalNotice(deleteFiles, res), 0, "", nil
}

// flagRemovalOtherRequesters sets OtherRequesters on each pending removal
// request in items, with one query for the page. A lookup error leaves the
// rows unflagged and is logged: the queue still lists, and a self approving
// removal never relies on this copy of the answer.
func (h *RequestHandler) flagRemovalOtherRequesters(ctx context.Context, items []models.LibraryRequest) {
	var ids []int64
	for _, it := range items {
		if it.Kind == models.RequestKindBookRemoval && (it.Status == models.RequestStatusPending || it.Status == models.RequestStatusApproving) {
			ids = append(ids, it.ID)
		}
	}
	if len(ids) == 0 {
		return
	}
	others, err := h.requests.OtherRequestersForRemovals(ctx, ids)
	if err != nil {
		slog.Warn("requests: could not list the other requesters of books up for removal", "error", err)
		return
	}
	for i := range items {
		items[i].OtherRequesters = others[items[i].ID]
	}
}
