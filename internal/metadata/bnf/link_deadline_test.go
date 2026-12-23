package bnf

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/metadata"
)

// The aggregator's shared fetch has no deadline of its own, so a lookup still
// running when the caller gave up threw away the main page too (#4441). A
// slow lookup must instead leave its author unlinked.
func TestSearchBooks_SlowNameLookupKeepsThePage(t *testing.T) {
	prev := nameLookupReserve
	nameLookupReserve = 1500 * time.Millisecond
	t.Cleanup(func() { nameLookupReserve = prev })

	book := func(ark, surname string) string {
		return `<record><recordData><record id="ark:/12148/cb` + ark + `x" type="Bibliographic"><leader>     a    22        450 </leader>` +
			`<datafield tag="200" ind1="1" ind2=" "><subfield code="a">Livre de ` + surname + `</subfield></datafield>` +
			`<datafield tag="700" ind1=" " ind2=" "><subfield code="a">` + surname + `</subfield><subfield code="b">Jean</subfield></datafield>` +
			`</record></recordData></record>`
	}
	const person = `<record><recordData><record id="ark:/12148/cb10000001x" type="Authority"><leader>     cx  a22        45  </leader>` +
		`<datafield tag="200" ind1=" " ind2="0"><subfield code="a">Martin</subfield><subfield code="b">Jean</subfield></datafield></record></recordData></record>`
	wrap := func(records string) []byte {
		return []byte(`<searchRetrieveResponse><numberOfRecords>2</numberOfRecords><records>` + records + `</records></searchRetrieveResponse>`)
	}
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("query")
		switch {
		case !strings.Contains(q, "aut.accesspoint"):
			_, _ = w.Write(wrap(book("20000001", "Martin") + book("20000002", "Durand")))
		case strings.Contains(q, "Martin"):
			_, _ = w.Write(wrap(person))
		default: // Durand's lookup never answers.
			select {
			case <-r.Context().Done():
			case <-release:
			}
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	books, err := metadata.NewAggregator(testClient(srv.URL)).SearchPrimaryBooks(ctx, "livre")
	if err != nil || len(books) != 2 {
		t.Fatalf("books = %d err = %v, want the whole page", len(books), err)
	}
	got := map[string]string{}
	for _, b := range books {
		if b.Author != nil {
			got[b.Title] = b.Author.ForeignID
		}
	}
	if got["Livre de Martin"] != "bnf:author:10000001" || got["Livre de Durand"] != "" {
		t.Errorf("authors = %v, want only Martin linked", got)
	}
}
