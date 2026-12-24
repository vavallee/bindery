package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/vavallee/bindery/internal/downloader/clienthost"
	"github.com/vavallee/bindery/internal/models"
)

type DownloadRepo struct {
	db *sql.DB
}

const downloadSelectColumns = `
	id, guid, book_id, edition_id, indexer_id, download_client_id,
	title, nzb_url, size, sabnzbd_nzo_id, torrent_id, status, protocol,
	quality, indexer_flags, error_message, added_at, grabbed_at, completed_at, imported_at,
	dead_at, import_retry_count, COALESCE(owner_user_id, 0), import_path, media_type, handed_off_at`

// deadAtSQL is the moment a dead download's attempt ended, as the scheduler's
// re-grab cooldown measures it. dead_at is the stamp written at the moment of
// death (migration 091); the rest of the chain only covers a row that died
// before that column existed and escaped the backfill, and can only report a
// death as older than it was. Keep it in step with models.Download.DeadSince.
const deadAtSQL = `COALESCE(dead_at, completed_at, grabbed_at, added_at)`

// deadStamp is the value to write into dead_at for a row moving to next: the
// moment of death for a state the row cannot leave on its own, and NULL for
// every other state, which is what clears the stamp when a blocked row is
// re-armed. Keep the condition in step with models.DownloadState.IsDeadForRegrab.
func deadStamp(next models.DownloadState, now time.Time) any {
	if next.IsDeadForRegrab() {
		return now
	}
	return nil
}

func NewDownloadRepo(db *sql.DB) *DownloadRepo {
	return &DownloadRepo{db: db}
}

func (r *DownloadRepo) List(ctx context.Context) ([]models.Download, error) {
	return r.query(ctx, "SELECT "+downloadSelectColumns+" FROM downloads ORDER BY added_at DESC")
}

func (r *DownloadRepo) ListByUser(ctx context.Context, userID int64) ([]models.Download, error) {
	where, args := QueryScope("", userID)
	q := "SELECT " + downloadSelectColumns + " FROM downloads " + where + " ORDER BY added_at DESC"
	return r.query(ctx, q, args...)
}

// The queue view's list is two selects joined by UNION ALL, one per kind of
// row it shows, so that each can use its own index (migration 140) and neither
// reads an import that is too old to list:
//
//   - activeOpenSelect: every row that is not imported, however old. The state
//     is written into the SQL rather than bound because SQLite only uses the
//     partial index idx_downloads_not_imported when the query repeats the
//     index's own predicate.
//   - activeRecentSelect: imported rows that finished at or after the bound
//     time, found through idx_downloads_status_finished. The COALESCE must stay
//     identical to the one in that index.
//
// As one statement with an OR between the two conditions, SQLite walked
// idx_downloads_added_at and fetched every row of the table to test it.
// TestActiveQueueSelectsMatchStateImported pins the literal to
// models.StateImported.
const (
	activeOpenSelect   = "SELECT " + downloadSelectColumns + " FROM downloads WHERE status <> 'imported'"
	activeRecentSelect = "SELECT " + downloadSelectColumns + " FROM downloads WHERE status = 'imported'" +
		" AND COALESCE(imported_at, completed_at, added_at) >= ?"
)

// activeQuery builds the queue view's statement and its arguments. userID 0
// lists every owner's rows; any other value adds QueryScope's strict owner
// equality to both selects. Rows come back newest first, and rows added at the
// same instant highest id first, which is the order the single index walk this
// replaced produced.
func activeQuery(userID int64, importedSince time.Time) (string, []any) {
	open, openArgs := QueryScope(activeOpenSelect, userID)
	recent, recentArgs := QueryScope(activeRecentSelect, userID, importedSince.UTC())
	return "SELECT * FROM (" + open + " UNION ALL " + recent + ") ORDER BY added_at DESC, id DESC",
		append(openArgs, recentArgs...)
}

// ListActive returns the downloads the queue view shows, newest first: every
// row EXCEPT an imported one that finished before importedSince.
//
// Imported is the only state hidden, and only once it is old. It is the one
// state with nothing left to do: the book is in the library, there is no Retry
// or Match, and the history page already records the grab and the import. Every
// other state stays however old it is, because each is either live work
// (grabbed, downloading, completed, importPending, importing, importExternal,
// importHeld) or waiting for a person (importFailed, importBlocked and failed,
// which carry Retry, Retry import, Match to book and Remove). Hiding any of
// those by age would hide an action the user has not taken yet.
//
// The age of an imported row is imported_at, falling back to completed_at and
// then added_at for a row written before imported_at was stamped.
//
// It exists so the queue endpoint, which the UI polls every 5 seconds, does not
// load and serialise the whole table on every request, and since migration 140
// does not read the hidden rows either. The table gains a row per grab and
// nothing removed old ones before TrimTerminal.
func (r *DownloadRepo) ListActive(ctx context.Context, importedSince time.Time) ([]models.Download, error) {
	q, args := activeQuery(0, importedSince)
	return r.query(ctx, q, args...)
}

// ListActiveByUser is ListActive scoped to one owner with the strict equality
// ListByUser uses.
func (r *DownloadRepo) ListActiveByUser(ctx context.Context, userID int64, importedSince time.Time) ([]models.Download, error) {
	q, args := activeQuery(userID, importedSince)
	return r.query(ctx, q, args...)
}

// ListByNzoIDs returns the downloads whose sabnzbd_nzo_id is one of ids, keyed
// by that id, in one query per 500 ids. It is GetByNzoID for a whole poll's
// worth of queue items at once, so a poller does not run one query per item.
//
// When two rows name the same id the lowest download id wins, which is the row
// GetByNzoID returns (the index walks in rowid order within one key). Blank ids
// match nothing, and ids that no row names are simply absent from the map.
func (r *DownloadRepo) ListByNzoIDs(ctx context.Context, ids []string) (map[string]models.Download, error) {
	out := make(map[string]models.Download, len(ids))
	const chunk = 500
	for start := 0; start < len(ids); start += chunk {
		end := min(start+chunk, len(ids))
		args := make([]any, 0, end-start)
		for _, id := range ids[start:end] {
			if id != "" {
				args = append(args, id)
			}
		}
		if len(args) == 0 {
			continue
		}
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(args)), ",")
		rows, err := r.query(ctx,
			"SELECT "+downloadSelectColumns+" FROM downloads WHERE sabnzbd_nzo_id IN ("+placeholders+") ORDER BY id ASC",
			args...)
		if err != nil {
			return nil, err
		}
		for _, d := range rows {
			if d.SABnzbdNzoID == nil {
				continue
			}
			if _, taken := out[*d.SABnzbdNzoID]; !taken {
				out[*d.SABnzbdNzoID] = d
			}
		}
	}
	return out, nil
}

func (r *DownloadRepo) ListByStatus(ctx context.Context, status models.DownloadState) ([]models.Download, error) {
	return r.query(ctx, "SELECT "+downloadSelectColumns+" FROM downloads WHERE status=? ORDER BY added_at DESC", status)
}

// ListByStatuses returns the downloads in any of the given states, in one
// query. Callers that care about several states at once (the wanted sweep's
// in-flight filter) used to loop ListByStatus and scan the table once per
// state (#2370). No statuses returns no rows and no query.
//
// The placeholders are generated from the argument count and every value is
// bound, so nothing from the caller reaches the SQL text.
func (r *DownloadRepo) ListByStatuses(ctx context.Context, statuses ...models.DownloadState) ([]models.Download, error) {
	if len(statuses) == 0 {
		return nil, nil
	}
	in, args := statusIn(statuses)
	return r.query(ctx,
		"SELECT "+downloadSelectColumns+" FROM downloads WHERE "+in+" ORDER BY added_at DESC",
		args...)
}

// statusIn is the "status IN (?,…)" predicate for statuses, with its
// arguments. statuses must not be empty.
func statusIn(statuses []models.DownloadState) (string, []any) {
	args := make([]any, len(statuses))
	for i, st := range statuses {
		args[i] = st
	}
	return "status IN (" + strings.TrimSuffix(strings.Repeat("?,", len(statuses)), ",") + ")", args
}

// CountByStatuses counts the downloads in any of the given states, scoped to
// one owner when userID is non zero (strict equality, as ListActiveByUser).
// It is the nav badge's query: one COUNT, no rows loaded.
func (r *DownloadRepo) CountByStatuses(ctx context.Context, userID int64, statuses ...models.DownloadState) (int, error) {
	if len(statuses) == 0 {
		return 0, nil
	}
	in, args := statusIn(statuses)
	where, args := QueryScope("WHERE "+in, userID, args...)
	var n int
	if err := r.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM downloads "+where, args...).Scan(&n); err != nil {
		return 0, fmt.Errorf("count downloads by status: %w", err)
	}
	return n, nil
}

// CountByStatus returns the number of downloads in each status across every
// owner. It backs the bindery_queue_items gauge, which an operator scrapes,
// so it is one indexed GROUP BY and carries no per user detail.
func (r *DownloadRepo) CountByStatus(ctx context.Context) (map[string]int, error) {
	rows, err := r.db.QueryContext(ctx, "SELECT status, COUNT(*) FROM downloads GROUP BY status")
	if err != nil {
		return nil, fmt.Errorf("count downloads by status: %w", err)
	}
	defer rows.Close()
	out := make(map[string]int)
	for rows.Next() {
		var status string
		var n int
		if err := rows.Scan(&status, &n); err != nil {
			return nil, fmt.Errorf("count downloads by status: %w", err)
		}
		out[status] = n
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("count downloads by status: %w", err)
	}
	return out, nil
}

func (r *DownloadRepo) ListByStatusAndUser(ctx context.Context, status models.DownloadState, userID int64) ([]models.Download, error) {
	where, args := QueryScope("WHERE status=?", userID, status)
	return r.query(ctx, "SELECT "+downloadSelectColumns+" FROM downloads "+where+" ORDER BY added_at DESC", args...)
}

func (r *DownloadRepo) GetByGUID(ctx context.Context, guid string) (*models.Download, error) {
	dl, err := r.query(ctx, "SELECT "+downloadSelectColumns+" FROM downloads WHERE guid=?", guid)
	if err != nil || len(dl) == 0 {
		return nil, err
	}
	return &dl[0], nil
}

func (r *DownloadRepo) GetByID(ctx context.Context, id int64) (*models.Download, error) {
	dl, err := r.query(ctx, "SELECT "+downloadSelectColumns+" FROM downloads WHERE id=?", id)
	if err != nil || len(dl) == 0 {
		return nil, err
	}
	return &dl[0], nil
}

func (r *DownloadRepo) GetByNzoID(ctx context.Context, nzoID string) (*models.Download, error) {
	dl, err := r.query(ctx, "SELECT "+downloadSelectColumns+" FROM downloads WHERE sabnzbd_nzo_id=?", nzoID)
	if err != nil || len(dl) == 0 {
		return nil, err
	}
	return &dl[0], nil
}

// ListByClientTorrentID returns every download whose torrent_id is torrentID
// on client or on any other client entry that talks to the same daemon,
// across all owners. A torrent client adopts a torrent it already holds when a
// grab sends the same info hash again, so several rows can name one torrent,
// and two entries configured against one daemon (separate ebook and audiobook
// entries, say) adopt across each other. Callers use this to find out whether
// anything else still depends on a torrent before removing it from the client.
//
// torrent_id is written lower case (SetTorrentID), but the comparison folds
// case anyway so a row written by an older path still matches. An empty or
// whitespace only id never matches anything, and neither does a NULL one.
func (r *DownloadRepo) ListByClientTorrentID(ctx context.Context, client *models.DownloadClient, torrentID string) ([]models.Download, error) {
	torrentID = strings.ToLower(strings.TrimSpace(torrentID))
	if torrentID == "" || client == nil {
		return nil, nil
	}
	return r.listOnSameDaemon(ctx, client, "LOWER(TRIM(torrent_id))=?", torrentID)
}

// ListByClientNzoID is ListByClientTorrentID for the usenet clients, keyed on
// sabnzbd_nzo_id (SABnzbd's nzo id, or NZBGet's numeric NZBID as text).
func (r *DownloadRepo) ListByClientNzoID(ctx context.Context, client *models.DownloadClient, nzoID string) ([]models.Download, error) {
	nzoID = strings.TrimSpace(nzoID)
	if nzoID == "" || client == nil {
		return nil, nil
	}
	return r.listOnSameDaemon(ctx, client, "TRIM(sabnzbd_nzo_id)=?", nzoID)
}

// listOnSameDaemon runs cond against the downloads of client and of every
// other client entry of the same type whose connection target
// (clienthost.TargetKey) matches client's.
func (r *DownloadRepo) listOnSameDaemon(ctx context.Context, client *models.DownloadClient, cond string, arg any) ([]models.Download, error) {
	ids, err := r.sameDaemonClientIDs(ctx, client)
	if err != nil {
		return nil, err
	}
	args := make([]any, 0, len(ids)+1)
	for _, id := range ids {
		args = append(args, id)
	}
	args = append(args, arg)
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	return r.query(ctx,
		"SELECT "+downloadSelectColumns+" FROM downloads WHERE download_client_id IN ("+placeholders+") AND "+cond,
		args...)
}

// sameDaemonClientIDs returns client.ID plus the ids of every other client
// entry of the same type configured against the same daemon.
func (r *DownloadRepo) sameDaemonClientIDs(ctx context.Context, client *models.DownloadClient) ([]int64, error) {
	ids := []int64{client.ID}
	want := clienthost.TargetKey(client.Type, client.Host, client.Port, client.UseSSL, client.URLBase)
	rows, err := r.db.QueryContext(ctx,
		"SELECT id, host, port, use_ssl, url_base FROM download_clients WHERE LOWER(type)=LOWER(?) AND id<>?",
		client.Type, client.ID)
	if err != nil {
		return nil, fmt.Errorf("list download clients on the same daemon: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			id      int64
			host    string
			port    int
			ssl     bool
			urlBase sql.NullString
		)
		if err := rows.Scan(&id, &host, &port, &ssl, &urlBase); err != nil {
			return nil, fmt.Errorf("scan download client: %w", err)
		}
		if clienthost.TargetKey(client.Type, host, port, ssl, urlBase.String) == want {
			ids = append(ids, id)
		}
	}
	return ids, rows.Err()
}

// downloadOwnerArg maps 0 to NULL so unowned downloads keep the legacy
// NULL-owner representation (matching CreateForUser's ownerArg idiom).
func downloadOwnerArg(ownerUserID int64) any {
	if ownerUserID == 0 {
		return nil
	}
	return ownerUserID
}

func (r *DownloadRepo) Create(ctx context.Context, d *models.Download) error {
	now := time.Now().UTC()
	result, err := r.db.ExecContext(ctx, `
		INSERT INTO downloads (guid, book_id, edition_id, indexer_id, download_client_id,
		                       title, nzb_url, size, sabnzbd_nzo_id, torrent_id, status, protocol,
		                       quality, indexer_flags, error_message, owner_user_id, media_type, added_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		d.GUID, d.BookID, d.EditionID, d.IndexerID, d.DownloadClientID,
		d.Title, d.NZBURL, d.Size, d.SABnzbdNzoID, d.TorrentID, d.Status, d.Protocol,
		d.Quality, d.IndexerFlags, d.ErrorMessage, downloadOwnerArg(d.OwnerUserID), d.MediaType, now)
	if err != nil {
		return fmt.Errorf("create download: %w", err)
	}
	id, err := result.LastInsertId()
	if err != nil {
		return fmt.Errorf("get download id: %w", err)
	}
	d.ID = id
	d.AddedAt = now
	return nil
}

// RetryFailed atomically claims an existing DEAD download row for a re-grab of
// the same release, resetting it to StateGrabbed with a clean error message,
// timestamps and retry count. It returns false when the row has since moved to
// a state that is not re-grabbable, which is what makes the claim atomic
// against a concurrent grab.
//
// Two states qualify. StateFailed is the download-side failure. StateImportBlocked
// (#1955) is the import-side one: terminal to every automatic path, so without
// this the row pins the GUID forever and every later Grab of that release
// answers "already grabbed".
//
// So does one further kind of row: an imported download whose book has been
// deleted (#2289). book_id is ON DELETE SET NULL, so the row outlives its book
// and would otherwise pin the GUID for good. The book_id IS NULL condition sits
// in the WHERE clause rather than only in the caller, so an imported row that
// still has its book can never be claimed, whatever the caller decided.
//
// Every per grab column is rewritten or reset, so the claimed row carries
// nothing of the grab it replaces. Two of them were missed until #2289:
// owner_user_id takes d's owner, because the row is now that user's download
// (keeping the old owner showed it in their queue instead, 404ed the new
// grabber's own actions on it, and let the old owner delete it and the torrent
// with it); and import_path is cleared, because Match to book imports straight
// from it and would pick up the previous grab's files. guid is the reuse key;
// edition_id and indexer_flags are the caller's to pass.
//
// Keep this in sync with api.regrabbable, which gates the caller.
func (r *DownloadRepo) RetryFailed(ctx context.Context, d *models.Download) (bool, error) {
	return r.claimForRegrab(ctx, d,
		regrabClaimSQL+`(status IN (?, ?) OR (status=? AND book_id IS NULL))`,
		models.StateFailed, models.StateImportBlocked, models.StateImported)
}

// RetryImported is RetryFailed for a grab the user forced over an earlier
// import of the same release (#2289): the same reset, claimed only while the
// row is still imported, book or no book. A row that moved to any other state
// since the caller read it is refused, so a force can never take over live
// work. The caller (api.forceRegrabbable) decides who may force.
func (r *DownloadRepo) RetryImported(ctx context.Context, d *models.Download) (bool, error) {
	return r.claimForRegrab(ctx, d, regrabClaimSQL+`status=?`, models.StateImported)
}

// RetryDeadForAutoGrab is RetryFailed for the scheduler's auto grab: the same
// reset, over a narrower set of rows, with one extra condition of its own.
//
// A failed row is claimed only when it died at or before deadBefore. That
// cooldown is what keeps the auto grab from looping: without it the scheduler
// would re-grab a release that fails at the client on every sweep, and the
// sweep can run as often as hourly. A manual grab has no such bound because a
// person asked for it. An orphaned import (imported, book deleted) is claimed
// whatever its age, exactly as before (#2289): nothing about it will change
// with time.
//
// StateImportBlocked is claimable by RetryFailed and NOT here, for the reasons
// models.Download.BlocksAutoRegrab gives. The accepted states are exactly the
// ones models.Download.BlocksAutoRegrab lets through, and
// TestRetryDeadForAutoGrabMatchesThePredicate fails if they diverge.
//
// deadAtSQL is when the attempt ended; times are stored as RFC3339 UTC, so the
// bound time.Time compares correctly against them.
//
// The cooldown lives in SQL rather than only in the caller for the same reason
// the states do: between the scheduler reading the row and claiming it, a
// manual grab can claim it and fail, leaving a row that died seconds ago where
// the scheduler saw one that died months ago.
func (r *DownloadRepo) RetryDeadForAutoGrab(ctx context.Context, d *models.Download, deadBefore time.Time) (bool, error) {
	return r.claimForRegrab(ctx, d,
		regrabClaimSQL+`((status=? AND `+deadAtSQL+` <= ?)
		       OR (status=? AND book_id IS NULL))`,
		models.StateFailed, deadBefore.UTC(), models.StateImported)
}

// regrabClaimSQL is the UPDATE shared by RetryFailed and RetryDeadForAutoGrab.
// It rewrites or resets every per grab column; each claim appends the states
// it accepts after the trailing AND.
const regrabClaimSQL = `
		UPDATE downloads
		SET book_id=?,
		    edition_id=?,
		    indexer_id=?,
		    download_client_id=?,
		    title=?,
		    nzb_url=?,
		    size=?,
		    sabnzbd_nzo_id=NULL,
		    torrent_id=NULL,
		    status=?,
		    protocol=?,
		    quality=?,
		    indexer_flags=?,
		    owner_user_id=?,
		    media_type=?,
		    error_message='',
		    import_path='',
		    added_at=?,
		    grabbed_at=NULL,
		    completed_at=NULL,
		    imported_at=NULL,
		    dead_at=NULL,
		    client_seen_at=NULL,
		    handed_off_at=NULL,
		    import_retry_count=0
		WHERE id=? AND `

// claimForRegrab runs one of the regrabClaimSQL claims and, when it took the
// row, mirrors the reset onto d.
func (r *DownloadRepo) claimForRegrab(ctx context.Context, d *models.Download, query string, states ...any) (bool, error) {
	now := time.Now().UTC()
	args := []any{
		d.BookID, d.EditionID, d.IndexerID, d.DownloadClientID,
		d.Title, d.NZBURL, d.Size, models.StateGrabbed, d.Protocol,
		d.Quality, d.IndexerFlags, downloadOwnerArg(d.OwnerUserID), d.MediaType, now, d.ID,
	}
	args = append(args, states...)
	result, err := r.db.ExecContext(ctx, query, args...)
	if err != nil {
		return false, fmt.Errorf("retry failed download: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("retry failed download rows affected: %w", err)
	}
	if affected == 0 {
		return false, nil
	}
	d.Status = models.StateGrabbed
	d.SABnzbdNzoID = nil
	d.TorrentID = nil
	d.ErrorMessage = ""
	d.AddedAt = now
	d.GrabbedAt = nil
	d.CompletedAt = nil
	d.ImportedAt = nil
	d.DeadAt = nil
	d.ImportRetryCount = 0
	d.ImportPath = ""
	d.HandedOffAt = nil
	return true, nil
}

// ResetImportRetry atomically re-enables scanner retries for a download stuck
// in StateImportFailed — or one already terminally blocked (StateImportBlocked)
// after exhausting its retry budget, which it flips back to StateImportFailed so
// the scanner picks it up again with a fresh count (#1589). It returns
// accepted=false when the row exists but is in another (non-recoverable) state,
// and found=false when no row exists.
//
// The retry also clears error_message (#1633). The message describes the attempt
// that just got re-armed ("import retry limit reached (3 attempts)"), so keeping
// it would leave a healthy row contradicting itself: only StateImported clears
// the field on the way through UpdateStatus, and the external hand-off settles
// in StateImportExternal instead, where the row lives in the queue permanently
// and would display the stale error next to an import that demonstrably worked.
//
// An incomplete download keeps a short marker (#4361). Without it the scanner
// cannot tell that an empty file list from the client must not be imported.
func (r *DownloadRepo) ResetImportRetry(ctx context.Context, id int64) (accepted bool, found bool, err error) {
	// dead_at is cleared with the rest: a re-armed row is no longer dead, and
	// leaving the stamp would have it describe an attempt that is being
	// retried (#2710).
	result, err := r.db.ExecContext(ctx,
		"UPDATE downloads SET import_retry_count=0, error_message=CASE WHEN instr(error_message, ?)=1 THEN ? ELSE '' END, dead_at=NULL, status=? WHERE id=? AND status IN (?, ?)",
		models.IncompleteDownloadPrefix, models.IncompleteDownloadPrefix+"checking again for the missing files",
		models.StateImportFailed, id, models.StateImportFailed, models.StateImportBlocked)
	if err != nil {
		return false, false, fmt.Errorf("reset import retry: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, false, fmt.Errorf("reset import retry rows affected: %w", err)
	}
	if affected > 0 {
		return true, true, nil
	}

	var existingID int64
	if err := r.db.QueryRowContext(ctx, "SELECT id FROM downloads WHERE id=?", id).Scan(&existingID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, false, nil
		}
		return false, false, fmt.Errorf("lookup download for import retry: %w", err)
	}
	return false, true, nil
}

// UpdateStatus validates the transition from the current state to next and
// applies it, also stamping the per-state timestamp column when one is
// associated with the destination state.
//
// Invariant (Wave 4 / finding 22): grabbed_at MUST be populated whenever the
// download has ever entered StateGrabbed or any later in-flight state. The
// stall detector and queue UI both filter on grabbed_at being non-NULL, so a
// row that leaves it NULL is invisible to stall detection and shows a blank
// "grabbed" timestamp in the queue.
//
// Historically StateGrabbed itself was only set by Create (which writes
// added_at, not grabbed_at) and the StateDownloading branch below was the
// only path that stamped grabbed_at. A direct StateGrabbed -> StateCompleted
// hop (#769 duplicate-add fast-path: qBittorrent reports the torrent already
// at 100 percent and the scanner skips Downloading) therefore left grabbed_at
// NULL forever. Auto-stamping it here whenever the row transitions out of
// StateGrabbed without it ever having been set fixes the wedge without
// requiring every caller to remember.
//
// SetGrabbedAt remains available for callers that need to restore a historical
// value (backup replay, manual fixup). The auto-stamp only fires when
// grabbed_at IS NULL, so it never clobbers a value SetGrabbedAt has written.
func (r *DownloadRepo) UpdateStatus(ctx context.Context, id int64, next models.DownloadState) error {
	// Look up the current state to validate the transition.
	var current models.DownloadState
	err := r.db.QueryRowContext(ctx, "SELECT status FROM downloads WHERE id=?", id).Scan(&current)
	if err != nil {
		return fmt.Errorf("lookup current state: %w", err)
	}
	if !current.CanTransitionTo(next) {
		return models.ErrInvalidTransition{From: current, To: next}
	}

	now := time.Now().UTC()
	// Every UPDATE below guards on `status=current` so the check-and-set is
	// atomic in a single statement. The CanTransitionTo check above is only a
	// fast-path/early-exit: between that read and the write, a concurrent
	// writer could have moved the row on (re-completing an already-imported
	// row, double-stamping a timestamp, or any other illegal hop). The SQL
	// guard is the real safety — if the status has changed out from under us
	// the UPDATE matches zero rows and we report the transition as invalid
	// rather than clobbering the new state. See RetryFailed /
	// RecoverInterruptedImports for the same pattern.
	var result sql.Result
	switch next {
	case models.StateDownloading:
		// Stamp grabbed_at on the Grabbed -> Downloading transition. The
		// COALESCE preserves an earlier SetGrabbedAt value (e.g. a replayed
		// historical timestamp) so an explicit override is never clobbered.
		result, err = r.db.ExecContext(ctx,
			"UPDATE downloads SET status=?, grabbed_at=COALESCE(grabbed_at, ?) WHERE id=? AND status=?",
			next, now, id, current)
	case models.StateCompleted:
		// Backfill grabbed_at on the duplicate-add fast-path (#769 and finding
		// 22): a torrent that was already at 100 percent jumps straight from
		// StateGrabbed to StateCompleted without ever passing through
		// StateDownloading. Without the backfill the row stays invisible to
		// the stall detector (which filters on grabbed_at IS NOT NULL) and
		// shows an empty Grabbed column in the queue UI.
		result, err = r.db.ExecContext(ctx,
			"UPDATE downloads SET status=?, completed_at=?, grabbed_at=COALESCE(grabbed_at, ?) WHERE id=? AND status=?",
			next, now, now, id, current)
	case models.StateImported:
		// Clear any stale error_message: a download that failed (e.g. unmatched)
		// and later imported — via manual match (#1589) or a client re-poll —
		// is no longer in error, so the queue must not keep showing the old
		// "could not match…" line next to an Imported status.
		result, err = r.db.ExecContext(ctx,
			"UPDATE downloads SET status=?, imported_at=?, error_message='' WHERE id=? AND status=?", next, now, id, current)
	default:
		// StateGrabbed -> StateFailed (couldn't send to client) deliberately
		// leaves grabbed_at NULL: nothing was ever grabbed. All other forward
		// transitions stay in the import lifecycle, which is gated by the
		// validTransitions table and only reachable after StateCompleted has
		// already backfilled grabbed_at above.
		//
		// This is also the branch a row dies on (grabbed/downloading ->
		// failed, importing -> importBlocked) and the one a blocked row is
		// re-armed on, so dead_at is stamped or cleared here (#2710).
		result, err = r.db.ExecContext(ctx,
			"UPDATE downloads SET status=?, dead_at=? WHERE id=? AND status=?",
			next, deadStamp(next, now), id, current)
	}
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("update status rows affected: %w", err)
	}
	if affected == 0 {
		// The row's status changed between our read and write — the transition
		// we validated no longer applies. Report it as invalid rather than
		// silently no-op'ing.
		return models.ErrInvalidTransition{From: current, To: next}
	}
	return nil
}

// SetGrabbedAt overrides the grabbed_at timestamp for a download. It exists
// for callers that need to restore a historical value (backup replay, manual
// fixup); the normal forward state machine in UpdateStatus auto-stamps the
// column on the way through StateGrabbed and never overwrites a value already
// set by SetGrabbedAt.
func (r *DownloadRepo) SetGrabbedAt(ctx context.Context, id int64, t time.Time) error {
	_, err := r.db.ExecContext(ctx,
		"UPDATE downloads SET grabbed_at=? WHERE id=?", t.UTC(), id)
	return err
}

func (r *DownloadRepo) SetNzoID(ctx context.Context, id int64, nzoID string) error {
	_, err := r.db.ExecContext(ctx, "UPDATE downloads SET sabnzbd_nzo_id=? WHERE id=?", nzoID, id)
	return err
}

func (r *DownloadRepo) SetTorrentID(ctx context.Context, id int64, torrentID string) error {
	torrentID = strings.ToLower(torrentID)
	_, err := r.db.ExecContext(ctx, "UPDATE downloads SET torrent_id=? WHERE id=?", torrentID, id)
	return err
}

// SetBookID associates a download with a catalogue book after the fact. Used by
// the importer when it recovers the association for a download that was grabbed
// without one (e.g. a free-text Search grab) — issue #1014.
func (r *DownloadRepo) SetBookID(ctx context.Context, id, bookID int64) error {
	_, err := r.db.ExecContext(ctx, "UPDATE downloads SET book_id=? WHERE id=?", bookID, id)
	return err
}

// SetImportPath records the on-disk location of a completed download's files so
// a later manual "Match to book" (#1589) can import them directly. Called when
// an import fails only because no catalogue book matched — the files are valid
// and present, they just have nowhere to go yet. Pair gating records a held
// download's files here, and an external hand-off records the source files it
// handed off (models.EncodeHandedOffSources), so the manual import folder scan
// does not offer them again.
func (r *DownloadRepo) SetImportPath(ctx context.Context, id int64, path string) error {
	_, err := r.db.ExecContext(ctx, "UPDATE downloads SET import_path=? WHERE id=?", path, id)
	return err
}

// SetImportManual records whether a download parked by pair gating was a manual
// import (#3945), so a later release, which runs under another call's context,
// can still tell. Only a held row's value is read.
func (r *DownloadRepo) SetImportManual(ctx context.Context, id int64, manual bool) error {
	_, err := r.db.ExecContext(ctx, "UPDATE downloads SET import_manual=? WHERE id=?", manual, id)
	return err
}

// ImportManual reports what SetImportManual recorded for a download.
func (r *DownloadRepo) ImportManual(ctx context.Context, id int64) (bool, error) {
	var manual bool
	err := r.db.QueryRowContext(ctx, "SELECT import_manual FROM downloads WHERE id=?", id).Scan(&manual)
	return manual, err
}

// MarkClientSeen records that a poll found this download's source in its
// client, the first time only (#4111): the UPDATE matches a row whose
// client_seen_at is still NULL, so every later call writes nothing. It reports
// whether this call was the first sighting. A re-grab clears the column with
// the other per grab columns, so each attempt is seen on its own.
//
// addedAt is the attempt the caller loaded the row for. A re-grab resets
// added_at, so a poller still holding a copy from before the re-grab matches
// nothing and cannot stamp the new attempt as seen.
func (r *DownloadRepo) MarkClientSeen(ctx context.Context, id int64, addedAt time.Time) (bool, error) {
	res, err := r.db.ExecContext(ctx,
		"UPDATE downloads SET client_seen_at=? WHERE id=? AND added_at=? AND client_seen_at IS NULL",
		time.Now().UTC(), id, addedAt.UTC())
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// ClientSeen reports whether a poll has ever found this download's source in
// its client for the current attempt. Rows that were live when migration 136
// ran read as seen, so an upgrade cannot make an old row look never received.
func (r *DownloadRepo) ClientSeen(ctx context.Context, id int64) (bool, error) {
	var seen bool
	err := r.db.QueryRowContext(ctx, "SELECT client_seen_at IS NOT NULL FROM downloads WHERE id=?", id).Scan(&seen)
	return seen, err
}

// SetError marks the download failed with the message that killed it, and
// stamps dead_at: this is the moment the attempt ended, and the scheduler's
// re-grab cooldown measures from it (#2710). Nothing else on the row moves
// here, which is why the cooldown cannot be read off added_at or grabbed_at.
func (r *DownloadRepo) SetError(ctx context.Context, id int64, errMsg string) error {
	_, err := r.db.ExecContext(ctx,
		"UPDATE downloads SET status=?, error_message=?, dead_at=? WHERE id=?",
		models.StateFailed, errMsg, time.Now().UTC(), id)
	return err
}

// SetErrorWithStatus transitions the download to the given failure state and
// persists the error message. Use this for import failures (StateImportFailed,
// StateImportBlocked) so the user can see why an import didn't complete.
func (r *DownloadRepo) SetErrorWithStatus(ctx context.Context, id int64, status models.DownloadState, errMsg string) error {
	var current models.DownloadState
	if err := r.db.QueryRowContext(ctx, "SELECT status FROM downloads WHERE id=?", id).Scan(&current); err != nil {
		return fmt.Errorf("lookup current state: %w", err)
	}
	if current != status && !current.CanTransitionTo(status) {
		return models.ErrInvalidTransition{From: current, To: status}
	}
	// Guard on status=current so the validated transition is applied
	// atomically: a concurrent writer that moved the row on between our read
	// and write matches zero rows and we report the transition as invalid
	// rather than stamping a failure onto whatever state it landed in.
	// dead_at is stamped when status is one the row cannot leave on its own
	// (importBlocked), and cleared when it is not (importFailed), so the stamp
	// always describes the attempt the row currently holds (#2710).
	result, err := r.db.ExecContext(ctx,
		"UPDATE downloads SET status=?, error_message=?, dead_at=? WHERE id=? AND status=?",
		status, errMsg, deadStamp(status, time.Now().UTC()), id, current)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("set error with status rows affected: %w", err)
	}
	if affected == 0 {
		return models.ErrInvalidTransition{From: current, To: status}
	}
	return nil
}

// IncrementImportRetryCount bumps the import_retry_count for the download by
// one. It is called just before each automatic import retry (Bug #7) so the
// retry cap can be enforced on subsequent check cycles.
func (r *DownloadRepo) IncrementImportRetryCount(ctx context.Context, id int64) error {
	_, err := r.db.ExecContext(ctx,
		"UPDATE downloads SET import_retry_count = import_retry_count + 1 WHERE id=?", id)
	return err
}

// RecoverInterruptedImports moves every download stuck in a non-terminal,
// non-resumable import state (StateImporting, StateImportPending) to
// StateImportFailed so the scanner's retry path (which only fires from
// StateImportFailed) can pick them up. It is called once on startup: a process
// crash or timeout mid-import leaves the download in StateImporting/Pending
// with no automatic re-entry, wedging it forever (issue #706 finding 1).
//
// StateImportExternal is intentionally NOT swept — it is a legitimate
// long-lived parked state awaiting reconciliation by ScanLibrary, not a
// crash artefact.
//
// It returns the IDs of the downloads it transitioned so the caller can log /
// emit history events for them.
func (r *DownloadRepo) RecoverInterruptedImports(ctx context.Context) ([]int64, error) {
	ids, err := r.interruptedImportIDs(ctx)
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, nil
	}

	// Both StateImporting and StateImportPending can legally transition to
	// StateImportFailed (see validTransitions), so a single guarded UPDATE is
	// safe. The error_message records why the state moved so the cause is
	// visible in the Queue/History UI.
	const msg = "import interrupted (process restart) — re-queued for retry"
	recovered := make([]int64, 0, len(ids))
	for _, id := range ids {
		if _, err := r.db.ExecContext(ctx,
			"UPDATE downloads SET status=?, error_message=? WHERE id=? AND status IN (?, ?)",
			models.StateImportFailed, msg, id, models.StateImporting, models.StateImportPending); err != nil {
			return recovered, fmt.Errorf("recover interrupted import %d: %w", id, err)
		}
		recovered = append(recovered, id)
	}
	return recovered, nil
}

// interruptedImportIDs returns the ids of downloads stuck mid-import. It is a
// separate function so the result set is closed (via defer) before the caller
// issues its recovery UPDATEs — the pool is single-connection, so an open
// query would block the writes.
func (r *DownloadRepo) interruptedImportIDs(ctx context.Context) ([]int64, error) {
	rows, err := r.db.QueryContext(ctx,
		"SELECT id FROM downloads WHERE status IN (?, ?)",
		models.StateImporting, models.StateImportPending)
	if err != nil {
		return nil, fmt.Errorf("list interrupted imports: %w", err)
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan interrupted import id: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate interrupted imports: %w", err)
	}
	return ids, nil
}

// RecoverWedgedCompleted finds downloads stuck in StateCompleted that never
// progressed to import and re-queues them as StateImportPending so the normal
// CheckDownloads tick will pick them up.
//
// Background (Wave 4 / finding 21): the state machine allows
// StateCompleted -> StateImportPending, but the transition is only driven by
// the scanner's tick after the download client reports the file ready. If the
// process restarts between StateCompleted being set and the scanner moving
// the row on, nothing else ever transitions it: the row sits in Completed
// forever, the file may already be on the seed/download path, and the user
// sees "not imported" in the queue with no obvious cause.
//
// Behaviour:
//   - Only StateCompleted rows whose import_retry_count is below
//     importRetryLimit are touched. A row that has already been retried the
//     full budget is left in Completed and logged at ERROR by the caller, so
//     we never loop on the same broken row across restart cycles.
//   - At most cap rows are re-queued per call. Setting cap <= 0 disables the
//     cap. The caller passes a small number so a database with thousands of
//     wedged rows does not thundering-herd the importer on first boot after
//     upgrade.
//   - The row's import_retry_count is bumped so the cap is enforced even when
//     the scanner later runs out of attempts; see CheckDownloads for the
//     consumption side.
//
// Returns the IDs of the rows it re-queued so the caller can log them and
// emit history events.
func (r *DownloadRepo) RecoverWedgedCompleted(ctx context.Context, retryLimit, cap int) ([]int64, error) {
	ids, err := r.wedgedCompletedIDs(ctx, retryLimit, cap)
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, nil
	}

	const msg = "import never started (process restart before scanner tick) — re-queued for retry"
	recovered := make([]int64, 0, len(ids))
	for _, id := range ids {
		// Bump import_retry_count atomically with the state change so a row
		// that has already burned its budget cannot be re-queued by the next
		// startup sweep. The guarded WHERE ensures we never accidentally move
		// a row that has been transitioned out of StateCompleted in the
		// meantime (e.g. by a concurrent CheckDownloads tick).
		if _, err := r.db.ExecContext(ctx, `
			UPDATE downloads
			SET status=?,
			    error_message=?,
			    import_retry_count = import_retry_count + 1
			WHERE id=? AND status=?`,
			models.StateImportPending, msg, id, models.StateCompleted); err != nil {
			return recovered, fmt.Errorf("recover wedged completed %d: %w", id, err)
		}
		recovered = append(recovered, id)
	}
	return recovered, nil
}

// wedgedCompletedIDs returns the ids of downloads that look stuck in
// StateCompleted: status is Completed, the retry budget has room, and no
// book_files row has been written for the associated book yet. The last
// condition rules out a row whose import actually landed but whose terminal
// state-update lost the race (would otherwise re-import a file that is
// already on disk). The result set is closed via defer before the caller
// runs UPDATEs against the single-writer connection pool.
func (r *DownloadRepo) wedgedCompletedIDs(ctx context.Context, retryLimit, cap int) ([]int64, error) {
	q := `
		SELECT d.id
		FROM downloads d
		WHERE d.status = ?
		  AND d.import_retry_count < ?
		  AND (
		    d.book_id IS NULL OR NOT EXISTS (
		      SELECT 1 FROM book_files bf WHERE bf.book_id = d.book_id
		    )
		  )
		ORDER BY d.id`
	args := []interface{}{models.StateCompleted, retryLimit}
	if cap > 0 {
		q += " LIMIT ?"
		args = append(args, cap)
	}
	rows, err := r.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("list wedged completed: %w", err)
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan wedged completed id: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate wedged completed: %w", err)
	}
	return ids, nil
}

// CountWedgedCompletedOverRetryLimit returns the number of StateCompleted
// rows whose import_retry_count has reached or exceeded retryLimit. The
// caller uses this to log an ERROR on startup so an operator can see the
// rows that the boot reconciliation deliberately skipped (Wave 4 / finding 21).
func (r *DownloadRepo) CountWedgedCompletedOverRetryLimit(ctx context.Context, retryLimit int) (int, error) {
	var n int
	if err := r.db.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM downloads d
		WHERE d.status = ?
		  AND d.import_retry_count >= ?
		  AND (
		    d.book_id IS NULL OR NOT EXISTS (
		      SELECT 1 FROM book_files bf WHERE bf.book_id = d.book_id
		    )
		  )`, models.StateCompleted, retryLimit).Scan(&n); err != nil {
		return 0, fmt.Errorf("count over-limit wedged completed: %w", err)
	}
	return n, nil
}

func (r *DownloadRepo) Delete(ctx context.Context, id int64) error {
	_, err := r.db.ExecContext(ctx, "DELETE FROM downloads WHERE id=?", id)
	return err
}

// SetHandedOffAt records the earliest moment the external import tool could
// have had a download's files (#4257).
func (r *DownloadRepo) SetHandedOffAt(ctx context.Context, id int64, t time.Time) error {
	_, err := r.db.ExecContext(ctx, "UPDATE downloads SET handed_off_at=? WHERE id=?", t.UTC(), id)
	return err
}

// StampMediaTypeIfUnset records the format slot (ebook or audiobook) a download
// fills, only when the row has none yet. It reports whether the row was
// stamped. A format already recorded, such as the one a grab stamps, is never
// overwritten.
func (r *DownloadRepo) StampMediaTypeIfUnset(ctx context.Context, id int64, mediaType string) (bool, error) {
	res, err := r.db.ExecContext(ctx, "UPDATE downloads SET media_type=? WHERE id=? AND media_type=''", mediaType, id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// ListRetiredHandOffs returns the downloads a library scan retired from
// StateImportExternal (#4257) whose book still has a file of that format. Their
// recorded sources have already been handed off, so the manual import folder
// scan must keep treating them that way.
func (r *DownloadRepo) ListRetiredHandOffs(ctx context.Context) ([]models.Download, error) {
	return r.query(ctx, "SELECT "+downloadSelectColumns+` FROM downloads
		WHERE status = 'imported' AND handed_off_at IS NOT NULL AND EXISTS (
			SELECT 1 FROM book_files bf
			WHERE bf.book_id = downloads.book_id AND bf.format = downloads.media_type)`)
}

// GetOwnerByID returns the owner_user_id of a download. The second return
// value reports whether the row exists; the int64 may be 0 even when the row
// exists if the column is NULL (pre-migration-025 data, or a row inserted by
// a code path that does not populate the FK yet). Callers in the auth path
// should map a missing row to 404 and pass the (possibly zero) owner id to
// auth.CheckOwnership, which has explicit semantics for the 0-owner case.
func (r *DownloadRepo) GetOwnerByID(ctx context.Context, id int64) (int64, bool, error) {
	var owner sql.NullInt64
	err := r.db.QueryRowContext(ctx,
		"SELECT owner_user_id FROM downloads WHERE id=?", id).Scan(&owner)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("get download owner: %w", err)
	}
	return owner.Int64, true, nil
}

// HasImportInFlight reports whether a download for the book is still on its
// way into the library: grabbed, downloading, or completed and not yet through
// the import. The book page polls while this is true (#2423). The parked
// hand-off states (importExternal, importHeld) are left out on purpose: they
// can wait hours on another tool, and a page should not poll for that long.
//
// userID scopes it the way the queue is scoped (QueryScope, strict owner
// equality; 0 is unscoped), so a user looking at a book nobody owns cannot
// learn from it that another user has a grab in flight.
func (r *DownloadRepo) HasImportInFlight(ctx context.Context, bookID, userID int64) (bool, error) {
	where, args := QueryScope("WHERE book_id = ? AND status IN (?, ?, ?, ?, ?)", userID,
		bookID, models.StateGrabbed, models.StateDownloading, models.StateCompleted,
		models.StateImportPending, models.StateImporting)
	var n int
	err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM downloads `+where, args...).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("import in flight for book %d: %w", bookID, err)
	}
	return n > 0, nil
}

// trimTerminalSQL deletes one batch of rows retention may remove. Its two
// date arguments are the cutoff, then the batch limit follows.
//
// A trimmable row is imported or failed and older than the cutoff, where age is
// imported_at for an import, dead_at for a failure, then the rest of the chain
// for a row that predates those stamps (the same idea as deadAtSQL).
// importBlocked is deliberately left out even though nothing polls it: it holds
// import_path, the only source the Match to book action imports from, and it
// is waiting for a person. Every non terminal state, importFailed included, is
// live work.
//
// The NOT EXISTS keeps a row while another row that is not itself trimmable
// names the same client job. The statement is a literal, with no pieces joined
// in, so nothing from a caller can reach the SQL text.
const trimTerminalSQL = `
	DELETE FROM downloads WHERE id IN (
		SELECT d.id FROM downloads d
		WHERE d.status IN ('imported','failed')
		  AND COALESCE(d.imported_at, d.dead_at, d.completed_at, d.grabbed_at, d.added_at) < ?
		  AND NOT EXISTS (
			SELECT 1 FROM downloads o
			WHERE o.id <> d.id
			  AND ((d.torrent_id IS NOT NULL AND d.torrent_id <> '' AND o.torrent_id = d.torrent_id)
			    OR (d.sabnzbd_nzo_id IS NOT NULL AND d.sabnzbd_nzo_id <> '' AND o.sabnzbd_nzo_id = d.sabnzbd_nzo_id))
			  AND NOT (o.status IN ('imported','failed')
			    AND COALESCE(o.imported_at, o.dead_at, o.completed_at, o.grabbed_at, o.added_at) < ?)
		  )
		LIMIT ?)`

// TrimTerminal deletes imported and failed download rows that reached that
// state before cutoff, in batches of batchSize with pause between them, and
// returns how many it removed. History, the blocklist and every book are left
// alone: nothing references downloads by foreign key, so a delete cannot
// cascade.
//
// A row is kept while another row that is NOT itself trimmable names the same
// client job (the same torrent_id or sabnzbd_nzo_id). downloader.OtherDownloadUsingClientJob
// consults the surviving rows before it removes a torrent or usenet job from a
// client, and an imported row on a client that keeps imported torrents counts
// as still seeding there (#3051). Deleting it while a newer row shares the job
// would let that newer row's removal take the job, and its files, with it. Ids
// are compared exactly, which is how they are written (torrent ids lower
// case): the guard's own case folding would defeat the torrent_id index on
// every candidate row.
//
// Each batch is one short DELETE with a LIMIT, so the single connection the
// pool holds is free between batches for whatever request is waiting for it.
// ctx cancels between batches.
//
// What this changes: downloads.guid is UNIQUE, and an imported row whose book
// still exists is what makes the grab path refuse that release as already
// grabbed (models.Download.BlocksRegrab). Once the row is gone the same release
// can be grabbed again. See docs/DEPLOYMENT.md.
func (r *DownloadRepo) TrimTerminal(ctx context.Context, cutoff time.Time, batchSize int, pause time.Duration) (int64, error) {
	if batchSize <= 0 {
		batchSize = 500
	}
	cut := cutoff.UTC()
	query := trimTerminalSQL
	var total int64
	for {
		res, err := r.db.ExecContext(ctx, query, cut, cut, batchSize)
		if err != nil {
			return total, fmt.Errorf("trim terminal downloads: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return total, fmt.Errorf("trim terminal downloads rows affected: %w", err)
		}
		total += n
		if n < int64(batchSize) {
			return total, nil
		}
		select {
		case <-ctx.Done():
			return total, ctx.Err()
		case <-time.After(pause):
		}
	}
}

func (r *DownloadRepo) DeleteByBook(ctx context.Context, bookID int64) error {
	_, err := r.db.ExecContext(ctx, "DELETE FROM downloads WHERE book_id=?", bookID)
	return err
}

func (r *DownloadRepo) query(ctx context.Context, q string, args ...interface{}) ([]models.Download, error) {
	rows, err := r.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var downloads []models.Download
	for rows.Next() {
		var d models.Download
		if err := rows.Scan(
			&d.ID, &d.GUID, &d.BookID, &d.EditionID, &d.IndexerID, &d.DownloadClientID,
			&d.Title, &d.NZBURL, &d.Size, &d.SABnzbdNzoID, &d.TorrentID, &d.Status, &d.Protocol,
			&d.Quality, &d.IndexerFlags, &d.ErrorMessage,
			&d.AddedAt, &d.GrabbedAt, &d.CompletedAt, &d.ImportedAt, &d.DeadAt,
			&d.ImportRetryCount, &d.OwnerUserID, &d.ImportPath, &d.MediaType, &d.HandedOffAt,
		); err != nil {
			return nil, fmt.Errorf("scan download: %w", err)
		}
		downloads = append(downloads, d)
	}
	return downloads, rows.Err()
}
