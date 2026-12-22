package api

import (
	"errors"
	"net/http"

	"github.com/vavallee/bindery/internal/auth"
	"github.com/vavallee/bindery/internal/db"
)

// mergeUndoNote is in every merge response, so a client shows it as well.
const mergeUndoNote = "A merge cannot be undone. The merged book's ids are recorded so it is not created again."

// Merge is POST /book/{id}/merge (#1358). The book in the path is merged into
// the book named by winnerId and deleted; the winner keeps its title,
// description, language and monitored state.
//
//	{"winnerId": 12, "confirmLanguage": false, "dryRun": false}
//
// It is admin only (the route sits behind auth.RequireAdmin, and requesters
// are not on the allow list). A dry run answers with what would move and which
// refusals apply, and changes nothing. A refusal answers 409 with the same
// plan. Nothing here compares titles: the caller names both books.
func (h *BookHandler) Merge(w http.ResponseWriter, r *http.Request) {
	loser, ok := h.loadWritableBook(w, r)
	if !ok {
		return
	}
	var req struct {
		WinnerID        int64 `json:"winnerId"`
		ConfirmLanguage bool  `json:"confirmLanguage"`
		DryRun          bool  `json:"dryRun"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.WinnerID <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "winnerId is required"})
		return
	}
	// The winner is checked the way the loser was: a book the caller cannot
	// write is reported as missing, so the endpoint does not confirm that
	// another user's book exists.
	winner, err := h.books.GetByID(r.Context(), req.WinnerID)
	if err != nil {
		writeServerError(w, r, err)
		return
	}
	if winner == nil || !auth.CheckWriteOwnership(r.Context(), winner.OwnerUserID) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "the book to keep was not found"})
		return
	}

	plan, err := h.books.MergeBooks(r.Context(), winner.ID, loser.ID, db.BookMergeOptions{
		ConfirmLanguage: req.ConfirmLanguage,
		DryRun:          req.DryRun,
		ActorUserID:     auth.UserIDFromContext(r.Context()),
	})
	var refused *db.MergeRefusedError
	switch {
	case errors.As(err, &refused):
		writeJSON(w, http.StatusConflict, map[string]any{
			"error": refused.Error(), "merged": false, "plan": plan,
		})
		return
	case err != nil:
		writeServerError(w, r, err)
		return
	}

	if req.DryRun {
		resp := map[string]any{"merged": false, "dryRun": true, "plan": plan, "undoable": false, "note": mergeUndoNote}
		if len(plan.Refusals) > 0 {
			resp["error"] = (&db.MergeRefusedError{Refusals: plan.Refusals}).Error()
		}
		writeJSON(w, http.StatusOK, resp)
		return
	}

	merged, err := h.books.GetByID(r.Context(), winner.ID)
	if err != nil || merged == nil {
		// The merge is committed; answer with the plan rather than failing.
		writeJSON(w, http.StatusOK, map[string]any{"merged": true, "plan": plan, "undoable": false, "note": mergeUndoNote})
		return
	}
	h.prepareBookDetail(r.Context(), merged)
	writeJSON(w, http.StatusOK, map[string]any{
		"merged": true, "plan": plan, "undoable": false, "note": mergeUndoNote, "book": merged,
	})
}
