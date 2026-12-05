package models

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"
)

type DownloadClient struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Type     string `json:"type"`
	Host     string `json:"host"`
	Port     int    `json:"port"`
	APIKey   string `json:"apiKey"`
	UseSSL   bool   `json:"useSsl"`
	URLBase  string `json:"urlBase"`
	Category string `json:"category"`
	// CategoryAudiobook is the category/label/tag used when sending an
	// audiobook download. When empty, audiobooks fall back to Category, which
	// preserves pre-#700 behaviour for clients that have not opted in to the
	// per-media-type split.
	CategoryAudiobook string `json:"categoryAudiobook"`
	PathRemap         string `json:"pathRemap"`
	Priority          int    `json:"priority"`
	Enabled           bool   `json:"enabled"`
	// EnabledForBooks and EnabledForAudiobooks gate whether this client is
	// ever considered for a grab of that media type — independent of which
	// category label Category/CategoryAudiobook assigns it. Both default true
	// so a client handles everything until a user opts it out of one type.
	EnabledForBooks      bool                  `json:"enabledForBooks"`
	EnabledForAudiobooks bool                  `json:"enabledForAudiobooks"`
	RemoveOnImport       bool                  `json:"removeOnImport"`
	CreatedAt            time.Time             `json:"createdAt"`
	UpdatedAt            time.Time             `json:"updatedAt"`
	Health               *DownloadClientHealth `json:"health,omitempty"`

	// Username and Password are used by download clients that authenticate with
	// credentials rather than an API key (e.g. qBittorrent, Transmission).
	// These fields are persisted in dedicated download_clients table columns.
	//
	// APIKey and Password are write-only over the HTTP API: the handlers blank
	// them on every response and report presence through the two booleans
	// below instead (#2213).
	Username string `json:"username"`
	Password string `json:"password"`

	// APIKeyConfigured and PasswordConfigured are response-only. They are
	// never persisted and never read from a request body; the API layer sets
	// them so a caller can tell that a credential is stored without being
	// handed the credential itself.
	APIKeyConfigured   bool `json:"apiKeyConfigured"`
	PasswordConfigured bool `json:"passwordConfigured"`

	// ProxyUsername and ProxyPassword are optional HTTP basic auth credentials
	// for a qBittorrent client behind a reverse proxy that demands them before
	// the request reaches qBittorrent (#3693). They are separate from the
	// client's own Username and Password. ProxyPassword is write-only like
	// Password: blanked on every response, with ProxyPasswordConfigured
	// reporting presence.
	ProxyUsername           string `json:"proxyUsername"`
	ProxyPassword           string `json:"proxyPassword"`
	ProxyPasswordConfigured bool   `json:"proxyPasswordConfigured"`
}

type DownloadClientHealth struct {
	Status  string `json:"status"`
	Message string `json:"message"`
}

type Download struct {
	ID   int64  `json:"id"`
	GUID string `json:"guid"`
	// OwnerUserID scopes the download to the user whose grab created it
	// (#1457). 0 = unowned (persisted as NULL); the downloads list uses the
	// STRICT owner scope, so stamping is what makes a non-admin's queue
	// non-empty under tenancy. Background grabs inherit the book's owner.
	OwnerUserID      int64         `json:"-"`
	BookID           *int64        `json:"bookId"`
	EditionID        *int64        `json:"editionId"`
	IndexerID        *int64        `json:"indexerId"`
	DownloadClientID *int64        `json:"downloadClientId"`
	Title            string        `json:"title"`
	NZBURL           string        `json:"nzbUrl"`
	Size             int64         `json:"size"`
	SABnzbdNzoID     *string       `json:"sabnzbdNzoId"`
	TorrentID        *string       `json:"torrentId"`
	Status           DownloadState `json:"status"`
	Protocol         string        `json:"protocol"`
	Quality          string        `json:"quality"`
	IndexerFlags     string        `json:"indexerFlags"`
	ErrorMessage     string        `json:"errorMessage"`
	AddedAt          time.Time     `json:"addedAt"`
	GrabbedAt        *time.Time    `json:"grabbedAt"`
	CompletedAt      *time.Time    `json:"completedAt"`
	ImportedAt       *time.Time    `json:"importedAt"`
	// DeadAt is when this download entered a state it cannot leave on its own
	// (failed, importBlocked), stamped by the repo writers that put it there
	// and cleared again when a grab claims the row (#2710). NULL for a row
	// that is not dead, and for one that died before migration 091, which the
	// migration backfills from the row's other stamps.
	//
	// It exists because nothing else records the moment of death: added_at,
	// grabbed_at and completed_at all belong to the attempt's beginning, so a
	// cooldown measured from them counts from the wrong instant.
	DeadAt           *time.Time `json:"-"`
	ImportRetryCount int        `json:"importRetryCount"`
	// ImportPath is the on-disk location of the completed download's files,
	// recorded when an import fails because no catalogue book matched (#1589).
	// The queue "Match to book" action imports from here directly. A download
	// held by pair gating (StateImportHeld) records its download path here.
	// A download handed off to an external tool (StateImportExternal) records
	// the exact source files it handed off, which is how the manual import
	// folder scan recognises them; see EncodeHandedOffSources. Empty when no
	// path was recorded (never completed, or imported normally).
	ImportPath string `json:"-"`
	// MediaType is the format slot this grab was made for, MediaTypeEbook or
	// MediaTypeAudiobook, stamped when the grab is created (#1964). The import
	// path reads it ahead of every inference. Empty for a row that predates
	// the column, a manual import, or a grab whose format was never known;
	// callers treat empty as "unknown" and fall back to deriving it.
	MediaType string `json:"-"`
	// HandedOffAt is the earliest moment the external import tool could have
	// had this download's files (#4257). Nil for a download that was never
	// handed off, and for one handed off before migration 142.
	HandedOffAt *time.Time `json:"-"`
}

// EncodeHandedOffSources is the ImportPath value for an external hand-off of
// paths: one path stored as itself, several as a JSON array. The column holds
// one string and no migration is needed for it, and a hand-off can cover many
// files: a torrent's own files inside a shared category folder (Transmission
// reports the folder, the files come separately), or loose audiobook tracks.
// Recording their folder instead would cover every unrelated file beside them.
// An absolute path never starts with "[", so the two forms cannot be confused.
//
// A Linux path is any bytes but NUL, so a name can be invalid UTF-8 (a Latin-1
// name from an old archive), and encoding/json would swap those bytes for
// U+FFFD, naming a file that does not exist. Only such a path is written
// differently: as the object {"b64":"<base64 of its bytes>"} in the array.
// Every valid UTF-8 path is written exactly as before, so a downgrade still
// reads the common case. An object entry cannot be mistaken for a path, since
// it sits inside the array and a path there is always a JSON string. A single
// path is stored as the plain string whatever its bytes: the TEXT column keeps
// them as they are (see the database round trip test).
func EncodeHandedOffSources(paths []string) string {
	kept := make([]string, 0, len(paths))
	for _, p := range paths {
		if p = strings.TrimSpace(p); p != "" {
			kept = append(kept, p)
		}
	}
	switch len(kept) {
	case 0:
		return ""
	case 1:
		return kept[0]
	}
	entries := make([]any, len(kept))
	for i, p := range kept {
		if utf8.ValidString(p) {
			entries[i] = p
		} else {
			entries[i] = handedOffRawPath{B64: base64.StdEncoding.EncodeToString([]byte(p))}
		}
	}
	raw, err := json.Marshal(entries)
	if err != nil {
		return ""
	}
	return string(raw)
}

// handedOffRawPath is how a path that is not valid UTF-8 is recorded.
type handedOffRawPath struct {
	B64 string `json:"b64"`
}

// HandedOffSources decodes ImportPath as EncodeHandedOffSources wrote it. A
// plain path, which is what every other writer stores, comes back as itself.
func (d *Download) HandedOffSources() []string {
	v := strings.TrimSpace(d.ImportPath)
	if v == "" {
		return nil
	}
	if strings.HasPrefix(v, "[") {
		var entries []json.RawMessage
		if err := json.Unmarshal([]byte(v), &entries); err != nil {
			return nil
		}
		paths := make([]string, 0, len(entries))
		for _, e := range entries {
			var s string
			if err := json.Unmarshal(e, &s); err == nil {
				paths = append(paths, s)
				continue
			}
			var o handedOffRawPath
			if err := json.Unmarshal(e, &o); err != nil || o.B64 == "" {
				return nil
			}
			b, err := base64.StdEncoding.DecodeString(o.B64)
			if err != nil {
				return nil
			}
			paths = append(paths, string(b))
		}
		return paths
	}
	return []string{v}
}

// IsOrphanedImport reports whether d finished importing into a book that has
// since been deleted: status imported with no book (#2289). downloads.book_id
// is ON DELETE SET NULL, so such a row outlives its book and, unless a grab
// may reuse it, pins the release's GUID for good.
//
// A NULL book_id alone is not enough: an in flight row can legitimately have
// no book, since a free text grab is matched by the importer later.
//
// The manual grab (api.regrabbable) and the scheduler's auto grab both gate on
// this, and db.DownloadRepo.RetryFailed and RetryDeadForAutoGrab repeat it in
// SQL. Keep them in agreement.
func (d *Download) IsOrphanedImport() bool {
	return d != nil && d.Status == StateImported && d.BookID == nil
}

// BlocksRegrab reports whether d, the existing row holding a release's GUID,
// must stop a fresh grab of that release.
//
// Only live work blocks: a row that is grabbed, downloading, completed,
// importing or imported into a book that still exists. Re-grabbing any of
// those would duplicate a download that is already running or throw away an
// import that already worked.
//
// A dead row does not block (#2710). It is a finished attempt with no
// automatic path out, and the reason it died is usually gone by the time the
// release is chosen again: the reporter had twenty five rows failed on a
// loopback URL refusal and on indexer 429 and 500 responses, all long since
// fixed, and every automatic re-grab of those releases was dropped on the
// GUID. An orphaned import does not block either, for the separate reason
// IsOrphanedImport gives (#2289).
//
// This is the whole predicate for the manual grab (api.regrabbable). The
// scheduler's automatic grab is narrower: see BlocksAutoRegrab.
func (d *Download) BlocksRegrab() bool {
	if d == nil {
		return false
	}
	return !d.Status.IsDeadForRegrab() && !d.IsOrphanedImport()
}

// BlocksAutoRegrab is BlocksRegrab for the scheduler's automatic grab. It
// blocks everything BlocksRegrab blocks, and importBlocked as well.
//
// An importBlocked row's files are still on disk and its release downloaded
// fine; what failed was placing it in the library. Re-downloading is a
// reasonable thing for a person to choose there, which is why the manual grab
// allows it and the queue's Retry import sits next to it, but it is the wrong
// default for an unattended sweep: it fetches bytes that are already on disk,
// leaves the previous torrent in the client untracked (the claim clears
// torrent_id and import_path, and nothing removes the old source), and, since
// nothing blocklists the release, does it again every cycle with a grab
// notification each time. The state has a dedicated manual affordance, and the
// scheduler cannot tell whether the files are still there, so it leaves this
// one alone.
//
// The scheduler also applies a cooldown on top of this, so a release that
// keeps failing is not re-grabbed on every sweep.
func (d *Download) BlocksAutoRegrab() bool {
	if d == nil {
		return false
	}
	return !d.Status.IsDeadForAutoRegrab() && !d.IsOrphanedImport()
}

// DeadRegrabCooldown is how long a failed download row keeps blocking the
// scheduler's automatic re-grab of the same release, measured from the moment
// the row died (models.Download.DeadSince, dead_at).
//
// A finished attempt must not block a re-grab for good (#2710): the causes are
// usually transient, and a release poisoned by one indexer 429 stayed
// ungrabbable until the user deleted the queue row by hand. But it must not be
// retried on every sweep either, because a release that fails at the download
// client fails again the moment it is re-sent, and only the stall path
// blocklists. Six hours sits between the two: shorter than the default twelve
// hour search cadence, so the ordinary next sweep of that book retries the
// release, and longer than the one hour minimum cadence, so the tightest
// configured sweep still cannot hammer the client with it.
//
// A person clicking Grab is not bound by this for their own rows: the manual
// path (api.grab) retries a dead row of theirs immediately. Under tenancy it
// is bound by it for another user's failed row, which it claims on exactly
// the scheduler's terms (db.DownloadRepo.RetryDeadForAutoGrab), so a failed
// row neither pins a release against other users for good nor can be taken
// from its owner the moment it fails.
const DeadRegrabCooldown = 6 * time.Hour

// DeadSince is when this download's last attempt ended, for a row that is
// dead. That is DeadAt, the stamp the repo writes at the moment of death
// (#2710).
//
// The fallback matters only for a row that died before migration 091 and was
// somehow not backfilled: completed_at, else grabbed_at, else added_at. Those
// are all stamps from the attempt's BEGINNING, so the fallback can only report
// a death as older than it was, never newer. It is the same approximation the
// backfill uses, kept here so a missing stamp cannot make a dead row
// permanently ineligible.
//
// db.DownloadRepo.RetryDeadForAutoGrab computes the same value in SQL as
// COALESCE(dead_at, completed_at, grabbed_at, added_at); keep the two in
// agreement.
func (d *Download) DeadSince() time.Time {
	switch {
	case d == nil:
		return time.Time{}
	case d.DeadAt != nil:
		return *d.DeadAt
	case d.CompletedAt != nil:
		return *d.CompletedAt
	case d.GrabbedAt != nil:
		return *d.GrabbedAt
	default:
		return d.AddedAt
	}
}

// Legacy status aliases — callers should prefer the typed State* constants in
// download_state.go. These are kept for any scanner comparisons that still use
// the old names; they will be removed in a future cleanup.
const (
	DownloadStatusDownloading = StateDownloading
	DownloadStatusCompleted   = StateCompleted
	DownloadStatusFailed      = StateFailed
	DownloadStatusImported    = StateImported
)
