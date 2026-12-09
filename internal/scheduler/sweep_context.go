package scheduler

import (
	"context"
	"log/slog"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/indexer"
	"github.com/vavallee/bindery/internal/models"
)

// sweepContext is a snapshot of the tables an automatic search reads that
// cannot change while one sweep runs. searchWanted loads them once and hands
// the same snapshot to every book, instead of every book reloading the indexer
// list, the whole blocklist, the delay profiles and the preferred-language
// setting for itself. The blocklist grows monotonically, so the old shape cost
// O(wanted books x blocklist rows) of decoding per tick (#2370).
//
// A nil *sweepContext means "no sweep in progress": each value is loaded on
// demand, which is what SearchAndGrabBook's other callers (the on-add hook, the
// stall re-search, the API) get, and what keeps a one-off search reading fresh
// state.
type sweepContext struct {
	indexers []models.Indexer
	// blocklistLoaded distinguishes "the blocklist is empty" from "the
	// blocklist could not be read", because only the first should still build
	// the spec. Same distinction the per-book code made with its err check.
	blocklist       []models.BlocklistEntry
	blocklistLoaded bool
	delayProfiles   []models.DelayProfile
	preferredLang   string
	// unmonitoredAuthors is the set of author ids whose monitored flag is off
	// (#2742). Loaded with the rest so the author monitoring rule costs one
	// query per sweep rather than one per wanted book, which is the whole
	// point of this type.
	//
	// unmonitoredAuthorsLoaded separates "every author is monitored" from
	// "the authors table could not be read", the same distinction
	// blocklistLoaded makes: only the first may suppress a grab, because a
	// failed read must not silently stop the sweep grabbing anything.
	unmonitoredAuthors       map[int64]bool
	unmonitoredAuthorsLoaded bool
}

// newSweepContext loads the sweep-invariant tables once. It returns nil when
// the indexer list cannot be read, which drops the sweep back to the per-book
// lazy path so each book reports (and fails on) the error the way it always
// has, rather than the whole sweep silently searching no indexers.
func (s *Scheduler) newSweepContext(ctx context.Context) *sweepContext {
	sweep := &sweepContext{}
	if s.indexers != nil {
		idxs, err := s.indexers.List(ctx)
		if err != nil {
			slog.Error("wanted sweep: failed to list indexers, falling back to a per-book load", "error", err)
			return nil
		}
		sweep.indexers = idxs
	}
	if s.blocklist != nil {
		if entries, err := s.blocklist.List(ctx); err != nil {
			slog.Warn("wanted sweep: failed to load the blocklist", "error", err)
		} else {
			sweep.blocklist = entries
			sweep.blocklistLoaded = true
		}
	}
	if s.delayProfiles != nil {
		if profiles, err := s.delayProfiles.List(ctx); err != nil {
			slog.Warn("wanted sweep: failed to load delay profiles", "error", err)
		} else {
			sweep.delayProfiles = profiles
		}
	}
	if s.authors != nil {
		if ids, err := s.authors.UnmonitoredAuthorIDs(ctx); err != nil {
			slog.Warn("wanted sweep: failed to load unmonitored authors, falling back to a per-book load", "error", err)
		} else {
			sweep.unmonitoredAuthors = ids
			sweep.unmonitoredAuthorsLoaded = true
		}
	}
	sweep.preferredLang = s.loadPreferredLanguage(ctx)
	return sweep
}

// skipUnmonitoredAuthor reports whether this search must not run because the
// book's author is not monitored, and logs the reason when it does.
//
// Two rules meet here, and both are load bearing:
//
//   - Only an automatic search is suppressed. SearchOrigin.Automatic draws
//     that line, and a search the user asked for by name still runs, so
//     unmonitoring an author never breaks "search this book now".
//   - The author flag wins outright, whatever the book's own monitored flag
//     says. That is the #2742 report: a bulk unmonitor on the Authors page
//     wrote the author flag and never cascaded to the books, so every book
//     under those 200 authors was still monitored and the sweep kept grabbing.
//     Reading the author directly means a stale or partly cascaded state
//     cannot grab either.
//
// It fails open, like autoGrabEnabled: no authors repo, an unreadable row, or
// a book whose author has gone all keep searching. Closing on a failed read
// would turn one bad query into a library that silently stops grabbing, which
// is a worse failure than the one this fixes.
func (s *Scheduler) skipUnmonitoredAuthor(ctx context.Context, book models.Book, sweep *sweepContext) bool {
	if !indexer.SearchOriginFrom(ctx).Automatic() {
		return false
	}
	name, unmonitored := s.authorMonitorState(ctx, book, sweep)
	if !unmonitored {
		return false
	}
	slog.Info("skipping automatic search: the author is not monitored",
		"book_id", book.ID, "title", book.Title, "author", name,
		"origin", string(indexer.SearchOriginFrom(ctx)), "issue", 2742)
	return true
}

// authorMonitorState answers "is this book's author unmonitored", plus the
// author name for the log line. The sweep snapshot answers it without a query
// when there is one; a one-off search loads the single author it needs.
func (s *Scheduler) authorMonitorState(ctx context.Context, book models.Book, sweep *sweepContext) (string, bool) {
	name := ""
	if book.Author != nil {
		name = book.Author.Name
	}
	if sweep != nil && sweep.unmonitoredAuthorsLoaded {
		return name, sweep.unmonitoredAuthors[book.AuthorID]
	}
	if s.authors == nil {
		return name, false
	}
	author, err := s.authors.GetByID(ctx, book.AuthorID)
	if err != nil {
		slog.Warn("failed to load the author for a search, allowing it", "book_id", book.ID, "author_id", book.AuthorID, "error", err)
		return name, false
	}
	if author == nil {
		return name, false
	}
	if name == "" {
		name = author.Name
	}
	return name, !author.Monitored
}

// sweepIndexers returns the indexer list for one search: the sweep snapshot
// when there is one, a fresh load otherwise.
func (s *Scheduler) sweepIndexers(ctx context.Context, sweep *sweepContext) ([]models.Indexer, error) {
	if sweep != nil {
		return sweep.indexers, nil
	}
	if s.indexers == nil {
		return nil, nil
	}
	return s.indexers.List(ctx)
}

// sweepBlocklist returns the blocklist entries and whether they were readable.
// A false second value means the blocklist spec must not be built, matching the
// pre-snapshot behaviour of skipping the spec when the load errored.
func (s *Scheduler) sweepBlocklist(ctx context.Context, sweep *sweepContext) ([]models.BlocklistEntry, bool) {
	if sweep != nil {
		return sweep.blocklist, sweep.blocklistLoaded
	}
	if s.blocklist == nil {
		return nil, false
	}
	entries, err := s.blocklist.List(ctx)
	if err != nil {
		return nil, false
	}
	return entries, true
}

// sweepDelayProfiles returns the delay profiles for one search.
func (s *Scheduler) sweepDelayProfiles(ctx context.Context, sweep *sweepContext) []models.DelayProfile {
	if sweep != nil {
		return sweep.delayProfiles
	}
	if s.delayProfiles == nil {
		return nil
	}
	profiles, err := s.delayProfiles.List(ctx)
	if err != nil {
		return nil
	}
	return profiles
}

// sweepPreferredLanguage returns the search.preferredLanguage setting for one
// search.
func (s *Scheduler) sweepPreferredLanguage(ctx context.Context, sweep *sweepContext) string {
	if sweep != nil {
		return sweep.preferredLang
	}
	return s.loadPreferredLanguage(ctx)
}

// loadPreferredLanguage reads the global search.preferredLanguage setting,
// falling back to "" (no filter) when it is unset or unreadable.
func (s *Scheduler) loadPreferredLanguage(ctx context.Context) string {
	if s.settings == nil {
		return ""
	}
	langSetting, err := s.settings.Get(ctx, "search.preferredLanguage")
	if err != nil {
		slog.Warn("failed to load preferred search language", "error", err)
		return ""
	}
	if langSetting == nil {
		return ""
	}
	return langSetting.Value
}

// resolveAllowedLanguages returns the parsed allowed-language list for an
// author's metadata profile, mirroring the api package's resolver. Returns
// empty (no filter) when the repo is unattached or the profile cannot be
// loaded — falling back to English-only would silently break users whose
// indexers return language-tagged releases.
func (s *Scheduler) resolveAllowedLanguages(ctx context.Context, author *models.Author) []string {
	if s.profiles == nil {
		return nil
	}
	res, err := db.ResolveMetadataProfile(ctx, s.profiles, author)
	if err != nil {
		return nil
	}
	return models.ParseAllowedLanguages(res.Profile.AllowedLanguages)
}
