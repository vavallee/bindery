package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/vavallee/bindery/internal/models"
)

// TestQualityProfileUpdateCoverageRefusals covers the id, body, validation
// and name collision refusals on update; none of them may change the row.
func TestQualityProfileUpdateCoverageRefusals(t *testing.T) {
	h, repo, database, ctx := qualityProfileFixture(t)
	mk := func(name string) *models.QualityProfile {
		p := &models.QualityProfile{Name: name, Cutoff: "epub", Items: []models.QualityItem{{Quality: "epub", Allowed: true}}}
		if err := repo.Create(ctx, p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	target := mk("Target")
	mk("Taken")
	idStr := strconv.FormatInt(target.ID, 10)
	update := func(id, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.Update(rec, withURLParam(httptest.NewRequest(http.MethodPut, "/api/v1/qualityprofile/"+id, bytes.NewBufferString(body)), "id", id))
		return rec
	}

	cases := []struct {
		name, id, body string
		want           int
		wantErr        string
	}{
		{"bad id", "abc", validProfileBody("X"), http.StatusBadRequest, "invalid id"},
		{"bad body", idStr, `{"name":`, http.StatusBadRequest, "invalid request body"},
		{"blank name", idStr, `{"name":"  ","items":[{"quality":"epub","allowed":true}]}`, http.StatusBadRequest, "name required"},
		{"no items", idStr, `{"name":"Y","items":[]}`, http.StatusBadRequest, "at least one format is required"},
		{"empty format", idStr, `{"name":"Y","items":[{"quality":" ","allowed":true}]}`, http.StatusBadRequest, "format name cannot be empty"},
		{"duplicate format", idStr, `{"name":"Y","items":[{"quality":"EPUB","allowed":true},{"quality":"epub","allowed":true}]}`, http.StatusBadRequest, "duplicate format in preference order: epub"},
		{"name taken", idStr, validProfileBody("Taken"), http.StatusConflict, "a quality profile with that name already exists"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := update(c.id, c.body)
			if rec.Code != c.want {
				t.Fatalf("status = %d body=%s, want %d", rec.Code, rec.Body.String(), c.want)
			}
			var body map[string]string
			_ = json.Unmarshal(rec.Body.Bytes(), &body)
			if body["error"] != c.wantErr {
				t.Fatalf("error = %q, want %q", body["error"], c.wantErr)
			}
			got, _ := repo.GetByID(ctx, target.ID)
			if got.Name != "Target" || len(got.Items) != 1 {
				t.Fatalf("a refused update changed the profile: %+v", got)
			}
		})
	}

	// Renaming to its own current name is not a collision.
	if rec := update(idStr, validProfileBody("Target")); rec.Code != http.StatusOK {
		t.Fatalf("same-name update: %d %s", rec.Code, rec.Body.String())
	}

	database.Close()
	if rec := update(idStr, validProfileBody("Target")); rec.Code != http.StatusInternalServerError {
		t.Fatalf("repo error: %d, want 500", rec.Code)
	}
}
