package importer

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/vavallee/bindery/internal/models"
	"github.com/vavallee/bindery/internal/releasefail"
)

// sabnzbdFailureClass says how a SABnzbd failure outside the content list
// counts (#4272). A failed NZB fetch is the indexer's, and the messages
// SABnzbd has for its own disk are never counted. Everything else can be,
// under releasefail.AssessClient.
func sabnzbdFailureClass(failMessage string) releasefail.Class {
	msg := strings.ToLower(failMessage)
	if strings.Contains(msg, "fetching failed") {
		return ""
	}
	for _, m := range []string{"disk full", "disk is full", "write error", "too large for filesystem", "failed to move", "duplicate nzb"} {
		if strings.Contains(msg, m) {
			return releasefail.ClassClientError
		}
	}
	return releasefail.ClassClientProcess
}

// nzbgetFailureClass is sabnzbdFailureClass for the NZBGet statuses that are
// not content failures. A deleted job was somebody's decision.
func nzbgetFailureClass(status string) releasefail.Class {
	switch {
	case status == "FAILURE/FETCH" || strings.HasPrefix(status, "DELETED"):
		return ""
	case status == "FAILURE/MOVE":
		return releasefail.ClassClientError
	}
	return releasefail.ClassClientProcess
}

// recordUsenetFailure writes the history event for a job a usenet client
// failed, and blocklists a release that keeps failing while the client is
// otherwise working (#4272). An empty class is recorded and never counted.
func (s *Scanner) recordUsenetFailure(ctx context.Context, client *models.DownloadClient, dl *models.Download, message string, class releasefail.Class) {
	data := map[string]string{"guid": dl.GUID, "message": message}
	var verdict releasefail.Verdict
	if class != "" {
		onClient := *dl
		onClient.DownloadClientID = &client.ID
		verdict = releasefail.AssessClient(ctx, s.history, s.downloads, &onClient, class, time.Now().UTC())
		data["class"] = string(verdict.Class)
		data["clientId"] = strconv.FormatInt(client.ID, 10)
	}
	if verdict.Block {
		data["message"] = fmt.Sprintf("%s. Blocklisted after %d failures in a row.", strings.TrimSuffix(message, "."), verdict.Count)
	}
	s.createHistoryEvent(ctx, models.HistoryEventDownloadFailed, dl.Title, dl.BookID, dl.OwnerUserID, data)
	if verdict.Block {
		// Nothing from the client's message goes into the reason: it can
		// name paths on the client's machine.
		releasefail.Blocklist(ctx, s.blocklist, dl, releasefail.Reason("the download client could not process the release", verdict.Count))
	}
}
