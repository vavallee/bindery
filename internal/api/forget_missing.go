package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/vavallee/bindery/internal/auth"
	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/models"
)

// forgetMissingMaxFiles is the most book_files rows one apply will forget. A
// larger batch is refused so a mistake cannot empty a big library in one
// click; the caller narrows it by author or format and runs again.
const forgetMissingMaxFiles = 5000

// forgetMissingClassified is a test seam run after the missing files are
// chosen and before any row is dropped: the window in which a share can come
// back.
var forgetMissingClassified func()

// forgetMissingSampleSize is how many affected files a response lists.
const forgetMissingSampleSize = 20

// ForgetMissingHandler serves the bulk "forget missing files" action (#4516).
//
// It does what the per book Forget this file button does (deregisterBookFile),
// for every book_files row whose file is confirmed gone: it drops the row,
// leaves the disk alone and lets BookRepo.RemoveBookFile recompute the book's
// status, which returns a book with nothing left to Wanted.
//
// The danger is an unmounted share or a failed mount: every file under it
// then looks gone. A missing file only counts when the library root that
// holds it can be listed and is not empty. If any root with missing files fails
// that test the whole apply is refused, so the action never forgets half of a
// library because one volume was away.
type ForgetMissingHandler struct {
	books   *db.BookRepo
	history *db.HistoryRepo
	roots   *LibraryRoots
}

// NewForgetMissingHandler builds the handler. roots must be the same
// LibraryRoots the delete handlers use; with a nil roots nothing can be
// confirmed missing and every request is refused.
func NewForgetMissingHandler(books *db.BookRepo, history *db.HistoryRepo, roots *LibraryRoots) *ForgetMissingHandler {
	return &ForgetMissingHandler{books: books, history: history, roots: roots}
}

type forgetMissingRequest struct {
	Format string `json:"format"` // ebook, audiobook or both
	// AuthorID narrows the action to one author. 0 means the whole library.
	AuthorID int64 `json:"authorId"`
	// DryRun defaults to true when omitted: only an explicit false deletes.
	DryRun *bool `json:"dryRun"`
	// ExpectedFiles must equal the file count a dry run reported, so an apply
	// only ever does what the person confirmed.
	ExpectedFiles int `json:"expectedFiles"`
}

type forgetMissingSample struct {
	BookID int64  `json:"bookId"`
	Title  string `json:"title"`
	Format string `json:"format"`
	Path   string `json:"path"`
}

type forgetMissingResponse struct {
	DryRun bool `json:"dryRun"`
	Files  int  `json:"files"`
	Books  int  `json:"books"`
	// BooksLeftEmpty counts books that keep no file at all after this, and so
	// return to Wanted if they were Imported (a dry run's estimate).
	BooksLeftEmpty int `json:"booksLeftEmpty"`
	// ReturnedToWanted is the number of books whose status actually changed
	// from imported to wanted. Only set on an apply.
	ReturnedToWanted int                   `json:"returnedToWanted"`
	Sample           []forgetMissingSample `json:"sample"`
	// OutsideRoots counts missing files under no configured root. They are
	// never forgotten, because nothing vouches that their volume is mounted.
	OutsideRoots int `json:"outsideRoots"`
	// BlockedRoots lists configured roots that hold missing files but are
	// themselves missing, unreadable or empty. Any entry blocks an apply.
	BlockedRoots []string `json:"blockedRoots"`
	Max          int      `json:"max"`
}

// Run handles POST /library/forget-missing. Admin only (mounted behind
// auth.RequireAdmin).
func (h *ForgetMissingHandler) Run(w http.ResponseWriter, r *http.Request) {
	var req forgetMissingRequest
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<16))
	if err != nil || json.Unmarshal(body, &req) != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	var formats []string
	switch req.Format {
	case models.MediaTypeEbook, models.MediaTypeAudiobook:
		formats = []string{req.Format}
	case "both":
		formats = []string{models.MediaTypeEbook, models.MediaTypeAudiobook}
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "format must be ebook, audiobook or both"})
		return
	}
	dryRun := req.DryRun == nil || *req.DryRun

	ctx := r.Context()
	cands, err := h.books.ListForgetCandidates(ctx, formats, req.AuthorID, auth.ListScopeUserID(ctx))
	if err != nil {
		writeServerError(w, r, err)
		return
	}
	missing, resp := h.classify(ctx, cands)
	resp.DryRun = dryRun
	resp.Max = forgetMissingMaxFiles

	if dryRun {
		writeJSON(w, http.StatusOK, resp)
		return
	}
	if len(resp.BlockedRoots) > 0 {
		resp.Sample = nil
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":        "a library root that holds missing files is itself missing, unreadable or empty; check the mount before forgetting anything",
			"blockedRoots": resp.BlockedRoots,
		})
		return
	}
	if len(missing) != req.ExpectedFiles {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error": "the number of missing files changed since the dry run; run the dry run again",
			"files": len(missing),
		})
		return
	}
	if len(missing) > forgetMissingMaxFiles {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{
			"error": fmt.Sprintf("more than %d files; narrow it by author or format and run again", forgetMissingMaxFiles),
			"files": len(missing),
		})
		return
	}

	forgotten := make(map[int64][]string)
	var order []int64
	titles := make(map[int64]string)
	owners := make(map[int64]int64)

	if forgetMissingClassified != nil {
		forgetMissingClassified()
	}
	for _, c := range missing {
		// Look again right before dropping the row: a share that came back
		// since the dry run must not lose its rows.
		if db.BookFilePathResolves(c.Path) {
			continue
		}
		if _, err := h.books.RemoveBookFile(ctx, c.Path); err != nil {
			slog.Error("forget missing files stopped on an error", "book_id", c.BookID, "path", c.Path, "forgotten_so_far", countForgotten(forgotten), "error", err)
			writeServerError(w, r, err)
			return
		}
		if _, seen := forgotten[c.BookID]; !seen {
			order = append(order, c.BookID)
			titles[c.BookID] = c.Title
			owners[c.BookID] = c.OwnerUserID
		}
		forgotten[c.BookID] = append(forgotten[c.BookID], c.Path)
	}
	for _, id := range order {
		h.recordHistory(ctx, id, titles[id], owners[id], forgotten[id])
	}
	resp.Files = countForgotten(forgotten)
	resp.Books = len(order)
	resp.ReturnedToWanted = h.countReturned(ctx, order)
	slog.Info("forgot missing book files (no on-disk delete)", "files", resp.Files, "books", resp.Books, "format", req.Format)
	writeJSON(w, http.StatusOK, resp)
}

func countForgotten(m map[int64][]string) int {
	n := 0
	for _, p := range m {
		n += len(p)
	}
	return n
}

// countReturned counts how many of the books ended up Wanted.
func (h *ForgetMissingHandler) countReturned(ctx context.Context, ids []int64) int {
	n := 0
	for _, id := range ids {
		b, err := h.books.GetByID(ctx, id)
		if err == nil && b != nil && b.Status == models.BookStatusWanted {
			n++
		}
	}
	return n
}

func (h *ForgetMissingHandler) recordHistory(ctx context.Context, bookID int64, title string, owner int64, paths []string) {
	if h.history == nil {
		return
	}
	data, err := json.Marshal(map[string]any{"paths": paths, "deregistered": true, "bulk": true})
	if err != nil {
		return
	}
	id := bookID
	if err := h.history.Create(ctx, &models.HistoryEvent{
		BookID:      &id,
		EventType:   models.HistoryEventBookFileDeleted,
		SourceTitle: title,
		Data:        string(data),
		OwnerUserID: owner,
	}); err != nil {
		slog.Warn("failed to create forgotten file history event", "book_id", bookID, "error", err)
	}
}

// classify splits the candidates into the rows whose file is confirmed gone
// and everything else, and fills the counts of the response.
func (h *ForgetMissingHandler) classify(ctx context.Context, cands []db.ForgetCandidate) ([]db.ForgetCandidate, forgetMissingResponse) {
	resp := forgetMissingResponse{Sample: []forgetMissingSample{}, BlockedRoots: []string{}}
	var roots []string
	if h.roots != nil {
		roots = h.roots.Configured(ctx)
	}
	health := make(map[string]bool)
	blocked := make(map[string]bool)
	var missing []db.ForgetCandidate
	books := make(map[int64]int)
	for _, c := range cands {
		if db.BookFilePathResolves(c.Path) {
			continue
		}
		root := owningRoot(roots, c.Path)
		if root == "" {
			resp.OutsideRoots++
			continue
		}
		ok, seen := health[root]
		if !seen {
			ok = rootLooksMounted(root)
			health[root] = ok
		}
		if !ok {
			blocked[root] = true
			continue
		}
		missing = append(missing, c)
		books[c.BookID]++
		if len(resp.Sample) < forgetMissingSampleSize {
			resp.Sample = append(resp.Sample, forgetMissingSample{BookID: c.BookID, Title: c.Title, Format: c.Format, Path: c.Path})
		}
	}
	for root := range blocked {
		resp.BlockedRoots = append(resp.BlockedRoots, root)
	}
	resp.Files = len(missing)
	resp.Books = len(books)
	// A book is left empty when every row it has is being forgotten. Count the
	// rows the books hold in total against what is being dropped.
	if len(books) > 0 {
		ids := make([]int64, 0, len(books))
		for id := range books {
			ids = append(ids, id)
		}
		if all, err := h.books.ListFilesForBooks(ctx, ids); err == nil {
			for id, n := range books {
				if len(all[id]) <= n {
					resp.BooksLeftEmpty++
				}
			}
		}
	}
	return missing, resp
}

// owningRoot returns the deepest configured root that holds path, or "".
func owningRoot(roots []string, path string) string {
	path = filepath.Clean(path)
	best := ""
	for _, root := range roots {
		rel, err := filepath.Rel(root, path)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		if len(root) > len(best) {
			best = root
		}
	}
	return best
}

// rootLooksMounted reports whether a library root is a readable directory
// with at least one entry. An unmounted share is usually an empty mount point
// or a missing directory, and both must stop the action.
func rootLooksMounted(root string) bool {
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return false
	}
	f, err := os.Open(root)
	if err != nil {
		return false
	}
	defer f.Close()
	names, err := f.Readdirnames(1)
	return err == nil && len(names) > 0
}
