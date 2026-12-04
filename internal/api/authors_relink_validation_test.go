package api

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/vavallee/bindery/internal/auth"
	"github.com/vavallee/bindery/internal/metadata"
	"github.com/vavallee/bindery/internal/models"
)

func TestAuthorRelinkUpstreamCoverage(t *testing.T) {
	absAuthor := func() *models.Author {
		return &models.Author{ForeignID: "abs:author:jay", Name: "Jay Dee", SortName: "Dee, Jay", MetadataProvider: "audiobookshelf", Monitored: true}
	}
	jay := models.Author{ForeignID: "OL-JAY", Name: "Jay Dee", SortName: "Dee, Jay", MetadataProvider: "openlibrary"}

	type tc struct {
		name     string
		meta     func() *metadata.Aggregator
		seed     func(t *testing.T, env *covAuEnv)
		author   func() *models.Author
		body     string
		urlID    string
		want     int
		wantMsg  string
		unlinked bool
	}
	primary := func(p *covAuSearchProvider) func() *metadata.Aggregator {
		return func() *metadata.Aggregator {
			p.name = "openlibrary"
			return metadata.NewAggregator(p)
		}
	}
	cases := []tc{
		{name: "bad id", urlID: "x", want: http.StatusBadRequest, wantMsg: "invalid id"},
		{name: "missing author", urlID: "9999", want: http.StatusNotFound, wantMsg: "author not found"},
		{name: "already linked", author: func() *models.Author {
			return &models.Author{ForeignID: "OL-LINKED", Name: "Linked", SortName: "Linked", MetadataProvider: "openlibrary"}
		}, want: http.StatusConflict, wantMsg: "author is already linked to upstream metadata"},
		{name: "no aggregator", want: http.StatusFailedDependency},
		{name: "no match", meta: primary(&covAuSearchProvider{}), want: http.StatusConflict, wantMsg: "no confident upstream author match found"},
		{name: "provider error", meta: primary(&covAuSearchProvider{searchErr: errors.New("boom")}), want: http.StatusBadGateway, wantMsg: "metadata provider unavailable"},
		{name: "primary down, enricher match", meta: func() *metadata.Aggregator {
			return metadata.NewAggregator(
				&covAuSearchProvider{stubMetaProvider: stubMetaProvider{name: "openlibrary"}, searchErr: errors.New("ol down")},
				&covAuSearchProvider{stubMetaProvider: stubMetaProvider{name: "hardcover"}, results: []models.Author{{ForeignID: "hc:jay", Name: "Jay Dee", MetadataProvider: "hardcover"}}},
			)
		}, want: http.StatusServiceUnavailable},
		{name: "matched but upstream record gone", meta: primary(&covAuSearchProvider{results: []models.Author{jay}}), want: http.StatusConflict, wantMsg: "no confident upstream author match found"},
		{name: "explicit id not found", meta: primary(&covAuSearchProvider{}), body: `{"foreignAuthorId":"OL-NOPE"}`, want: http.StatusConflict, wantMsg: "no confident upstream author match found"},
		{name: "explicit id lookup error", meta: primary(&covAuSearchProvider{getErr: errors.New("get failed")}), body: `{"foreignAuthorId":"OL-NOPE"}`, want: http.StatusBadGateway, wantMsg: "metadata provider unavailable"},
		{name: "upstream name already a local author", meta: primary(&covAuSearchProvider{byID: map[string]*models.Author{"OL-BOB": {ForeignID: "OL-BOB", Name: "Bob Writer"}}}),
			body: `{"foreignAuthorId":"OL-BOB"}`, want: http.StatusConflict, wantMsg: "author name already resolves to an existing author — confirm merge"},
		{name: "upstream id already local", meta: primary(&covAuSearchProvider{byID: map[string]*models.Author{"OL-BOB-A": {ForeignID: "OL-BOB-A", Name: "Robert Writer"}}}),
			body: `{"foreignAuthorId":"OL-BOB-A"}`, want: http.StatusConflict, wantMsg: "upstream author already exists locally"},
		{name: "ambiguous local name", meta: primary(&covAuSearchProvider{byID: map[string]*models.Author{"OL-TWIN": {ForeignID: "OL-TWIN", Name: "Twin Name"}}}),
			seed: func(t *testing.T, env *covAuEnv) {
				for _, fid := range []string{"OL-TWIN-1", "OL-TWIN-2"} {
					if err := env.authors.Create(env.ctx, &models.Author{ForeignID: fid, Name: "Twin Name", SortName: "Name, Twin"}); err != nil {
						t.Fatal(err)
					}
				}
			},
			body: `{"foreignAuthorId":"OL-TWIN"}`, want: http.StatusConflict, wantMsg: "author name resolves ambiguously — merge manually"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			env := covAuSetup(t)
			var meta *metadata.Aggregator
			if c.meta != nil {
				meta = c.meta()
			}
			if c.seed != nil {
				c.seed(t, env)
			}
			mk := absAuthor
			if c.author != nil {
				mk = c.author
			}
			target := mk()
			if err := env.authors.Create(env.ctx, target); err != nil {
				t.Fatal(err)
			}
			urlID := c.urlID
			if urlID == "" {
				urlID = covAuID(target.ID)
			}
			h := covAuHandler(env, meta)
			rec := httptest.NewRecorder()
			h.RelinkUpstream(rec, covAuRequest(http.MethodPost, "/", c.body, map[string]string{"id": urlID}, 0, ""))
			if rec.Code != c.want {
				t.Fatalf("got %d %s, want %d", rec.Code, rec.Body.String(), c.want)
			}
			if c.wantMsg != "" && covAuErrorBody(t, rec) != c.wantMsg {
				t.Fatalf("error = %q, want %q", covAuErrorBody(t, rec), c.wantMsg)
			}
			after, _ := env.authors.GetByID(env.ctx, target.ID)
			if after == nil || after.ForeignID != target.ForeignID || after.Name != target.Name {
				t.Fatalf("a rejected relink changed the author: %+v", after)
			}
		})
	}

	t.Run("repo error is 500", func(t *testing.T) {
		env := covAuSetup(t)
		h := covAuHandler(env, nil)
		_ = env.database.Close()
		rec := httptest.NewRecorder()
		h.RelinkUpstream(rec, covAuRequest(http.MethodPost, "/", "", map[string]string{"id": "1"}, 0, ""))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("got %d %s", rec.Code, rec.Body.String())
		}
	})
}

func TestAuthorRelinkCandidatesCoverage(t *testing.T) {
	auth.SetEnforceTenancyForTests(t, true)
	call := func(h *AuthorHandler, id string, user int64) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.RelinkCandidates(rec, covAuRequest(http.MethodGet, "/", "", map[string]string{"id": id}, user, "user"))
		return rec
	}

	env := covAuSetup(t)
	if rec := call(covAuHandler(env, nil), "x", env.alice); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad id: %d", rec.Code)
	}
	if rec := call(covAuHandler(env, nil), "9999", env.alice); rec.Code != http.StatusNotFound {
		t.Fatalf("missing: %d", rec.Code)
	}
	if rec := call(covAuHandler(env, nil), covAuID(env.aliceA.ID), env.bob); rec.Code != http.StatusNotFound {
		t.Fatalf("cross-user: %d %s", rec.Code, rec.Body.String())
	}
	if rec := call(covAuHandler(env, nil), covAuID(env.aliceA.ID), env.alice); rec.Code != http.StatusFailedDependency {
		t.Fatalf("no aggregator: %d %s", rec.Code, rec.Body.String())
	}
	failing := metadata.NewAggregator(&covAuSearchProvider{searchErr: errors.New("search down")})
	if rec := call(covAuHandler(env, failing), covAuID(env.aliceA.ID), env.alice); rec.Code != http.StatusBadGateway || covAuErrorBody(t, rec) != "metadata provider unavailable" {
		t.Fatalf("search error: %d %s", rec.Code, rec.Body.String())
	}
	empty := metadata.NewAggregator(&covAuSearchProvider{})
	rec := call(covAuHandler(env, empty), covAuID(env.aliceA.ID), env.alice)
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Fatalf("no candidates: %d %q", rec.Code, rec.Body.String())
	}

	_ = env.database.Close()
	if rec := call(covAuHandler(env, empty), covAuID(env.aliceA.ID), env.alice); rec.Code != http.StatusInternalServerError {
		t.Fatalf("closed db: %d %s", rec.Code, rec.Body.String())
	}
}
