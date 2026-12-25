package importer

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/covers"
	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/models"
)

// TestImportNotifyMetadata_AudiobookEditionNarratorsAndSkippedFiles verifies
// that an audiobook bookImported webhook carries book and author metadata,
// prefers edition-level narrators over book.Narrator via EffectiveNarrators,
// sanitizes HTML/chat markup in description, and preserves all pre-existing
// keys (title, format, path, skippedFiles).
func TestImportNotifyMetadata_AudiobookEditionNarratorsAndSkippedFiles(t *testing.T) {
	t.Parallel()

	sharedDir := t.TempDir()
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })

	ctx := context.Background()
	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	editionRepo := db.NewEditionRepo(database)
	dlRepo := db.NewDownloadRepo(database)
	clientRepo := db.NewDownloadClientRepo(database)
	histRepo := db.NewHistoryRepo(database)
	settingsRepo := db.NewSettingsRepo(database)

	if err := settingsRepo.Set(ctx, "import.mode", "copy"); err != nil {
		t.Fatal(err)
	}

	author := &models.Author{
		ForeignID:        "OL-META-A1",
		Name:             "Frank Herbert",
		SortName:         "Herbert, Frank",
		Monitored:        true,
		MetadataProvider: "openlibrary",
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}

	rel := time.Date(1965, 8, 1, 0, 0, 0, 0, time.UTC)
	book := &models.Book{
		ForeignID:        "OL-META-B1",
		AuthorID:         author.ID,
		Title:            "Dune",
		SortTitle:        "Dune",
		Description:      "<p>Set on <b>Arrakis</b> &amp; featuring <a href=\"https://evil.example\">@everyone</a> [spoiler].</p>",
		ImageURL:         "https://covers.openlibrary.org/b/id/8675309-L.jpg",
		ReleaseDate:      &rel,
		Status:           models.BookStatusWanted,
		Monitored:        true,
		AnyEditionOK:     true,
		MediaType:        models.MediaTypeBoth,
		Narrator:         "Fallback Narrator",
		MetadataProvider: "openlibrary",
	}
	if err := bookRepo.Create(ctx, book); err != nil {
		t.Fatal(err)
	}

	edition := &models.Edition{
		ForeignID: "OL-META-E1",
		BookID:    book.ID,
		Title:     "Dune (Audio Edition)",
		Format:    "Audiobook",
		Narrators: []string{"Scott Brick", "Orlagh Cassidy"},
		Monitored: true,
	}
	if err := editionRepo.Upsert(ctx, edition); err != nil {
		t.Fatal(err)
	}

	s := NewScanner(dlRepo, clientRepo, bookRepo, authorRepo, histRepo, sharedDir, sharedDir, "", "", "").
		WithSettings(settingsRepo).
		WithEditions(editionRepo)

	// Import an ebook first so the book owns a shared folder, then drop a
	// cover.jpg there so the subsequent audiobook merge reports skippedFiles.
	ebookDLDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(ebookDLDir, "book.epub"), bookSized("epub-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	ebookDL := &models.Download{
		GUID:   "guid-meta-ebook-pre",
		Title:  "Dune [EPUB]",
		BookID: &book.ID,
		Status: models.StateCompleted,
	}
	if err := dlRepo.Create(ctx, ebookDL); err != nil {
		t.Fatal(err)
	}
	s.tryImportInternal(ctx, ebookDL, ebookDLDir, "", "", "", nil, nil)

	files, err := bookRepo.ListFiles(ctx, book.ID)
	if err != nil {
		t.Fatal(err)
	}
	var ebookDir string
	for _, f := range files {
		if f.Format == models.MediaTypeEbook {
			ebookDir = filepath.Dir(f.Path)
		}
	}
	if ebookDir == "" {
		t.Fatal("precondition: no ebook file recorded")
	}
	if err := os.WriteFile(filepath.Join(ebookDir, "cover.jpg"), []byte("existing-ebook-cover"), 0o644); err != nil {
		t.Fatal(err)
	}

	spy := &spyNotifier{}
	s.WithNotifier(spy)

	audioDLDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(audioDLDir, "book.m4b"), bookSized("audio-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(audioDLDir, "cover.jpg"), []byte("audiobook-cover"), 0o644); err != nil {
		t.Fatal(err)
	}
	audioDL := &models.Download{
		GUID:      "guid-meta-audio-1",
		Title:     "Dune [M4B]",
		BookID:    &book.ID,
		EditionID: &edition.ID,
		Status:    models.StateCompleted,
		Quality:   "m4b",
	}
	if err := dlRepo.Create(ctx, audioDL); err != nil {
		t.Fatal(err)
	}
	s.tryImportInternal(ctx, audioDL, audioDLDir, "", "", "", nil, nil)

	gotDL, err := dlRepo.GetByGUID(ctx, audioDL.GUID)
	if err != nil {
		t.Fatal(err)
	}
	if gotDL.Status != models.StateImported {
		t.Fatalf("audiobook import status = %q (%s), want %q", gotDL.Status, gotDL.ErrorMessage, models.StateImported)
	}

	call := spy.lookup(notifierEventBookImported)
	if call == nil {
		t.Fatalf("expected %s event; got %+v", notifierEventBookImported, spy.calls)
	}
	p := call.payload

	// Pre-existing keys stay unchanged.
	if p["title"] != "Dune" {
		t.Errorf("title = %#v, want %q", p["title"], "Dune")
	}
	if p["format"] != models.MediaTypeAudiobook {
		t.Errorf("format = %#v, want %q", p["format"], models.MediaTypeAudiobook)
	}
	if p["path"] != ebookDir {
		t.Errorf("path = %#v, want %q", p["path"], ebookDir)
	}
	if !reflect.DeepEqual(p["skippedFiles"], []string{"cover.jpg"}) {
		t.Errorf("skippedFiles = %#v, want [cover.jpg]", p["skippedFiles"])
	}

	// Additive book metadata keys.
	if p["bookId"] != book.ID {
		t.Errorf("bookId = %#v, want %d", p["bookId"], book.ID)
	}
	if p["authorId"] != author.ID {
		t.Errorf("authorId = %#v, want %d", p["authorId"], author.ID)
	}
	if p["author"] != "Frank Herbert" {
		t.Errorf("author = %#v, want %q", p["author"], "Frank Herbert")
	}
	if p["mediaType"] != models.MediaTypeAudiobook {
		t.Errorf("mediaType = %#v, want %q", p["mediaType"], models.MediaTypeAudiobook)
	}
	if p["releaseDate"] != "1965-08-01" {
		t.Errorf("releaseDate = %#v, want %q", p["releaseDate"], "1965-08-01")
	}
	if p["imageUrl"] != "https://covers.openlibrary.org/b/id/8675309-L.jpg" {
		t.Errorf("imageUrl = %#v, want upstream HTTPS cover URL", p["imageUrl"])
	}
	if p["narrator"] != "Scott Brick, Orlagh Cassidy" {
		t.Errorf("narrator = %#v, want edition narrators %q", p["narrator"], "Scott Brick, Orlagh Cassidy")
	}
	gotDesc, _ := p["description"].(string)
	if strings.Contains(gotDesc, "<p>") || strings.Contains(gotDesc, "<b>") || strings.Contains(gotDesc, "\uFF1Cp\uFF1E") {
		t.Errorf("description leaked HTML tag: %q", gotDesc)
	}
	if strings.ContainsAny(gotDesc, "@[]<>") || strings.Contains(gotDesc, "://") {
		t.Errorf("description leaked unsanitized chat markup: %q", gotDesc)
	}
	if !strings.Contains(gotDesc, "Set on Arrakis & featuring") {
		t.Errorf("description = %q, want stripped plain text with unescaped ampersand", gotDesc)
	}
	if _, hasBookTitle := p["bookTitle"]; hasBookTitle {
		t.Errorf("unexpected bookTitle key on bookImported: %#v", p["bookTitle"])
	}
}

// TestImportNotifyMetadata_AudiobookFallsBackToBookNarrator verifies that an
// audiobook import falls back to book.Narrator when the resolved edition has
// no narrators (or no edition is stored).
func TestImportNotifyMetadata_AudiobookFallsBackToBookNarrator(t *testing.T) {
	t.Parallel()

	libDir := t.TempDir()
	audioDir := t.TempDir()
	dlDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dlDir, "book.m4b"), bookSized("audio-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}

	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })

	ctx := context.Background()
	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	editionRepo := db.NewEditionRepo(database)
	dlRepo := db.NewDownloadRepo(database)
	clientRepo := db.NewDownloadClientRepo(database)
	histRepo := db.NewHistoryRepo(database)

	author := &models.Author{
		ForeignID:        "OL-META-A2",
		Name:             "Ursula K. Le Guin",
		SortName:         "Le Guin, Ursula K.",
		Monitored:        true,
		MetadataProvider: "openlibrary",
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	book := &models.Book{
		ForeignID:        "OL-META-B2",
		AuthorID:         author.ID,
		Title:            "A Wizard of Earthsea",
		SortTitle:        "Wizard of Earthsea, A",
		Status:           models.BookStatusWanted,
		Monitored:        true,
		AnyEditionOK:     true,
		MediaType:        models.MediaTypeAudiobook,
		Narrator:         "Rob Inglis & Harlan Ellison",
		MetadataProvider: "openlibrary",
	}
	if err := bookRepo.Create(ctx, book); err != nil {
		t.Fatal(err)
	}
	edition := &models.Edition{
		ForeignID: "OL-META-E2",
		BookID:    book.ID,
		Title:     "Earthsea Audio",
		Format:    "Audiobook",
		Monitored: true,
	}
	if err := editionRepo.Upsert(ctx, edition); err != nil {
		t.Fatal(err)
	}

	dl := &models.Download{
		GUID:      "guid-meta-audio-fallback",
		Title:     "A Wizard of Earthsea [M4B]",
		BookID:    &book.ID,
		EditionID: &edition.ID,
		Status:    models.StateCompleted,
		Quality:   "m4b",
	}
	if err := dlRepo.Create(ctx, dl); err != nil {
		t.Fatal(err)
	}

	spy := &spyNotifier{}
	s := NewScanner(dlRepo, clientRepo, bookRepo, authorRepo, histRepo, libDir, audioDir, "", "", "").
		WithEditions(editionRepo).
		WithNotifier(spy)
	s.tryImportInternal(ctx, dl, dlDir, "", "", "", nil, nil)

	call := spy.lookup(notifierEventBookImported)
	if call == nil {
		t.Fatalf("expected %s event; got %+v", notifierEventBookImported, spy.calls)
	}
	p := call.payload
	if p["mediaType"] != models.MediaTypeAudiobook {
		t.Errorf("mediaType = %#v, want %q", p["mediaType"], models.MediaTypeAudiobook)
	}
	if p["narrator"] != "Rob Inglis, Harlan Ellison" {
		t.Errorf("narrator = %#v, want fallback from book.Narrator", p["narrator"])
	}
	if p["bookId"] != book.ID || p["authorId"] != author.ID || p["author"] != author.Name {
		t.Errorf("unexpected identity fields: %+v", p)
	}
	if path, _ := p["path"].(string); path == "" {
		t.Errorf("expected non-empty audiobook path, got %#v", p["path"])
	}
}

// TestImportNotifyMetadata_EbookDualFormatOmitsNarrator verifies that an ebook
// bookImported webhook includes book metadata with mediaType "ebook" and omits
// narrator even on a dual-format ("both") book with book and edition narrators.
func TestImportNotifyMetadata_EbookDualFormatOmitsNarrator(t *testing.T) {
	t.Parallel()

	libDir := t.TempDir()
	dlDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dlDir, "book.epub"), bookSized("epub-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}

	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })

	ctx := context.Background()
	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	editionRepo := db.NewEditionRepo(database)
	dlRepo := db.NewDownloadRepo(database)
	clientRepo := db.NewDownloadClientRepo(database)
	histRepo := db.NewHistoryRepo(database)

	author := &models.Author{
		ForeignID:        "OL-META-A3",
		Name:             "Frank Herbert",
		SortName:         "Herbert, Frank",
		Monitored:        true,
		MetadataProvider: "openlibrary",
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}

	rel := time.Date(1965, 8, 1, 0, 0, 0, 0, time.UTC)
	book := &models.Book{
		ForeignID:        "OL-META-B3",
		AuthorID:         author.ID,
		Title:            "Dune",
		SortTitle:        "Dune",
		Description:      "<p>A desert planet called <i>Arrakis</i>.</p>",
		ImageURL:         "https://covers.openlibrary.org/b/id/8675309-L.jpg",
		ReleaseDate:      &rel,
		Status:           models.BookStatusWanted,
		Monitored:        true,
		AnyEditionOK:     true,
		MediaType:        models.MediaTypeBoth,
		Narrator:         "Scott Brick",
		MetadataProvider: "openlibrary",
	}
	if err := bookRepo.Create(ctx, book); err != nil {
		t.Fatal(err)
	}

	edition := &models.Edition{
		ForeignID: "OL-META-E3",
		BookID:    book.ID,
		Title:     "Dune Dual Edition",
		Format:    "EPUB",
		Narrators: []string{"Orlagh Cassidy"},
		Monitored: true,
	}
	if err := editionRepo.Upsert(ctx, edition); err != nil {
		t.Fatal(err)
	}

	dl := &models.Download{
		GUID:      "guid-meta-ebook-dual",
		Title:     "Dune [EPUB]",
		BookID:    &book.ID,
		EditionID: &edition.ID,
		Status:    models.StateCompleted,
	}
	if err := dlRepo.Create(ctx, dl); err != nil {
		t.Fatal(err)
	}

	spy := &spyNotifier{}
	s := NewScanner(dlRepo, clientRepo, bookRepo, authorRepo, histRepo, libDir, "", "", "", "").
		WithEditions(editionRepo).
		WithNotifier(spy)
	s.tryImportInternal(ctx, dl, dlDir, "", "", "", nil, nil)

	call := spy.lookup(notifierEventBookImported)
	if call == nil {
		t.Fatalf("expected %s event; got %+v", notifierEventBookImported, spy.calls)
	}
	p := call.payload

	if p["title"] != "Dune" {
		t.Errorf("title = %#v, want %q", p["title"], "Dune")
	}
	if p["format"] != models.MediaTypeEbook {
		t.Errorf("format = %#v, want %q", p["format"], models.MediaTypeEbook)
	}
	if p["mediaType"] != models.MediaTypeEbook {
		t.Errorf("mediaType = %#v, want %q", p["mediaType"], models.MediaTypeEbook)
	}
	if p["bookId"] != book.ID || p["authorId"] != author.ID || p["author"] != "Frank Herbert" {
		t.Errorf("unexpected identity metadata: %+v", p)
	}
	if p["releaseDate"] != "1965-08-01" {
		t.Errorf("releaseDate = %#v, want %q", p["releaseDate"], "1965-08-01")
	}
	if p["description"] != "A desert planet called Arrakis." {
		t.Errorf("description = %#v, want plain stripped text", p["description"])
	}
	if p["imageUrl"] != "https://covers.openlibrary.org/b/id/8675309-L.jpg" {
		t.Errorf("imageUrl = %#v, want upstream cover URL", p["imageUrl"])
	}
	for _, absent := range []string{"narrator", "bookTitle", "path", "skippedFiles"} {
		if _, ok := p[absent]; ok {
			t.Errorf("unexpected key %q = %#v on ebook bookImported", absent, p[absent])
		}
	}
}

// TestImportNotifyMetadata_EbookUpgradeKeepsFormatAndAddsMetadata verifies
// that an ebook upgrade event keeps format as the file extension ("epub") and
// replacedFiles, while adding mediaType "ebook" and book metadata (without
// narrator).
func TestImportNotifyMetadata_EbookUpgradeKeepsFormatAndAddsMetadata(t *testing.T) {
	t.Parallel()

	f := newUpgradeFixture(t, true, true)
	ctx := context.Background()

	editionRepo := db.NewEditionRepo(f.sqlDB)
	edition := &models.Edition{
		ForeignID: "OL-META-UPG-E1",
		BookID:    f.book.ID,
		Title:     "Mary, Mary",
		Format:    "EPUB",
		Narrators: []string{"Orlagh Cassidy"},
		Monitored: true,
	}
	if err := editionRepo.Upsert(ctx, edition); err != nil {
		t.Fatal(err)
	}

	// Reload before Update so file paths recorded by newUpgradeFixture stay intact.
	book, err := f.books.GetByID(ctx, f.book.ID)
	if err != nil || book == nil {
		t.Fatalf("reload book: %v", err)
	}
	rel := time.Date(2005, 11, 14, 0, 0, 0, 0, time.UTC)
	book.ReleaseDate = &rel
	book.Description = "<p>Alex Cross investigates a <b>chilling</b> case.</p>"
	book.ImageURL = "https://covers.openlibrary.org/b/id/987654-L.jpg"
	book.Narrator = "Peter J. Fernandez"
	book.SelectedEditionID = &edition.ID
	if err := f.books.Update(ctx, book); err != nil {
		t.Fatal(err)
	}
	f.scanner.WithEditions(editionRepo)

	f.writeEpubTitled(t, "book.epub", "Mary, Mary: Alex Cross, Book 11", "James Patterson")
	f.importDownload(t)

	dl, _ := f.reload(t)
	if dl.Status != models.StateImported {
		t.Fatalf("status = %q (%s), want %q", dl.Status, dl.ErrorMessage, models.StateImported)
	}
	if f.notif.lookup(notifierEventBookImported) != nil {
		t.Error("upgrade also emitted bookImported")
	}
	call := f.notif.lookup(notifierEventUpgrade)
	if call == nil {
		t.Fatalf("expected %s event; got %+v", notifierEventUpgrade, f.notif.calls)
	}
	p := call.payload

	if p["title"] != book.Title {
		t.Errorf("title = %#v, want %q", p["title"], book.Title)
	}
	if p["format"] != "epub" {
		t.Errorf("format = %#v, want extension %q", p["format"], "epub")
	}
	if p["replacedFiles"] != 1 {
		t.Errorf("replacedFiles = %#v, want 1", p["replacedFiles"])
	}
	if p["mediaType"] != models.MediaTypeEbook {
		t.Errorf("mediaType = %#v, want %q", p["mediaType"], models.MediaTypeEbook)
	}
	if p["bookId"] != book.ID || p["authorId"] != f.author.ID || p["author"] != f.author.Name {
		t.Errorf("unexpected identity metadata: %+v", p)
	}
	if p["releaseDate"] != "2005-11-14" {
		t.Errorf("releaseDate = %#v, want %q", p["releaseDate"], "2005-11-14")
	}
	if p["description"] != "Alex Cross investigates a chilling case." {
		t.Errorf("description = %#v, want plain stripped text", p["description"])
	}
	if p["imageUrl"] != "https://covers.openlibrary.org/b/id/987654-L.jpg" {
		t.Errorf("imageUrl = %#v, want upstream cover URL", p["imageUrl"])
	}
	for _, absent := range []string{"narrator", "bookTitle"} {
		if _, ok := p[absent]; ok {
			t.Errorf("unexpected key %q = %#v on ebook upgrade", absent, p[absent])
		}
	}
}

// TestImportNotifyMetadata_NonPublicCoversOmitted verifies that stored local
// covers (bindery-cover:... written by fillCoverFromFile) and Bindery's own
// authenticated image proxy (/api/v1/images?...) are omitted from imageUrl
// while all remaining book metadata is still delivered.
func TestImportNotifyMetadata_NonPublicCoversOmitted(t *testing.T) {
	t.Parallel()

	t.Run("stored local cover from fillCoverFromFile", func(t *testing.T) {
		t.Parallel()

		libDir := t.TempDir()
		dlDir := t.TempDir()
		writeCoverEpub(t, filepath.Join(dlDir, "fixture.epub"), true, fakeImage("notify-local"))

		database, err := db.OpenMemory()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { database.Close() })

		ctx := context.Background()
		authorRepo := db.NewAuthorRepo(database)
		bookRepo := db.NewBookRepo(database)
		dlRepo := db.NewDownloadRepo(database)
		clientRepo := db.NewDownloadClientRepo(database)
		histRepo := db.NewHistoryRepo(database)

		author := &models.Author{
			ForeignID:        "OL-META-COV-A1",
			Name:             "Blake Crouch",
			SortName:         "Crouch, Blake",
			Monitored:        true,
			MetadataProvider: "openlibrary",
		}
		if err := authorRepo.Create(ctx, author); err != nil {
			t.Fatal(err)
		}
		rel := time.Date(2019, 6, 11, 0, 0, 0, 0, time.UTC)
		book := &models.Book{
			ForeignID:        "OL-META-COV-B1",
			AuthorID:         author.ID,
			Title:            "Fixture",
			SortTitle:        "Fixture",
			Description:      "<p>Memory makes reality.</p>",
			ReleaseDate:      &rel,
			Status:           models.BookStatusWanted,
			Monitored:        true,
			AnyEditionOK:     true,
			MediaType:        models.MediaTypeEbook,
			MetadataProvider: "openlibrary",
		}
		if err := bookRepo.Create(ctx, book); err != nil {
			t.Fatal(err)
		}
		dl := &models.Download{
			GUID:   "guid-meta-local-cover",
			Title:  "Fixture [EPUB]",
			BookID: &book.ID,
			Status: models.StateCompleted,
		}
		if err := dlRepo.Create(ctx, dl); err != nil {
			t.Fatal(err)
		}

		spy := &spyNotifier{}
		s := NewScanner(dlRepo, clientRepo, bookRepo, authorRepo, histRepo, libDir, "", "", "", "").
			WithCoverStore(covers.NewStore(t.TempDir())).
			WithNotifier(spy)
		s.tryImportInternal(ctx, dl, dlDir, "", "", "", nil, nil)

		reloaded, err := bookRepo.GetByID(ctx, book.ID)
		if err != nil || reloaded == nil {
			t.Fatalf("reload book: %v", err)
		}
		if !covers.IsRef(reloaded.ImageURL) {
			t.Fatalf("precondition: expected fillCoverFromFile to store bindery-cover ref, got %q", reloaded.ImageURL)
		}

		call := spy.lookup(notifierEventBookImported)
		if call == nil {
			t.Fatalf("expected %s event; got %+v", notifierEventBookImported, spy.calls)
		}
		p := call.payload
		if _, hasImage := p["imageUrl"]; hasImage {
			t.Errorf("stored local cover leaked into imageUrl: %#v", p["imageUrl"])
		}
		if p["bookId"] != book.ID || p["authorId"] != author.ID || p["author"] != "Blake Crouch" {
			t.Errorf("missing identity metadata: %+v", p)
		}
		if p["mediaType"] != models.MediaTypeEbook || p["releaseDate"] != "2019-06-11" || p["description"] != "Memory makes reality." {
			t.Errorf("missing remaining book metadata: %+v", p)
		}
	})

	t.Run("internal api image proxy path", func(t *testing.T) {
		t.Parallel()

		libDir := t.TempDir()
		dlDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dlDir, "book.epub"), bookSized("epub-bytes"), 0o644); err != nil {
			t.Fatal(err)
		}

		database, err := db.OpenMemory()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { database.Close() })

		ctx := context.Background()
		authorRepo := db.NewAuthorRepo(database)
		bookRepo := db.NewBookRepo(database)
		dlRepo := db.NewDownloadRepo(database)
		clientRepo := db.NewDownloadClientRepo(database)
		histRepo := db.NewHistoryRepo(database)

		author := &models.Author{
			ForeignID:        "OL-META-COV-A2",
			Name:             "Blake Crouch",
			SortName:         "Crouch, Blake",
			Monitored:        true,
			MetadataProvider: "openlibrary",
		}
		if err := authorRepo.Create(ctx, author); err != nil {
			t.Fatal(err)
		}
		rel := time.Date(2016, 7, 26, 0, 0, 0, 0, time.UTC)
		book := &models.Book{
			ForeignID:        "OL-META-COV-B2",
			AuthorID:         author.ID,
			Title:            "Dark Matter",
			SortTitle:        "Dark Matter",
			Description:      "<p>Are you happy with your life?</p>",
			ImageURL:         "/api/v1/images?url=https%3A%2F%2Fcovers.openlibrary.org%2Fb%2Fid%2F1-L.jpg",
			ReleaseDate:      &rel,
			Status:           models.BookStatusWanted,
			Monitored:        true,
			AnyEditionOK:     true,
			MediaType:        models.MediaTypeEbook,
			MetadataProvider: "openlibrary",
		}
		if err := bookRepo.Create(ctx, book); err != nil {
			t.Fatal(err)
		}
		dl := &models.Download{
			GUID:   "guid-meta-proxy-cover",
			Title:  "Dark Matter [EPUB]",
			BookID: &book.ID,
			Status: models.StateCompleted,
		}
		if err := dlRepo.Create(ctx, dl); err != nil {
			t.Fatal(err)
		}

		spy := &spyNotifier{}
		s := NewScanner(dlRepo, clientRepo, bookRepo, authorRepo, histRepo, libDir, "", "", "", "").
			WithNotifier(spy)
		s.tryImportInternal(ctx, dl, dlDir, "", "", "", nil, nil)

		call := spy.lookup(notifierEventBookImported)
		if call == nil {
			t.Fatalf("expected %s event; got %+v", notifierEventBookImported, spy.calls)
		}
		p := call.payload
		if _, hasImage := p["imageUrl"]; hasImage {
			t.Errorf("authenticated proxy path leaked into imageUrl: %#v", p["imageUrl"])
		}
		if p["bookId"] != book.ID || p["authorId"] != author.ID || p["author"] != "Blake Crouch" {
			t.Errorf("missing identity metadata: %+v", p)
		}
		if p["mediaType"] != models.MediaTypeEbook || p["releaseDate"] != "2016-07-26" || p["description"] != "Are you happy with your life?" {
			t.Errorf("missing remaining book metadata: %+v", p)
		}
	})
}

// TestImportedPayload_UnmatchedNilBook verifies that importedPayload falls back
// to dl.Title and omits book metadata cleanly without panicking when book is
// nil, and omits mediaType when format is empty.
func TestImportedPayload_UnmatchedNilBook(t *testing.T) {
	t.Parallel()

	t.Run("nil book falls back to download title", func(t *testing.T) {
		t.Parallel()

		p := importedPayload(nil, nil, nil, &models.Download{Title: "Unmatched.Release.EPUB"}, models.MediaTypeEbook, "", nil)
		if p["title"] != "Unmatched.Release.EPUB" {
			t.Errorf("title = %#v, want %q", p["title"], "Unmatched.Release.EPUB")
		}
		if p["format"] != models.MediaTypeEbook {
			t.Errorf("format = %#v, want %q", p["format"], models.MediaTypeEbook)
		}
		if p["mediaType"] != models.MediaTypeEbook {
			t.Errorf("mediaType = %#v, want %q", p["mediaType"], models.MediaTypeEbook)
		}
		for _, absent := range []string{"bookId", "authorId", "author", "bookTitle", "releaseDate", "description", "imageUrl", "narrator", "path", "skippedFiles"} {
			if _, ok := p[absent]; ok {
				t.Errorf("unexpected key %q = %#v for nil book", absent, p[absent])
			}
		}
	})

	t.Run("empty format omits mediaType", func(t *testing.T) {
		t.Parallel()

		p := importedPayload(nil, nil, nil, &models.Download{Title: "Unknown.Release"}, "", "", nil)
		if p["title"] != "Unknown.Release" {
			t.Errorf("title = %#v, want %q", p["title"], "Unknown.Release")
		}
		if p["format"] != "" {
			t.Errorf("format = %#v, want empty string", p["format"])
		}
		for _, absent := range []string{"mediaType", "bookId", "authorId", "author", "bookTitle", "releaseDate", "description", "imageUrl", "narrator", "path", "skippedFiles"} {
			if _, ok := p[absent]; ok {
				t.Errorf("unexpected key %q = %#v for empty format and nil book", absent, p[absent])
			}
		}
	})
}
