package api

import (
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"github.com/vavallee/bindery/internal/models"
)

// id3Album is a minimal ID3v2.3 tag holding only a TALB album frame.
func id3Album(album string) []byte {
	body := append([]byte{0x03}, []byte(album)...)
	frame := []byte("TALB")
	var sz [4]byte
	binary.BigEndian.PutUint32(sz[:], uint32(len(body)))
	frame = append(frame, sz[:]...)
	frame = append(frame, 0, 0)
	frame = append(frame, body...)
	n := uint32(len(frame))
	h := []byte{'I', 'D', '3', 3, 0, 0, byte(n >> 21 & 0x7f), byte(n >> 14 & 0x7f), byte(n >> 7 & 0x7f), byte(n & 0x7f)}
	return append(h, frame...)
}

func writeTagged(t *testing.T, path, album string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	data := []byte("x")
	if album != "" {
		data = append(id3Album(album), 'x')
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestDeleteBook_RegisteredFolderLayouts pins which registered folders a
// delete with files removes and which it leaves alone. Refusing is only meant
// for a folder shared with other books; an ordinary book's own folder, however
// its files are named, goes with the book.
func TestDeleteBook_RegisteredFolderLayouts(t *testing.T) {
	type file struct{ rel, album string }
	tests := []struct {
		name    string
		folder  string // registered folder, relative to the root
		files   []file
		refused bool
	}{
		{"named chapters, tagged with one album", "Jane/Road", []file{{"Prologue.mp3", "The Road"}, {"The Road.mp3", "The Road"}, {"Epilogue.mp3", "The Road"}}, true},
		{"numbered tracks", "Jane/Road", []file{{"01.mp3", ""}, {"02.mp3", ""}, {"03.mp3", ""}}, false},
		{"Title - Part N", "Jane/Road", []file{{"The Road - Part 1.mp3", ""}, {"The Road - Part 2.mp3", ""}}, false},
		{"unnumbered duplicate", "Jane/Road", []file{{"The Road.mp3", ""}, {"The Road (2).mp3", ""}}, false},
		{"first level book folder with an extras folder", "Road", []file{{"Road.m4b", ""}, {"Extras/booklet.pdf", ""}}, false},
		{"podcast, one album, one folder", "Pod/Feed", []file{{"2024-01-01 Intro.mp3", "Feed"}, {"2024-02-01 Next.mp3", "Feed"}, {"Finale.mp3", "Feed"}}, false},
		{"numbered mp3 chapters with one album", "Jane/Road", []file{{"Road 01.mp3", "The Road"}, {"Road 02.mp3", "The Road"}}, false},
		{"title folder with CD1 and CD2", "Road", []file{{"CD1/01.mp3", "The Road"}, {"CD2/01.mp3", "The Road"}}, false},
		{"first level disc folders", "Road", []file{{"CD1/01.mp3", ""}, {"CD2/01.mp3", ""}}, false},
		{"deep disc folders", "Jane/Road", []file{{"CD1/01.mp3", ""}, {"CD2/01.mp3", ""}}, false},
		{"author folder of three tagged single file books", "Jane", []file{{"One.m4b", "One"}, {"Two.m4b", "Two"}, {"Three.m4b", "Three"}}, true},
		{"author folder of three untagged single file books", "Jane", []file{{"One.m4b", ""}, {"Two.m4b", ""}, {"Three.m4b", ""}}, true},
		{"numbered series, one album per file", "Jane/Saga", []file{{"Saga 1.m4b", "Saga One"}, {"Saga 2.m4b", "Saga Two"}}, true},
		{"series of m4b books, one series album", "Jane/Expanse", []file{{"Leviathan Wakes.m4b", "The Expanse"}, {"Caliban's War.m4b", "The Expanse"}, {"Abaddon.m4b", "The Expanse"}}, true},
		{"author folder, album is the author", "Jane", []file{{"A.m4b", "Jane"}, {"B.m4b", "Jane"}}, true},
		{"series album directly under the root", "Expanse", []file{{"A.m4b", "Expanse"}, {"B.m4b", "Expanse"}}, true},
		{"mp3 books whose album is the author folder", "Jane/Saga", []file{{"One.mp3", "Jane"}, {"Two.mp3", "Jane"}}, true},
		{"loose file beside an untagged book folder", "Jane", []file{{"One.m4b", ""}, {"Book1/01.mp3", ""}}, true},
		{"book folder with loose audio and a bonus audio folder", "Road", []file{{"Road.m4b", ""}, {"Bonus/intro.mp3", ""}}, true},
		{"m4b parts of a title, album Road", "Jane/Road", []file{{"Road - Part 1.m4b", "The Road"}, {"Road - Part 2.m4b", "The Road"}}, true},
		{"Saga - Part 1 and 2 m4b, untagged", "Jane/Saga", []file{{"Saga - Part 1.m4b", ""}, {"Saga - Part 2.m4b", ""}}, true},
		{"Saga - Part 1 and 2 m4b, album Saga", "Jane/Saga", []file{{"Saga - Part 1.m4b", "Saga"}, {"Saga - Part 2.m4b", "Saga"}}, true},
		{"Saga Chapter 1 and 2 m4b", "Jane/Saga", []file{{"Saga Chapter 1.m4b", ""}, {"Saga Chapter 2.m4b", ""}}, true},
		{"Saga Disc 1 and 2 m4b", "Jane/Saga", []file{{"Saga Disc 1.m4b", ""}, {"Saga Disc 2.m4b", ""}}, true},
		{"Saga Part One and Two m4b", "Jane/Saga", []file{{"Saga Part One.m4b", ""}, {"Saga Part Two.m4b", ""}}, true},
		{"Dune Part 1 and 2 m4b, album Dune", "Jane/Dune", []file{{"Dune Part 1.m4b", "Dune"}, {"Dune Part 2.m4b", "Dune"}}, true},
		{"mp3 series folder named after the series", "Jane/Expanse", []file{{"Leviathan Wakes.mp3", "The Expanse"}, {"Caliban's War.mp3", "The Expanse"}}, true},
		{"mp3 series folder, name variant", "Jane/Expanse, The", []file{{"A.mp3", "The Expanse"}, {"B.mp3", "The Expanse"}}, true},
		{"mp3 books, album Jane Doe in folder Doe, Jane", "Doe, Jane", []file{{"A.mp3", "Jane Doe"}, {"B.mp3", "Jane Doe"}}, true},
		{"flac series folder", "Jane/Expanse", []file{{"A.flac", "The Expanse"}, {"B.flac", "The Expanse"}}, true},
		{"m4a and mp3 mix", "Jane/Expanse", []file{{"A.m4a", "The Expanse"}, {"B.mp3", "The Expanse"}}, true},
		{"mp3 series album Expanse Saga in a series folder", "Jane/Expanse Saga", []file{{"A.mp3", "The Expanse"}, {"B.mp3", "The Expanse"}}, true},
		{"numbered mp3 books, differing albums", "Jane/Saga", []file{{"Saga 1.mp3", "Saga One"}, {"Saga 2.mp3", "Saga Two"}}, true},
		{"numbered mp3 books, album is the author folder at the first level", "Jane", []file{{"Saga 1.mp3", "Jane"}, {"Saga 2.mp3", "Jane"}}, true},
		{"author folder whose only content is another book as an ebook", "Jane", []file{{"Other/Other.epub", ""}}, true},
		{"series folder holding two book folders", "Jane/Series", []file{{"T1/01.mp3", ""}, {"T2/01.mp3", ""}}, true},
		{"author folder with a lone file and other books below", "Jane", []file{{"One.m4b", ""}, {"Provenance/01.mp3", ""}, {"Translation State/Translation State.epub", ""}}, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h, books, _, author, ctx := bookFixture(t)
			root := t.TempDir()
			h = h.WithRoots(NewLibraryRoots(nil, root))
			var paths []string
			for _, f := range tc.files {
				paths = append(paths, writeTagged(t, filepath.Join(root, tc.folder, f.rel), f.album))
			}
			b := &models.Book{ForeignID: "B-X", AuthorID: author.ID, Title: "X", SortTitle: "x", Status: "imported", Genres: []string{}, MetadataProvider: "openlibrary", Monitored: true}
			if err := books.Create(ctx, b); err != nil {
				t.Fatal(err)
			}
			if err := books.AddBookFile(ctx, b.ID, models.MediaTypeAudiobook, filepath.Join(root, tc.folder)); err != nil {
				t.Fatal(err)
			}
			deleteBookWithFiles(t, h, b.ID)
			for _, p := range paths {
				if tc.refused && !exists(p) {
					t.Errorf("%s was removed from a shared folder", p)
				}
				if !tc.refused && exists(p) {
					t.Errorf("%s survived the delete of its own book's folder", p)
				}
			}
		})
	}
}

// The exact (single row) delete is what Reject import and the per file delete
// use. It guards a shared folder the same way.
func TestSafeRemoveBookPathExact_LeavesASharedFolder(t *testing.T) {
	_, books, _, author, ctx := bookFixture(t)
	root := t.TempDir()
	roots := NewLibraryRoots(nil, root)
	one := mustWrite(t, filepath.Join(root, "Jane", "One.m4b"))
	two := mustWrite(t, filepath.Join(root, "Jane", "Two.m4b"))
	b := &models.Book{ForeignID: "B-E", AuthorID: author.ID, Title: "One", SortTitle: "one", Status: "imported", Genres: []string{}, MetadataProvider: "openlibrary", Monitored: true}
	if err := books.Create(ctx, b); err != nil {
		t.Fatal(err)
	}
	skipped, err := safeRemoveBookPathExact(ctx, roots, books, b.ID, filepath.Join(root, "Jane"), models.MediaTypeAudiobook)
	if err != nil || !skipped {
		t.Fatalf("skipped=%v err=%v, want the shared folder skipped", skipped, err)
	}
	if !exists(one) || !exists(two) {
		t.Errorf("the exact delete removed files from a shared folder")
	}
}

// sharedFolderReason names a library root and a folder containing one.
func TestSharedFolderReason_LibraryRoots(t *testing.T) {
	root := t.TempDir()
	nested := filepath.Join(root, "Shelf", "audio")
	if err := os.MkdirAll(nested, 0o750); err != nil {
		t.Fatal(err)
	}
	roots := NewLibraryRoots(nil, root, nested)
	ctx := context.Background()
	if r := sharedFolderReason(ctx, roots, nested, nil); r == "" {
		t.Errorf("a library root itself was not refused")
	}
	if r := sharedFolderReason(ctx, roots, filepath.Join(root, "Shelf"), nil); r == "" {
		t.Errorf("a folder containing a library root was not refused")
	}
	if r := sharedFolderReason(ctx, roots, filepath.Join(root, "Other"), nil); r != "" {
		t.Errorf("an unrelated folder was refused: %s", r)
	}
}

// One bulk delete reads a folder's tags once, and a cancelled request reads none.
func TestVerdictFor_CachesPerBulkDeleteAndHonoursContext(t *testing.T) {
	dir := t.TempDir()
	a := writeTagged(t, filepath.Join(dir, "a.mp3"), "One")
	b := writeTagged(t, filepath.Join(dir, "b.mp3"), "One")
	ctx := withFolderVerdicts(context.Background())
	if same, _, _ := verdictFor(ctx, dir, []string{a, b}); !same {
		t.Fatal("first read should find one album")
	}
	writeTagged(t, b, "Two")
	if same, differ, _ := verdictFor(ctx, dir, []string{a, b}); !same || differ {
		t.Errorf("the second read in one bulk delete should come from the cache")
	}
	if _, differ, _ := verdictFor(context.Background(), dir, []string{a, b}); !differ {
		t.Errorf("without the cache the changed tags should be read")
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if same, differ, _ := verdictFor(cancelled, dir, []string{a, b}); same || differ {
		t.Errorf("a cancelled request should read no tags")
	}
}

// The cached verdict is keyed by the files read: when another file leaves the
// set during a bulk delete, the answer is read again and not taken from the
// verdict of the larger set.
func TestVerdictFor_CacheIsKeyedByTheFileSet(t *testing.T) {
	dir := t.TempDir()
	a := writeTagged(t, filepath.Join(dir, "a.mp3"), "One")
	b := writeTagged(t, filepath.Join(dir, "b.mp3"), "Two")
	ctx := withFolderVerdicts(context.Background())
	if _, differ, _ := verdictFor(ctx, dir, []string{a, b}); !differ {
		t.Fatal("two albums should differ")
	}
	if _, differ, _ := verdictFor(ctx, dir, []string{a}); differ {
		t.Errorf("a verdict for two files was reused for one file")
	}
}
