package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/vavallee/bindery/internal/auth"
	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/downloader"
	"github.com/vavallee/bindery/internal/downloader/nethint"
	"github.com/vavallee/bindery/internal/downloader/slskd"
	"github.com/vavallee/bindery/internal/indexer"
	"github.com/vavallee/bindery/internal/indexer/newznab"
	"github.com/vavallee/bindery/internal/metrics"
	"github.com/vavallee/bindery/internal/models"
	"github.com/vavallee/bindery/internal/notifier"
)

// resolveSeedLimits returns the seed ratio (#883) and seed time (#2206)
// overrides for the given indexer. Each is nil when there is no indexer repo,
// no indexer id, the lookup fails, or the indexer has no such override; nil
// keeps the download client's own rule.
func (h *QueueHandler) resolveSeedLimits(ctx context.Context, indexerID *int64) downloader.SeedLimits {
	if h.indexers == nil || indexerID == nil || *indexerID == 0 {
		return downloader.SeedLimits{}
	}
	idx, err := h.indexers.GetByID(ctx, *indexerID)
	if err != nil {
		return downloader.SeedLimits{}
	}
	return downloader.SeedLimitsFor(idx)
}

// signNZBURL restores the indexer apikey that the search and queue responses
// strip out of a download URL, so the grab reaches the indexer authenticated.
//
// The web UI sends the release's indexer id back on grab, which names the
// credential directly. API clients post only {guid, nzbUrl} — nothing carries
// the id — so with no usable id (none sent, one that no longer resolves, or one
// whose own host does not match the download URL, which is the #2505 case) the
// key is taken from the configured indexer whose host matches the URL: only an
// indexer on that host could have produced it, and SignDownloadURLFor's host guard keeps the
// credential from travelling anywhere else. Several indexers on one host (the
// usual Prowlarr layout) are usable while they agree on the key; when they
// disagree there is nothing to choose between them and the URL is left alone.
//
// Returns rawURL unchanged when it already carries an apikey (scheduler and
// retry paths), when no indexer matches its host, or when there is no indexer
// repo attached.
//
// The second return is the indexer the host match resolved, and it is non-nil
// only on that path. It exists because the caller needs to record WHICH indexer
// produced the release, not just reach it: the download row's IndexerID drives
// queue attribution and the per-indexer seed-ratio override, and both were
// silently lost for exactly the callers this fallback serves (#2053). It stays
// nil when the caller's own id resolved, since that id already stands, and when
// several indexers on the host disagree, since nothing was chosen.
func (h *QueueHandler) signNZBURL(ctx context.Context, rawURL string, indexerID *int64) (string, *int64) {
	if h.indexers == nil || rawURL == "" {
		return rawURL, nil
	}
	// Checked before anything tries to sign, because signDownloadURL returns
	// its input unchanged both for "already signed" and for "could not sign",
	// and the two need different answers below.
	if newznab.HasAPIKey(rawURL) {
		return rawURL, nil
	}
	if indexerID != nil {
		if idx, err := h.indexers.GetByID(ctx, *indexerID); err == nil && idx != nil {
			if signed := newznab.SignDownloadURLFor(rawURL, idx.URL, idx.APIKey); signed != rawURL {
				return signed, nil
			}
			// The named indexer could not sign it. Prowlarr builds download
			// links from its own application URL, which need not carry the
			// same port as the indexer URL Bindery recorded ("prowlarr:9696"
			// against "prowlarr"), and returning the URL unsigned made the
			// indexer answer 401 with the grab recorded as successful (#2505).
			// So when the host NAME matches the named indexer, sign with the
			// named indexer's own key, ignoring the port.
			//
			// When the host belongs to some other indexer, the key of that
			// other indexer must not be appended: the named indexer's release
			// URL is attacker-influenced (it comes from the indexer's own
			// response), so falling through to a host match let indexer A
			// obtain indexer B's apikey on a URL it chose. The URL is left
			// unsigned instead.
			if idx.APIKey != "" && newznab.DownloadHostMatchesIndexer(rawURL, idx.URL) {
				if signed := newznab.SignDownloadURLFor(rawURL, rawURL, idx.APIKey); signed != rawURL {
					return signed, nil
				}
			}
			slog.Warn("the indexer named on the grab could not sign the download URL; leaving it unsigned",
				"indexer_id", *indexerID, "indexer_url", idx.URL,
				"url", newznab.RedactDownloadURL(rawURL))
			return rawURL, nil
		}
	}
	idxs, err := h.indexers.List(ctx)
	if err != nil {
		return rawURL, nil
	}
	signed := rawURL
	var matched *int64
	matches := 0
	for _, idx := range idxs {
		candidate := newznab.SignDownloadURLFor(rawURL, idx.URL, idx.APIKey)
		if candidate == rawURL {
			continue
		}
		if signed != rawURL && candidate != signed {
			slog.Warn("cannot restore indexer apikey: several indexers share the download URL host with different keys",
				"url", newznab.RedactDownloadURL(rawURL))
			return rawURL, nil
		}
		signed = candidate
		matched = &idx.ID
		matches++
	}
	if signed == rawURL {
		return rawURL, nil
	}
	// Attribution needs exactly one candidate. Two indexers on the host sharing
	// a key still sign unambiguously, but they are two different rows with two
	// different seed-ratio overrides, so picking whichever came last out of
	// List would be a guess wearing an answer's clothes. Sign, attribute
	// nothing.
	if matches != 1 {
		return signed, nil
	}
	return signed, matched
}

// grabRequest is the payload for grab operations (HTTP handler and pending force-grab).
// BookID and IndexerID are optional: the free-text search UI grabs releases that
// aren't tied to any local book or indexer, and the downloads table makes these
// columns nullable to support that flow.
type grabRequest struct {
	GUID      string `json:"guid"`
	Title     string `json:"title"`
	NZBURL    string `json:"nzbUrl"`
	Size      int64  `json:"size"`
	BookID    *int64 `json:"bookId"`
	IndexerID *int64 `json:"indexerId"`
	Protocol  string `json:"protocol"`
	MediaType string `json:"mediaType"`
	// Force re-grabs a release whose earlier download already imported,
	// after the user confirmed it (#2289). See forceRegrabbable.
	Force bool `json:"force"`
	// ownBook skips the write check on BookID. Set only by a retry, whose row
	// the caller already owns, so a book that became shared since does not
	// strand it. Not part of the request body.
	ownBook bool
	// fromFilteredStage is the stage that dropped this release when the
	// search result registry marks it as dropped for this user, set by Grab.
	// Server side only, so a client cannot claim it. Not
	// part of the request body.
	fromFilteredStage string
}

func (h *QueueHandler) Grab(w http.ResponseWriter, r *http.Request) {
	var req grabRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.GUID == "" || req.NZBURL == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "guid and nzbUrl required"})
		return
	}
	// A release a search returned is grabbed from the server's record, for
	// every caller: the raw download URL, indexer, protocol, title and size
	// replace the posted ones, so the grab never depends on what the client
	// posts back (search responses redact the URL). A non-admin may grab
	// nothing else. Bindery fetches the download URL itself and signs it with
	// an indexer key when the host matches, so trusting a posted URL let a user
	// read an indexer's API, or any LAN service, through the grab. Only API
	// key callers fall back to the posted URL for a GUID the registry does not
	// hold: a browser session posts back what a search response showed, which
	// has its credentials stripped, so grabbing it would go out without its
	// Jackett key or passkey and store a redacted GUID. See
	// SearchResultRegistry.
	if rel, ok := h.searchResults.lookup(req.GUID); ok {
		rel.apply(&req)
		// The stage is the verdict of this user's own latest search, never the
		// request's say so and never another user's search.
		req.fromFilteredStage = h.searchResults.filteredStage(auth.UserIDFromContext(r.Context()), req.GUID)
	} else if !callerMayPostDownloadURL(r.Context()) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": errReleaseNotSearched.Error()})
		return
	}

	dl, err := h.grab(r.Context(), req)
	if errors.Is(err, errAlreadyGrabbed) {
		// err carries alreadyGrabbedDetail's explanation; the search page shows
		// this string verbatim, so send it rather than the bare sentinel (#1955).
		// forceAvailable tells the UI it may offer to grab anyway (#2289).
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":          err.Error(),
			"forceAvailable": errors.Is(err, errRegrabForceable),
		})
		return
	}
	if errors.Is(err, errSoulseekGrabInvalid) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if errors.Is(err, errGrabBookNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	if err != nil {
		writeGrabError(w, r, err)
		return
	}

	slog.Info("download grabbed", "title", req.Title)
	writeJSON(w, http.StatusAccepted, dl)
}

// selectClients returns every enabled client of the given protocol that is
// eligible for the given media type, ranked best-first (priority, then
// category hint) — see db.FilterEligibleForMediaType and db.RankClientsForMediaType.
// grab() sends to the highest-ranked eligible client. A failed response can
// be ambiguous about whether the client accepted the release, so it must not
// be retried against another client automatically.
//
// When no client of the requested protocol is enabled, the returned error names
// the protocol and — if the user has enabled clients of the *other* protocol —
// spells out the mismatch so they don't re-check the client they already
// verified. See noProtocolClientError. When clients of the right protocol exist
// but none opted in to this media type, see noEligibleMediaTypeError.
func (h *QueueHandler) selectClients(ctx context.Context, protocol, mediaType string) ([]models.DownloadClient, error) {
	candidates, err := h.clients.GetEnabledByProtocol(ctx, protocol)
	if err != nil {
		return nil, err
	}
	if len(candidates) == 0 {
		return nil, h.noProtocolClientError(ctx, protocol)
	}
	eligible := db.FilterEligibleForMediaType(candidates, mediaType)
	if len(eligible) == 0 {
		otherProtocol := otherProtocol(protocol)
		var otherCandidates []models.DownloadClient
		var otherErr error
		if otherProtocol != "" {
			otherCandidates, otherErr = h.clients.GetEnabledByProtocol(ctx, otherProtocol)
		}
		if otherProtocol != "" && otherErr == nil && len(db.FilterEligibleForMediaType(otherCandidates, mediaType)) > 0 {
			mediaLabel := "books"
			if mediaType == models.MediaTypeAudiobook {
				mediaLabel = "audiobooks"
			}
			return nil, fmt.Errorf("no enabled %s download client is eligible for %s; the eligible %s client cannot handle this release, so configure an eligible %s client", protocolLabel(protocol), mediaLabel, otherProtocol, protocolLabel(protocol))
		}
		return nil, noEligibleMediaTypeError(mediaType)
	}
	return db.RankClientsForMediaType(eligible, mediaType), nil
}

// noEligibleMediaTypeError builds the "no enabled download client is eligible"
// error for when every enabled client of the right protocol has opted out of
// this release's media type (EnabledForBooks / EnabledForAudiobooks).
func noEligibleMediaTypeError(mediaType string) error {
	label := "books"
	if mediaType == models.MediaTypeAudiobook {
		label = "audiobooks"
	}
	return fmt.Errorf("no enabled download client is eligible for %s: enable a download client for %s in Settings", label, label)
}

// clientForGrab picks the client for a grab. An indexer pinned to a download
// client (#3080) gets exactly that client, whatever the protocol routing, media
// type or priority would have chosen, or a *db.PinnedClientError when it cannot
// be used: there is no fallback, because falling back is how a private
// tracker's traffic reaches the public client. The returned pinTarget is
// non-nil only for a pinned grab. An unpinned indexer, or no indexer, takes
// selectClient exactly as before.
func (h *QueueHandler) clientForGrab(ctx context.Context, indexerID *int64, protocol, mediaType string) (*models.DownloadClient, *pinTarget, error) {
	if h.indexers != nil && indexerID != nil && *indexerID != 0 {
		idx, err := h.indexers.GetByID(ctx, *indexerID)
		if err != nil {
			return nil, nil, err
		}
		if idx != nil && idx.DownloadClientID != nil {
			c, err := h.clients.ResolvePinnedClient(ctx, idx, protocol)
			if err != nil {
				return nil, nil, err
			}
			if len(db.FilterEligibleForMediaType([]models.DownloadClient{*c}, mediaType)) == 0 {
				return nil, nil, noEligibleMediaTypeError(mediaType)
			}
			return c, &pinTarget{indexer: idx.Name, client: c.Name}, nil
		}
	}
	candidates, err := h.selectClients(ctx, protocol, mediaType)
	if err != nil {
		return nil, nil, err
	}
	return &candidates[0], nil, nil
}

// noProtocolClientError builds an actionable "no enabled download client" error.
// If clients of the opposite protocol are enabled, it surfaces the mismatch
// (e.g. the release is usenet but only torrent clients are enabled) and names
// the kind of client to add. If no clients are enabled at all, it falls back to
// a plain "add a download client" message.
func (h *QueueHandler) noProtocolClientError(ctx context.Context, protocol string) error {
	other := otherProtocol(protocol)
	if other == "" {
		// Soulseek has no opposite protocol to point the user at.
		return &noClientError{msg: fmt.Sprintf("no enabled %s download client configured; add a %s client", protocolLabel(protocol), protocolClientSuggestions(protocol))}
	}
	otherEnabled, err := h.clients.GetEnabledByProtocol(ctx, other)
	if err != nil {
		// Don't mask the real failure with a guess about other clients.
		return &noClientError{msg: fmt.Sprintf("no enabled %s download client configured", protocolLabel(protocol))}
	}
	if len(otherEnabled) == 0 {
		return &noClientError{msg: "no enabled download client configured — add a download client"}
	}
	return &noClientError{msg: fmt.Sprintf(
		"no enabled %s download client configured — this release is %s but your only enabled client(s) are %s; add a %s client (%s)",
		protocolLabel(protocol), protocol, other, other, protocolClientSuggestions(protocol),
	)}
}

// otherProtocol returns the protocol opposite to the one given. Anything that
// isn't "torrent" is treated as usenet (selectClient's callers default to
// usenet), so the inverse of usenet is torrent. Soulseek has no opposite and
// answers "", which callers must treat as "nothing to compare against" so a
// soulseek failure is never routed to torrent code.
func otherProtocol(protocol string) string {
	if protocol == downloader.ProtocolSoulseek {
		return ""
	}
	if protocol == "torrent" {
		return "usenet"
	}
	return "torrent"
}

// protocolLabel renders the protocol for the error string. Usenet releases are
// commonly called "NZB", so we spell both out for the usenet case to remove any
// doubt about which kind of client is missing.
func protocolLabel(protocol string) string {
	if protocol == "usenet" {
		return "usenet (nzb)"
	}
	return protocol
}

// protocolClientSuggestions names the client software a user could add for the
// missing protocol.
func protocolClientSuggestions(protocol string) string {
	switch protocol {
	case "torrent":
		return "qBittorrent/Transmission/Deluge/rTorrent"
	case downloader.ProtocolSoulseek:
		return "slskd"
	}
	return "SABnzbd/NZBGet"
}

// grabMediaType resolves the media type a grab is dispatched under.
//
// A concrete "ebook" or "audiobook" from the caller wins: the interactive
// search classifies each result by the indexer category leg it came from,
// which is a stronger signal than the release title. Anything else ("both"
// from a dual-format book, or "" from a free-text grab) says nothing about the
// release, so the format token in its title decides, the same inference
// retryGrabRequest uses. A title with no token stays "", which every consumer
// treats as "no preference" and sends with the client's default category.
func grabMediaType(requested, title string) string {
	switch requested {
	case models.MediaTypeEbook, models.MediaTypeAudiobook:
		return requested
	}
	return indexer.MediaTypeForFormat(indexer.ParseRelease(title).Format)
}

// stampedMediaType is the value a grab records in downloads.media_type
// (#1964): the concrete slot, or "" when the grab never knew one. grabMediaType
// has already folded a title token in for a free-text grab, so a token inferred
// there is recorded as well; "both" and anything else is not a slot and is
// stored as unknown, which the import path answers by falling back.
func stampedMediaType(mediaType string) string {
	switch mediaType {
	case models.MediaTypeEbook, models.MediaTypeAudiobook:
		return mediaType
	}
	return ""
}

// grab executes the core grab logic: creates a download record and sends to the client.
// It is called by both the HTTP Grab handler and PendingHandler.Grab.
func (h *QueueHandler) grab(ctx context.Context, req grabRequest) (*models.Download, error) {
	if req.Protocol == "" {
		req.Protocol = "usenet"
	}
	soulseek := req.Protocol == downloader.ProtocolSoulseek || strings.HasPrefix(req.GUID, "slskd:")
	if soulseek {
		req.Protocol = downloader.ProtocolSoulseek
		// No indexer produced this result, so none is attributed, signed with
		// or pinned to. The address is validated before a row exists.
		req.IndexerID = nil
		grab, err := slskd.DecodeGrab(req.NZBURL)
		if err != nil {
			return nil, fmt.Errorf("%w: %s", errSoulseekGrabInvalid, err.Error())
		}
		// The files decide the format slot, not the book's search leg.
		if mt := indexer.MediaTypeForFormat(grab.Ext()); mt != "" {
			req.MediaType = mt
		}
	}
	existing, err := h.downloads.GetByGUID(ctx, req.GUID)
	if err != nil {
		return nil, err
	}
	// The GUID lookup is global because the column is UNIQUE, so under tenancy
	// the row it finds may be another user's, or a shared one with no owner. A
	// caller who may not change that row (the check Retry and Delete make) never
	// takes it over, whatever its state or age: the row is its owner's, and
	// reusing it would hand over the owner, the book link and the queue entry.
	// The column cannot be scoped per owner without a migration, so the grab is
	// refused and an admin clears a stale row. The scheduler's own re-grab
	// (RetryDeadForAutoGrab) is unaffected, and a caller keeps reusing their
	// own dead row (#2289). The refusal does not describe the row, since it is
	// not the caller's to see.
	foreignRow := existing != nil && !auth.CheckWriteOwnership(ctx, existing.OwnerUserID)
	if foreignRow {
		return nil, fmt.Errorf("%w: %s", errAlreadyGrabbed, foreignRowGrabbedDetail)
	}
	// forced is a grab the user confirmed over the "already imported"
	// refusal (#2289). Force is for the caller's own rows only; a foreign row
	// was refused above.
	forced := false
	if existing != nil && !regrabbable(existing) {
		if !forceRegrabbable(existing) {
			return nil, fmt.Errorf("%w: %s", errAlreadyGrabbed, alreadyGrabbedDetail(existing.Status))
		}
		if !req.Force {
			return nil, fmt.Errorf("%w: %s; %w", errAlreadyGrabbed, alreadyGrabbedDetail(existing.Status), errRegrabForceable)
		}
		forced = true
	}

	// Coerce zero-valued BookID/IndexerID to nil. A caller that JSON-decodes
	// into an older int64-typed grabRequest, or writes an explicit {"bookId":0},
	// would otherwise insert 0 into the FK column and violate the constraint.
	bookID := req.BookID
	if bookID != nil && *bookID == 0 {
		bookID = nil
	}
	indexerID := req.IndexerID
	if indexerID != nil && *indexerID == 0 {
		indexerID = nil
	}
	editionID := (*int64)(nil)
	indexerFlags := ""
	// Only the caller's own row lends its book, indexer, edition and flags to
	// the grab.
	if existing != nil {
		if bookID == nil {
			bookID = existing.BookID
		}
		if indexerID == nil {
			indexerID = existing.IndexerID
		}
		editionID = existing.EditionID
		indexerFlags = existing.IndexerFlags
	}
	// The book the release is grabbed for must be one the caller may change,
	// the same write check the book handlers make, and the same 404 for a book
	// that is someone else's, or shared with no owner, as for one that does not
	// exist. A grab creates a download and history row on the book, so a user
	// who could not edit it cannot grab for it either.
	var book *models.Book
	var bookOwner int64
	if bookID != nil {
		b, err := h.books.GetByID(ctx, *bookID)
		if err != nil {
			return nil, err
		}
		switch {
		case b == nil || !auth.CheckOwnership(ctx, b.OwnerUserID):
			return nil, errGrabBookNotFound
		case !req.ownBook && !auth.CheckWriteOwnership(ctx, b.OwnerUserID):
			return nil, grabBookSharedError{}
		}
		book = b
		bookOwner = b.OwnerUserID
	}

	// The media type picks the client, its category and the download
	// directory, so it has to name the release being sent, not the book it is
	// for. A dual-format book is "both", which no client category matches, so
	// an audiobook grabbed from the book page's combined search landed in the
	// ebook category (#2933). See grabMediaType.
	req.MediaType = grabMediaType(req.MediaType, req.Title)

	// Tenancy (#1457): stamp from the request identity. API key and trusted
	// local requests carry the first admin's id (auth.withOperatorUserID), so
	// they own what they grab like any signed-in user. A request reaches here
	// with no identity only when auth is disabled or no admin account exists;
	// it inherits the target book's owner when one is known, and is otherwise
	// stored unowned.
	//
	// A reused row gets exactly the owner a fresh Create would (#2289), since
	// it is now this grab's download. That includes unowned: the previous
	// owner is never carried over.
	grabOwner := auth.UserIDFromContext(ctx)
	if grabOwner == 0 {
		grabOwner = bookOwner
	}
	// Re-attach the indexer apikey the search/queue responses strip out
	// (SEC: the shared credential must not reach non-admin clients). The client
	// hands back an apikey-less download URL plus the indexer id; sign it
	// server-side here. No-op when the URL already carries a key (scheduler /
	// retry paths) or its host does not match the indexer.
	// One decision says which indexer the grab belongs to, before signing gets
	// a say (#3080). Signing only counts indexers that can sign and picks by
	// luck of who holds a key, so it may fill in an attribution the decision
	// left open but never replaces or overrides one. See resolveGrabPin.
	var decision grabPinDecision
	if h.indexers != nil && !soulseek {
		idxs, err := h.indexers.List(ctx)
		if err != nil {
			return nil, err
		}
		decision = resolveGrabPin(indexerID, req.NZBURL, idxs)
	}
	if decision.Kind == pinRefuse {
		return nil, &ambiguousPinError{reason: decision.Reason, pinned: decision.Pinned}
	}
	signWith := indexerID
	if decision.Kind == pinUseIndexer {
		id := decision.IndexerID
		signWith = &id
	}
	nzbURL, hostMatched := req.NZBURL, (*int64)(nil)
	if !soulseek {
		nzbURL, hostMatched = h.signNZBURL(ctx, req.NZBURL, signWith)
	}
	if decision.Kind == pinUseIndexer {
		// The decided indexer is the row's indexer, whoever signed the URL.
		id := decision.IndexerID
		indexerID = &id
	} else if hostMatched != nil {
		// Nothing decided: the host-match fallback knows which indexer signed
		// the URL, so record it. Without this the row keeps a nil (or dangling)
		// IndexerID for precisely the API callers the fallback exists for, and
		// both the queue's indexer attribution and resolveSeedLimits'
		// per-indexer overrides are lost (#2053).
		indexerID = hostMatched
	}
	// The client is chosen only now, after the host match above has settled
	// which indexer the release came from: an indexer pinned to a download
	// client (#3080) must be found even when the caller sent no indexer id.
	client, pin, err := h.clientForGrab(ctx, indexerID, req.Protocol, req.MediaType)
	if err != nil {
		// Both selectClient (see noProtocolClientError) and a failed pin
		// produce an actionable message; propagate it rather than flattening
		// it to the generic "no enabled download client configured".
		return nil, err
	}
	if client == nil {
		return nil, h.noProtocolClientError(ctx, req.Protocol)
	}
	protocol := downloader.ProtocolForClient(client.Type)
	dl := &models.Download{
		GUID:             req.GUID,
		BookID:           bookID,
		EditionID:        editionID,
		IndexerID:        indexerID,
		DownloadClientID: &client.ID,
		OwnerUserID:      grabOwner,
		Title:            req.Title,
		NZBURL:           nzbURL,
		Size:             req.Size,
		Status:           models.StateGrabbed,
		Protocol:         protocol,
		Quality:          indexer.ParseRelease(req.Title).Format,
		IndexerFlags:     indexerFlags,
		MediaType:        stampedMediaType(req.MediaType),
	}
	if existing != nil {
		dl.ID = existing.ID
		var ok bool
		switch {
		case forced:
			// Claims the row only while it is still imported, so a row that
			// moved on since the read above is a refusal, not a takeover.
			ok, err = h.downloads.RetryImported(ctx, dl)
		default:
			ok, err = h.downloads.RetryFailed(ctx, dl)
		}
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, errAlreadyGrabbed
		}
	} else if err := h.downloads.Create(ctx, dl); err != nil {
		return nil, err
	}

	sendRes, err := downloader.SendDownload(ctx, client, nzbURL, req.Title, downloader.SendOptions{
		MediaType:            req.MediaType,
		DownloadDir:          h.downloadDir,
		AudiobookDownloadDir: h.audiobookDownloadDir,
		GlobalRemap:          h.downloadPathRemap,
		DownloadID:           dl.ID,
		Source:               metrics.GrabSourceManual,
		FromFilteredStage:    req.fromFilteredStage,
	}.WithSeedLimits(h.resolveSeedLimits(ctx, indexerID)))
	if err != nil {
		slog.Error("failed to send download", "client", client.Name, "error", err, "title", req.Title)
		if setErr := h.downloads.SetError(ctx, dl.ID, downloader.SendFailureMessage(err)); setErr != nil {
			slog.Warn("failed to persist download error", "download_id", dl.ID, "error", setErr)
		}
		// History reaches accounts other than the admin's and a webhook leaves
		// the house, so both get fixed text; the client's own error, which
		// names its address, stays in the log line above and on the download row.
		failText := sendFailedMessage + nethint.ForErr(err)
		h.recordHistory(ctx, models.HistoryEventDownloadFailed, req.Title, bookID, grabOwner, map[string]any{"guid": req.GUID, "message": failText})
		if h.notif != nil {
			h.notif.Send(ctx, notifier.EventDownloadFailed, map[string]any{"title": req.Title, "message": failText})
		}
		return nil, &sendError{cause: err, pin: pin}
	}
	if remoteID := sendRes.RemoteID; remoteID != "" {
		if sendRes.UsesTorrentID {
			normalised := strings.ToLower(remoteID)
			if err := h.downloads.SetTorrentID(ctx, dl.ID, normalised); err != nil {
				slog.Warn("failed to set torrent ID", "download_id", dl.ID, "error", err)
			}
			dl.TorrentID = &normalised
		} else {
			if err := h.downloads.SetNzoID(ctx, dl.ID, remoteID); err != nil {
				slog.Warn("failed to set NZO ID", "download_id", dl.ID, "error", err)
			}
			dl.SABnzbdNzoID = &remoteID
		}
	}
	if err := h.downloads.UpdateStatus(ctx, dl.ID, models.StateDownloading); err != nil {
		slog.Warn("failed to update download status", "download_id", dl.ID, "status", models.StateDownloading, "error", err)
	}
	dl.Status = models.StateDownloading

	h.recordHistory(ctx, models.HistoryEventGrabbed, req.Title, bookID, grabOwner, map[string]any{
		"guid": req.GUID,
		"size": req.Size,
		// The resolved id, not req.IndexerID: the signNZBURL host-match
		// fallback above (#2053) fills it in for callers that omit it, and the
		// download row already records the resolved value. Recording the
		// request field instead left history with a null indexer for exactly
		// the callers the fallback exists to serve (#2368).
		"indexerId": indexerID,
	})
	if h.notif != nil {
		payload := map[string]any{"title": req.Title, "size": req.Size}
		// Keep IncludeAuthor false so normalizeEventPayload leaves manual and
		// pending grab message text as the release title alone (#4683).
		notifier.ApplyBookMetadata(payload, book, nil, notifier.BookMetadataOptions{
			MediaType:        dl.MediaType,
			IncludeBookTitle: true,
		})
		h.notif.Send(ctx, notifier.EventGrabbed, payload)
	}
	// Strip the apikey back off before the record leaves this function. The row
	// in the DB and the URL handed to the download client keep the credential;
	// what callers get back must not, because every caller of grab() writes the
	// returned record straight into an HTTP response (QueueHandler.Grab,
	// PendingHandler.Grab) and the indexer apikey is an admin-only setting.
	// Redacting here rather than at each writeJSON keeps a handler added later
	// alongside these from reintroducing the leak by simply echoing the record,
	// and makes the grab response agree with List, which redacts the same field.
	dl.NZBURL = newznab.RedactDownloadURL(dl.NZBURL)
	dl.GUID = newznab.RedactDownloadURL(dl.GUID)
	return dl, nil
}

// recordHistory is a helper to write a history event, swallowing errors. owner
// is the download's owner, used when the book has none (HistoryRepo.Create).
func (h *QueueHandler) recordHistory(ctx context.Context, eventType, sourceTitle string, bookID *int64, owner int64, data any) {
	if h.history == nil {
		return
	}
	dataJSON, err := json.Marshal(data)
	if err != nil {
		slog.Warn("failed to marshal history data", "event_type", eventType, "error", err)
		return
	}
	evt := &models.HistoryEvent{
		BookID:      bookID,
		EventType:   eventType,
		SourceTitle: sourceTitle,
		Data:        string(dataJSON),
		OwnerUserID: owner,
	}
	if err := h.history.Create(ctx, evt); err != nil {
		slog.Warn("failed to record history", "error", err)
	}
}
