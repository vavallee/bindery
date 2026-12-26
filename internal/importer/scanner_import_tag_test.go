package importer

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"sync/atomic"
	"testing"

	"github.com/vavallee/bindery/internal/models"
)

// TestScanLibrary_TagsOnlyOneConfirmedExternalImport checks when a library
// scan can mark a torrent for cleanup and whether the import stays saved.
func TestScanLibrary_TagsOnlyOneConfirmedExternalImport(t *testing.T) {
	const tag = "read & keep+1"
	for _, tc := range []struct {
		name, tag                           string
		other                               models.DownloadState
		removeOnImport, multipleBooks       bool
		failWrite, rejectTag, unsupported   bool
		unavailableFiles, unlinked, emptied bool
		wantTags                            int32
	}{
		{name: "confirmed import", tag: tag, wantTags: 1},
		{name: "rejected tag is not retried", tag: tag, rejectTag: true, wantTags: 1},
		{name: "failed status write", tag: tag, failWrite: true},
		{name: "disabled by default"},
		{name: "invalid stored tag list", tag: "one,two"},
		{name: "unsupported client", tag: tag, unsupported: true},
		{name: "removal enabled", tag: tag, removeOnImport: true},
		{name: "torrent file list unavailable", tag: tag, unavailableFiles: true},
		{name: "library file emptied after scan", tag: tag, emptied: true},
		{name: "unlinked download shares torrent", tag: tag, other: models.StateImportExternal, unlinked: true},
		{name: "two selected books", tag: tag, multipleBooks: true},
		{name: "two releases awaiting the same book", tag: tag, other: models.StateImportExternal},
		{name: "another download needs the torrent", tag: tag, other: models.StateImportFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The drop alone cannot authorize cleanup.
			f, _ := handOffFixture(t, models.MediaTypeEbook, models.MediaTypeEbook)
			if tc.tag != "" {
				f.setMode(t, "import.tag", tc.tag)
			}
			qb := &fakeQbit{t: t, files: []map[string]any{{"name": "book.epub", "size": MinPlausibleEbookBytes}}}
			if tc.unavailableFiles {
				qb.files = nil
			}
			if tc.multipleBooks {
				qb.files = append(qb.files, map[string]any{"name": "other.epub", "size": MinPlausibleEbookBytes})
			}
			client := &models.DownloadClient{Name: "Books", Type: "qbittorrent", Enabled: true, RemoveOnImport: tc.removeOnImport}
			if tc.unsupported {
				client.Type = "transmission"
			}
			requests := f.watchImportTags(qb, client, tag, tc.rejectTag)
			f.handOff(t)
			f.scanner.ScanLibrary(t.Context())
			if got := requests.Load(); got != 0 {
				t.Fatalf("received %d tag requests before the file arrived", got)
			}

			// A different release competes for the same book. A failed job shares the torrent.
			if tc.other != "" {
				other := *f.dl
				other.ID, other.GUID, other.Status = 0, "second-release", tc.other
				if tc.unlinked {
					other.BookID = nil
				} else if tc.other == models.StateImportExternal {
					other.TorrentID = nil
				}
				if err := f.downloads.Create(t.Context(), &other); err != nil {
					t.Fatalf("save competing download: %v", err)
				}
			}

			// Refuse only the final queue update after a successful handoff.
			wantStatus := models.StateImported
			if tc.failWrite {
				wantStatus = models.StateImportExternal
				if _, err := f.sqlDB.Exec(`CREATE TRIGGER refuse_import BEFORE UPDATE OF status ON downloads
					BEGIN SELECT RAISE(ABORT, 'status write refused'); END`); err != nil {
					t.Fatalf("install status rejection trigger: %v", err)
				}
			}

			// A library file can change between the scan and the final tag request.
			path := f.place(t, "Middlemarch.epub")
			if tc.emptied {
				arrived := arrivedFiles{}
				arrived.note(f.book.ID, models.MediaTypeEbook, path, path)
				if err := os.Truncate(path, 0); err != nil {
					t.Fatalf("empty the scanned library file: %v", err)
				}
				f.scanner.retireHandOffs(t.Context(), arrived)
			} else {
				f.scanner.ScanLibrary(t.Context())
			}

			// A rescan must never repeat the tag, even after rejection.
			if got := f.status(t, f.dl.ID); got != wantStatus {
				t.Errorf("saved status = %q, want %q", got, wantStatus)
			}
			if got := requests.Load(); got != tc.wantTags {
				t.Fatalf("tag requests after arrival = %d, want %d", got, tc.wantTags)
			}
			f.scanner.ScanLibrary(t.Context())
			if got := requests.Load(); got != tc.wantTags {
				t.Errorf("tag requests after rescan = %d, want %d", got, tc.wantTags)
			}
		})
	}
}

// watchImportTags connects the saved download client to a fake qBittorrent
// server and counts requests for the expected tag. The server can reject tags with HTTP 400.
func (f *contentFixture) watchImportTags(qb *fakeQbit, client *models.DownloadClient, tag string, rejectTag bool) *atomic.Int32 {
	t := qb.t
	t.Helper()

	// Only login, listing this torrent and tagging it after the save are allowed.
	var requests atomic.Int32
	id := f.dl.ID
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/auth/login", "/api/v2/torrents/files":
			wrongTorrent := r.URL.Path == "/api/v2/torrents/files" && r.URL.Query().Get("hash") != removeOnImportHash
			if wrongTorrent {
				t.Errorf("expected files for torrent %s, got %s", removeOnImportHash, r.URL)
			}
			qb.ServeHTTP(w, r)
		case "/api/v2/torrents/addTags":
			tagPost := r.Method == http.MethodPost && r.URL.RawQuery == ""
			if !tagPost {
				t.Errorf("expected addTags POST without query, got %s %s", r.Method, r.URL)
			}
			requests.Add(1)
			row, err := f.downloads.GetByID(r.Context(), id)
			committed := err == nil && row != nil && row.Status == models.StateImported
			if !committed {
				t.Errorf("tag arrived before download %d was imported: row=%+v, err=%v", id, row, err)
			}
			want := url.Values{"hashes": {removeOnImportHash}, "tags": {tag}}
			if err := r.ParseForm(); err != nil {
				t.Errorf("parse tag request: %v", err)
			} else if r.PostForm.Encode() != want.Encode() {
				t.Errorf("tag request = %v, want %v", r.PostForm, want)
			}
			if rejectTag {
				w.WriteHeader(http.StatusBadRequest)
			}
		default:
			t.Errorf("unexpected qBittorrent request %s %s", r.Method, r.RequestURI)
		}
	}))
	t.Cleanup(server.Close)

	// The scan reloads both the torrent and its client from SQLite.
	client.Host, client.Port = scannerTestHostPort(t, server.URL)
	if err := f.scanner.clients.Create(t.Context(), client); err != nil {
		t.Fatalf("save download client: %v", err)
	}
	if _, err := f.sqlDB.Exec("UPDATE downloads SET download_client_id=?, torrent_id=? WHERE id=?", client.ID, removeOnImportHash, id); err != nil {
		t.Fatalf("attach download to client: %v", err)
	}
	f.dl, _ = f.reload(t)
	return &requests
}

// TestIsSourceTheOnlySelectedBook_RequiresOneFilenameMatch checks which torrent files
// can accompany the handed-off book without risking another book's removal.
func TestIsSourceTheOnlySelectedBook_RequiresOneFilenameMatch(t *testing.T) {
	book := torrentFile{Name: "Release/book.epub", Size: MinPlausibleEbookBytes}
	for _, tc := range []struct {
		name  string
		files []torrentFile
		want  bool
	}{
		{"missing manifest", nil, false},
		{"wrong filename", []torrentFile{{Name: "other.epub", Size: book.Size}}, false},
		{"additional Calibre book", []torrentFile{book, {Name: "other.prc", Size: book.Size}}, false},
		{"unknown size", []torrentFile{book, {Name: "other.epub"}}, false},
		{"skipped book", []torrentFile{book, {Name: "other.pdf", Size: book.Size, Skipped: true}}, true},
		{"small notes", []torrentFile{book, {Name: "notes.txt", Size: int64(len("notes"))}}, true},
	} {
		if got := isSourceTheOnlySelectedBook("downloads/book.epub", tc.files); got != tc.want {
			t.Errorf("%s: is book.epub the only selected book? Got %t, want %t", tc.name, got, tc.want)
		}
	}
}
