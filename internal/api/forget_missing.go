package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/text/unicode/norm"

	"github.com/vavallee/bindery/internal/auth"
	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/models"
)

// forgetMissingMax is the most book_files rows one apply will forget. A larger
// batch is refused so a mistake cannot empty a big library in one click; the
// caller narrows it by author or format and runs again. A var so a test can
// pin the boundary without creating thousands of rows.
var forgetMissingMax = 5000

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
// status. Books that come back to Wanted and are monitored get searched by the
// scheduler, so the dry run says how many.
//
// The danger is an unmounted share, a failed mount or a dangling symlink:
// every file under it then looks gone. The action fails toward keeping rows:
//
//   - a file counts as gone only when Lstat says it does not exist (any other
//     error, and a dangling symlink, keep the row) and no sibling that differs
//     only in case or Unicode normalisation exists;
//   - the library root that holds it must be a readable, non empty directory;
//   - so must the immediate subfolder of that root (see subfolderOf): an empty
//     directory or a symlink that does not resolve blocks the run, and an
//     absent one needs the person to confirm it by name;
//   - the apply is refused when any of that holds, and each row is judged
//     again right before it is dropped.
//
// A hung hard mounted network share cannot be interrupted from here: the
// kernel does not let a blocked stat be cancelled. The run checks the request
// context between files only.
type ForgetMissingHandler struct {
	books   *db.BookRepo
	history *db.HistoryRepo
	roots   *LibraryRoots
	// remove drops one row and refreshes the book; refresh retries just the
	// refresh. Tests swap them to inject failures.
	remove  func(ctx context.Context, path string) (*models.Book, error)
	refresh func(ctx context.Context, bookID int64) error
}

// NewForgetMissingHandler builds the handler. roots must be the same
// LibraryRoots the delete handlers use; with a nil roots nothing can be
// confirmed missing and every request is refused.
func NewForgetMissingHandler(books *db.BookRepo, history *db.HistoryRepo, roots *LibraryRoots) *ForgetMissingHandler {
	return &ForgetMissingHandler{books: books, history: history, roots: roots, remove: books.RemoveBookFile, refresh: books.RefreshBookStatus}
}

type forgetMissingRequest struct {
	Format string `json:"format"` // ebook, audiobook or both
	// AuthorID narrows the action to one author. 0 means the whole library.
	AuthorID int64 `json:"authorId"`
	// DryRun defaults to true when omitted: only an explicit false deletes.
	DryRun *bool `json:"dryRun"`
	// ExpectedFiles and ExpectedHash must equal what a dry run reported, so an
	// apply only ever does what the person was shown.
	ExpectedFiles int    `json:"expectedFiles"`
	ExpectedHash  string `json:"expectedHash"`
	// ConfirmToken and ConfirmCount echo the dry run's PendingToken and
	// PendingCount, so a list of any length is confirmed with two fields.
	ConfirmToken string `json:"confirmToken"`
	ConfirmCount int    `json:"confirmCount"`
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
	// BooksToWanted is exactly the number of books whose status changes from
	// imported to wanted, including a dual format book that keeps one format
	// but still needs the other. Skipped and excluded books do not change.
	BooksToWanted int `json:"booksToWanted"`
	// BooksToSearch is how many of those are monitored and not excluded: the
	// scheduler's wanted sweep will search for and may download them.
	BooksToSearch int `json:"booksToSearch"`
	// ReturnedToWanted is the number that actually changed. Apply only.
	ReturnedToWanted int                   `json:"returnedToWanted"`
	Sample           []forgetMissingSample `json:"sample"`
	// OutsideRoots counts missing files under no configured root. They are
	// never forgotten, because nothing vouches that their volume is mounted.
	OutsideRoots int `json:"outsideRoots"`
	// BlockedRoots lists library roots and immediate subfolders that hold
	// missing files but are missing, unreadable, empty or a dead symlink.
	// Any entry blocks an apply.
	BlockedRoots []string `json:"blockedRoots"`
	// PendingConfirmations lists the immediate subfolders the person must
	// confirm by reading the list: ones that no longer exist, and ones that
	// exist but hold no tracked file that is still there (a placeholder
	// mount point with only .DS_Store, Thumbs.db or empty folders).
	PendingConfirmations []string `json:"pendingConfirmations"`
	// PendingCount and PendingToken (a hash of the sorted list) are what an
	// apply sends back; a mismatch is a 409.
	PendingCount int    `json:"pendingCount"`
	PendingToken string `json:"pendingToken"`
	// SetHash identifies the exact rows; an apply must send it back.
	SetHash string `json:"setHash"`
	Max     int    `json:"max"`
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
	all := cands
	if len(formats) < 2 || req.AuthorID != 0 {
		// Liveness of a folder is judged on every tracked file under it, not
		// only the ones this request selects.
		all, err = h.books.ListForgetCandidates(ctx, []string{models.MediaTypeEbook, models.MediaTypeAudiobook}, 0, auth.ListScopeUserID(ctx))
		if err != nil {
			writeServerError(w, r, err)
			return
		}
	}
	j := newJudge(h.configuredRoots(ctx), all)
	missing, resp, err := h.classify(ctx, j, cands)
	if err != nil {
		writeServerError(w, r, err)
		return
	}
	resp.DryRun = dryRun
	resp.Max = forgetMissingMax

	if dryRun {
		writeJSON(w, http.StatusOK, resp)
		return
	}
	if len(resp.BlockedRoots) > 0 {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":        "a library folder that holds missing files is itself missing, unreadable, empty or a dead link; check the mount before forgetting anything",
			"blockedRoots": resp.BlockedRoots,
		})
		return
	}
	if len(missing) != req.ExpectedFiles || resp.SetHash != req.ExpectedHash {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error": "the missing files changed since the dry run; run the dry run again",
			"files": len(missing),
		})
		return
	}
	if resp.PendingCount != req.ConfirmCount || resp.PendingToken != req.ConfirmToken {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":        "folders that are gone or hold no file that is still there must be confirmed; run the dry run again",
			"pendingCount": resp.PendingCount,
		})
		return
	}
	if len(missing) > forgetMissingMax {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{
			"error": fmt.Sprintf("more than %d files; narrow it by author or format and run again", forgetMissingMax),
			"files": len(missing),
		})
		return
	}
	if forgetMissingClassified != nil {
		forgetMissingClassified()
	}
	j.pending = pendingSet(resp.PendingConfirmations)
	h.apply(w, r, j, missing, resp)
}

type forgetGroup struct {
	bookID int64
	title  string
	owner  int64
	rows   []db.ForgetCandidate
}

func groupByBook(missing []db.ForgetCandidate) []*forgetGroup {
	var out []*forgetGroup
	idx := map[int64]*forgetGroup{}
	for _, c := range missing {
		g := idx[c.BookID]
		if g == nil {
			g = &forgetGroup{bookID: c.BookID, title: c.Title, owner: c.OwnerUserID}
			idx[c.BookID] = g
			out = append(out, g)
		}
		g.rows = append(g.rows, c)
	}
	return out
}

// apply drops the rows one at a time. A book's history event is written as
// soon as that book's rows are done, and on the way out of a failure for the
// rows already dropped, so history and rows never disagree and a rerun
// continues cleanly.
func (h *ForgetMissingHandler) apply(w http.ResponseWriter, r *http.Request, j *judge, missing []db.ForgetCandidate, resp forgetMissingResponse) {
	ctx := r.Context()
	groups := groupByBook(missing)
	before := make(map[int64]string, len(groups))
	for _, g := range groups {
		if b, err := h.books.GetByID(ctx, g.bookID); err == nil && b != nil {
			before[g.bookID] = b.Status
		}
	}

	files, books, returned := 0, 0, 0
	fail := func(status int, msg string, cause error) {
		slog.Error("forget missing files stopped", "reason", msg, "forgotten_files", files, "books", books, "error", cause)
		writeJSON(w, status, map[string]any{"error": msg, "forgottenFiles": files, "forgottenBooks": books})
	}
	for _, g := range groups {
		var done []string
		flush := func() {
			if len(done) == 0 {
				return
			}
			h.recordHistory(ctx, g.bookID, g.title, g.owner, done)
			files += len(done)
			books++
			if b, err := h.books.GetByID(ctx, g.bookID); err == nil && b != nil &&
				before[g.bookID] == models.BookStatusImported && b.Status == models.BookStatusWanted {
				returned++
			}
		}
		for _, c := range g.rows {
			if err := ctx.Err(); err != nil {
				flush()
				fail(http.StatusServiceUnavailable, "the request was cancelled; run it again to continue", err)
				return
			}
			// Judge the row again: a share that came back, or one that dropped
			// since the dry run, must not lose or wrongly lose rows.
			v := j.judgeFresh(c.Path)
			if v.kind == verdictPresent {
				continue
			}
			if v.kind == verdictBlocked || v.kind == verdictOutside || (v.kind == verdictConfirm && !j.pending[v.where]) {
				flush()
				fail(http.StatusConflict, "a library folder became unavailable or empty during the run: "+v.where, nil)
				return
			}
			if _, err := h.remove(ctx, c.Path); err != nil {
				// The row may be gone with only the status refresh failed. Then
				// the row counts as forgotten, so its history is written, and
				// the refresh is tried once more so the book does not stay
				// Imported with no file.
				if gone, ferr := h.rowGone(ctx, c.Path); ferr == nil && gone {
					done = append(done, c.Path)
					if rerr := h.refresh(ctx, g.bookID); rerr != nil {
						flush()
						fail(http.StatusInternalServerError, "the file entry was removed but the book status could not be updated", rerr)
						return
					}
					continue
				}
				flush()
				fail(http.StatusInternalServerError, "internal server error", err)
				return
			}
			done = append(done, c.Path)
		}
		flush()
	}
	resp.Files, resp.Books, resp.ReturnedToWanted = files, books, returned
	slog.Info("forgot missing book files (no on-disk delete)", "files", files, "books", books)
	writeJSON(w, http.StatusOK, resp)
}

// rowGone reports whether no book_files row is tracked at path any more.
func (h *ForgetMissingHandler) rowGone(ctx context.Context, path string) (bool, error) {
	f, err := h.books.FileByPath(ctx, path)
	if err != nil {
		return false, err
	}
	return f == nil, nil
}

func pendingSet(list []string) map[string]bool {
	m := make(map[string]bool, len(list))
	for _, p := range list {
		m[p] = true
	}
	return m
}

func (h *ForgetMissingHandler) configuredRoots(ctx context.Context) []string {
	if h.roots == nil {
		return nil
	}
	return h.roots.Configured(ctx)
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

type verdictKind int

const (
	verdictSafe    verdictKind = iota // gone, and its folders look mounted
	verdictPresent                    // the file, or a look alike, exists
	verdictOutside                    // under no configured root
	verdictBlocked                    // a root or subfolder looks unmounted
	verdictConfirm                    // subfolder absent or holding no live file: confirm
)

type verdict struct {
	kind  verdictKind
	where string // the root or subfolder the verdict is about
}

// judge is the single rule the dry run, the apply check and the per row re
// check all use. It caches one folded directory listing per parent folder for
// the whole request (nothing is invalidated within a request, so the cost of a
// big batch is one listing per folder, not one per file).
type judge struct {
	roots []string
	dirs  map[string]map[string]struct{} // parent -> folded names; nil entry = unreadable
	// subRows holds every tracked path under each first level subfolder, and
	// witness a path found alive there, so liveness costs one Lstat per row
	// check instead of a scan.
	subRows map[string][]string
	witness map[string]string
	noLive  map[string]bool
	pending map[string]bool // set once the dry run's list is confirmed

	rootOK   map[string]bool
	subCache map[string]subState
}

func newJudge(roots []string, all []db.ForgetCandidate) *judge {
	j := &judge{roots: roots, dirs: map[string]map[string]struct{}{}, subRows: map[string][]string{},
		witness: map[string]string{}, noLive: map[string]bool{}, rootOK: map[string]bool{}, subCache: map[string]subState{}}
	for _, c := range all {
		if root := owningRoot(roots, c.Path); root != "" {
			if sub := subfolderOf(root, c.Path); sub != "" {
				j.subRows[sub] = append(j.subRows[sub], c.Path)
			}
		}
	}
	return j
}

func (j *judge) judge(path string) verdict      { return j.decide(path, false) }
func (j *judge) judgeFresh(path string) verdict { return j.decide(path, true) }

// decide: fresh re-examines the root and subfolder health instead of using
// what the dry run saw.
func (j *judge) decide(path string, fresh bool) verdict {
	if !j.fileConfirmedGone(path) {
		return verdict{kind: verdictPresent}
	}
	root := owningRoot(j.roots, path)
	if root == "" {
		return verdict{kind: verdictOutside}
	}
	ok, seen := j.rootOK[root]
	if !seen || fresh {
		ok = rootLooksMounted(root)
		j.rootOK[root] = ok
	}
	if !ok {
		return verdict{kind: verdictBlocked, where: root}
	}
	sub := subfolderOf(root, path)
	if sub == "" {
		return verdict{kind: verdictSafe}
	}
	st, seen := j.subCache[sub]
	if !seen || fresh {
		st = subfolderState(sub)
		j.subCache[sub] = st
	}
	switch st {
	case subAbsent:
		return verdict{kind: verdictConfirm, where: sub}
	case subBlocked:
		return verdict{kind: verdictBlocked, where: sub}
	}
	if !j.subHasLiveRow(sub) {
		return verdict{kind: verdictConfirm, where: sub}
	}
	return verdict{kind: verdictSafe}
}

// subHasLiveRow reports whether some tracked file under the subfolder still
// exists. A folder that exists but holds none of its tracked files (only
// .DS_Store, Thumbs.db or empty directories) is as suspect as an absent one.
func (j *judge) subHasLiveRow(sub string) bool {
	// A folder found to hold no live row stays that way for the request: a
	// rescan per row would be quadratic, and a file reappearing only makes the
	// folder safer.
	if j.noLive[sub] {
		return false
	}
	if w := j.witness[sub]; w != "" {
		if _, err := os.Lstat(w); err == nil {
			return true
		}
		delete(j.witness, sub)
	}
	for _, p := range j.subRows[sub] {
		if _, err := os.Lstat(p); err == nil {
			j.witness[sub] = p
			return true
		}
	}
	j.noLive[sub] = true
	return false
}

// fileConfirmedGone is true only when Lstat reports the path does not exist
// and no entry in its folder differs from the file name only by case or
// Unicode normalisation. Any other Lstat error, a dangling symlink and an
// unreadable folder all keep the row.
func (j *judge) fileConfirmedGone(path string) bool {
	if path == "" {
		return false
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		return false
	}
	dir := filepath.Dir(path)
	names, cached := j.dirs[dir]
	if !cached {
		entries, err := os.ReadDir(dir)
		if err != nil {
			if os.IsNotExist(err) {
				names = map[string]struct{}{}
			} else {
				names = nil
			}
		} else {
			names = make(map[string]struct{}, len(entries))
			for _, e := range entries {
				names[foldName(e.Name())] = struct{}{}
			}
		}
		j.dirs[dir] = names
	}
	if names == nil {
		return false
	}
	_, found := names[foldName(filepath.Base(path))]
	return !found
}

func foldName(n string) string { return strings.ToLower(norm.NFC.String(n)) }

// classify applies the judge to every candidate and works out the counts and
// the exact status changes.
func (h *ForgetMissingHandler) classify(ctx context.Context, j *judge, cands []db.ForgetCandidate) ([]db.ForgetCandidate, forgetMissingResponse, error) {
	resp := forgetMissingResponse{Sample: []forgetMissingSample{}, BlockedRoots: []string{}, PendingConfirmations: []string{}}
	blocked := map[string]bool{}
	pending := map[string]bool{}
	var missing []db.ForgetCandidate
	for _, c := range cands {
		if err := ctx.Err(); err != nil {
			return nil, resp, err
		}
		v := j.judge(c.Path)
		switch v.kind {
		case verdictPresent:
			continue
		case verdictOutside:
			resp.OutsideRoots++
			continue
		case verdictBlocked:
			blocked[v.where] = true
			continue
		case verdictConfirm:
			pending[v.where] = true
		}
		missing = append(missing, c)
		if len(resp.Sample) < forgetMissingSampleSize {
			resp.Sample = append(resp.Sample, forgetMissingSample{BookID: c.BookID, Title: c.Title, Format: c.Format, Path: c.Path})
		}
	}
	for k := range blocked {
		resp.BlockedRoots = append(resp.BlockedRoots, k)
	}
	for k := range pending {
		resp.PendingConfirmations = append(resp.PendingConfirmations, k)
	}
	slices.Sort(resp.BlockedRoots)
	slices.Sort(resp.PendingConfirmations)
	resp.PendingCount = len(resp.PendingConfirmations)
	ps := sha256.New()
	for _, p := range resp.PendingConfirmations {
		ps.Write([]byte(p + "\n"))
	}
	resp.PendingToken = hex.EncodeToString(ps.Sum(nil))[:24]
	resp.Files = len(missing)
	resp.Books, resp.BooksToWanted, resp.BooksToSearch = h.simulate(ctx, missing)
	ids := make([]int64, len(missing))
	for i, c := range missing {
		ids[i] = c.FileID
	}
	slices.Sort(ids)
	sum := sha256.New()
	for _, id := range ids {
		sum.Write([]byte(strconv.FormatInt(id, 10) + ","))
	}
	resp.SetHash = hex.EncodeToString(sum.Sum(nil))[:24]
	return missing, resp, nil
}

// simulate reproduces BookRepo.refreshBookStatusOnce for every affected book
// with the chosen rows removed, so the dry run counts exactly the books that
// will flip from imported to wanted (a dual format book that keeps one format
// can still flip, a skipped or excluded book never does). The media type
// widening refreshBookStatusOnce also does cannot change the outcome here: it
// only applies when both formats keep a row, and then nothing is needed.
func (h *ForgetMissingHandler) simulate(ctx context.Context, missing []db.ForgetCandidate) (books, toWanted, toSearch int) {
	groups := groupByBook(missing)
	if len(groups) == 0 {
		return 0, 0, 0
	}
	ids := make([]int64, len(groups))
	for i, g := range groups {
		ids[i] = g.bookID
	}
	all, err := h.books.ListFilesForBooks(ctx, ids)
	if err != nil {
		return len(groups), 0, 0
	}
	for _, g := range groups {
		drop := map[int64]bool{}
		for _, c := range g.rows {
			drop[c.FileID] = true
		}
		var ebook, audio bool
		for _, f := range all[g.bookID] {
			if drop[f.ID] {
				continue
			}
			switch f.Format {
			case models.MediaTypeEbook:
				ebook = true
			case models.MediaTypeAudiobook:
				audio = true
			}
		}
		b, err := h.books.GetByID(ctx, g.bookID)
		if err != nil || b == nil {
			continue
		}
		b.EbookFilePath, b.AudiobookFilePath = "", ""
		if ebook {
			b.EbookFilePath = "x"
		}
		if audio {
			b.AudiobookFilePath = "x"
		}
		if b.Status == models.BookStatusImported && (b.NeedsEbook() || b.NeedsAudiobook()) {
			toWanted++
			if b.Monitored && !b.Excluded {
				toSearch++
			}
		}
	}
	return len(groups), toWanted, toSearch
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

// subfolderOf returns the immediate subfolder of root that holds path (the
// first path component below the root), or "" for a file directly in the root.
// It is the one definition the dry run, the apply and the per row re check
// share.
func subfolderOf(root, path string) string {
	rel, err := filepath.Rel(root, filepath.Clean(path))
	if err != nil {
		return ""
	}
	first, rest, found := strings.Cut(rel, string(filepath.Separator))
	if !found || rest == "" {
		return ""
	}
	return filepath.Join(root, first)
}

type subState int

const (
	subOK      subState = iota
	subAbsent           // does not exist: confirm by name
	subBlocked          // empty, unreadable, a dead symlink or not a directory
)

// subfolderState looks at an immediate subfolder. A symlink whose target is
// gone, an empty directory (a mount point whose volume is down) and anything
// unreadable block; only a plain absence can be confirmed by the person.
func subfolderState(dir string) subState {
	info, err := os.Lstat(dir)
	if os.IsNotExist(err) {
		return subAbsent
	}
	if err != nil {
		return subBlocked
	}
	if info.Mode()&os.ModeSymlink != 0 {
		if _, err := os.Stat(dir); err != nil {
			return subBlocked
		}
	}
	return dirHasEntries(dir)
}

func dirHasEntries(dir string) subState {
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return subBlocked
	}
	f, err := os.Open(dir)
	if err != nil {
		return subBlocked
	}
	defer f.Close()
	names, err := f.Readdirnames(1)
	if err != nil || len(names) == 0 {
		return subBlocked
	}
	return subOK
}

// rootLooksMounted reports whether a library root is a readable directory
// with at least one entry. An unmounted share is usually an empty mount point
// or a missing directory, and both must stop the action.
func rootLooksMounted(root string) bool {
	return dirHasEntries(root) == subOK
}
