package api

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/auth"
	"github.com/vavallee/bindery/internal/models"
)

// #4656. With no enabled download client a bulk search still asked every
// indexer and then ended with "no download client for protocol", while the
// response said ok:true. The Wanted page just reloaded and the book page said
// "Automatic search started". These tests pin the refusal that replaces it:
// the same per id shape as the auto grab refusal (#2669), with its own code.

// withClients wires the fixture's download client table into the handler and
// seeds the given clients.
func (f *refusalFixture) withClients(t *testing.T, clients ...models.DownloadClient) *refusalFixture {
	t.Helper()
	for i := range clients {
		c := clients[i]
		if err := f.clients.Create(f.ctx, &c); err != nil {
			t.Fatalf("seed client %q: %v", c.Name, err)
		}
	}
	f.handler.WithDownloadClients(f.clients)
	return f
}

func torrentClient(enabled bool) models.DownloadClient {
	return models.DownloadClient{
		Name: "qbit", Type: "qbittorrent", Host: "127.0.0.1", Port: 8080,
		Enabled: enabled, EnabledForBooks: true, EnabledForAudiobooks: true,
	}
}

// assertNoClientRefusal is the user visible contract for this cause.
func assertNoClientRefusal(t *testing.T, resp bulkResponse, id int64) {
	t.Helper()
	got, ok := resp.Results[fmt.Sprintf("%d", id)]
	if !ok {
		t.Fatalf("no result entry for id %d", id)
	}
	if got.OK {
		t.Fatalf("id %d reported ok:true with no enabled download client; nothing can be grabbed (#4656)", id)
	}
	if got.Code != noDownloadClientCode {
		t.Fatalf("id %d code = %q, want %q", id, got.Code, noDownloadClientCode)
	}
	if !strings.Contains(got.Error, "Download Clients") {
		t.Fatalf("id %d error %q does not name Settings > Download Clients", id, got.Error)
	}
}

func TestWantedBulkSearch_NoDownloadClient_RefusesVisibly(t *testing.T) {
	f := newRefusalFixture(t, "true").withClients(t)
	ids := f.bookIDs()

	rec := postBulk(t, f.handler.WantedBulk, fmt.Sprintf(`{"ids":[%d,%d],"action":"search"}`, ids[0], ids[1]))
	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	resp := decodeBulk(t, rec)
	for _, id := range ids {
		assertNoClientRefusal(t, resp, id)
	}
	f.searcher.assertNoCall(t, 200*time.Millisecond)
}

// The book page's Automatic search posts one id here.
func TestBooksBulkSearch_NoDownloadClient_RefusesVisibly(t *testing.T) {
	f := newRefusalFixture(t, "true").withClients(t)
	ids := f.bookIDs()

	rec := postBulk(t, f.handler.BooksBulk, fmt.Sprintf(`{"ids":[%d],"action":"search"}`, ids[0]))
	assertNoClientRefusal(t, decodeBulk(t, rec), ids[0])
	f.searcher.assertNoCall(t, 200*time.Millisecond)
}

// The author page's "Search N wanted" posts here.
func TestAuthorsBulkSearch_NoDownloadClient_RefusesVisibly(t *testing.T) {
	f := newRefusalFixture(t, "true").withClients(t)

	rec := postBulk(t, f.handler.AuthorsBulk, fmt.Sprintf(`{"ids":[%d],"action":"search"}`, f.author.ID))
	assertNoClientRefusal(t, decodeBulk(t, rec), f.author.ID)
	f.searcher.assertNoCall(t, 200*time.Millisecond)
}

// A configured but disabled client is no client: the scheduler lists enabled
// clients only.
func TestBulkSearch_OnlyADisabledClient_Refuses(t *testing.T) {
	f := newRefusalFixture(t, "true").withClients(t, torrentClient(false))
	ids := f.bookIDs()

	rec := postBulk(t, f.handler.WantedBulk, fmt.Sprintf(`{"ids":[%d],"action":"search"}`, ids[0]))
	assertNoClientRefusal(t, decodeBulk(t, rec), ids[0])
	f.searcher.assertNoCall(t, 200*time.Millisecond)
}

// Any enabled client lets the search run, whatever its protocol. Whether the
// indexers return releases that client can take is only known after the
// search, and the scheduler records that as the run's outcome.
func TestBulkSearch_AnyEnabledClient_StillQueues(t *testing.T) {
	searchPaceInterval = 0
	t.Cleanup(func() { searchPaceInterval = 3 * time.Second })

	f := newRefusalFixture(t, "true").withClients(t, torrentClient(false), torrentClient(true))
	ids := f.bookIDs()

	rec := postBulk(t, f.handler.WantedBulk, fmt.Sprintf(`{"ids":[%d],"action":"search"}`, ids[0]))
	resp := decodeBulk(t, rec)
	if got := resp.Results[fmt.Sprintf("%d", ids[0])]; !got.OK || got.Code != "" || !got.Queued {
		t.Fatalf("result = %+v, want ok:true queued with no code when an enabled client exists", got)
	}
	f.searcher.waitForCall(t, 2*time.Second)
}

// Both causes at once: the auto grab switch is reported, as before. It is the
// one the user turned off on purpose, and its message already names a way to
// search by hand.
func TestBulkSearch_AutoGrabOffAndNoClient_ReportsAutoGrab(t *testing.T) {
	f := newRefusalFixture(t, "false").withClients(t)
	ids := f.bookIDs()

	rec := postBulk(t, f.handler.WantedBulk, fmt.Sprintf(`{"ids":[%d],"action":"search"}`, ids[0]))
	assertRefused(t, decodeBulk(t, rec), ids[0])
}

// Monitoring a wanted book starts a search (#2722). With no client the
// monitor still succeeds and the entry says why no search followed.
func TestBooksBulkMonitor_NoDownloadClient_SkipsTheSearch(t *testing.T) {
	f := newRefusalFixture(t, "true").withClients(t)
	b := f.books[0]
	b.Monitored = false
	if err := f.handler.books.Update(f.ctx, b); err != nil {
		t.Fatalf("unmonitor seed: %v", err)
	}

	rec := postBulk(t, f.handler.BooksBulk, fmt.Sprintf(`{"ids":[%d],"action":"monitor"}`, b.ID))
	got := decodeBulk(t, rec).Results[fmt.Sprintf("%d", b.ID)]
	if !got.OK || got.Queued || got.SearchSkipped != searchSkipNoDownloadClient {
		t.Fatalf("monitor result = %+v, want ok:true, not queued, searchSkipped %q", got, searchSkipNoDownloadClient)
	}
	f.searcher.assertNoCall(t, 200*time.Millisecond)
}

// The refusal does not change any action that never searches.
func TestBulk_NoDownloadClient_LeavesOtherActionsAlone(t *testing.T) {
	f := newRefusalFixture(t, "true").withClients(t)
	ids := f.bookIDs()

	rec := postBulk(t, f.handler.WantedBulk, fmt.Sprintf(`{"ids":[%d],"action":"unmonitor"}`, ids[0]))
	if got := decodeBulk(t, rec).Results[fmt.Sprintf("%d", ids[0])]; !got.OK || got.Code != "" {
		t.Fatalf("unmonitor result = %+v, want ok:true", got)
	}
}

// Ownership is checked before the refusal, so a stranger gets the opaque not
// found and learns nothing about the book or the server's clients.
func TestBooksBulkSearch_NoDownloadClient_OwnershipFirst(t *testing.T) {
	auth.SetEnforceTenancyForTests(t, true)
	f := seedTwoUserBulk(t)
	h := NewBulkHandler(f.authors, f.books, nil, newMockBookSearcher()).
		WithDownloadClients(emptyClientLister{})

	rec := postBulkAs(t, h.BooksBulk, fmt.Sprintf(`{"ids":[%d],"action":"search"}`, f.b1.ID), f.u2, "user")
	got := decodeBulk(t, rec).Results[fmt.Sprintf("%d", f.b1.ID)]
	if got.OK || got.Code != "" || got.Error != errBulkBookNotOwned.Error() {
		t.Fatalf("cross user result = %+v, want the opaque not found with no code", got)
	}

	rec = postBulkAs(t, h.BooksBulk, fmt.Sprintf(`{"ids":[%d],"action":"search"}`, f.b1.ID), f.u1, "user")
	if got := decodeBulk(t, rec).Results[fmt.Sprintf("%d", f.b1.ID)]; got.Code != noDownloadClientCode {
		t.Fatalf("owner result = %+v, want code %q", got, noDownloadClientCode)
	}
}

// A failed client lookup must not refuse a search the scheduler might run:
// the check fails open, like the auto grab check.
func TestBulkSearch_ClientLookupError_FailsOpen(t *testing.T) {
	searchPaceInterval = 0
	t.Cleanup(func() { searchPaceInterval = 3 * time.Second })

	f := newRefusalFixture(t, "true")
	f.handler.WithDownloadClients(failingClientLister{})
	ids := f.bookIDs()

	rec := postBulk(t, f.handler.WantedBulk, fmt.Sprintf(`{"ids":[%d],"action":"search"}`, ids[0]))
	if got := decodeBulk(t, rec).Results[fmt.Sprintf("%d", ids[0])]; !got.OK {
		t.Fatalf("result = %+v with a failing client lookup, want ok:true (fail open)", got)
	}
	f.searcher.waitForCall(t, 2*time.Second)
}

// The log line names the cause, so an operator reading it is not sent to the
// auto grab switch.
func TestBulkSearch_NoDownloadClient_LogNamesTheCause(t *testing.T) {
	f := newRefusalFixture(t, "true").withClients(t)
	buf := captureLogs(t)
	ids := f.bookIDs()

	postBulk(t, f.handler.WantedBulk, fmt.Sprintf(`{"ids":[%d,%d],"action":"search"}`, ids[0], ids[1]))

	out := buf.String()
	if n := strings.Count(out, "manual search refused"); n != 1 {
		t.Fatalf("refusal log lines = %d, want 1:\n%s", n, out)
	}
	if !strings.Contains(out, "reason="+noDownloadClientCode) || strings.Contains(out, "autoGrab.enabled") {
		t.Fatalf("refusal line does not name the no client cause:\n%s", out)
	}
}

type emptyClientLister struct{}

func (emptyClientLister) ListEnabled(context.Context) ([]models.DownloadClient, error) {
	return nil, nil
}

type failingClientLister struct{}

func (failingClientLister) ListEnabled(context.Context) ([]models.DownloadClient, error) {
	return nil, errors.New("database is locked")
}

// The author bulk search checks ownership before the refusal too, so a
// stranger posting author ids gets the opaque not found and learns nothing.
func TestAuthorsBulkSearch_NoDownloadClient_OwnershipFirst(t *testing.T) {
	auth.SetEnforceTenancyForTests(t, true)
	f := seedTwoUserBulk(t)
	h := NewBulkHandler(f.authors, f.books, nil, newMockBookSearcher()).
		WithDownloadClients(emptyClientLister{})

	rec := postBulkAs(t, h.AuthorsBulk, fmt.Sprintf(`{"ids":[%d],"action":"search"}`, f.a1.ID), f.u2, "user")
	got := decodeBulk(t, rec).Results[fmt.Sprintf("%d", f.a1.ID)]
	if got.OK || got.Code != "" || got.Error != errBulkAuthorNotOwned.Error() {
		t.Fatalf("cross user result = %+v, want the opaque not found with no code", got)
	}

	rec = postBulkAs(t, h.AuthorsBulk, fmt.Sprintf(`{"ids":[%d],"action":"search"}`, f.a1.ID), f.u1, "user")
	if got := decodeBulk(t, rec).Results[fmt.Sprintf("%d", f.a1.ID)]; got.Code != noDownloadClientCode {
		t.Fatalf("owner result = %+v, want code %q", got, noDownloadClientCode)
	}
}

// Each bulk path's refusal line names the cause, not only the Wanted one.
func TestBulkSearch_NoDownloadClient_LogNamesTheCause_AuthorAndBookPaths(t *testing.T) {
	for _, tc := range []struct {
		path string
		post func(f *refusalFixture)
	}{
		{"author bulk search", func(f *refusalFixture) {
			postBulk(t, f.handler.AuthorsBulk, fmt.Sprintf(`{"ids":[%d],"action":"search"}`, f.author.ID))
		}},
		{"book bulk search", func(f *refusalFixture) {
			postBulk(t, f.handler.BooksBulk, fmt.Sprintf(`{"ids":[%d],"action":"search"}`, f.books[0].ID))
		}},
	} {
		t.Run(tc.path, func(t *testing.T) {
			f := newRefusalFixture(t, "true").withClients(t)
			buf := captureLogs(t)
			tc.post(f)
			out := buf.String()
			if !strings.Contains(out, `path="`+tc.path+`"`) || !strings.Contains(out, "reason="+noDownloadClientCode) || strings.Contains(out, "autoGrab.enabled") {
				t.Fatalf("refusal line does not name the no client cause:\n%s", out)
			}
		})
	}
}
