package importer

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/models"
)

// TestImport_SingleFileTorrentSkipsSiblingFiles is the end-to-end regression
// test for issue #903.
//
// Scenario: Transmission reports a completed torrent whose single file (an
// .m4b audiobook) sits directly inside the shared download root. The same
// shared root holds unrelated sibling files (other books seeded by the
// user). Before the fix, Bindery walked downloadDir and imported every
// recognised book file there, dragging the unrelated siblings into the
// library. With the file-list API the importer asks Transmission which
// files belong to THIS torrent and only stages those.
func TestImport_SingleFileTorrentSkipsSiblingFiles(t *testing.T) {
	// One shared download root with three book files: the torrent's own
	// file plus two unrelated siblings that must NOT be imported.
	sharedDownloadDir := t.TempDir()
	ownFile := filepath.Join(sharedDownloadDir, "the-book.m4b")
	siblingA := filepath.Join(sharedDownloadDir, "other-book-a.m4b")
	siblingB := filepath.Join(sharedDownloadDir, "unrelated-ebook.epub")
	for _, p := range []string{ownFile, siblingA, siblingB} {
		if err := os.WriteFile(p, []byte("data"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	libraryDir := t.TempDir()
	audiobookDir := t.TempDir()

	// Transmission stub. torrent-get for fields=[id, files] returns ONLY
	// "the-book.m4b" so the importer must not pick up the siblings.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Method    string         `json:"method"`
			Arguments map[string]any `json:"arguments"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Method != "torrent-get" {
			_, _ = w.Write([]byte(`{"result":"success","arguments":{}}`))
			return
		}
		fields, _ := body.Arguments["fields"].([]any)
		hasFiles := false
		for _, f := range fields {
			if f == "files" {
				hasFiles = true
				break
			}
		}
		if hasFiles {
			_, _ = w.Write([]byte(`{
				"result":"success",
				"arguments":{
					"torrents":[{
						"id":42,
						"files":[{"name":"the-book.m4b","length":4,"bytesCompleted":4}]
					}]
				}
			}`))
			return
		}
		// listing call (the one driven by GetTorrents)
		torrents := []map[string]any{{
			"id":          42,
			"hashString":  "h",
			"name":        "the-book",
			"percentDone": 1.0,
			"status":      3,
			"downloadDir": sharedDownloadDir,
		}}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"result":    "success",
			"arguments": map[string]any{"torrents": torrents},
		})
	}))
	defer srv.Close()

	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })

	ctx := context.Background()
	dlRepo := db.NewDownloadRepo(database)
	clientRepo := db.NewDownloadClientRepo(database)
	bookRepo := db.NewBookRepo(database)
	authorRepo := db.NewAuthorRepo(database)
	histRepo := db.NewHistoryRepo(database)

	s := NewScanner(dlRepo, clientRepo, bookRepo, authorRepo, histRepo, libraryDir, audiobookDir, "", "", "")

	author := &models.Author{Name: "Test Author", ForeignID: "a-903", SortName: "Author, Test"}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	book := &models.Book{AuthorID: author.ID, Title: "The Book", ForeignID: "b-903", Status: "wanted", MediaType: models.MediaTypeAudiobook}
	if err := bookRepo.Create(ctx, book); err != nil {
		t.Fatal(err)
	}

	host, port := scannerTestHostPort(t, srv.URL)
	client := &models.DownloadClient{
		Name: "transmission-903", Type: "transmission",
		Host: host, Port: port, Enabled: true,
	}
	if err := clientRepo.Create(ctx, client); err != nil {
		t.Fatal(err)
	}

	torrentID := "h" // matches the fixture torrent's hashString
	dl := &models.Download{
		GUID:             "guid-903",
		Title:            "The Book",
		Status:           models.StateDownloading,
		Protocol:         "torrent",
		TorrentID:        &torrentID,
		BookID:           &book.ID,
		DownloadClientID: &client.ID,
	}
	if err := dlRepo.Create(ctx, dl); err != nil {
		t.Fatal(err)
	}

	s.checkTransmissionDownloads(ctx, client)

	got, err := dlRepo.GetByGUID(ctx, dl.GUID)
	if err != nil {
		t.Fatalf("get download: %v", err)
	}
	if got.Status != models.StateImported {
		t.Fatalf("issue #903: expected StateImported, got %q; the file-list path may not have been taken", got.Status)
	}

	// The book's audiobook file must point inside the library, not somewhere
	// derived from the shared download root.
	files, err := bookRepo.ListFiles(ctx, book.ID)
	if err != nil {
		t.Fatalf("list book files: %v", err)
	}
	if len(files) == 0 {
		t.Fatal("expected a book file entry after a successful import")
	}
	// Walk the audiobook output dir and assert ONLY the torrent's own file
	// landed there. The two sibling files must not appear in the library.
	var landed []string
	if err := filepath.Walk(audiobookDir, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		landed = append(landed, filepath.Base(path))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, name := range landed {
		if name != "the-book.m4b" {
			t.Errorf("issue #903 regression: sibling file %q landed in the audiobook library; expected only the-book.m4b", name)
		}
	}
	if len(landed) == 0 {
		t.Error("expected the-book.m4b to land in the audiobook library; nothing did")
	}

	// The siblings must remain untouched in the shared download dir,
	// confirming the importer never reached for them.
	for _, sibling := range []string{siblingA, siblingB} {
		if _, statErr := os.Stat(sibling); statErr != nil {
			t.Errorf("issue #903 regression: sibling %q was disturbed by the import: %v", sibling, statErr)
		}
	}
}

// TestImport_FallsBackToDirWalkWhenFilesUnavailable verifies the fallback
// behaviour: when the per-client Files() RPC returns an error the importer
// must emit a WARN log and fall back to walking the download path, rather
// than failing the import. This preserves behaviour for older client
// protocol versions and transient RPC failures.
//
// The test exercises tryImportInternal directly with explicitFiles=nil
// (the way the call site behaves after a failed Files() lookup) and asserts
// that the directory walk picks up the book file. A separate test
// (TestImport_SingleFileTorrentSkipsSiblingFiles) covers the
// happy-path file-list shape end-to-end through checkTransmissionDownloads.
func TestImport_FallsBackToDirWalkWhenFilesUnavailable(t *testing.T) {
	downloadDir := t.TempDir()
	libraryDir := t.TempDir()

	bookFile := filepath.Join(downloadDir, "fallback-book.epub")
	if err := os.WriteFile(bookFile, bookSized("epub"), 0o644); err != nil {
		t.Fatal(err)
	}

	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })

	ctx := context.Background()
	dlRepo := db.NewDownloadRepo(database)
	clientRepo := db.NewDownloadClientRepo(database)
	bookRepo := db.NewBookRepo(database)
	authorRepo := db.NewAuthorRepo(database)
	histRepo := db.NewHistoryRepo(database)

	s := NewScanner(dlRepo, clientRepo, bookRepo, authorRepo, histRepo, libraryDir, "", "", "", "")

	author := &models.Author{Name: "Fallback Author", ForeignID: "a-fb", SortName: "Author, Fallback"}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	book := &models.Book{AuthorID: author.ID, Title: "Fallback Book", ForeignID: "b-fb", Status: "wanted", MediaType: models.MediaTypeEbook}
	if err := bookRepo.Create(ctx, book); err != nil {
		t.Fatal(err)
	}

	dl := &models.Download{
		GUID:   "guid-fallback",
		Title:  "Fallback Book",
		Status: models.StateCompleted,
		BookID: &book.ID,
	}
	if err := dlRepo.Create(ctx, dl); err != nil {
		t.Fatal(err)
	}

	// explicitFiles=nil: the caller couldn't get a file list (e.g. RPC
	// error), so tryImportInternal must walk downloadDir itself. With a
	// valid book file present the import should succeed.
	s.tryImportInternal(ctx, dl, downloadDir, "transmission", "42", "", nil, nil)

	got, err := dlRepo.GetByGUID(ctx, dl.GUID)
	if err != nil {
		t.Fatalf("get download: %v", err)
	}
	if got.Status != models.StateImported {
		t.Fatalf("fallback path: expected StateImported, got %q", got.Status)
	}
	files, err := bookRepo.ListFiles(ctx, book.ID)
	if err != nil || len(files) == 0 {
		t.Fatalf("expected book file recorded after fallback walk; files=%v err=%v", files, err)
	}
}

// TestResolveTorrentFiles_BuildsAbsoluteBinderyPaths verifies the helper
// that maps the downloader's per-torrent file list onto absolute Bindery-
// side paths. The path-remap rule rewrites the client view to Bindery's
// mount point; IsBookFile drops non-book entries; malformed names with
// ".." or absolute paths are skipped.
func TestResolveTorrentFiles_BuildsAbsoluteBinderyPaths(t *testing.T) {
	s, _, _, _ := scannerFixture(t, t.TempDir())
	client := &models.DownloadClient{
		Name:      "trans",
		Type:      "transmission",
		PathRemap: "/data/downloads:/local/downloads",
	}
	files := []torrentFile{
		{Name: "MyBook/disc01.m4b", Size: 1024},
		{Name: "MyBook/cover.jpg", Size: 128}, // dropped by IsBookFile
		{Name: "MyBook/disc02.m4b", Size: 2048},
	}
	got := s.resolveTorrentFiles(client, "/data/downloads", files)
	want := []string{
		"/local/downloads/MyBook/disc01.m4b",
		"/local/downloads/MyBook/disc02.m4b",
	}
	if len(got) != len(want) {
		t.Fatalf("len mismatch: want %d, got %d (%v)", len(want), len(got), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("[%d] want %q, got %q", i, want[i], got[i])
		}
	}
}

// TestResolveTorrentFiles_RejectsMalformedNames covers the safety guard.
// A file-list response containing an absolute path or a ".." traversal
// must be silently skipped rather than producing a path that could
// resolve outside the torrent's save path.
func TestResolveTorrentFiles_RejectsMalformedNames(t *testing.T) {
	s, _, _, _ := scannerFixture(t, t.TempDir())
	client := &models.DownloadClient{Name: "trans", Type: "transmission"}
	files := []torrentFile{
		{Name: "/etc/passwd"},            // absolute — rejected
		{Name: "../escape.epub"},         // dotdot — rejected
		{Name: "MyBook/../outside.epub"}, // hidden dotdot — rejected
		{Name: "good.epub", Size: 1},     // accepted
	}
	got := s.resolveTorrentFiles(client, "/downloads", files)
	if len(got) != 1 {
		t.Fatalf("want 1 accepted file, got %d: %v", len(got), got)
	}
	if !strings.HasSuffix(got[0], "good.epub") {
		t.Errorf("expected only good.epub to pass, got %q", got[0])
	}
}

// TestResolveAudiobookSource_SingleFileReturnsFileItself — single-file
// torrent: source is the file itself so the not-a-directory branch of the
// audiobook flow places it inside destDir. Critically the shared download
// root is NOT used.
func TestResolveAudiobookSource_SingleFileReturnsFileItself(t *testing.T) {
	s, _, _, _ := scannerFixture(t, t.TempDir())
	got, perFile := s.resolveAudiobookSource("/data/downloads", []string{"/data/downloads/lone.m4b"}, false)
	if perFile {
		t.Fatal("single file: expected dir-based placement (perFile=false)")
	}
	if got != "/data/downloads/lone.m4b" {
		t.Errorf("single file: expected file itself, got %q", got)
	}
}

// TestResolveAudiobookSource_CommonSubdirAcceptedAsSource — multi-file
// torrent whose files share a strict subdir of the download root: the
// helper returns that subdir so MoveDirCtx handles the whole folder.
func TestResolveAudiobookSource_CommonSubdirAcceptedAsSource(t *testing.T) {
	s, _, _, _ := scannerFixture(t, t.TempDir())
	got, perFile := s.resolveAudiobookSource("/data/downloads", []string{
		"/data/downloads/MyBook/01.m4b",
		"/data/downloads/MyBook/02.m4b",
	}, false)
	if perFile {
		t.Fatal("common subdir: expected dir-based placement (perFile=false)")
	}
	if got != "/data/downloads/MyBook" {
		t.Errorf("expected common subdir, got %q", got)
	}
}

// TestResolveAudiobookSource_SharedRootFallsBackToPerFile — multi-file
// torrent whose files sit DIRECTLY at the shared download root (no
// containing subfolder). Moving downloadPath would catch unrelated
// siblings; the helper must signal per-file placement instead.
func TestResolveAudiobookSource_SharedRootFallsBackToPerFile(t *testing.T) {
	s, _, _, _ := scannerFixture(t, t.TempDir())
	_, perFile := s.resolveAudiobookSource("/data/downloads", []string{
		"/data/downloads/disc01.m4b",
		"/data/downloads/disc02.m4b",
	}, false)
	if !perFile {
		t.Fatal("issue #903: files at the shared root must fall back to per-file placement")
	}
}

// A finished torrent whose own files are only a RAR archive, reported by a
// Transmission-compatible client (Plundrio for Put.io) whose download folder
// is shared by every grab. The client's file list names no book or audio file,
// and the importer then walked the whole shared folder and imported another
// download's book, or the folder itself as an audiobook, as this book. The
// fixture is that client's real answer for such a torrent: the single-file
// transfer sits in a folder named after itself, under /mmovies/downloads,
// which the client's path remap maps into Bindery's mount.
func TestImport_TorrentListingNoBookFileImportsNothingFromSharedFolder(t *testing.T) {
	root := t.TempDir()
	shared := filepath.Join(root, "downloads")
	rar := "Wheat Belly.PlentyofeBooks.net.rar/Wheat Belly.PlentyofeBooks.net.rar"
	otherDownload := filepath.Join(shared, "Emma by Jane Austen.epub", "Emma - Jane Austen.epub")
	for path, body := range map[string][]byte{
		filepath.Join(shared, filepath.FromSlash(rar)): []byte("Rar!\x1a\x07\x01\x00"),
		otherDownload: bookSized("epub"),
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, body, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	libraryDir := filepath.Join(root, "ebooks")
	audiobookDir := filepath.Join(root, "audiobooks")
	for _, dir := range []string{libraryDir, audiobookDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	const hash = "1a87efdeeea85469c11be842f16fab8ba157ba61"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Method != "torrent-get" {
			_, _ = w.Write([]byte(`{"result":"success","arguments":{}}`))
			return
		}
		torrent := map[string]any{
			"id": 107856076, "hashString": hash, "name": "Wheat Belly.PlentyofeBooks.net.rar",
			"percentDone": 1.0, "status": 6, "downloadDir": "/mmovies/downloads",
			"leftUntilDone": 0, "sizeWhenDone": 3996102,
			"files":     []map[string]any{{"name": rar, "length": 3996102, "bytesCompleted": 3996102}},
			"fileStats": []map[string]any{{"bytesCompleted": 3996102, "wanted": true, "priority": 0}},
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"result": "success", "arguments": map[string]any{"torrents": []any{torrent}}})
	}))
	defer srv.Close()

	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	ctx := context.Background()
	dlRepo := db.NewDownloadRepo(database)
	clientRepo := db.NewDownloadClientRepo(database)
	bookRepo := db.NewBookRepo(database)
	authorRepo := db.NewAuthorRepo(database)
	settings := db.NewSettingsRepo(database)
	if err := settings.Set(ctx, "import.mode", "hardlink"); err != nil {
		t.Fatal(err)
	}
	s := NewScanner(dlRepo, clientRepo, bookRepo, authorRepo, db.NewHistoryRepo(database), libraryDir, audiobookDir, "", "", "").
		WithDownloadDir(shared).WithAudiobookDownloadDir(shared).WithSettings(settings)

	author := &models.Author{Name: "William Davis", ForeignID: "a-wheat-belly", SortName: "Davis, William"}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	book := &models.Book{AuthorID: author.ID, Title: "Wheat Belly", ForeignID: "b-wheat-belly", Status: "wanted", MediaType: models.MediaTypeEbook}
	if err := bookRepo.Create(ctx, book); err != nil {
		t.Fatal(err)
	}
	host, port := scannerTestHostPort(t, srv.URL)
	client := &models.DownloadClient{Name: "Plundrio (Put.io)", Type: "transmission", Host: host, Port: port,
		Enabled: true, Category: "/mmovies/downloads", PathRemap: "/mmovies:" + root}
	if err := clientRepo.Create(ctx, client); err != nil {
		t.Fatal(err)
	}
	torrentID := hash
	dl := &models.Download{GUID: "guid-wheat-belly", Title: "Wheat Belly By William Davis: Lose the Wheat [PDF, ePub, Kindle]",
		Status: models.StateDownloading, Protocol: "torrent", TorrentID: &torrentID, BookID: &book.ID, DownloadClientID: &client.ID}
	if err := dlRepo.Create(ctx, dl); err != nil {
		t.Fatal(err)
	}

	s.checkTransmissionDownloads(ctx, client)

	got, err := dlRepo.GetByGUID(ctx, dl.GUID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != models.StateImportBlocked || !strings.Contains(got.ErrorMessage, "no book files in this torrent") {
		t.Errorf("download: status %q, message %q; want importBlocked saying there are no book files in this torrent", got.Status, got.ErrorMessage)
	}
	files, err := bookRepo.ListFiles(ctx, book.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		t.Errorf("Wheat Belly was given a %s file it does not own: %s", f.Format, f.Path)
	}
	for _, dir := range []string{libraryDir, audiobookDir} {
		for name := range relFiles(t, dir) {
			t.Errorf("placed in the library: %s", filepath.Join(dir, name))
		}
	}
	if _, err := os.Stat(otherDownload); err != nil {
		t.Errorf("the other download's book was disturbed: %v", err)
	}
}
