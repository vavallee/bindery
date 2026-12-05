package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/models"
)

func TestNotificationDeliveries_ListsWithoutSecrets(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	ctx := context.Background()
	targets := db.NewNotificationRepo(database)
	log := db.NewNotificationDeliveryRepo(database)
	target := &models.Notification{Name: "ntfy", URL: "https://example.com/url-secret", Headers: `{"X-Key":"header-secret"}`, Enabled: true}
	if err := targets.Create(ctx, target); err != nil {
		t.Fatal(err)
	}
	for _, subject := range []string{"first", "second"} {
		if err := log.Enqueue(ctx, target.ID, "grabbed", subject, `{"p":"payload-secret"}`, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	h := NewNotificationHandler(targets, nil).WithDeliveries(log)
	get := func(query string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.Deliveries(rec, httptest.NewRequest(http.MethodGet, "/api/v1/notification/deliveries"+query, nil))
		return rec
	}

	rec := get("")
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, `"notificationName":"ntfy"`) {
		t.Fatalf("status %d body %s", rec.Code, body)
	}
	if strings.Index(body, "second") > strings.Index(body, "first") {
		t.Errorf("not newest first: %s", body)
	}
	if strings.Contains(body, "secret") {
		t.Errorf("response carries a secret: %s", body)
	}
	if body := get("?limit=1").Body.String(); strings.Contains(body, "first") {
		t.Errorf("limit ignored: %s", body)
	}
	if body := strings.TrimSpace(get("?problems=true").Body.String()); body != "[]" {
		t.Errorf("rows just queued are not problems: %s", body)
	}
	if err := log.Enqueue(ctx, target.ID, "grabbed", "waiting", `{}`, time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if body := get("?problems=true").Body.String(); !strings.Contains(body, "waiting") {
		t.Errorf("a stuck row is hidden: %s", body)
	}
	for _, bad := range []string{"?limit=0", "?limit=x"} {
		if code := get(bad).Code; code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", bad, code)
		}
	}
}
