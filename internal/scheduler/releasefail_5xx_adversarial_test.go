package scheduler

import (
	"context"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/models"
	"github.com/vavallee/bindery/internal/releasefail"
)

// Transient 5xx runs that end in a successful send of the same release never
// add up, however many times the outage repeats: each success resets the
// count (#4111).
func TestRecordSendFailure_ServerErrorThenSuccessNeverBlocklists(t *testing.T) {
	f, dl := failureFixture(t)
	ctx := context.Background()
	for round := 0; round < 3; round++ {
		failSpaced(t, f, dl, indexer500, releasefail.EscalateAfter-1)
		// The outage ends: this very release is sent and grabbed.
		if err := f.s.history.Create(ctx, &models.HistoryEvent{
			BookID: &f.book.ID, EventType: models.HistoryEventGrabbed, SourceTitle: dl.Title,
			Data: `{"guid":"` + regrabGUID + `"}`,
		}); err != nil {
			t.Fatal(err)
		}
		ageHistory(t, f, time.Hour)
	}
	if n := len(blocklistEntries(t, f)); n != 0 {
		t.Fatalf("%d entries after outages that each stayed below the threshold", n)
	}
}

// Anything that is not the indexer fetch ("indexer returned HTTP N") stays
// local and is never counted or paused, whatever the digits: a timeout, EOF, a
// reset connection, a magnet the client rejects, a client side 5xx.
func TestRecordSendFailure_NonIndexerErrorsNeverCount(t *testing.T) {
	msgs := []string{
		"fetch torrent content: fetch torrent: Get \"https://idx.example/dl\": context deadline exceeded",
		"fetch torrent content: fetch torrent: EOF",
		"fetch torrent content: fetch torrent: read tcp: connection reset by peer",
		"add torrent: magnet rejected HTTP 502 bad gateway",
		"add torrent HTTP 503: client busy",
	}
	for _, msg := range msgs {
		f, dl := failureFixture(t)
		failSpaced(t, f, dl, msg, 2*releasefail.EscalateAfter)
		if n := len(blocklistEntries(t, f)); n != 0 {
			t.Errorf("%q blocklisted the release (%d entries)", msg, n)
		}
		if _, backed := f.s.indexerBackedOff(*dl.IndexerID, time.Now()); backed {
			t.Errorf("%q paused the indexer", msg)
		}
	}
}

// Mixed 5xx and 404 failures of one release count together (same rule), and a
// 429 in the middle is neither counted nor does it reset the count.
func TestRecordSendFailure_ServerErrorAndNotFoundShareOneCount(t *testing.T) {
	f, dl := failureFixture(t)
	failSpacedWide(t, f, dl, indexer500, 1)
	failSpacedWide(t, f, dl, indexer404, 1)
	if n := len(blocklistEntries(t, f)); n != 0 {
		t.Fatalf("two failures blocklisted (%d)", n)
	}
	failSpacedWide(t, f, dl, indexer429, 1)
	if n := len(blocklistEntries(t, f)); n != 0 {
		t.Fatalf("a 429 counted (%d)", n)
	}
	failSpacedWide(t, f, dl, indexer500, 1)
	if n := len(blocklistEntries(t, f)); n != 1 {
		t.Fatalf("blocklist entries = %d, want 1 after a third counted failure", n)
	}
}

// A 5xx carrying Retry-After is a rate limit or maintenance: it only pauses
// the indexer, however often it repeats.
func TestRecordSendFailure_ServerErrorWithRetryAfterNeverBlocklists(t *testing.T) {
	for _, msg := range []string{
		"fetch torrent content: fetch torrent: indexer returned HTTP 503 (Retry-After: 3600): ",
		"fetch torrent content: fetch torrent: indexer returned HTTP 503 (Retry-After: Wed, 21 Oct 2037 07:28:00 GMT): ",
	} {
		f, dl := failureFixture(t)
		failSpacedWide(t, f, dl, msg, 3*releasefail.EscalateAfter)
		if n := len(blocklistEntries(t, f)); n != 0 {
			t.Errorf("%q blocklisted the release (%d entries)", msg, n)
		}
	}
}

// 5xx at the real retry cadence: three failures in 14 hours do not blocklist,
// and the failure after the run has covered a day does.
func TestRecordSendFailure_ServerErrorWaitsForTheSpan(t *testing.T) {
	f, dl := failureFixture(t)
	failSpaced(t, f, dl, indexer500, releasefail.EscalateAfter) // 0, 7 and 14 hours in
	if n := len(blocklistEntries(t, f)); n != 0 {
		t.Fatalf("three 500s inside 14 hours blocklisted (%d entries)", n)
	}
	failSpaced(t, f, dl, indexer500, 1) // 21 hours in
	if n := len(blocklistEntries(t, f)); n != 0 {
		t.Fatalf("four 500s inside 21 hours blocklisted (%d entries)", n)
	}
	failSpaced(t, f, dl, indexer500, 1) // 28 hours in
	if n := len(blocklistEntries(t, f)); n != 1 {
		t.Fatalf("entries = %d, want 1 once the run spans a day", n)
	}
}

// 404 keeps its rule: three 7 hours apart (14 hours in all) still blocklist.
func TestRecordSendFailure_NotFoundIsNotHeldToTheSpan(t *testing.T) {
	f, dl := failureFixture(t)
	failSpaced(t, f, dl, indexer404, releasefail.EscalateAfter)
	if n := len(blocklistEntries(t, f)); n != 1 {
		t.Fatalf("entries = %d, want 1 after three 404s in 14 hours", n)
	}
}
