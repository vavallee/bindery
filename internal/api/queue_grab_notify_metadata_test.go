package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/httpsec"
	"github.com/vavallee/bindery/internal/models"
	"github.com/vavallee/bindery/internal/notifier"
)

type grabNotifyFixture struct {
	h         *QueueHandler
	database  *sql.DB
	books     *db.BookRepo
	ctx       context.Context
	srvURL    string
	mu        sync.Mutex
	hooks     []map[string]any
	decodeErr error
}

func newGrabNotifyFixture(t *testing.T) *grabNotifyFixture {
	t.Helper()
	t.Cleanup(httpsec.AllowLoopbackForTests())

	_, srv := newCategoryRecorder(t)
	h, database, _, clients, books, ctx := queueFixture(t)
	host, port := testServerHostPort(t, srv.URL)
	if err := clients.Create(ctx, &models.DownloadClient{
		Name: "sab", Type: "sabnzbd", Host: host, Port: port, Enabled: true,
		EnabledForBooks: true, EnabledForAudiobooks: true,
	}); err != nil {
		t.Fatalf("create client: %v", err)
	}

	f := &grabNotifyFixture{
		h:        h,
		database: database,
		books:    books,
		ctx:      ctx,
		srvURL:   srv.URL,
	}
	hookSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		var body map[string]any
		dec := json.NewDecoder(r.Body)
		dec.UseNumber()
		err := dec.Decode(&body)
		f.mu.Lock()
		if err != nil && f.decodeErr == nil {
			f.decodeErr = err
		}
		f.hooks = append(f.hooks, body)
		f.mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(hookSrv.Close)

	notifs := db.NewNotificationRepo(database)
	if err := notifs.Create(ctx, &models.Notification{
		Name: "grab-hook", Type: "webhook", URL: hookSrv.URL, Enabled: true, OnGrab: true,
	}); err != nil {
		t.Fatalf("create notification: %v", err)
	}
	n := notifier.New(notifs)
	n.SetValidator(nil)
	h.WithNotifier(n)
	return f
}

func (f *grabNotifyFixture) singleWebhook(t *testing.T) map[string]any {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.decodeErr != nil {
		t.Fatalf("decode webhook payload: %v", f.decodeErr)
	}
	if len(f.hooks) != 1 {
		t.Fatalf("webhook calls = %d, want 1", len(f.hooks))
	}
	return f.hooks[0]
}

func assertWebhookInt64(t *testing.T, payload map[string]any, key string, want int64) {
	t.Helper()
	raw, ok := payload[key]
	if !ok {
		t.Errorf("missing key %q (want %d)", key, want)
		return
	}
	num, ok := raw.(json.Number)
	if !ok {
		t.Errorf("key %q = %#v (%T), want json.Number(%d)", key, raw, raw, want)
		return
	}
	got, err := num.Int64()
	if err != nil || got != want {
		t.Errorf("key %q = %q (err=%v), want %d", key, num, err, want)
	}
}

func TestQueueGrab_WebhookBookMetadata(t *testing.T) {
	releaseDate := time.Date(1965, 8, 1, 0, 0, 0, 0, time.UTC)

	t.Run("ebook includes public cover and omits narrator", func(t *testing.T) {
		f := newGrabNotifyFixture(t)
		authors := db.NewAuthorRepo(f.database)
		author := &models.Author{ForeignID: "meta-a-ebook", Name: "Frank Herbert", SortName: "Herbert, Frank", Monitored: true}
		if err := authors.Create(f.ctx, author); err != nil {
			t.Fatalf("create author: %v", err)
		}
		book := &models.Book{
			ForeignID:   "meta-b-ebook",
			AuthorID:    author.ID,
			Title:       "Dune",
			SortTitle:   "dune",
			MediaType:   models.MediaTypeBoth,
			Description: "<p>Set on <b>Arrakis</b>.</p>",
			ImageURL:    "https://covers.openlibrary.org/b/id/8675309-L.jpg",
			ReleaseDate: &releaseDate,
			Narrator:    "Scott Brick, Orlagh Cassidy",
		}
		if err := f.books.Create(f.ctx, book); err != nil {
			t.Fatalf("create book: %v", err)
		}

		const releaseTitle = "Frank Herbert - Dune [EPUB]"
		reqBody, _ := json.Marshal(map[string]any{
			"guid":      "meta-grab-ebook",
			"title":     releaseTitle,
			"nzbUrl":    f.srvURL + "/release.nzb",
			"size":      2048000,
			"bookId":    book.ID,
			"protocol":  "usenet",
			"mediaType": models.MediaTypeEbook,
		})
		rec := httptest.NewRecorder()
		f.h.Grab(rec, httptest.NewRequest(http.MethodPost, "/api/v1/queue/grab", bytes.NewReader(reqBody)))
		if rec.Code != http.StatusAccepted {
			t.Fatalf("grab: status %d: %s", rec.Code, rec.Body.String())
		}

		got := f.singleWebhook(t)
		wantStrings := map[string]string{
			"eventType":   notifier.EventGrabbed,
			"title":       "Release Grabbed",
			"item":        releaseTitle,
			"message":     releaseTitle,
			"body":        releaseTitle,
			"bookTitle":   "Dune",
			"mediaType":   models.MediaTypeEbook,
			"releaseDate": "1965-08-01",
			"description": "Set on Arrakis.",
			"imageUrl":    "https://covers.openlibrary.org/b/id/8675309-L.jpg",
		}
		for k, want := range wantStrings {
			if got[k] != want {
				t.Errorf("webhook[%q] = %#v, want %q", k, got[k], want)
			}
		}
		assertWebhookInt64(t, got, "size", 2048000)
		assertWebhookInt64(t, got, "bookId", book.ID)
		assertWebhookInt64(t, got, "authorId", author.ID)
		if v, ok := got["author"]; ok {
			t.Errorf("manual ebook grab must omit author so message text stays unchanged, got %#v", v)
		}
		if v, ok := got["narrator"]; ok {
			t.Errorf("ebook grab must omit narrator, got %#v", v)
		}
	})

	t.Run("audiobook includes narrator and omits local cover", func(t *testing.T) {
		f := newGrabNotifyFixture(t)
		authors := db.NewAuthorRepo(f.database)
		author := &models.Author{ForeignID: "meta-a-audio", Name: "Frank Herbert", SortName: "Herbert, Frank", Monitored: true}
		if err := authors.Create(f.ctx, author); err != nil {
			t.Fatalf("create author: %v", err)
		}
		book := &models.Book{
			ForeignID:   "meta-b-audio",
			AuthorID:    author.ID,
			Title:       "Dune",
			SortTitle:   "dune",
			MediaType:   models.MediaTypeBoth,
			Description: "<p>Desert planet audiobook.</p>",
			ImageURL:    "bindery-cover:deadbeef.jpg",
			ReleaseDate: &releaseDate,
			Narrator:    "Scott Brick, Orlagh Cassidy",
		}
		if err := f.books.Create(f.ctx, book); err != nil {
			t.Fatalf("create book: %v", err)
		}

		const releaseTitle = "Frank Herbert - Dune [M4B]"
		reqBody, _ := json.Marshal(map[string]any{
			"guid":      "meta-grab-audio",
			"title":     releaseTitle,
			"nzbUrl":    f.srvURL + "/release.nzb",
			"size":      512000000,
			"bookId":    book.ID,
			"protocol":  "usenet",
			"mediaType": models.MediaTypeAudiobook,
		})
		rec := httptest.NewRecorder()
		f.h.Grab(rec, httptest.NewRequest(http.MethodPost, "/api/v1/queue/grab", bytes.NewReader(reqBody)))
		if rec.Code != http.StatusAccepted {
			t.Fatalf("grab: status %d: %s", rec.Code, rec.Body.String())
		}

		got := f.singleWebhook(t)
		wantStrings := map[string]string{
			"eventType":   notifier.EventGrabbed,
			"title":       "Release Grabbed",
			"item":        releaseTitle,
			"message":     releaseTitle,
			"body":        releaseTitle,
			"bookTitle":   "Dune",
			"mediaType":   models.MediaTypeAudiobook,
			"releaseDate": "1965-08-01",
			"description": "Desert planet audiobook.",
			"narrator":    "Scott Brick, Orlagh Cassidy",
		}
		for k, want := range wantStrings {
			if got[k] != want {
				t.Errorf("webhook[%q] = %#v, want %q", k, got[k], want)
			}
		}
		assertWebhookInt64(t, got, "size", 512000000)
		assertWebhookInt64(t, got, "bookId", book.ID)
		assertWebhookInt64(t, got, "authorId", author.ID)
		if v, ok := got["author"]; ok {
			t.Errorf("manual audiobook grab must omit author so message text stays unchanged, got %#v", v)
		}
		if v, ok := got["imageUrl"]; ok {
			t.Errorf("local bindery-cover image must be omitted, got %#v", v)
		}
	})
}

func TestQueueGrab_WebhookFreeTextOmitsBookMetadata(t *testing.T) {
	f := newGrabNotifyFixture(t)

	const releaseTitle = "Unmatched Free-Text Release"
	reqBody, _ := json.Marshal(map[string]any{
		"guid":     "meta-grab-freetext",
		"title":    releaseTitle,
		"nzbUrl":   f.srvURL + "/release.nzb",
		"size":     1024000,
		"protocol": "usenet",
	})
	rec := httptest.NewRecorder()
	f.h.Grab(rec, httptest.NewRequest(http.MethodPost, "/api/v1/queue/grab", bytes.NewReader(reqBody)))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("grab: status %d: %s", rec.Code, rec.Body.String())
	}

	got := f.singleWebhook(t)
	if got["eventType"] != notifier.EventGrabbed {
		t.Errorf("eventType = %#v, want %q", got["eventType"], notifier.EventGrabbed)
	}
	if got["title"] != "Release Grabbed" {
		t.Errorf("title = %#v, want %q", got["title"], "Release Grabbed")
	}
	if got["item"] != releaseTitle {
		t.Errorf("item = %#v, want %q", got["item"], releaseTitle)
	}
	if got["message"] != releaseTitle {
		t.Errorf("message = %#v, want %q", got["message"], releaseTitle)
	}
	assertWebhookInt64(t, got, "size", 1024000)

	for _, absent := range []string{
		"bookId", "authorId", "author", "bookTitle", "mediaType",
		"releaseDate", "description", "imageUrl", "narrator",
	} {
		if v, ok := got[absent]; ok {
			t.Errorf("free-text grab must omit %q, got %#v", absent, v)
		}
	}
}

func TestPendingGrab_WebhookIncludesBookMetadata(t *testing.T) {
	f := newGrabNotifyFixture(t)
	releaseDate := time.Date(1968, 11, 1, 0, 0, 0, 0, time.UTC)

	authors := db.NewAuthorRepo(f.database)
	author := &models.Author{ForeignID: "meta-a-pending", Name: "Ursula K. Le Guin", SortName: "Le Guin, Ursula K.", Monitored: true}
	if err := authors.Create(f.ctx, author); err != nil {
		t.Fatalf("create author: %v", err)
	}
	book := &models.Book{
		ForeignID:   "meta-b-pending",
		AuthorID:    author.ID,
		Title:       "A Wizard of Earthsea",
		SortTitle:   "wizard of earthsea",
		MediaType:   models.MediaTypeBoth,
		Description: "<p>Ged comes of age on Roke.</p>",
		ImageURL:    "https://covers.openlibrary.org/b/id/240727-L.jpg",
		ReleaseDate: &releaseDate,
		Narrator:    "Rob Inglis",
	}
	if err := f.books.Create(f.ctx, book); err != nil {
		t.Fatalf("create book: %v", err)
	}

	const releaseTitle = "Ursula K. Le Guin - A Wizard of Earthsea [M4B]"
	releaseJSON, _ := json.Marshal(map[string]any{
		"guid":     "meta-pending-audio",
		"title":    releaseTitle,
		"nzbUrl":   f.srvURL + "/release.nzb",
		"size":     307200000,
		"protocol": "usenet",
	})
	pending := db.NewPendingReleaseRepo(f.database)
	if err := pending.Upsert(f.ctx, &models.PendingRelease{
		BookID:      book.ID,
		MediaType:   models.MediaTypeAudiobook,
		Title:       releaseTitle,
		GUID:        "meta-pending-audio",
		Protocol:    "usenet",
		Reason:      "delay",
		ReleaseJSON: string(releaseJSON),
	}); err != nil {
		t.Fatalf("upsert pending: %v", err)
	}
	all, err := pending.List(f.ctx)
	if err != nil || len(all) != 1 {
		t.Fatalf("pending list: %v (%d rows)", err, len(all))
	}
	id := strconv.FormatInt(all[0].ID, 10)

	ph := NewPendingHandler(pending, f.h, f.h.downloads, f.h.books)
	rec := httptest.NewRecorder()
	ph.Grab(rec, withURLParam(httptest.NewRequest(http.MethodPost, "/api/v1/pending/"+id+"/grab", nil), "id", id))
	if rec.Code != http.StatusCreated {
		t.Fatalf("pending grab: status %d: %s", rec.Code, rec.Body.String())
	}

	got := f.singleWebhook(t)
	wantStrings := map[string]string{
		"eventType":   notifier.EventGrabbed,
		"title":       "Release Grabbed",
		"item":        releaseTitle,
		"message":     releaseTitle,
		"body":        releaseTitle,
		"bookTitle":   "A Wizard of Earthsea",
		"mediaType":   models.MediaTypeAudiobook,
		"releaseDate": "1968-11-01",
		"description": "Ged comes of age on Roke.",
		"imageUrl":    "https://covers.openlibrary.org/b/id/240727-L.jpg",
		"narrator":    "Rob Inglis",
	}
	for k, want := range wantStrings {
		if got[k] != want {
			t.Errorf("webhook[%q] = %#v, want %q", k, got[k], want)
		}
	}
	assertWebhookInt64(t, got, "size", 307200000)
	assertWebhookInt64(t, got, "bookId", book.ID)
	assertWebhookInt64(t, got, "authorId", author.ID)
	if v, ok := got["author"]; ok {
		t.Errorf("pending grab must omit author so message text stays unchanged, got %#v", v)
	}
}
