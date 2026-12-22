package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/vavallee/bindery/internal/auth"
	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/indexer"
	"github.com/vavallee/bindery/internal/metadata"
	"github.com/vavallee/bindery/internal/models"
	"github.com/vavallee/bindery/internal/searchruns"
)

// addBookParams is everything an Add Book needs, independent of HTTP. The
// AddBook handler fills it from the request body; other callers (library
// adoption, request approval) fill it themselves. Ownership is not a field:
// the core reads the acting user from ctx, exactly as the handler always has.
type addBookParams struct {
	ForeignBookID   string
	ForeignAuthorID string
	AuthorName      string
	SearchOnAdd     bool
	// MediaType optionally forces ebook, audiobook or both for the added
	// book (#1397). Empty keeps the provider's media type, falling back to
	// the default.media_type setting.
	MediaType string
	// Language is set and locked on the book this add creates, so search
	// follows it (#4384). It is never written to a row that was there before;
	// addBookResult.LanguageApplied says whether it was.
	Language string
	// Monitored overrides the monitored flag step 3 sets on the book. Nil
	// keeps the handler's behaviour, which always marks the book monitored.
	Monitored *bool
	// SkipCatalogueSync suppresses the single work fallback sync that runs
	// when the direct insert produced no row. With it set, the core looks
	// for the row once instead of polling, since nothing it started could
	// still create it. False keeps the handler's behaviour.
	//
	// That fallback is the only sync this core ever starts, so the skip
	// removes exactly one author works call and the row it would create.
	// It skips nothing else: the fallback is a single work run, which never
	// refreshes the author profile (description, image), never relinks a
	// Calibre author and never searches. SearchOnAdd is independent of it
	// and still searches for the added book, so the two may be combined.
	SkipCatalogueSync bool
}

// addBookResult is what an Add Book produced.
type addBookResult struct {
	// LanguageApplied is true when addBookParams.Language was set on the book.
	LanguageApplied bool
	// Book is the library row the add resolved to, after the monitored and
	// media type update.
	Book *models.Book
	// BookCreated is true when this call made the row: the direct insert
	// created it, or the single work fallback sync ran and the row it found
	// was created after this call started. False when an existing title
	// equivalent row was adopted, and when the fallback ran but the row it
	// found is older than this call (one that took this foreign id meanwhile).
	// A removal request relies on it (requests.created_book), so when in doubt
	// it is false.
	BookCreated bool
	// Author is the author the book was filed under.
	Author *models.Author
	// AuthorCreated is true when this call inserted the author row.
	AuthorCreated bool
	// SearchRunID is the run of the search on add this call started, for GET
	// /search/runs/{id}. Empty when no search was started (#3133).
	SearchRunID string
}

// Refusals from addBookCore that carry no data. The AddBook handler maps
// each to the status and body it has always answered with (see
// addBookErrorResponses); other callers match them with errors.Is.
var (
	errAddBookForeignBookIDRequired     = errors.New("add book: foreignBookId required")
	errAddBookInvalidMediaType          = errors.New("add book: invalid media type")
	errAddBookAuthorMetadataUnavailable = errors.New("add book: author metadata unavailable")
	errAddBookAuthorExists              = errors.New("add book: author already exists")
	errAddBookAuthorUnresolved          = errors.New("add book: could not resolve author")
	errAddBookCancelled                 = errors.New("add book: request cancelled")
	errAddBookNotFound                  = errors.New("add book: book not found after author sync")
	errAddBookHeldByAnotherUser         = errors.New("add book: book is held by another user")
)

// addBookErrorResponses holds the status and body for each sentinel above.
var addBookErrorResponses = []struct {
	err    error
	status int
	body   string
}{
	{errAddBookForeignBookIDRequired, http.StatusBadRequest, "foreignBookId required"},
	{errAddBookInvalidMediaType, http.StatusBadRequest, "mediaType must be 'ebook', 'audiobook', or 'both'"},
	{errAddBookAuthorMetadataUnavailable, http.StatusUnprocessableEntity, "Author metadata unavailable for this result. Add the author manually first (Authors → Add Author by name), then try again."},
	{errAddBookAuthorExists, http.StatusConflict, "author already exists"},
	{errAddBookAuthorUnresolved, http.StatusInternalServerError, "could not resolve author"},
	{errAddBookCancelled, http.StatusGatewayTimeout, "request cancelled"},
	{errAddBookNotFound, http.StatusNotFound, "book not found after author sync — try again shortly"},
	{errAddBookHeldByAnotherUser, http.StatusConflict, "book is held by another user"},
}

// bookInLibraryError refuses to re-add a book the user can already see
// (#1227). Book is the existing row, which the handler returns in the 409.
type bookInLibraryError struct {
	Book *models.Book
	// FormatWidened is set when this request widened Book to both formats
	// while deduplicating onto it (#3482).
	FormatWidened bool
}

func (e *bookInLibraryError) Error() string { return "add book: book already in library" }

// primaryProviderUnavailableError refuses a fallback provider's record
// because the primary metadata provider did not answer (#2612).
type primaryProviderUnavailableError struct {
	Primary string
}

func (e *primaryProviderUnavailableError) Error() string {
	return primaryProviderUnavailableMessage(e.Primary)
}

// addBookLookupError wraps a failed book metadata lookup while resolving the
// author for a result that carried no author id. The handler answers 502
// through writeUpstreamError; the wrapped error's text, which can embed the
// provider's request URL, is logged and never sent.
type addBookLookupError struct {
	Err error
}

func (e *addBookLookupError) Error() string { return e.Err.Error() }
func (e *addBookLookupError) Unwrap() error { return e.Err }

// writeAddBookError answers an addBookCore error with the status and body
// the AddBook handler returned before the core was split out.
func (h *AuthorHandler) writeAddBookError(w http.ResponseWriter, r *http.Request, err error) {
	var inLibrary *bookInLibraryError
	if errors.As(err, &inLibrary) {
		h.writeExistingBookConflict(w, inLibrary.Book, inLibrary.FormatWidened)
		return
	}
	var unavailable *primaryProviderUnavailableError
	if errors.As(err, &unavailable) {
		writePrimaryProviderUnavailable(w, unavailable.Primary)
		return
	}
	var lookup *addBookLookupError
	if errors.As(err, &lookup) {
		writeUpstreamError(w, lookup.Err)
		return
	}
	for _, resp := range addBookErrorResponses {
		if errors.Is(err, resp.err) {
			writeJSON(w, resp.status, map[string]string{"error": resp.body})
			return
		}
	}
	writeServerError(w, r, err)
}

// refuseBookHeldByAnotherUser returns errAddBookHeldByAnotherUser when the
// foreign id already has a row the caller cannot see. books.foreign_id is
// UNIQUE across users, so such a row can never become the caller's: the
// direct insert would collide with it and the poll would find it. Refusing
// here, before the author is resolved, means the request creates no author
// row, makes no provider call, and never holds the other user's row at all.
// The refusal carries no row data.
//
// scopeID is the library scope the conflict gate used (auth.ListScopeUserID).
// Zero means the caller sees every row, so the gate already answered for any
// existing row and there is nothing left to refuse.
func (h *AuthorHandler) refuseBookHeldByAnotherUser(ctx context.Context, foreignID string, scopeID int64) error {
	if scopeID == 0 {
		return nil
	}
	held, err := h.books.GetByForeignID(ctx, foreignID)
	if err != nil {
		return err
	}
	if held != nil && held.OwnerUserID != 0 && held.OwnerUserID != scopeID {
		return errAddBookHeldByAnotherUser
	}
	return nil
}

// newBookOwnerUserID is the owner a book gets when a person adds it by hand
// under author: the author's owner, so the book lands in the library the
// author belongs to. Under tenancy a shared (unowned) author does not make
// the book shared: a user who is not an admin asked for it, so it is theirs,
// since with no owner it would appear in every user's library as a book they
// never added. auth.ListScopeUserID is 0 for an admin and with tenancy off,
// which keep a book under a shared author unowned.
//
// Every interactive add uses it: Add Book's direct insert, a manual book and
// adding a recommendation (#4090), so the same caller adding the same work
// under the same author gets the same owner whichever way they add it.
func newBookOwnerUserID(ctx context.Context, author *models.Author) int64 {
	if author.OwnerUserID != 0 {
		return author.OwnerUserID
	}
	return auth.ListScopeUserID(ctx)
}

// addBookCore adds one book to the library: it resolves or creates the
// author, inserts the requested work, waits for the row, and marks it
// monitored. It is AddBook without the HTTP layer; see addBookParams for
// the inputs and the error types above for its refusals.
func (h *AuthorHandler) addBookCore(ctx context.Context, req addBookParams) (addBookResult, error) {
	if req.ForeignBookID == "" {
		return addBookResult{}, errAddBookForeignBookIDRequired
	}
	switch req.MediaType {
	case "", models.MediaTypeEbook, models.MediaTypeAudiobook, models.MediaTypeBoth:
	default:
		return addBookResult{}, errAddBookInvalidMediaType
	}

	// bookInserted and fallbackSynced record how the row came to exist, for
	// addBookResult.BookCreated.
	bookInserted := false
	fallbackSynced := false
	// Not truncated: books.created_at is written by BookRepo.Create with the
	// full clock reading, so a row another writer made earlier in the same
	// second is still told apart from one this add made.
	started := time.Now().UTC()

	// bookCreated flips true once the poll loop confirms the requested
	// book is in the DB. The orphan-cleanup defer below reads it on
	// AddBook return — when false (poll timeout, ctx cancel, etc.) the
	// just-created author row is deleted iff it has zero books. Fixes
	// issue #667 bug 3.
	bookCreated := false

	// authorWasJustCreated tracks whether this request inserted the author
	// row (vs. found it already present). Used by both the orphan-cleanup
	// defer and the direct-insert block below — when the author was just
	// created the async catalogue sync may take longer than the 15s poll
	// budget for prolific authors, so we synchronously persist the requested
	// book to guarantee it exists before the cleanup defer runs (#804).
	authorWasJustCreated := false

	// 0. Refuse to re-add a book the user already owns (#1227). Before this
	// check the handler reused the existing row and force-monitored it at
	// step 3, so re-adding an owned book silently flipped it back to wanted.
	// Runs before any author creation or upstream fetch so a conflict has no
	// side effects. Scoped like the library list the user is looking at
	// (ListScopeUserID plus NULL owners): a NULL owned row is in that list,
	// and an admin under tenancy sees every row, so both are conflicts. A
	// non admin's request never sees another user's copy here; the check
	// right after refuses that case before anything is fetched or written,
	// and the guard after the poll covers a row that appears mid request.
	userID := auth.UserIDFromContext(ctx)
	scopeID := auth.ListScopeUserID(ctx)
	if existing, err := h.books.GetByForeignIDVisibleTo(ctx, req.ForeignBookID, scopeID); err != nil {
		return addBookResult{}, err
	} else if existing != nil {
		return addBookResult{}, &bookInLibraryError{Book: existing}
	}
	// An id the user merged into another book by hand answers with that book,
	// the same as an id already in the library (#1358). Creating it again is
	// what the merge exists to prevent.
	if merged, err := h.books.MergedWinnerVisibleTo(ctx, req.ForeignBookID, userID); err != nil {
		return addBookResult{}, err
	} else if merged != nil {
		return addBookResult{}, &bookInLibraryError{Book: merged}
	}
	if err := h.refuseBookHeldByAnotherUser(ctx, req.ForeignBookID, scopeID); err != nil {
		return addBookResult{}, err
	}

	if req.ForeignAuthorID == "" {
		resolved, outcome, err := h.resolveAuthorForBook(ctx, req.ForeignBookID)
		if err != nil {
			return addBookResult{}, &addBookLookupError{Err: err}
		}
		// The ISBN walk steps past a primary that timed out, so a fallback's
		// record can win here only because the primary never answered. Adding
		// it makes that provider the author's permanent link, and the same
		// person is duplicated once the primary is back (#2117, #2612). Nothing
		// has been written yet, so refuse and let a retry do the resolving.
		if resolved != nil && !outcome.SafeToBind(resolved.Author.ForeignID) {
			slog.Warn("AddBook: refusing to bind author to a fallback provider",
				"foreignBookId", req.ForeignBookID, "primary", outcome.Primary,
				"failed", outcome.FailureSummary(), "wouldHaveLinked", resolved.Author.ForeignID)
			return addBookResult{}, &primaryProviderUnavailableError{Primary: outcome.Primary}
		}
		if resolved != nil {
			// Rewrite the request so the existing fetch+poll flow targets the
			// canonical provider's IDs. The user sees the canonical record (e.g.
			// the OpenLibrary version) in their library; the original DNB record
			// is dropped because bindery's author/book identity is single-source.
			req.ForeignBookID = resolved.ForeignID
			req.ForeignAuthorID = resolved.Author.ForeignID
			if req.AuthorName == "" {
				req.AuthorName = resolved.Author.Name
			}
			// The canonical id may itself already be in the library even though
			// the id the client sent was not (#1227).
			if existing, err := h.books.GetByForeignIDVisibleTo(ctx, req.ForeignBookID, scopeID); err != nil {
				return addBookResult{}, err
			} else if existing != nil {
				return addBookResult{}, &bookInLibraryError{Book: existing}
			}
			if merged, err := h.books.MergedWinnerVisibleTo(ctx, req.ForeignBookID, userID); err != nil {
				return addBookResult{}, err
			} else if merged != nil {
				return addBookResult{}, &bookInLibraryError{Book: merged}
			}
			if err := h.refuseBookHeldByAnotherUser(ctx, req.ForeignBookID, scopeID); err != nil {
				return addBookResult{}, err
			}
		} else if req.AuthorName != "" {
			// ISBN-based resolution failed (e.g. Google Books: author name, no
			// author ID, no ISBN). Resolve the author by NAME — prefer one already
			// in the library so we reuse the user's existing author instead of
			// duplicating it; otherwise adopt OpenLibrary's canonical record. Keep
			// the chosen edition (req.ForeignBookID) — the other providers don't
			// have this book.
			if existing := h.findLibraryAuthorByName(ctx, req.AuthorName); existing != nil {
				req.ForeignAuthorID = existing.ForeignID
			} else if canonical, lookup, cErr := h.meta.ResolveCanonicalAuthorLookup(ctx, req.AuthorName); cErr == nil && canonical != nil && outcome.SafeToBind(canonical.ForeignID) {
				// The canonical lookup is OpenLibrary's, which is a fallback
				// when another provider is primary, so the same guard applies.
				req.ForeignAuthorID = canonical.ForeignID
			} else if lookup.Consulted && lookup.SameNameRecords == 0 && strings.HasPrefix(req.ForeignBookID, "gb:") {
				// A Google Books title that nobody else knows (#3538). Only
				// an OpenLibrary that was really asked, answered, and holds no
				// record of this name at all (not even an empty one) counts as
				// "nobody knows". OpenLibrary being switched off, a failed
				// lookup, or a same name record we declined to trust all fall
				// through to the refusal below instead of minting an author who
				// would later duplicate the real one. An unusable name gives ""
				// and refuses too. The ISBN walk never runs for these volumes,
				// so outcome carries no evidence here and is not consulted.
				req.ForeignAuthorID = metadata.SyntheticGoogleBooksAuthorID(req.AuthorName)
			}
		}
		if req.ForeignAuthorID == "" && outcome.PrimaryFailed {
			// No provider placed the author, but the primary never answered,
			// so "add the author manually" is the wrong advice: the primary
			// may well know this book.
			return addBookResult{}, &primaryProviderUnavailableError{Primary: outcome.Primary}
		}
		if req.ForeignAuthorID == "" {
			return addBookResult{}, errAddBookAuthorMetadataUnavailable
		}
	}

	// 1. Find or create the author (unmonitored if new so we don't auto-want all
	// books, unless the install asks otherwise, see below).
	author, _ := h.authors.GetByForeignIDForUser(ctx, req.ForeignAuthorID, scopeID)
	if author == nil {
		author, _ = h.authors.GetByAnyForeignIDForUser(ctx, req.ForeignAuthorID, scopeID)
	}
	if author == nil {
		name := req.AuthorName
		if name == "" {
			name = req.ForeignAuthorID
		}
		fetched, err := h.meta.GetAuthor(ctx, req.ForeignAuthorID)
		if err != nil || fetched == nil {
			fetched = &models.Author{
				ForeignID:        req.ForeignAuthorID,
				Name:             name,
				SortName:         sortName(name),
				MetadataProvider: models.AuthorProviderFromForeignID(req.ForeignAuthorID),
			}
		}
		fetched.Monitored = false
		// Left unset: Create stamps the install default metadata profile,
		// which is never an id that was deleted (#4132).
		fetched.MetadataProfileID = nil

		// Dedupe path: if a canonical provider (OL / Hardcover / …) is being
		// added for a SortName previously persisted as a synthetic DNB-only
		// row, migrate that row in place rather than creating a duplicate.
		// The synthetic row was created because the DNB record had only an
		// author name (no GND link, no OL coverage). Now that a canonical
		// identity exists, collapse the two onto a single primary key so
		// the user keeps one author with all their books attached.
		if !strings.HasPrefix(fetched.ForeignID, "dnb:") {
			// A shared placeholder (no owner) is upgraded for any caller: the
			// upgrade only replaces its identity and descriptive fields
			// (db.AuthorRepo.UpgradeSyntheticDNB), never its owner, monitoring,
			// profiles or root folders. Leaving it would give the caller a new
			// author under the provider id next to a shared placeholder for the
			// same person, which every user would then see twice.
			if existing, lookupErr := h.authors.GetByDNBSyntheticName(ctx, fetched.SortName, userID); lookupErr == nil && existing != nil {
				if err := h.authors.UpgradeSyntheticDNB(ctx, existing.ID, existing.ForeignID, fetched); err != nil {
					slog.Debug("AddBook: upgrade synthetic DNB author failed", "from", existing.ForeignID, "to", fetched.ForeignID, "error", err)
				} else {
					// Re-fetch the row by its new canonical ForeignID so subsequent
					// steps see the upgraded record (ID preserved).
					if upgraded, getErr := h.authors.GetByForeignIDForUser(ctx, fetched.ForeignID, scopeID); getErr == nil && upgraded != nil {
						author = upgraded
					}
				}
			}
		}

		// CreateForUser may collide with a concurrent request inserting the
		// same author; the UNIQUE-constraint branch below recovers by
		// re-fetching the row. authorWasJustCreated stays false on the race
		// path so the orphan-cleanup defer never rolls back somebody else's
		// author row (issue #667).
		if author == nil {
			// Add-book creates the author as a side effect, so it never carries
			// an explicit monitor choice — take the install-wide default (#1666).
			// A caller that asks for an unmonitored book is an import (library
			// adoption, Match all), which leaves its author unmonitored (#4440).
			if req.Monitored == nil || *req.Monitored {
				db.ApplyBookAddAuthorDefaults(ctx, h.settings, fetched)
			}
			db.ApplyAuthorCreateDefaults(ctx, h.settings, fetched)
			if err := h.authors.CreateForUser(ctx, fetched, userID); err != nil {
				if !strings.Contains(err.Error(), "UNIQUE constraint failed") && !errors.Is(err, db.ErrAuthorIdentifierConflict) {
					return addBookResult{}, err
				}
				// Race: another request created it between our check and insert.
				// Another account's row for the same author no longer collides:
				// authors are keyed per owner under tenancy (#3555).
				author, _ = h.authors.GetByAnyForeignIDForUser(ctx, req.ForeignAuthorID, scopeID)
				if author == nil {
					return addBookResult{}, errAddBookAuthorExists
				}
			} else {
				author = fetched
				authorWasJustCreated = true
				// No speculative catalogue fetch here (#1816). Adding a book
				// creates its author as a side effect; the user picked ONE
				// title, and pulling that author's whole bibliography in behind
				// it is the "my collection went from 75 books to over 500"
				// report — the thing nobody expects because adding a film to
				// Radarr does not import the director's filmography.
				//
				// Nothing downstream needs it: the direct insert below creates
				// the picked book synchronously, which is what makes the poll
				// succeed and what keeps the orphan-cleanup defer from
				// rolling the author back. The narrow case where that insert
				// cannot produce the row has its own single-work fallback,
				// just past the direct-insert block.
			}
		}
		// Defer the orphan cleanup so cancellation paths inside the poll
		// loop also benefit. Runs only after a CreateForUser this request.
		if authorWasJustCreated {
			defer h.cleanupOrphanIfNoBooks(author, &bookCreated)
		}
	}
	if author == nil {
		return addBookResult{}, errAddBookAuthorUnresolved
	}

	// The single work fallback sync stamps the same owner on the row it
	// creates as the direct insert below (newBookOwnerUserID): the author's,
	// or the caller's library scope under an unowned author.
	ownerForUnownedAuthor := scopeID

	// dedupedOnto is the existing row the direct insert below merged the
	// request into without that row taking the requested foreign id (#3466).
	var dedupedOnto *models.Book
	// dedupedWidened is true when that merge also widened the row to both
	// formats, so the 409 can say the book is now tracked as both (#3482).
	dedupedWidened := false

	// 1b. Direct insert for the requested book.
	//
	// Originally added (#667) for DNB synthetic IDs, whose async sync returns
	// zero books because DNB's public SRU has no author→works relationship.
	// #804 widened this: for any author the request just created, the async
	// catalogue sync can take longer than the 15 s poll budget (OpenLibrary
	// took >32 s for a 175-work author in the bug report). When the poll
	// times out, the orphan-cleanup defer deletes the author row — and the
	// still-running goroutine then logs a FK-constraint failure for every
	// book it tries to insert against the now-deleted author_id.
	//
	// Synchronously fetching and persisting the single requested record
	// guarantees the poll succeeds on its first iteration AND that the
	// cleanup defer sees a non-empty book list (so it keeps the author).
	// The async sync still runs as a backfill for the rest of the catalogue;
	// any UNIQUE collision against this row is silently tolerated.
	//
	// #1612 made the direct insert unconditional. When the author already
	// EXISTED, AddBook used to skip it and rely entirely on a catalogue sync
	// having created the row — but the sync can deterministically refuse a
	// specific work (e.g. the work-level language sampled from the first few
	// OpenLibrary editions falls outside the profile's allowed set, which is
	// how heavily-translated works ended up permanently un-addable). Every
	// attempt then polled 15 s for a row nothing would ever create and
	// returned 404 "try again shortly" forever. An explicit add of one
	// specific work is the strongest possible user signal and must not be
	// vetoed by catalogue-sync heuristics; those heuristics still govern
	// everything the user did NOT explicitly pick.
	if existing, _ := h.books.GetByForeignID(ctx, req.ForeignBookID); existing == nil {
		primary, err := h.meta.GetBook(ctx, req.ForeignBookID)
		if err != nil {
			slog.Warn("AddBook: direct fetch failed",
				"foreignBookId", req.ForeignBookID, "error", err)
		} else if primary != nil && h.directInsertTitleUsable(primary.Title, author.Name) {
			primary.AuthorID = author.ID
			// Tenancy (#1457): inherit the author's owner. Read off the author
			// row rather than the request, because that row usually pre-exists
			// this request (#1612) — the scoped lookup above is what makes it
			// the correct owner either way.
			primary.OwnerUserID = newBookOwnerUserID(ctx, author)
			primary.Monitored = author.Monitored
			if primary.Status == "" {
				primary.Status = models.BookStatusWanted
			}
			// An explicit request choice wins over the provider's media type
			// (#1397). Otherwise some providers (notably Google Books) don't
			// set one; fall back to the global default so the row isn't
			// created with an empty format (which would mis-route its
			// indexer search).
			if req.MediaType != "" {
				primary.MediaType = req.MediaType
			} else if primary.MediaType == "" {
				primary.MediaType = h.resolveDefaultMediaType(ctx)
			}
			// Reuse a title-equivalent row under the same author instead of
			// inserting a second one. The catalogue sync runs this same dedup
			// (see the FindByAuthorAndDedupKey switch above), and skipping it
			// here produced real duplicates: a Calibre-imported library holds
			// the work under a `calibre:` foreign id, and OpenLibrary splits
			// some works into separate ebook and audiobook Works that the sync
			// merges into one media_type=both row — in both cases the
			// requested foreign id has no row of its own, which is exactly the
			// state that brings a user here.
			//
			// Only a row the caller may own is a candidate. The author can be
			// shared (NULL owner) while the books under it are not, and the
			// adopt below rewrites the match's foreign id and format, so under
			// tenancy another user's title match must never reach it: the guard
			// after the poll would refuse the request, but only once that
			// user's row had already been changed. The scope is the caller's
			// own id even for an admin, because the guard refuses an admin
			// another user's row too. Tenancy off keeps the shared library.
			adoptScope := int64(0)
			if auth.EnforceTenancy() {
				adoptScope = userID
			}
			match, ferr := h.books.FindByAuthorAndDedupKeyVisibleTo(ctx, author.ID, primary.Title, adoptScope)
			// A subtitle-collapsed dedup key (indexer.CanonicalDedupKey strips a
			// ": subtitle" tail) merges every "Series: Volume" sibling onto one
			// key. Adopting such a match would rebind the requested foreign id
			// onto a *different* volume and — because adopt is a no-op when the
			// row needs no field change — leave the poll below unable to find the
			// requested id, returning 404 forever. When the requested work is a
			// distinct volume of the matched row's series (same series, different
			// sequence), skip the adopt and create a distinct row instead.
			//
			// The scope above still includes rows with no owner, and the adopt
			// writes the row, so the match must also pass the write check: a
			// user who is not an admin never adopts a shared row, and gets a
			// row of their own instead.
			if ferr == nil && match != nil && auth.CheckWriteOwnership(ctx, match.OwnerUserID) && !h.directInsertSeriesConflict(ctx, match.ID, primary.SeriesRefs) {
				// Before the adopt, which writes to the match.
				if languageConflicts(match.Language, req.Language) {
					return addBookResult{}, &bookLanguageError{Language: req.Language}
				}
				// A match with no language keeps none, rather than taking the
				// provider's, which is not the one asked for.
				if req.Language != "" {
					primary.Language = ""
				}
				widened := h.adoptDirectInsertMatch(ctx, match, primary, req.ForeignBookID)
				if match.ForeignID != req.ForeignBookID {
					dedupedOnto = match
					dedupedWidened = widened
				}
			} else if err := h.createWithLanguage(ctx, primary, req.Language); err != nil {
				if !strings.Contains(err.Error(), "UNIQUE constraint failed") {
					slog.Warn("AddBook: direct insert failed",
						"foreignBookId", req.ForeignBookID, "error", err)
				}
			} else {
				bookInserted = true
				// An explicit request format is a pin; a provider- or
				// default-derived one is not (see addBookParams.MediaType above).
				h.hydrateHardcoverEditions(ctx, primary, nil, req.MediaType != "")
				// Same post-create work every other creation path does
				// (recommendations.go, series.go): check the library for a
				// file we already have and link the book into its series.
				// Without this the row is wanted-but-unchecked, so with
				// searchOnAdd enabled Bindery re-downloads a book already on
				// disk — the regression #940 and migration 026 exist to stop.
				created := *primary
				handleNewWantedBook(ctx, h.books, h.series, h.finder, created, author.Name)
			}
		}
	}

	// 1b-2. The request was deduplicated onto a row that keeps its own work id
	// ("Ready Player One" onto "Ready Player One (Movie Tie-In)"). Nothing will
	// ever create a row for the requested id, so polling for one only ends in a
	// 404 "try again shortly" that no retry fixes (#3466). Answer with the row
	// the request was merged into, the same as re-adding a known id (#1227).
	if dedupedOnto != nil {
		if existing, _ := h.books.GetByForeignID(ctx, req.ForeignBookID); existing == nil {
			return addBookResult{}, &bookInLibraryError{Book: dedupedOnto, FormatWidened: dedupedWidened}
		}
	}

	// 1c. Single-work fallback. The direct insert above covers the request in
	// all but a couple of cases: the provider's book endpoint failed (#1612's
	// OpenLibrary 502) or returned a record the title guard rejected, and the
	// library has no row for the id either way. Ask the author endpoint for
	// this ONE work instead — the same fetch the old speculative catalogue
	// sync ran, restricted to the work the user actually picked, so the poll
	// below can still succeed without the rest of the bibliography riding
	// along (#1816).
	if existing, _ := h.books.GetByForeignID(ctx, req.ForeignBookID); existing == nil && !req.SkipCatalogueSync {
		// mediaType only fills a format the provider left blank, and step 3
		// below applies the request's explicit choice to whatever row the poll
		// finds — so the default is the right value to pass here. It no longer
		// decides whether the work is created at all: a single-work run is
		// exempt from the strict media-type clamp (#1612).
		fallbackSynced = true
		h.fetchAuthorBooksAsync(author, catalogueSyncOptions{
			mediaType:             h.resolveDefaultMediaType(ctx),
			onlyForeignID:         req.ForeignBookID,
			ownerForUnownedAuthor: ownerForUnownedAuthor,
		})
	}

	// 2. Poll until the book appears (the single-work fallback, if it ran,
	// creates it asynchronously).
	deadline := time.Now().Add(15 * time.Second)
	if req.SkipCatalogueSync {
		deadline = time.Now()
	}
	var book *models.Book
	for {
		b, _ := h.books.GetByForeignID(ctx, req.ForeignBookID)
		if b != nil {
			book = b
			break
		}
		if time.Now().After(deadline) {
			break
		}
		select {
		case <-ctx.Done():
			return addBookResult{}, errAddBookCancelled
		case <-time.After(500 * time.Millisecond):
		}
	}

	if book == nil {
		return addBookResult{}, errAddBookNotFound
	}
	// The poll looks the row up globally because books.foreign_id is UNIQUE
	// across users, so under tenancy it can return another user's copy: the
	// conflict gate above never saw it (scoped to this user), the direct
	// insert skipped it, and until #1227 the update below then flipped that
	// user's book to monitored. Refuse instead, with no row in the body since
	// the caller is not allowed to see it. bookCreated stays false so the
	// orphan cleanup defer removes any author row this request created.
	if book.OwnerUserID != 0 && scopeID != 0 && book.OwnerUserID != scopeID {
		return addBookResult{}, errAddBookHeldByAnotherUser
	}
	// A shared row with no owner that appeared mid request (another add, a
	// sync) is visible to the caller but changeable only by an admin, and the
	// update below would write it. Answer as step 0 does for a shared row
	// that was already there. A row this request created never lands here
	// for such a caller: the direct insert and the single work fallback stamp
	// it with their id.
	if !auth.CheckWriteOwnership(ctx, book.OwnerUserID) {
		return addBookResult{}, &bookInLibraryError{Book: book}
	}
	// A row this add did not make, one a concurrent insert put there included,
	// is refused in another language before it is monitored or searched.
	isNew := bookInserted || (fallbackSynced && !book.CreatedAt.Before(started))
	if !isNew && languageConflicts(book.Language, req.Language) {
		return addBookResult{}, &bookLanguageError{Language: req.Language}
	}
	bookCreated = true

	// The language goes only on a row this add made: one that was already
	// there, a title match adopted above included, may be someone else's.
	if !isNew {
		req.Language = ""
	}

	// 3 and 4. Monitor the book, apply the requested format and language,
	// optionally search.
	runID, err := h.monitorBookAndSearch(ctx, book, req, "")
	if err != nil {
		return addBookResult{}, err
	}

	return addBookResult{
		Book:            book,
		LanguageApplied: req.Language != "",
		BookCreated:     isNew,
		Author:          author,
		AuthorCreated:   authorWasJustCreated,
		SearchRunID:     runID,
	}, nil
}

// bookLanguageError refuses an add that asked for a language when the book is
// already in the library in another one (#4384). Nothing is written to it.
type bookLanguageError struct{ Language string }

func (e *bookLanguageError) Error() string {
	name := models.LanguageName(e.Language)
	return "This book is already in the library and approving does not change its language. To approve without " +
		name + ", set the language to Default. To get it in " + name + ", change the language on the book first."
}

// languageConflicts reports whether a book in have cannot stand in for one
// asked for in want. No request language, and a book with no language, do not
// conflict.
func languageConflicts(have, want string) bool {
	return want != "" && !models.IsUndeterminedLanguage(have) && models.NormalizeLanguageCode(have) != want
}

// lockRequestedLanguage sets and locks language on book. An empty language
// changes nothing.
func lockRequestedLanguage(book *models.Book, language string) {
	if language == "" {
		return
	}
	book.Language = language
	book.LockField(models.BookFieldLanguage)
}

// createWithLanguage inserts book with language set and locked, so the file
// check and edition hydration that follow the insert already see it.
func (h *AuthorHandler) createWithLanguage(ctx context.Context, book *models.Book, language string) error {
	lockRequestedLanguage(book, language)
	return h.books.Create(ctx, book)
}

// monitorBookAndSearch is steps 3 and 4 of addBookCore, shared with the
// request approval of a book that is already in the library (#3835): mark
// book monitored, apply req.MediaType and re-evaluate its status, save it, and
// start the search when req.SearchOnAdd asks for one. It returns the search run
// id, or "" when no search started. book is changed in place.
//
// A non-empty expectedUpdatedAt (the snapshot's UpdatedAtRaw) makes the save
// conditional: if the row changed since book was read, nothing is written, no
// search starts and errBookChangedMeanwhile comes back, so a concurrent import
// is never overwritten from a stale snapshot. addBookCore passes "".
func (h *AuthorHandler) monitorBookAndSearch(ctx context.Context, book *models.Book, req addBookParams, expectedUpdatedAt string) (string, error) {
	// 3. Mark the book monitored (wanted). An explicit media-type choice is
	// applied here too — the poll may have found a row created by the async
	// catalogue sync (or one already in the library) carrying the default.
	// Re-evaluate status on a change so e.g. adding an already-imported ebook
	// as 'both' flips it back to wanted for the missing format (#1148).
	book.Monitored = true
	if req.Monitored != nil {
		book.Monitored = *req.Monitored
	}
	if req.MediaType != "" && book.MediaType != req.MediaType {
		book.MediaType = req.MediaType
		reevaluateBookStatus(book)
	}
	lockRequestedLanguage(book, req.Language)
	if expectedUpdatedAt != "" {
		ok, err := h.books.UpdateIfUnchanged(ctx, book, expectedUpdatedAt)
		if err != nil {
			return "", err
		}
		if !ok {
			return "", errBookChangedMeanwhile
		}
	} else if err := h.books.Update(ctx, book); err != nil {
		return "", err
	}

	// 3b. Say so when this add went past the strict media-type policy (#1759).
	//
	// The policy is a catalogue-population rule, not a veto on what the user
	// may own: the direct insert above never consults it, and the single-work
	// fallback is exempt by #1612's rule that "an explicit add of one specific
	// work must not be vetoed by catalogue-sync heuristics". Both of those are
	// deliberate, because silently refusing an explicit user action is the
	// worse of the two failures.
	//
	// What was missing is that it happened invisibly, so a user who turned the
	// setting on to stop un-grabbable rows appearing had no way to learn that
	// their own add was the exception. The setting's help text now says the
	// same thing, which is the half most people will actually see.
	h.logStrictMediaTypeBypass(ctx, book)

	// 4. Optionally trigger an indexer search. Use the process-lifecycle
	// context so the search goroutine is cancelled on shutdown rather than
	// running against context.Background(). See #846.
	// OriginAdd, not OriginAuthor (#2742): this is one book the user named and
	// explicitly asked to search on add, so the author monitoring rule must
	// leave it alone. The other OriginAuthor site is the catalogue sync fanning
	// out over works it discovered by itself, which the rule does suppress.
	// The run id lets the caller poll how this search ends (#3133); it is on
	// the result and on the book the AddBook handler writes back.
	runID := ""
	if req.SearchOnAdd {
		runID = h.startAddSearch(book)
	}

	return runID, nil
}

// startAddSearch starts the OriginAdd search for book in the background and
// returns its run id, or "" when no searcher is wired. It is the one search
// entry point the Add dialog and every request approval share.
func (h *AuthorHandler) startAddSearch(book *models.Book) string {
	if h.searcher == nil {
		return ""
	}
	runID := h.runs.Start(book.OwnerUserID, book.ID, string(indexer.OriginAdd))
	book.SearchRunID = runID
	go h.searcher.SearchAndGrabBook(indexer.WithSearchOrigin(searchruns.WithRunID(h.bgCtx(), runID), indexer.OriginAdd), *book) // #nosec G118 -- intentional: search must outlive the request
	return runID
}

// searchExistingBookCore searches a book already in the library without
// changing it, for an approval whose book is monitored for the requested
// format but has no file for it (#3961). The row is not written.
func (h *AuthorHandler) searchExistingBookCore(_ context.Context, book *models.Book) string {
	return h.startAddSearch(book)
}

// errBookChangedMeanwhile means a conditional save lost to a concurrent write
// to the same book row (an import setting a file path, say).
var errBookChangedMeanwhile = errors.New("the book changed while it was being saved")

// monitorExistingBookCore is the add for a book that is already in the
// library, used when a request for it is approved (#3835). addBookCore refuses
// such a book on purpose, so the Add dialog can never flip an owned book back
// to wanted by accident. An approver deciding on a request is an explicit act,
// so here the existing row is monitored for mediaType, which the caller has
// already widened to include what the row had, and searched when asked.
// A book the user skipped is wanted again; otherwise status is re-derived from
// the formats still missing, as for any media type change.
//
// The save only lands if the row is as book was read (errBookChangedMeanwhile
// otherwise), because it rewrites every column and a concurrent import must not
// lose its file path to this snapshot.
func (h *AuthorHandler) monitorExistingBookCore(ctx context.Context, book *models.Book, mediaType string, searchOnAdd bool) (addBookResult, error) {
	if book.Status == models.BookStatusSkipped {
		book.Status = models.BookStatusWanted
	}
	runID, err := h.monitorBookAndSearch(ctx, book, addBookParams{MediaType: mediaType, SearchOnAdd: searchOnAdd}, book.UpdatedAtRaw)
	if err != nil {
		return addBookResult{}, err
	}
	return addBookResult{Book: book, SearchRunID: runID}, nil
}
