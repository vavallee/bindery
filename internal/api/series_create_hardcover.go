package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"sync"

	"github.com/vavallee/bindery/internal/db"
)

// Bounds on the client supplied Hardcover fields. The catalogue overrides them
// whenever it answers, so only fallbacks (the slug) are ever stored from here.
const (
	hardcoverCreateTextMax = 500
	hardcoverCreateSlugMax = 200
)

var hardcoverSeriesForeignIDRe = regexp.MustCompile(`^hc-series:[0-9]{1,18}$`)

// createMu serialises the duplicate check, insert and link store of
// createFromHardcover, so parallel identical requests cannot each pass the
// check and create several series for one Hardcover series. The app is a
// single process and the route is admin only, so no database constraint is
// needed. It is never held across the provider call.
var createMu sync.Mutex

// writeHardcoverLinkConflict answers 409 with the owning series id when err
// says the Hardcover id is already linked to another series (#3368). The
// explicit link routes reject rather than merge: moving a link between series
// is the series merge's job (#2554), and the call is the user's.
func writeHardcoverLinkConflict(w http.ResponseWriter, err error) bool {
	var conflict *db.HardcoverLinkConflictError
	if !errors.As(err, &conflict) {
		return false
	}
	writeJSON(w, http.StatusConflict, map[string]any{
		"error":    "this hardcover series is already linked to another series",
		"seriesId": conflict.SeriesID,
	})
	return true
}

func writeHardcoverLinkConflictOr(w http.ResponseWriter, r *http.Request, err error) {
	if !writeHardcoverLinkConflict(w, err) {
		writeServerError(w, r, err)
	}
}

// duplicateHardcoverSeries answers 409 with the existing series id when one of
// the given Hardcover ids is already in the library. It reports whether it
// wrote a response (a duplicate or an error).
func (h *SeriesHandler) duplicateHardcoverSeries(w http.ResponseWriter, r *http.Request, ids ...string) bool {
	for _, hcID := range ids {
		existing, err := h.series.GetByHardcoverSeriesID(r.Context(), hcID)
		if err != nil {
			writeServerError(w, r, err)
			return true
		}
		if existing != nil {
			writeJSON(w, http.StatusConflict, map[string]any{
				"error":    "this hardcover series is already in your library",
				"seriesId": existing.ID,
			})
			return true
		}
	}
	return false
}

// createFromHardcover creates a series from a Hardcover search result and
// links it. A Hardcover series that is already in the library is not created
// twice: the answer is 409 carrying the existing series id, which the UI opens
// instead of showing an error. The id is checked before the provider is asked
// (so a duplicate costs no Hardcover call), and again under createMu once the
// catalogue has resolved it. An id the provider does not know is a 404 and
// creates nothing; the provider is asked first, so a failure never creates a
// series either. If storing the link still fails the new series is deleted
// again, so no orphan is left behind.
func (h *SeriesHandler) createFromHardcover(w http.ResponseWriter, r *http.Request, rawTitle string, req seriesHardcoverLinkRequest) {
	if !h.requireEnhancedHardcoverAPI(w, r) {
		return
	}
	ctx := r.Context()
	req.ForeignID = strings.TrimSpace(req.ForeignID)
	if req.ForeignID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "hardcover.foreignId is required"})
		return
	}
	if !hardcoverSeriesForeignIDRe.MatchString(req.ForeignID) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "hardcover.foreignId is not a hardcover series id"})
		return
	}
	if len(req.Title) > hardcoverCreateTextMax || len(req.AuthorName) > hardcoverCreateTextMax ||
		len(req.ProviderID) > hardcoverCreateSlugMax || len(req.Slug) > hardcoverCreateSlugMax {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "hardcover fields are too long"})
		return
	}
	if req.BookCount < 0 {
		req.BookCount = 0
	}
	if req.Confidence > 1 {
		req.Confidence = 1
	}

	if h.duplicateHardcoverSeries(w, r, req.ForeignID) {
		return
	}
	link, found, err := h.linkFromRequestCatalog(ctx, 0, req, "manual")
	if err != nil {
		if errors.Is(err, errSeriesMetadataProvider) {
			writeUpstreamError(w, err)
			return
		}
		writeServerError(w, r, err)
		return
	}
	if !found {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "hardcover series not found"})
		return
	}
	title, validationErr := validateSeriesTitle(firstNonEmpty(strings.TrimSpace(rawTitle), link.HardcoverTitle, strings.TrimSpace(req.Title)))
	if validationErr != "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": validationErr})
		return
	}

	createMu.Lock()
	defer createMu.Unlock()
	if h.duplicateHardcoverSeries(w, r, req.ForeignID, link.HardcoverSeriesID) {
		return
	}
	series, err := h.series.CreateManual(ctx, title)
	if err != nil {
		writeServerError(w, r, err)
		return
	}
	link.SeriesID = series.ID
	if err := h.series.UpsertHardcoverLink(ctx, link); err != nil {
		if delErr := h.series.Delete(context.WithoutCancel(ctx), series.ID); delErr != nil {
			slog.Error("series: could not roll back a series whose hardcover link failed",
				"seriesID", series.ID, "error", delErr)
		}
		writeHardcoverLinkConflictOr(w, r, err)
		return
	}
	series.HardcoverLink = link
	writeSeries(w, http.StatusCreated, series)
}
