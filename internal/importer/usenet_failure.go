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
// counts (#4272). It is an allowlist: only the messages that name neither the
// release nor the client's machine can count, under releasefail.AssessClient.
// Anything else, including a message in another language (SABnzbd translates
// fail_message), a script exit code and every disk, move and permission
// fault, is read as the client's own and never counted. A failed NZB fetch is
// the indexer's and a duplicate NZB is nobody's, so neither has a class.
func sabnzbdFailureClass(failMessage string) releasefail.Class {
	msg := strings.ToLower(strings.TrimSpace(failMessage))
	if strings.Contains(msg, "fetching failed") || strings.HasPrefix(msg, "duplicate nzb") {
		return ""
	}
	// "Repairing failed, <exception>" and the others can carry the operating
	// system's own error text.
	for _, m := range []string{"errno", "space", "disk", "permission", "denied", "read-only", "quota"} {
		if strings.Contains(msg, m) {
			return releasefail.ClassClientError
		}
	}
	for _, p := range []string{"post-processing was aborted", "unpacking failed, see logfile", "repairing failed, "} {
		if strings.HasPrefix(msg, p) {
			return releasefail.ClassClientProcess
		}
	}
	return releasefail.ClassClientError
}

// nzbgetFailureClass is sabnzbdFailureClass for the NZBGet statuses that are
// not content failures. A script's status says nothing about why it failed,
// and a deleted job was somebody's decision.
func nzbgetFailureClass(status string) releasefail.Class {
	switch {
	case status == "FAILURE/INTERNAL_ERROR":
		return releasefail.ClassClientProcess
	case status == "FAILURE/FETCH" || strings.HasPrefix(status, "DELETED"):
		return ""
	}
	return releasefail.ClassClientError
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
		data[releasefail.ClientBlockKey] = releasefail.ClientBlockValue
		data["mediaType"] = dl.MediaType
		data["message"] = fmt.Sprintf("%s. Blocklisted after %d failures in a row.", strings.TrimSuffix(message, "."), verdict.Count)
	}
	s.createHistoryEvent(ctx, models.HistoryEventDownloadFailed, dl.Title, dl.BookID, dl.OwnerUserID, data)
	if verdict.Block {
		// Nothing from the client's message goes into the reason: it can
		// name paths on the client's machine.
		releasefail.Blocklist(ctx, s.blocklist, dl, releasefail.Reason("the download client could not process the release", verdict.Count))
	}
}
