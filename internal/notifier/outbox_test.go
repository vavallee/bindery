package notifier

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/jobs"
	"github.com/vavallee/bindery/internal/models"
)

type outboxFixture struct {
	n    *Notifier
	repo *db.NotificationRepo
	log  *db.NotificationDeliveryRepo
	mu   sync.Mutex
	at   time.Time
}

func newOutboxFixture(t *testing.T) *outboxFixture {
	t.Helper()
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	f := &outboxFixture{
		repo: db.NewNotificationRepo(database),
		log:  db.NewNotificationDeliveryRepo(database),
		at:   time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC),
	}
	f.n = New(f.repo).WithOutbox(f.log, nil)
	f.n.SetValidator(nil)
	f.n.http = &http.Client{Timeout: 5 * time.Second}
	f.n.now = func() time.Time {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.at
	}
	t.Cleanup(func() {
		f.n.inflight.Wait()
		database.Close()
	})
	return f
}

func (f *outboxFixture) advance(d time.Duration) {
	f.mu.Lock()
	f.at = f.at.Add(d)
	f.mu.Unlock()
}

func (f *outboxFixture) target(t *testing.T, url string) *models.Notification {
	t.Helper()
	target := &models.Notification{
		Name: "t", URL: url, OnGrab: true, Enabled: true,
		Headers: `{"Authorization":"Bearer header-secret"}`,
	}
	if err := f.repo.Create(context.Background(), target); err != nil {
		t.Fatal(err)
	}
	return target
}

func (f *outboxFixture) send(title string) {
	f.n.Send(context.Background(), EventGrabbed, map[string]interface{}{"title": title, "size": int64(9007199254740993)})
}

func (f *outboxFixture) runDue() {
	f.n.DeliverDue(context.Background())
	f.n.inflight.Wait()
}

func (f *outboxFixture) rows(t *testing.T, problemsOnly bool) []models.NotificationDelivery {
	t.Helper()
	rows, err := f.log.List(context.Background(), problemsOnly, 100)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func TestOutbox_SendDoesNotWaitAndASlowTargetHoldsUpNoOther(t *testing.T) {
	f := newOutboxFixture(t)
	release := make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	slow := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	defer slow.Close()
	defer unblock()
	got := make(chan string, 4)
	fast := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got <- string(b)
	}))
	defer fast.Close()
	f.target(t, slow.URL)
	f.target(t, fast.URL)

	done := make(chan struct{})
	go func() {
		f.send("one")
		f.send("two")
		close(done)
	}()
	wait := time.After(3 * time.Second)
	select {
	case <-done:
	case <-wait:
		t.Fatal("Send waited on a webhook")
	}
	for _, want := range []string{"one", "two"} {
		select {
		case body := <-got:
			// The queued body is sent unchanged, large numbers included.
			if !strings.Contains(body, `"item":"`+want+`"`) || !strings.Contains(body, `"size":9007199254740993`) {
				t.Errorf("body = %s, want %s", body, want)
			}
		case <-wait:
			t.Fatal("the fast target waited on the slow one")
		}
	}
	unblock()
	f.n.inflight.Wait()
	rows := f.rows(t, false)
	if len(rows) != 4 {
		t.Fatalf("rows = %d, want 4", len(rows))
	}
	for _, r := range rows {
		if r.State != models.NotificationDeliveryDelivered || r.Attempts != 1 || r.DeliveredAt == nil || r.NextAttemptAt != nil {
			t.Errorf("row = %+v, want delivered once", r)
		}
	}
	if len(f.rows(t, true)) != 0 {
		t.Error("delivered rows listed as problems")
	}
}

func TestOutbox_RetriesWithBackoffThenSucceeds(t *testing.T) {
	f := newOutboxFixture(t)
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusBadGateway)
		}
	}))
	defer srv.Close()
	f.target(t, srv.URL)

	f.send("book")
	f.n.inflight.Wait()
	rows := f.rows(t, true)
	if len(rows) != 1 || rows[0].State != models.NotificationDeliveryPending || rows[0].Attempts != 1 ||
		rows[0].ErrorCode != "http_status" || rows[0].StatusCode != 502 || rows[0].Subject != "book" {
		t.Fatalf("after failure: %+v", rows)
	}
	if want := f.at.Add(outboxBackoff[0]); !rows[0].NextAttemptAt.Equal(want) {
		t.Errorf("next = %s, want %s", rows[0].NextAttemptAt, want)
	}

	f.advance(outboxBackoff[0] - time.Second)
	f.runDue()
	if calls.Load() != 1 {
		t.Fatalf("retried before the backoff ran out: %d calls", calls.Load())
	}
	f.advance(time.Second)
	f.runDue()
	rows = f.rows(t, false)
	if calls.Load() != 2 || rows[0].State != models.NotificationDeliveryDelivered || rows[0].Attempts != 2 || rows[0].ErrorCode != "" {
		t.Fatalf("after retry: calls=%d rows=%+v", calls.Load(), rows)
	}
}

func TestOutbox_GivesUpAndNeverStoresSecrets(t *testing.T) {
	f := newOutboxFixture(t)
	// A closed server: the *url.Error quotes the URL.
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	f.target(t, srv.URL+"/hooks/path-secret?token=query-secret")

	f.send("book")
	f.n.inflight.Wait()
	for _, wait := range outboxBackoff {
		f.advance(wait)
		f.runDue()
	}
	rows := f.rows(t, true)
	if len(rows) != 1 || rows[0].State != models.NotificationDeliveryFailed ||
		rows[0].Attempts != len(outboxBackoff)+1 || rows[0].ErrorCode != "connection" {
		t.Fatalf("rows = %+v, want given up", rows)
	}
	stored, _ := json.Marshal(rows)
	if strings.Contains(string(stored), "secret") {
		t.Errorf("delivery log carries a secret: %s", stored)
	}
	if next, _ := f.log.NextDue(context.Background(), rows[0].NotificationID, f.at.Add(48*time.Hour)); next != nil {
		t.Error("a given up row came due again")
	}

	f.advance(outboxRetention + time.Minute)
	f.runDue()
	if got := f.rows(t, false); len(got) != 0 {
		t.Errorf("old rows not trimmed: %+v", got)
	}
}

func TestOutbox_FailureStopsThatTargetsQueue(t *testing.T) {
	f := newOutboxFixture(t)
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()
	target := f.target(t, srv.URL)
	for _, title := range []string{"a", "b", "c"} {
		if err := f.log.Enqueue(context.Background(), target.ID, EventGrabbed, title, `{}`, f.at); err != nil {
			t.Fatal(err)
		}
	}
	f.runDue()
	if calls.Load() != 1 {
		t.Fatalf("calls = %d, want one per pass while the target fails", calls.Load())
	}
}

func TestOutbox_DisabledAndDeletedTargets(t *testing.T) {
	f := newOutboxFixture(t)
	ctx := context.Background()
	target := f.target(t, "http://127.0.0.1:1/never")
	if err := f.log.Enqueue(ctx, target.ID, EventGrabbed, "x", `{}`, f.at); err != nil {
		t.Fatal(err)
	}
	target.Enabled = false
	if err := f.repo.Update(ctx, target); err != nil {
		t.Fatal(err)
	}
	f.runDue()
	rows := f.rows(t, false)
	if len(rows) != 1 || rows[0].State != models.NotificationDeliveryFailed || rows[0].ErrorCode != "disabled" || rows[0].Attempts != 0 {
		t.Fatalf("rows = %+v, want dropped unsent", rows)
	}
	if err := f.repo.Delete(ctx, target.ID); err != nil {
		t.Fatal(err)
	}
	if got := f.rows(t, false); len(got) != 0 {
		t.Errorf("rows outlived their target: %+v", got)
	}
}

func TestOutbox_ShutdownIsNotAnAttempt(t *testing.T) {
	f := newOutboxFixture(t)
	group := jobs.NewGroup(context.Background())
	f.n.WithOutbox(f.log, group)
	started := make(chan struct{})
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		close(started)
		<-release
	}))
	defer srv.Close()
	defer close(release)
	f.target(t, srv.URL)

	f.send("book")
	<-started
	if left := group.Shutdown(3 * time.Second); len(left) != 0 {
		t.Fatalf("sends still running: %v", left)
	}
	// An event raised during shutdown is still queued for the next start.
	f.send("late")
	rows := f.rows(t, false)
	if len(rows) != 2 {
		t.Fatalf("rows = %+v, want 2", rows)
	}
	for _, r := range rows {
		if r.State != models.NotificationDeliveryPending || r.Attempts != 0 {
			t.Errorf("row = %+v, want pending and untried", r)
		}
	}
}

func TestDeliveryError_Codes(t *testing.T) {
	f := newOutboxFixture(t)
	f.n.SetValidator(func(string) error { return context.Canceled })
	err := f.n.send(context.Background(), &models.Notification{URL: "http://x.invalid"}, map[string]interface{}{})
	if code, _ := deliveryError(err); code != "url_not_allowed" {
		t.Errorf("blocked url: %q", code)
	}
	f.n.SetValidator(nil)
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	defer srv.Close()
	defer close(release)
	f.n.http = &http.Client{Timeout: 50 * time.Millisecond}
	err = f.n.send(context.Background(), &models.Notification{URL: srv.URL}, map[string]interface{}{})
	if code, _ := deliveryError(err); code != "timeout" {
		t.Errorf("timeout: %q (%v)", code, err)
	}
	if code, _ := deliveryError(context.Canceled); code != "request" {
		t.Errorf("other: %q", code)
	}
}
