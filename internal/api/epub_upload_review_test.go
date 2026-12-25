package api

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/vavallee/bindery/internal/models"
)

// readCounter reports whether anything read the request body.
type readCounter struct {
	r io.Reader
	n int
}

func (c *readCounter) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += n
	return n, err
}

// deadlineRecorder is a ResponseWriter that supports http.ResponseController
// deadlines, as the real server's writer does.
type deadlineRecorder struct {
	*httptest.ResponseRecorder
	read, write time.Time
}

func (d *deadlineRecorder) SetReadDeadline(t time.Time) error  { d.read = t; return nil }
func (d *deadlineRecorder) SetWriteDeadline(t time.Time) error { d.write = t; return nil }

func uploadRouter(f *handoffFixture) http.Handler {
	router := chi.NewRouter()
	router.With(WithMaxBody(EPUBUploadBodyLimit)).Post("/book/{id}/epub", f.h.UploadEPUB)
	return router
}

func filesUnder(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			out = append(out, p)
		}
		return nil
	})
	sort.Strings(out)
	return out
}

func TestUploadEPUBRefusesAudiobookOnlyBooks(t *testing.T) {
	f := newHandoffFixture(t, "copy")
	f.book.MediaType = models.MediaTypeAudiobook
	if err := f.books.Update(context.Background(), f.book); err != nil {
		t.Fatal(err)
	}
	if rec := testEPUBUpload(t, f, "book.epub", testEPUBContent(t)); rec.Code != http.StatusBadRequest {
		t.Fatalf("upload = %d, body = %s", rec.Code, rec.Body)
	}
	if rows, _ := f.downloads.List(context.Background()); len(rows) != 0 {
		t.Fatalf("refused upload left downloads: %+v", rows)
	}
}

func TestUploadEPUBReportsExistingEbookBeforeReadingTheBody(t *testing.T) {
	f := newHandoffFixture(t, "copy")
	content := testEPUBContent(t)
	if rec := testEPUBUpload(t, f, "book.epub", content); rec.Code != http.StatusOK {
		t.Fatalf("first upload = %d, body = %s", rec.Code, rec.Body)
	}
	body, contentType := multipartBody(t, "file", "book.epub", content)
	counter := &readCounter{r: body}
	rec := postEPUB(f, fmt.Sprint(f.book.ID), contentType, counter)
	if rec.Code != http.StatusConflict {
		t.Fatalf("second upload = %d, body = %s", rec.Code, rec.Body)
	}
	if counter.n != 0 {
		t.Fatalf("handler read %d body bytes before reporting the conflict", counter.n)
	}
}

func TestUploadEPUBExtendsTheServerDeadlines(t *testing.T) {
	f := newHandoffFixture(t, "copy")
	body, contentType := multipartBody(t, "file", "book.epub", testEPUBContent(t))
	req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/book/%d/epub", f.book.ID), body)
	req.Header.Set("Content-Type", contentType)
	rec := &deadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
	before := time.Now()
	uploadRouter(f).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("upload = %d, body = %s", rec.Code, rec.Body)
	}
	for name, got := range map[string]time.Time{"read": rec.read, "write": rec.write} {
		if got.Sub(before) < 5*time.Minute {
			t.Fatalf("%s deadline = %v after the request started, want at least 5 minutes", name, got.Sub(before))
		}
	}
}

func TestUploadEPUBInExternalModeHandsOffToTheDropFolder(t *testing.T) {
	f := newHandoffFixture(t, "external")
	rec := testEPUBUpload(t, f, "book.epub", testEPUBContent(t))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("upload = %d, body = %s", rec.Code, rec.Body)
	}
	if got := filesUnder(t, f.dock); len(got) != 1 {
		t.Fatalf("drop folder holds %v, want the uploaded EPUB", got)
	}
	if got := filesUnder(t, filepath.Join(filepath.Dir(f.intake), "library")); len(got) != 0 {
		t.Fatalf("library should wait for the external tool: %v", got)
	}
	rows, err := f.downloads.List(context.Background())
	if err != nil || len(rows) != 1 || rows[0].Status != models.StateImportExternal {
		t.Fatalf("hand off must keep its download row for reconciliation: %+v, %v", rows, err)
	}
}

func TestUploadEPUBInExternalModeWithoutDropFolderCopiesIntoTheLibrary(t *testing.T) {
	f := newHandoffFixture(t, "external")
	if err := f.settings.Set(context.Background(), "import.drop_folder", ""); err != nil {
		t.Fatal(err)
	}
	if rec := testEPUBUpload(t, f, "book.epub", testEPUBContent(t)); rec.Code != http.StatusOK {
		t.Fatalf("upload = %d, body = %s", rec.Code, rec.Body)
	}
	if got := filesUnder(t, filepath.Join(filepath.Dir(f.intake), "library")); len(got) != 1 {
		t.Fatalf("library holds %v, want the uploaded EPUB", got)
	}
}

func TestUploadEPUBStagesInTheDataDirAndCleansUp(t *testing.T) {
	dataDir := t.TempDir()
	t.Setenv("BINDERY_DB_PATH", filepath.Join(dataDir, "bindery.db"))
	f := newHandoffFixture(t, "copy")
	stub := &stubManualImportScanner{}
	f.h.scanner = stub
	if rec := testEPUBUpload(t, f, "book.epub", testEPUBContent(t)); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("upload = %d, body = %s", rec.Code, rec.Body)
	}
	stub.importMu.Lock()
	staged := stub.lastPath
	stub.importMu.Unlock()
	if filepath.Dir(staged) != filepath.Join(dataDir, "tmp") {
		t.Fatalf("staged at %q, want a file under %s", staged, filepath.Join(dataDir, "tmp"))
	}
	// Every exit path: failed import above, invalid file and oversize below.
	testEPUBUpload(t, f, "book.epub", "not an EPUB")
	testEPUBUpload(t, f, "book.epub", strings.Repeat("a", int(epubFileLimit)+1))
	if left := filesUnder(t, filepath.Join(dataDir, "tmp")); len(left) != 0 {
		t.Fatalf("staging files left behind: %v", left)
	}
}

func TestUploadEPUBConcurrentUploadsImportOnce(t *testing.T) {
	f := newHandoffFixture(t, "copy")
	content := testEPUBContent(t)
	var wg sync.WaitGroup
	codes := make([]int, 4)
	for i := range codes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			body, contentType := multipartBody(t, "file", "book.epub", content)
			codes[i] = postEPUB(f, fmt.Sprint(f.book.ID), contentType, body).Code
		}()
	}
	wg.Wait()
	ok, conflict := 0, 0
	for _, c := range codes {
		switch c {
		case http.StatusOK:
			ok++
		case http.StatusConflict:
			conflict++
		}
	}
	if ok != 1 || conflict != len(codes)-1 {
		t.Fatalf("codes = %v, want one 200 and the rest 409", codes)
	}
	if got := filesUnder(t, filepath.Join(filepath.Dir(f.intake), "library")); len(got) != 1 {
		t.Fatalf("library holds %v, want one file", got)
	}
}

func TestUploadEPUBIgnoresTheClientFileName(t *testing.T) {
	f := newHandoffFixture(t, "copy")
	if rec := testEPUBUpload(t, f, "../../../evil.epub", testEPUBContent(t)); rec.Code != http.StatusOK {
		t.Fatalf("upload = %d, body = %s", rec.Code, rec.Body)
	}
	base := filepath.Dir(f.intake)
	for _, p := range filesUnder(t, filepath.Dir(base)) {
		if strings.Contains(filepath.Base(p), "evil") {
			t.Fatalf("client file name reached the disk: %s", p)
		}
	}
}

func TestUploadEPUBRejectsMultipleFilesAndTruncatedBodies(t *testing.T) {
	f := newHandoffFixture(t, "copy")
	content := testEPUBContent(t)
	twoBody, twoType := multipartBodyWithFields(t, "book.epub", content, nil)
	// A second file part after the first.
	raw := strings.Replace(twoBody.String(), "--\r\n", "\r\n", 1)
	boundary := strings.TrimPrefix(twoType[strings.Index(twoType, "boundary="):], "boundary=")
	raw += "--" + boundary + "\r\nContent-Disposition: form-data; name=\"file\"; filename=\"two.epub\"\r\n\r\n" + content + "\r\n--" + boundary + "--\r\n"
	if rec := postEPUB(f, fmt.Sprint(f.book.ID), twoType, strings.NewReader(raw)); rec.Code != http.StatusBadRequest {
		t.Fatalf("two files = %d, body = %s", rec.Code, rec.Body)
	}
	body, contentType := multipartBody(t, "file", "book.epub", content)
	truncated := body.String()[:body.Len()/2]
	if rec := postEPUB(f, fmt.Sprint(f.book.ID), contentType, strings.NewReader(truncated)); rec.Code != http.StatusBadRequest {
		t.Fatalf("truncated = %d, body = %s", rec.Code, rec.Body)
	}
	if rows, _ := f.downloads.List(context.Background()); len(rows) != 0 {
		t.Fatalf("rejected uploads left downloads: %+v", rows)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(f.intake), "library")); err != nil {
		t.Fatal(err)
	}
}

func TestUploadEPUBAcceptsBooksWantedInBothFormats(t *testing.T) {
	f := newHandoffFixture(t, "copy")
	f.book.MediaType = models.MediaTypeBoth
	if err := f.books.Update(context.Background(), f.book); err != nil {
		t.Fatal(err)
	}
	if rec := testEPUBUpload(t, f, "book.epub", testEPUBContent(t)); rec.Code != http.StatusOK {
		t.Fatalf("upload = %d, body = %s", rec.Code, rec.Body)
	}
}

func TestUploadEPUBHandOffStampsTheEbookSlotSoTheScanCanRetireIt(t *testing.T) {
	f := newHandoffFixture(t, "external")
	if rec := testEPUBUpload(t, f, "book.epub", testEPUBContent(t)); rec.Code != http.StatusAccepted {
		t.Fatalf("upload = %d, body = %s", rec.Code, rec.Body)
	}
	rows, err := f.downloads.List(context.Background())
	if err != nil || len(rows) != 1 || rows[0].MediaType != models.MediaTypeEbook {
		t.Fatalf("hand off row = %+v, %v; want mediaType ebook", rows, err)
	}
}

func TestUploadEPUBIsNotHeldByPairGatingAndKeepsTheFile(t *testing.T) {
	f := newHandoffFixture(t, "external")
	ctx := context.Background()
	f.book.MediaType = models.MediaTypeBoth
	if err := f.books.Update(ctx, f.book); err != nil {
		t.Fatal(err)
	}
	if err := f.settings.Set(ctx, "import.drop_pair_gating", "true"); err != nil {
		t.Fatal(err)
	}
	rec := testEPUBUpload(t, f, "book.epub", testEPUBContent(t))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("upload = %d, body = %s", rec.Code, rec.Body)
	}
	if got := filesUnder(t, f.dock); len(got) != 1 {
		t.Fatalf("drop folder holds %v, want the uploaded EPUB", got)
	}
}

func TestUploadEPUBRequiresAnEPUBNameAndTheFileField(t *testing.T) {
	f := newHandoffFixture(t, "copy")
	content := testEPUBContent(t)
	if rec := testEPUBUpload(t, f, "book.txt", content); rec.Code != http.StatusBadRequest {
		t.Fatalf("valid EPUB named .txt = %d, body = %s", rec.Code, rec.Body)
	}
	body, contentType := multipartBody(t, "attachment", "book.epub", content)
	if rec := postEPUB(f, fmt.Sprint(f.book.ID), contentType, body); rec.Code != http.StatusBadRequest {
		t.Fatalf("wrong field name = %d, body = %s", rec.Code, rec.Body)
	}
	if rows, _ := f.downloads.List(context.Background()); len(rows) != 0 {
		t.Fatalf("rejected uploads left downloads: %+v", rows)
	}
}
