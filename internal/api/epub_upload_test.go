package api

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/vavallee/bindery/internal/models"
)

func TestUploadEPUBImportsTheSelectedBookInExternalModeWithoutADropFolder(t *testing.T) {
	f := newHandoffFixture(t, "external")
	if err := f.settings.Set(context.Background(), "import.drop_folder", ""); err != nil {
		t.Fatal(err)
	}
	body := testEPUBContent(t)
	if rec := testEPUBUpload(t, f, "book.epub", body); rec.Code != http.StatusOK {
		t.Fatalf("upload = %d, body = %s", rec.Code, rec.Body)
	}
	ctx := context.Background()
	book, err := f.books.GetByID(ctx, f.book.ID)
	if err != nil || book == nil || book.Status != models.BookStatusImported {
		t.Fatalf("book = %+v, err = %v", book, err)
	}
	contents, err := os.ReadFile(book.EbookFilePath)
	if err != nil || !bytes.Equal(contents, []byte(body)) {
		t.Fatalf("library copy differs: %v", err)
	}
	if entries, err := os.ReadDir(f.dock); err != nil || len(entries) != 0 {
		t.Fatalf("external drop folder should stay empty: %v, %v", entries, err)
	}
	if rec := testEPUBUpload(t, f, "book.epub", body); rec.Code != http.StatusConflict {
		t.Fatalf("second upload = %d, body = %s", rec.Code, rec.Body)
	}
	if rows, err := f.downloads.List(ctx); err != nil || len(rows) != 1 || rows[0].Status != models.StateImported {
		t.Fatalf("expected only the successful upload in the queue: %+v, %v", rows, err)
	}
	events, err := f.history.ListByType(ctx, models.HistoryEventBookImported)
	if err != nil || len(events) != 1 {
		t.Fatalf("expected one import history event: %+v, %v", events, err)
	}
	var provenance map[string]any
	if err := json.Unmarshal([]byte(events[0].Data), &provenance); err != nil || provenance["importMethod"] != "browser-upload" {
		t.Fatalf("upload provenance: %v, %v", provenance, err)
	}
}

func testEPUBContent(t *testing.T) string {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, entry := range []struct{ name, content string }{
		{"mimetype", "application/epub+zip"},
		{"META-INF/container.xml", `<container><rootfiles><rootfile full-path="book.opf"/></rootfiles></container>`},
		{"book.opf", `<package xmlns:dc="http://purl.org/dc/elements/1.1/"><metadata><dc:title>Moby Dick</dc:title><dc:creator>Herman Melville</dc:creator></metadata></package>`},
	} {
		w, err := z.CreateHeader(&zip.FileHeader{Name: entry.name, Method: zip.Store})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fmt.Fprint(w, entry.content); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

func TestUploadEPUBRejectsInvalidFileBeforeCreatingImport(t *testing.T) {
	f := newHandoffFixture(t, "copy")
	for _, name := range []string{"book.pdf", "book.epub"} {
		if rec := testEPUBUpload(t, f, name, "not an EPUB"); rec.Code != http.StatusBadRequest {
			t.Fatalf("upload %s = %d, body = %s", name, rec.Code, rec.Body)
		}
	}
	if rows, err := f.downloads.List(context.Background()); err != nil || len(rows) != 0 {
		t.Fatalf("invalid uploads should not create download rows: %+v, %v", rows, err)
	}
}

func TestUploadEPUBRejectsMalformedRequests(t *testing.T) {
	f := newHandoffFixture(t, "copy")
	bookID := fmt.Sprint(f.book.ID)
	extraFieldBody, extraFieldType := multipartBodyWithFields(t, "book.epub", "file", map[string]string{"title": "extra"})
	for _, tc := range []struct {
		name, id, contentType string
		body                  io.Reader
		want                  int
	}{
		{"invalid book ID", "invalid", "", nil, http.StatusBadRequest},
		{"missing book", fmt.Sprint(f.book.ID + 1000), "", nil, http.StatusNotFound},
		{"not multipart", bookID, "application/json", strings.NewReader("{}"), http.StatusBadRequest},
		{"missing file", bookID, "multipart/form-data; boundary=upload", strings.NewReader("--upload--\r\n"), http.StatusBadRequest},
		{"extra field", bookID, extraFieldType, extraFieldBody, http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := postEPUB(f, tc.id, tc.contentType, tc.body)
			if rec.Code != tc.want {
				t.Fatalf("upload = %d, want %d, body = %s", rec.Code, tc.want, rec.Body)
			}
		})
	}
	if rows, err := f.downloads.List(context.Background()); err != nil || len(rows) != 0 {
		t.Fatalf("malformed requests should not create downloads: %+v, %v", rows, err)
	}
}

func TestUploadEPUBDoesNotKeepAFailedImportInTheQueue(t *testing.T) {
	f := newHandoffFixture(t, "copy")
	f.h.scanner = &stubManualImportScanner{}
	if rec := testEPUBUpload(t, f, "book.epub", testEPUBContent(t)); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("upload = %d, body = %s", rec.Code, rec.Body)
	}
	if rows, err := f.downloads.List(context.Background()); err != nil || len(rows) != 0 {
		t.Fatalf("failed upload should not leave a download: %+v, %v", rows, err)
	}
}

func TestUploadEPUBRejectsFilesOverTheUploadLimit(t *testing.T) {
	f := newHandoffFixture(t, "copy")
	body := strings.Repeat("a", int(epubFileLimit)+1)
	if rec := testEPUBUpload(t, f, "book.epub", body); rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("upload = %d, body = %s", rec.Code, rec.Body)
	}
	if rows, err := f.downloads.List(context.Background()); err != nil || len(rows) != 0 {
		t.Fatalf("oversized upload should not leave a download: %+v, %v", rows, err)
	}
}

func testEPUBUpload(t *testing.T, f *handoffFixture, name, content string) *httptest.ResponseRecorder {
	t.Helper()
	body, contentType := multipartBody(t, "file", name, content)
	return postEPUB(f, fmt.Sprint(f.book.ID), contentType, body)
}

func postEPUB(f *handoffFixture, id, contentType string, body io.Reader) *httptest.ResponseRecorder {
	router := chi.NewRouter()
	router.With(WithMaxBody(EPUBUploadBodyLimit)).Post("/book/{id}/epub", f.h.UploadEPUB)
	req := httptest.NewRequest(http.MethodPost, "/book/"+id+"/epub", body)
	req.Header.Set("Content-Type", contentType)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}
