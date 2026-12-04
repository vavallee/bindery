package releasefail

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/models"
)

// The usenet half (#4272). A SABnzbd or NZBGet failure that is not one of the
// content failures (#3024) is usually the client's own fault, but one release
// can also trip it every time, and then it was re-sent after every cooldown
// for ever. The same rules as for torrents apply, with the download client in
// the indexer's place.
const (
	// ClassClientProcess is a usenet client failing a job for a reason that
	// names neither the release nor the client's machine. It counts only under
	// AssessClient's conditions.
	ClassClientProcess Class = "clientProcess"
	// ClassClientWide is a ClassClientProcess failure that was not counted
	// because it is not evidence about this release: other releases failed on
	// the same client, or the client completed nothing else.
	ClassClientWide Class = "clientWide"
)

// clientFailureClasses are the classes whose events on a client say the client
// had a bad moment. ClassClientError is a full disk or a failed move.
var clientFailureClasses = []string{
	string(ClassClientProcess), string(ClassClientWide), string(ClassClientError),
}

// AssessClient is Assess for a failure a usenet client reported. Only
// ClassClientProcess can count; any other class is returned unchanged. Call it
// before writing the history event, and store Verdict.Class and the client id
// ("clientId") on that event.
//
// A full disk, a permissions problem or a broken script fails whatever is sent,
// so a failure does not count when:
//   - another release failed on the same client in the last IndexerWideWindow;
//   - the client completed no other release since this one's last counted
//     failure (or in the last IndexerWideWindow for the first).
//
// A release is blocked after EscalateAfter counted failures, at least
// MinSpacing apart, inside Window, the first and last at least MinSpan apart.
// A history or download lookup error counts as no failure.
func AssessClient(ctx context.Context, history *db.HistoryRepo, downloads *db.DownloadRepo, dl *models.Download, class Class, now time.Time) Verdict {
	v := Verdict{Class: class}
	if class != ClassClientProcess || history == nil || downloads == nil || strings.TrimSpace(dl.GUID) == "" {
		return v
	}
	wide := Verdict{Class: ClassClientWide}
	if dl.DownloadClientID == nil {
		return wide
	}
	n, err := history.ClientFailuresElsewhere(ctx, *dl.DownloadClientID, dl.GUID, clientFailureClasses, now.Add(-IndexerWideWindow))
	if err != nil {
		slog.Warn("could not look for client wide failures", "guid", dl.GUID, "error", err)
		return wide
	}
	if n > 0 {
		return wide
	}
	run, err := history.ClientFailureRun(ctx, dl.GUID, dl.Title, dl.BookID, now.Add(-Window), string(ClassClientProcess), MinSpacing)
	if err != nil {
		slog.Warn("could not count prior failures of a release", "guid", dl.GUID, "error", err)
		return wide
	}
	since := now.Add(-IndexerWideWindow)
	if !run.Last.IsZero() {
		since = run.Last
	}
	completed, err := downloads.ClientCompletedElsewhere(ctx, *dl.DownloadClientID, dl.GUID, since)
	if err != nil {
		slog.Warn("could not check that the download client is completing jobs", "guid", dl.GUID, "error", err)
	}
	if !completed {
		wide.Count = run.Count
		return wide
	}
	v.Count = run.Count
	if run.Last.IsZero() || now.Sub(run.Last) >= MinSpacing {
		v.Count++
	}
	v.Block = v.Count >= EscalateAfter && !run.First.IsZero() && now.Sub(run.First) >= MinSpan
	return v
}
