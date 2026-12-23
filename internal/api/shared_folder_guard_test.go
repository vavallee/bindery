package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/vavallee/bindery/internal/models"
)

// guardLayout is one real folder layout. reg is the folder an old book row
// names (relative to the library root, "" for the root itself). keep says the
// delete must leave every file in place; otherwise it must remove every file
// under reg, because nothing else in the folder can belong to another book.
type guardLayout struct {
	name  string
	files []string
	reg   string
	keep  bool
}

// guardLayouts is the table both the scoped and the exact delete run. Any
// layout where the folder may hold more than one book must say keep: a kept
// file can be adopted again, a deleted one cannot.
var guardLayouts = []guardLayout{
	// Single book folders: the folder goes, which is what Delete files means.
	{"one m4b with cover", []string{"Jane Doe/Title/Title.m4b", "Jane Doe/Title/cover.jpg"}, "Jane Doe/Title", false},
	{"one m4b with opf and nfo sidecars", []string{"Jane Doe/Title/Title.m4b", "Jane Doe/Title/metadata.opf", "Jane Doe/Title/Title.nfo"}, "Jane Doe/Title", false},
	{"one mp3", []string{"Jane Doe/Title/Title.mp3"}, "Jane Doe/Title", false},
	{"one flac", []string{"Jane Doe/Title/Title.flac"}, "Jane Doe/Title", false},
	{"one ebook only", []string{"Jane Doe/Title/Title.epub"}, "Jane Doe/Title", false},
	{"audiobook and ebook with the same stem", []string{"Jane Doe/Title/Title.m4b", "Jane Doe/Title/Title.epub"}, "Jane Doe/Title", false},
	{"same stem differing in case only", []string{"Brontë/Jane Eyre/Jane Eyre.m4b", "Brontë/Jane Eyre/jane eyre.EPUB"}, "Brontë/Jane Eyre", false},
	{"upper case extension single file", []string{"Jane Doe/Title/TITLE.M4B"}, "Jane Doe/Title", false},
	{"cover and cue named for the track, in a leaf folder", []string{"Jane Doe/Audio Only/cover.jpg", "Jane Doe/Audio Only/01.cue", "Jane Doe/Audio Only/01.mp3"}, "Jane Doe/Audio Only", false},
	{"a subfolder book with a sidecar named for it", []string{"Jane Doe/Title/Audio/Title.m4b", "Jane Doe/Title/Audio/Title.nfo"}, "Jane Doe/Title", false},
	{"one audible aax book alone", []string{"Jane Doe/Title/Title.aax", "Jane Doe/Title/cover.jpg"}, "Jane Doe/Title", false},
	{"one kepub ebook alone", []string{"Jane Doe/Title/Title.kepub"}, "Jane Doe/Title", false},
	{"one wma book alone", []string{"Jane Doe/Title/Title.wma"}, "Jane Doe/Title", false},
	{"same stem sidecars of every kind", []string{"Jane Doe/Title/Title.m4b", "Jane Doe/Title/TITLE.JPG", "Jane Doe/Title/Title.cue", "Jane Doe/Title/Title.nfo", "Jane Doe/Title/title.opf", "Jane Doe/Title/folder.png"}, "Jane Doe/Title", false},
	{"operating system litter beside one book", []string{"Jane Doe/Title/Title.m4b", "Jane Doe/Title/._Title.m4b", "Jane Doe/Title/.DS_Store", "Jane Doe/Title/Thumbs.db", "Jane Doe/Title/desktop.ini"}, "Jane Doe/Title", false},
	{"sidecars only, no book file", []string{"Jane Doe/Title/cover.jpg", "Jane Doe/Title/Title.nfo"}, "Jane Doe/Title", true},
	{"series folder holding one book", []string{"Jane Doe/Expanse/One.m4b"}, "Jane Doe/Expanse", false},
	{"author folder holding one loose book", []string{"Jane Doe/Title.m4b"}, "Jane Doe", false},
	{"another folder's cover beside one book", []string{"Jane Doe/Title.m4b", "Jane Doe/Art/poster.jpg"}, "Jane Doe", true},
	{"another book's cover in a subfolder", []string{"Jane Doe/Title.m4b", "Jane Doe/Other/cover.jpg"}, "Jane Doe", true},
	{"another book's cover loose", []string{"Jane Doe/Title.m4b", "Jane Doe/Other.jpg"}, "Jane Doe", true},
	{"another book's cue, nfo and opf", []string{"Jane Doe/Title.m4b", "Jane Doe/Other/Other.cue", "Jane Doe/Other/Other.nfo", "Jane Doe/Other/Other.opf"}, "Jane Doe", true},
	{"one m4b and a cover named for another book", []string{"Jane Doe/Title/Title.m4b", "Jane Doe/Title/Other Book.jpg"}, "Jane Doe/Title", true},
	{"book file and a fixed cover inside one subfolder only", []string{"Jane Doe/Title/Audio/Title.m4b", "Jane Doe/Title/Audio/cover.jpg"}, "Jane Doe/Title", true},
	{"a cover beside a track in a disc folder", []string{"Jane Doe/Audio Only/cover.jpg", "Jane Doe/Audio Only/Disc 1/01.mp3"}, "Jane Doe/Audio Only", true},
	{"author folder with a loose book and cover.jpg", []string{"Jane/Title.m4b", "Jane/cover.jpg"}, "Jane", true},
	{"author folder with a loose book and folder.jpg", []string{"Jane/Title.m4b", "Jane/folder.jpg"}, "Jane", true},
	{"author folder with a loose book and metadata.opf", []string{"Jane/Title.m4b", "Jane/metadata.opf"}, "Jane", true},
	{"author portrait named for the author", []string{"Jane/Title.m4b", "Jane/Jane.jpg"}, "Jane", true},
	{"author note named for the author", []string{"Jane/Title.m4b", "Jane/Jane.nfo", "Jane/Jane.cue"}, "Jane", true},
	{"series art named for the series", []string{"Jane/Dune/Book.m4b", "Jane/Dune/Dune.jpg"}, "Jane/Dune", true},
	{"series art named for the series, Expanse", []string{"Jane/Expanse/One.m4b", "Jane/Expanse/Expanse.jpg"}, "Jane/Expanse", true},
	{"cover above the book folder", []string{"Jane/Book1/b.m4b", "Jane/cover.jpg"}, "Jane", true},
	{"cover two folders above the book", []string{"Jane/A/B/C/b.m4b", "Jane/A/cover.jpg"}, "Jane", true},
	{"series folder cover above a book folder", []string{"Jane/Saga/Book1/b.m4b", "Jane/Saga/folder.jpg"}, "Jane/Saga", true},
	{"a lone mp4 video", []string{"Jane Doe/Movie/movie.mp4"}, "Jane Doe/Movie", true},
	{"a lone webm video", []string{"Jane Doe/Movie/movie.webm"}, "Jane Doe/Movie", true},
	{"a lone 3gp clip beside a book", []string{"Jane Doe/Title/Title.m4b", "Jane Doe/Title/clip.3gp"}, "Jane Doe/Title", true},
	{"a ringtone", []string{"Jane Doe/Tones/ring.m4r"}, "Jane Doe/Tones", true},
	{"a cue named for neither the folder nor a book file", []string{"Jane Doe/Title/Title.m4b", "Jane Doe/Title/Other.cue"}, "Jane Doe/Title", true},
	{"a cover in a folder with no book beside or below it", []string{"Jane Doe/Title/Title.m4b", "Jane Doe/Title/Art/cover.jpg"}, "Jane Doe/Title", true},
	{"a zip named like the book file", []string{"Jane Doe/Title/Title.m4b", "Jane Doe/Title/Title.zip"}, "Jane Doe/Title", true},
	{"only operating system litter", []string{"Jane Doe/Title/.DS_Store", "Jane Doe/Title/._x"}, "Jane Doe/Title", true},
	{"scans folder beside one book", []string{"Jane Doe/Title.m4b", "Jane Doe/Scans/page1.png"}, "Jane Doe", true},
	{"hidden folder beside one book", []string{"Jane Doe/Title.m4b", "Jane Doe/.private/photo.jpg"}, "Jane Doe", true},
	{"extensionless file beside one book", []string{"Jane Doe/Title.m4b", "Jane Doe/Other/Other"}, "Jane Doe", true},
	{"partial download beside one book", []string{"Jane Doe/Title.m4b", "Jane Doe/Other.m4b.part"}, "Jane Doe", true},
	{"aax books only, no counted book file", []string{"Jane Doe/Other/a.aax", "Jane Doe/Other/b.aax"}, "Jane Doe/Other", true},
	{"wma books in two folders, none counted before", []string{"Jane Doe/A/a.wma", "Jane Doe/B/b.wma"}, "Jane Doe", true},
	{"series folder with a wma book", []string{"Jane Doe/Saga/Book1/b1.m4b", "Jane Doe/Saga/Book2/b2.wma"}, "Jane Doe/Saga", true},
	{"one m4b with a pdf booklet", []string{"Jane Doe/Title/Title.m4b", "Jane Doe/Title/Title - booklet.pdf"}, "Jane Doe/Title", true},
	{"epub and mobi of one title", []string{"Jane Doe/Title/Title.epub", "Jane Doe/Title/Title.mobi"}, "Jane Doe/Title", true},

	// Several books, or not provably one: everything stays.
	{"author folder, loose m4b and another book folder", []string{"Jane Doe/Title.m4b", "Jane Doe/Other/Other.m4b"}, "Jane Doe", true},
	{"author folder, loose m4b and a numbered mp3 book", []string{"Jane Doe/Title.m4b", "Jane Doe/Book1/01.mp3"}, "Jane Doe", true},
	{"author folder, loose m4b and an ebook in another folder", []string{"Jane Doe/Title.m4b", "Jane Doe/Other/other.epub"}, "Jane Doe", true},
	{"author folder, several book folders", []string{"Jane Doe/A/A.m4b", "Jane Doe/B/B.m4b", "Jane Doe/C/C.mp3"}, "Jane Doe", true},
	{"author folder, several ebook folders", []string{"Jane Doe/A/A.epub", "Jane Doe/B/B.epub"}, "Jane Doe", true},
	{"author folder, one audio folder and one ebook folder", []string{"Jane Doe/A/A.m4b", "Jane Doe/B/B.epub"}, "Jane Doe", true},
	{"series folder of single file m4b", []string{"Jane Doe/Expanse/One.m4b", "Jane Doe/Expanse/Two.m4b", "Jane Doe/Expanse/Three.m4b"}, "Jane Doe/Expanse", true},
	{"series folder of numbered m4b", []string{"Jane Doe/Expanse/01 - Alpha.m4b", "Jane Doe/Expanse/02 - Beta.m4b"}, "Jane Doe/Expanse", true},
	{"Saga Part 1 and Part 2 m4b", []string{"Jane Doe/Saga/Saga - Part 1.m4b", "Jane Doe/Saga/Saga - Part 2.m4b"}, "Jane Doe/Saga", true},
	{"Dune Part 1 and Part 2 m4b", []string{"Frank/Dune/Dune Part 1.m4b", "Frank/Dune/Dune Part 2.m4b"}, "Frank/Dune", true},
	{"Saga Chapter, Disc and Part One m4b", []string{"Jane Doe/Saga/Saga Chapter 1.m4b", "Jane Doe/Saga/Saga Disc 2.m4b", "Jane Doe/Saga/Saga Part One.m4b"}, "Jane Doe/Saga", true},
	{"series folder of mp3 sharing a stem", []string{"Jane Doe/Expanse/Saga 1.mp3", "Jane Doe/Expanse/Saga 2.mp3"}, "Jane Doe/Expanse", true},
	{"Jane/Expanse/A.mp3 and B.mp3 registered at the series folder", []string{"Jane/Expanse/A.mp3", "Jane/Expanse/B.mp3"}, "Jane/Expanse", true},
	{"Jane/Expanse/A.mp3 and B.mp3 registered at the author folder", []string{"Jane/Expanse/A.mp3", "Jane/Expanse/B.mp3"}, "Jane", true},
	{"named chapter mp3 files", []string{"Jane Doe/Title/Prologue.mp3", "Jane Doe/Title/The Road.mp3"}, "Jane Doe/Title", true},
	{"thirty numbered mp3 tracks of one book", numberedTracks("Jane Doe/Title", 30), "Jane Doe/Title", true},
	{"two disc folders of one book", []string{"Jane Doe/Title/CD1/01.mp3", "Jane Doe/Title/CD2/01.mp3"}, "Jane Doe/Title", true},
	{"audiobook and an unrelated ebook loose in the author folder", []string{"Jane Doe/A.m4b", "Jane Doe/B.epub"}, "Jane Doe", true},
	{"audiobook and ebook whose stems differ in accent", []string{"Brontë/Jane Eyre/Jane Éyre.m4b", "Brontë/Jane Eyre/Jane Eyre.epub"}, "Brontë/Jane Eyre", true},
	{"book with an Extras folder holding a pdf", []string{"Jane Doe/Title/Title.m4b", "Jane Doe/Title/Extras/booklet.pdf"}, "Jane Doe/Title", true},
	{"two ebook formats of different books", []string{"Jane Doe/A.epub", "Jane Doe/B.mobi"}, "Jane Doe", true},
	{"m4a and mp3 mixed", []string{"Jane Doe/Expanse/A.m4a", "Jane Doe/Expanse/B.mp3"}, "Jane Doe/Expanse", true},
	{"aac files that are not tracked as book files", []string{"Jane Doe/Expanse/A.aac", "Jane Doe/Expanse/B.aac"}, "Jane Doe/Expanse", true},
	{"upper case extensions, two books", []string{"Jane Doe/Expanse/A.M4B", "Jane Doe/Expanse/B.M4B"}, "Jane Doe/Expanse", true},
	{"podcast style folder of episodes", numberedTracks("Podcasts/Show", 12), "Podcasts/Show", true},
	{"box set with nested book folders", []string{"Jane Doe/Box/Book 1/01.mp3", "Jane Doe/Box/Book 2/01.mp3"}, "Jane Doe/Box", true},
	{"one m4b and a deep nested mp3", []string{"Jane Doe/Title/Title.m4b", "Jane Doe/Title/Bonus/Deep/extra.mp3"}, "Jane Doe/Title", true},
	{"flac and mp3 of one title", []string{"Jane Doe/Title/Title.flac", "Jane Doe/Title/Title.mp3"}, "Jane Doe/Title", true},
	{"one audiobook folder and one ebook folder with the same stem", []string{"Jane Doe/A/Title.m4b", "Jane Doe/B/Title.epub"}, "Jane Doe", true},
	{"loose audiobook and a subfolder ebook with the same stem", []string{"Jane Doe/Title.m4b", "Jane Doe/Other/Title.epub"}, "Jane Doe", true},
	{"two kobo and prc ebooks that the scan does not track", []string{"Jane Doe/A.kepub", "Jane Doe/B.prc"}, "Jane Doe", true},
	{"the library root itself", []string{"A/A.m4b"}, "", true},
}

func init() {
	// Another book in a format Bindery does not track must keep the folder.
	for _, ext := range []string{
		".aax", ".aaxc", ".wma", ".wav", ".ape", ".aiff", ".mka", ".oga", ".mpc", ".mp4", ".wv", ".m4p", ".3gp", ".webm",
		".kfx", ".docx", ".html", ".odt", ".lrf", ".snb", ".pdb", ".ibooks", ".zip", ".rar", ".7z", ".iso", ".bin",
	} {
		guardLayouts = append(guardLayouts, guardLayout{
			"another book as " + ext,
			[]string{"Jane Doe/Title.m4b", "Jane Doe/Other/Other" + ext},
			"Jane Doe", true,
		})
	}
}

func numberedTracks(dir string, n int) []string {
	out := make([]string, 0, n)
	for i := 1; i <= n; i++ {
		out = append(out, dir+"/"+twoDigits(i)+".mp3")
	}
	return out
}

func twoDigits(i int) string {
	return string([]byte{byte('0' + i/10), byte('0' + i%10)})
}

func layoutSnapshot(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(root, p)
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	sort.Strings(out)
	return out
}

func runGuardLayout(t *testing.T, l guardLayout, exact bool) {
	root := t.TempDir()
	for _, f := range l.files {
		mustWrite(t, filepath.Join(root, filepath.FromSlash(f)))
	}
	before := layoutSnapshot(t, root)
	roots := NewLibraryRoots(nil, root)
	reg := filepath.Join(root, filepath.FromSlash(l.reg))
	var err error
	if exact {
		_, err = safeRemoveBookPathExact(context.Background(), roots, nil, 1, reg, "", "id", 1)
	} else {
		_, err = safeRemoveBookPath(context.Background(), roots, nil, 1, reg, "", "id", 1)
	}
	if err != nil {
		t.Fatalf("delete: %v", err)
	}
	after := layoutSnapshot(t, root)
	if l.keep {
		if strings.Join(before, "\n") != strings.Join(after, "\n") {
			t.Errorf("must keep every file\nbefore: %v\nafter:  %v", before, after)
		}
		return
	}
	prefix := filepath.ToSlash(l.reg)
	for _, a := range after {
		if prefix == "" || strings.HasPrefix(a, prefix+"/") {
			t.Errorf("a single book folder must be removed whole, %s is left", a)
		}
	}
}

// TestSharedFolderGuard_Layouts runs the real delete on a table of layouts for
// a book whose old row names the folder reg. The rule reads no tags, only the
// names and places of book files, so a tagged and an untagged copy of a layout
// are the same case.
func TestSharedFolderGuard_Layouts(t *testing.T) {
	if len(guardLayouts) < 30 {
		t.Fatalf("the table must hold at least 30 layouts, has %d", len(guardLayouts))
	}
	for _, l := range guardLayouts {
		t.Run("scoped/"+l.name, func(t *testing.T) { runGuardLayout(t, l, false) })
		t.Run("exact/"+l.name, func(t *testing.T) { runGuardLayout(t, l, true) })
	}
}

// TestSharedFolderGuard_LibraryRootAncestor keeps a folder that contains a
// configured library root, whatever it holds.
func TestSharedFolderGuard_LibraryRootAncestor(t *testing.T) {
	top := t.TempDir()
	rootDir := filepath.Join(top, "library")
	f := mustWrite(t, filepath.Join(rootDir, "Jane", "Title.m4b"))
	roots := NewLibraryRoots(nil, rootDir, top)
	if _, err := safeRemoveBookPath(context.Background(), roots, nil, 1, rootDir, "", "id", 1); err != nil {
		t.Fatal(err)
	}
	if !exists(f) {
		t.Fatal("a folder holding a library root must stay")
	}
}

// TestSharedFolderGuard_SymlinkedFolderTarget never follows a link out of the
// folder: the link goes with the folder, what it points at stays.
func TestSharedFolderGuard_SymlinkedFolderTarget(t *testing.T) {
	root := t.TempDir()
	elsewhere := t.TempDir()
	other := mustWrite(t, filepath.Join(elsewhere, "Other.m4b"))
	mustWrite(t, filepath.Join(root, "Jane", "Title", "Title.m4b"))
	if err := os.Symlink(elsewhere, filepath.Join(root, "Jane", "Title", "Linked")); err != nil {
		t.Skip("symlinks unavailable")
	}
	roots := NewLibraryRoots(nil, root)
	if _, err := safeRemoveBookPath(context.Background(), roots, nil, 1, filepath.Join(root, "Jane", "Title"), "", "id", 1); err != nil {
		t.Fatal(err)
	}
	if !exists(other) {
		t.Fatal("a file behind a link in the folder must survive")
	}
}

// TestBookDelete_KeepsFilesOfAnAuthorFolderRow is #4555 through the handler: an
// older version registered a book to the whole author folder, which also holds
// another book nobody has adopted. Delete with files drops the book and leaves
// every file.
func TestBookDelete_KeepsFilesOfAnAuthorFolderRow(t *testing.T) {
	h, books, _, author, ctx := bookFixture(t)
	root := t.TempDir()
	h.roots = NewLibraryRoots(nil, root)
	authorDir := filepath.Join(root, "Jane Doe")
	own := mustWrite(t, filepath.Join(authorDir, "Title.m4b"))
	other := mustWrite(t, filepath.Join(authorDir, "Other", "Other.m4b"))

	b := &models.Book{ForeignID: "B-AUTHOR-ROW", AuthorID: author.ID, Title: "Title", SortTitle: "title", Status: "wanted", Genres: []string{}, MetadataProvider: "openlibrary", Monitored: true}
	if err := books.Create(ctx, b); err != nil {
		t.Fatal(err)
	}
	if err := books.AddBookFile(ctx, b.ID, models.MediaTypeAudiobook, authorDir); err != nil {
		t.Fatal(err)
	}

	deleteBookWithFiles(t, h, b.ID)

	if !exists(other) || !exists(own) {
		t.Errorf("an author folder row must not delete files, own kept=%v other kept=%v", exists(own), exists(other))
	}
	if got, _ := books.GetByID(ctx, b.ID); got != nil {
		t.Error("the book itself must still be deleted")
	}
}

// TestBookDelete_RemovesAnOrdinaryBookFolder keeps the usual delete working.
func TestBookDelete_RemovesAnOrdinaryBookFolder(t *testing.T) {
	h, books, _, author, ctx := bookFixture(t)
	root := t.TempDir()
	h.roots = NewLibraryRoots(nil, root)
	bookDir := filepath.Join(root, "Jane Doe", "Title")
	f := mustWrite(t, filepath.Join(bookDir, "Title.m4b"))
	b := &models.Book{ForeignID: "B-ONE", AuthorID: author.ID, Title: "Title", SortTitle: "title", Status: "wanted", Genres: []string{}, MetadataProvider: "openlibrary", Monitored: true}
	if err := books.Create(ctx, b); err != nil {
		t.Fatal(err)
	}
	if err := books.AddBookFile(ctx, b.ID, models.MediaTypeAudiobook, bookDir); err != nil {
		t.Fatal(err)
	}
	deleteBookWithFiles(t, h, b.ID)
	if exists(f) || exists(bookDir) {
		t.Error("a single book folder must be removed with its book")
	}
}

// TestBookDeleteFile_MultiTrackAudiobookFolderKept pins the cost of the rule:
// an ordinary book of several audio files is kept whole on delete, because
// several files cannot be told from several books.
func TestBookDeleteFile_MultiTrackAudiobookFolderKept(t *testing.T) {
	h, books, _, author, ctx := bookFixture(t)
	root := t.TempDir()
	h.roots = NewLibraryRoots(nil, root)
	dir := filepath.Join(root, "Jane Doe", "Title")
	a := mustWrite(t, filepath.Join(dir, "01.mp3"))
	b := mustWrite(t, filepath.Join(dir, "02.mp3"))
	book := &models.Book{ForeignID: "B-TRACKS", AuthorID: author.ID, Title: "Title", SortTitle: "title", Status: "wanted", Genres: []string{}, MetadataProvider: "openlibrary", Monitored: true}
	if err := books.Create(ctx, book); err != nil {
		t.Fatal(err)
	}
	if err := books.AddBookFile(ctx, book.ID, models.MediaTypeAudiobook, dir); err != nil {
		t.Fatal(err)
	}
	deleteBookWithFiles(t, h, book.ID)
	if !exists(a) || !exists(b) {
		t.Error("a folder of several audio files must be kept")
	}
}

// TestSharedFolderGuard_ContainsNestedRoot keeps a folder that holds a second
// configured library root, which is itself inside the first.
func TestSharedFolderGuard_ContainsNestedRoot(t *testing.T) {
	lib := t.TempDir()
	audio := filepath.Join(lib, "Jane", "Audio")
	f := mustWrite(t, filepath.Join(audio, "Title.m4b"))
	roots := NewLibraryRoots(nil, lib, audio)
	if _, err := safeRemoveBookPath(context.Background(), roots, nil, 1, filepath.Join(lib, "Jane"), "", "id", 1); err != nil {
		t.Fatal(err)
	}
	if !exists(f) {
		t.Fatal("a folder holding a library root must stay")
	}
}

// TestSharedFolderGuard_UnreadableSubfolder keeps the folder when part of it
// cannot be read, since nothing can be said about what is in that part.
func TestSharedFolderGuard_UnreadableSubfolder(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every folder")
	}
	root := t.TempDir()
	f := mustWrite(t, filepath.Join(root, "Jane", "Title.m4b"))
	hidden := filepath.Join(root, "Jane", "Hidden")
	mustWrite(t, filepath.Join(hidden, "Other.m4b"))
	if err := os.Chmod(hidden, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(hidden, 0o750) })
	roots := NewLibraryRoots(nil, root)
	if _, err := safeRemoveBookPath(context.Background(), roots, nil, 1, filepath.Join(root, "Jane"), "", "id", 1); err != nil {
		t.Fatal(err)
	}
	if !exists(f) {
		t.Fatal("a folder with an unreadable part must stay whole")
	}
}

// TestBookDelete_ReportsKeptFilesInAHeader: the delete stays a 204 and says in
// X-Bindery-Files-Kept how many paths it left on disk.
func TestBookDelete_ReportsKeptFilesInAHeader(t *testing.T) {
	h, books, _, author, ctx := bookFixture(t)
	root := t.TempDir()
	h.roots = NewLibraryRoots(nil, root)
	dir := filepath.Join(root, "Jane Doe")
	mustWrite(t, filepath.Join(dir, "Title.m4b"))
	mustWrite(t, filepath.Join(dir, "Other", "Other.m4b"))
	b := &models.Book{ForeignID: "B-HDR", AuthorID: author.ID, Title: "Title", SortTitle: "title", Status: "wanted", Genres: []string{}, MetadataProvider: "openlibrary", Monitored: true}
	if err := books.Create(ctx, b); err != nil {
		t.Fatal(err)
	}
	if err := books.AddBookFile(ctx, b.ID, models.MediaTypeAudiobook, dir); err != nil {
		t.Fatal(err)
	}
	req := withURLParam(httptest.NewRequest(http.MethodDelete, "/api/v1/book/"+strconv.FormatInt(b.ID, 10)+"?deleteFiles=true", nil), "id", strconv.FormatInt(b.ID, 10))
	rec := httptest.NewRecorder()
	h.Delete(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status %d", rec.Code)
	}
	if got := rec.Header().Get("X-Bindery-Files-Kept"); got != "1" {
		t.Errorf("X-Bindery-Files-Kept = %q, want 1", got)
	}
}

// TestBookDeleteFile_KeptFolderRefusesAndChangesNothing: when the folder guard
// keeps the book's only path, the format delete answers 409 with the header,
// leaves the book_files row, and does not take the book back to Wanted, so a
// monitored book is not searched again next to the folder it still has.
func TestBookDeleteFile_KeptFolderRefusesAndChangesNothing(t *testing.T) {
	h, books, _, author, ctx := bookFixture(t)
	root := t.TempDir()
	h.roots = NewLibraryRoots(nil, root)
	dir := filepath.Join(root, "Jane Doe")
	own := mustWrite(t, filepath.Join(dir, "Title.m4b"))
	other := mustWrite(t, filepath.Join(dir, "Other", "Other.m4b"))
	b := &models.Book{ForeignID: "B-HDR2", AuthorID: author.ID, Title: "Title", SortTitle: "title", Status: models.BookStatusImported, Genres: []string{}, MetadataProvider: "openlibrary", Monitored: true}
	if err := books.Create(ctx, b); err != nil {
		t.Fatal(err)
	}
	if err := books.AddBookFile(ctx, b.ID, models.MediaTypeAudiobook, dir); err != nil {
		t.Fatal(err)
	}
	beforeBook, _ := books.GetByID(ctx, b.ID)
	req := withURLParam(httptest.NewRequest(http.MethodDelete, "/api/v1/book/"+strconv.FormatInt(b.ID, 10)+"/file", nil), "id", strconv.FormatInt(b.ID, 10))
	rec := httptest.NewRecorder()
	h.DeleteFile(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status %d, want 409: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("X-Bindery-Files-Kept"); got != "1" {
		t.Errorf("X-Bindery-Files-Kept = %q, want 1", got)
	}
	if !strings.Contains(rec.Body.String(), "may hold other books") {
		t.Errorf("the answer must say why: %s", rec.Body.String())
	}
	files, _ := books.ListFiles(ctx, b.ID)
	if len(files) != 1 || files[0].Path != dir {
		t.Errorf("the book_files row must stay, got %+v", files)
	}
	got, _ := books.GetByID(ctx, b.ID)
	if got == nil || beforeBook == nil || got.Status != beforeBook.Status || got.Monitored != beforeBook.Monitored {
		t.Errorf("the book must keep its status and monitoring, before %+v after %+v", beforeBook, got)
	}
	if !exists(own) || !exists(other) {
		t.Error("no file may be removed")
	}
}

// TestBookDeleteFile_KeptFolderWithRemovedFile: when one path is kept and
// another is removed, the answer is the usual 200 with the header, the removed
// path loses its row and the kept one keeps it.
func TestBookDeleteFile_KeptFolderWithRemovedFile(t *testing.T) {
	h, books, _, author, ctx := bookFixture(t)
	root := t.TempDir()
	h.roots = NewLibraryRoots(nil, root)
	dir := filepath.Join(root, "Jane Doe")
	mustWrite(t, filepath.Join(dir, "Title.m4b"))
	mustWrite(t, filepath.Join(dir, "Other", "Other.m4b"))
	epub := mustWrite(t, filepath.Join(root, "Solo", "Title.epub"))
	b := &models.Book{ForeignID: "B-HDR3", AuthorID: author.ID, Title: "Title", SortTitle: "title", Status: models.BookStatusImported, Genres: []string{}, MetadataProvider: "openlibrary", Monitored: true}
	if err := books.Create(ctx, b); err != nil {
		t.Fatal(err)
	}
	if err := books.AddBookFile(ctx, b.ID, models.MediaTypeAudiobook, dir); err != nil {
		t.Fatal(err)
	}
	if err := books.AddBookFile(ctx, b.ID, models.MediaTypeEbook, epub); err != nil {
		t.Fatal(err)
	}
	req := withURLParam(httptest.NewRequest(http.MethodDelete, "/api/v1/book/"+strconv.FormatInt(b.ID, 10)+"/file", nil), "id", strconv.FormatInt(b.ID, 10))
	rec := httptest.NewRecorder()
	h.DeleteFile(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("X-Bindery-Files-Kept"); got != "1" {
		t.Errorf("X-Bindery-Files-Kept = %q, want 1", got)
	}
	files, _ := books.ListFiles(ctx, b.ID)
	if len(files) != 1 || files[0].Path != dir {
		t.Errorf("only the kept folder row should remain, got %+v", files)
	}
	if exists(epub) {
		t.Error("the epub should be removed")
	}
}

// TestBookDeleteFile_KeptFolderWithPathOutsideRoots: a kept folder beside a
// path the containment check skips is not a pure refusal, so the answer is the
// usual 200 and only the skipped path loses its row.
func TestBookDeleteFile_KeptFolderWithPathOutsideRoots(t *testing.T) {
	h, books, _, author, ctx := bookFixture(t)
	root := t.TempDir()
	h.roots = NewLibraryRoots(nil, root)
	dir := filepath.Join(root, "Jane Doe")
	mustWrite(t, filepath.Join(dir, "Title.m4b"))
	mustWrite(t, filepath.Join(dir, "Other", "Other.m4b"))
	outside := mustWrite(t, filepath.Join(t.TempDir(), "Title.epub"))
	b := &models.Book{ForeignID: "B-HDR4", AuthorID: author.ID, Title: "Title", SortTitle: "title", Status: models.BookStatusImported, Genres: []string{}, MetadataProvider: "openlibrary", Monitored: true}
	if err := books.Create(ctx, b); err != nil {
		t.Fatal(err)
	}
	if err := books.AddBookFile(ctx, b.ID, models.MediaTypeAudiobook, dir); err != nil {
		t.Fatal(err)
	}
	if err := books.AddBookFile(ctx, b.ID, models.MediaTypeEbook, outside); err != nil {
		t.Fatal(err)
	}
	req := withURLParam(httptest.NewRequest(http.MethodDelete, "/api/v1/book/"+strconv.FormatInt(b.ID, 10)+"/file", nil), "id", strconv.FormatInt(b.ID, 10))
	rec := httptest.NewRecorder()
	h.DeleteFile(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	files, _ := books.ListFiles(ctx, b.ID)
	if len(files) != 1 || files[0].Path != dir {
		t.Errorf("only the kept folder row should remain, got %+v", files)
	}
}
