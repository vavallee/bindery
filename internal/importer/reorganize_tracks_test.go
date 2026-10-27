package importer

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/vavallee/bindery/internal/models"
)

const testTrackTemplate = "{Title} ({Year}) - {Author}{ - Pt. Part:3}.{ext}"

func (env reorgEnv) setTrackTemplate(t *testing.T, ctx context.Context, tmpl string) {
	t.Helper()
	if err := env.s.settings.Set(ctx, "naming.audiobook_file_template", tmpl); err != nil {
		t.Fatal(err)
	}
}

func writeTrack(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func statOrFatal(t *testing.T, path string) os.FileInfo {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %q: %v", path, err)
	}
	return info
}

func readOrFatal(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %q: %v", path, err)
	}
	return string(b)
}

func (env reorgEnv) trackFolder(t *testing.T, ctx context.Context, book *models.Book, folder string) {
	t.Helper()
	if err := env.books.AddBookFile(ctx, book.ID, models.MediaTypeAudiobook, folder); err != nil {
		t.Fatal(err)
	}
}

func TestReorganize_RenamesTracksInsideFolderInPlace(t *testing.T) {
	env, _, audiobookDir, ctx := reorgFixture(t)
	env.setTrackTemplate(t, ctx, testTrackTemplate)
	book := env.seed(t, ctx, "Jane Doe", "My Book")

	folder := filepath.Join(audiobookDir, "Jane Doe", "My Book (2020)")
	writeTrack(t, filepath.Join(folder, "Audiobook.m4b"), "the book")
	env.trackFolder(t, ctx, book, folder)
	folderBefore := statOrFatal(t, folder)
	trackBefore := statOrFatal(t, filepath.Join(folder, "Audiobook.m4b"))

	moves, err := env.s.PreviewReorganizeBook(ctx, book.ID)
	if err != nil {
		t.Fatal(err)
	}
	wantTracks := []TrackRename{{From: "Audiobook.m4b", To: "My Book (2020) - Jane Doe.m4b"}}
	if len(moves) != 1 || moves[0].Status != ReorgStatusMove || moves[0].Proposed != folder {
		t.Fatalf("preview = %+v, want move in place at %q", moves, folder)
	}
	if !equalTrackRenames(moves[0].Tracks, wantTracks) {
		t.Fatalf("tracks = %+v, want %+v", moves[0].Tracks, wantTracks)
	}

	results := env.s.ApplyReorganize(ctx, []int64{moves[0].FileID})
	if results[0].Status != ReorgStatusMoved {
		t.Fatalf("apply = %+v, want moved", results[0])
	}
	if !os.SameFile(folderBefore, statOrFatal(t, folder)) {
		t.Error("folder was recreated; it must keep its inode")
	}
	renamed := filepath.Join(folder, "My Book (2020) - Jane Doe.m4b")
	if !os.SameFile(trackBefore, statOrFatal(t, renamed)) {
		t.Error("track was copied; it must keep its inode")
	}
	if _, err := os.Stat(filepath.Join(folder, "Audiobook.m4b")); !os.IsNotExist(err) {
		t.Errorf("old track name should be gone, stat err = %v", err)
	}

	again, err := env.s.PreviewReorganizeBook(ctx, book.ID)
	if err != nil {
		t.Fatal(err)
	}
	if again[0].Status != ReorgStatusNoop || len(again[0].Tracks) != 0 {
		t.Errorf("second preview = %+v, want noop with no track renames", again[0])
	}
}

func TestReorganize_RenamesTracksAndMovesFolder(t *testing.T) {
	env, _, audiobookDir, ctx := reorgFixture(t)
	env.setTrackTemplate(t, ctx, testTrackTemplate)
	book := env.seed(t, ctx, "Jane Doe", "My Book")

	oldFolder := filepath.Join(audiobookDir, "Jane Doe", "1 - My Book")
	writeTrack(t, filepath.Join(oldFolder, "Audiobook 01.mp3"), "part one")
	writeTrack(t, filepath.Join(oldFolder, "Audiobook 02.mp3"), "part two")
	writeTrack(t, filepath.Join(oldFolder, "cover.jpg"), "cover")
	env.trackFolder(t, ctx, book, oldFolder)
	folderBefore := statOrFatal(t, oldFolder)
	partOneBefore := statOrFatal(t, filepath.Join(oldFolder, "Audiobook 01.mp3"))

	moves, err := env.s.PreviewReorganizeBook(ctx, book.ID)
	if err != nil {
		t.Fatal(err)
	}
	newFolder := filepath.Join(audiobookDir, "Jane Doe", "My Book (2020)")
	if moves[0].Status != ReorgStatusMove || moves[0].Proposed != newFolder || len(moves[0].Tracks) != 2 {
		t.Fatalf("preview = %+v, want move to %q with 2 track renames", moves[0], newFolder)
	}

	results := env.s.ApplyReorganize(ctx, []int64{moves[0].FileID})
	if results[0].Status != ReorgStatusMoved {
		t.Fatalf("apply = %+v, want moved", results[0])
	}
	if !os.SameFile(folderBefore, statOrFatal(t, newFolder)) {
		t.Error("folder was recreated; it must be renamed and keep its inode")
	}
	partOne := filepath.Join(newFolder, "My Book (2020) - Jane Doe - Pt. 001.mp3")
	if !os.SameFile(partOneBefore, statOrFatal(t, partOne)) {
		t.Error("part one was copied; it must keep its inode")
	}
	if got := readOrFatal(t, filepath.Join(newFolder, "My Book (2020) - Jane Doe - Pt. 002.mp3")); got != "part two" {
		t.Errorf("Pt. 002 holds %q, want part two", got)
	}
	if got := readOrFatal(t, filepath.Join(newFolder, "cover.jpg")); got != "cover" {
		t.Errorf("cover.jpg holds %q, want it untouched", got)
	}
	files, err := env.books.ListBookFiles(ctx, book.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0].Path != newFolder {
		t.Errorf("book_files = %v, want the folder at %q", files, newFolder)
	}
}

func TestReorganize_TrackOrderFollowsImportOrdering(t *testing.T) {
	env, _, audiobookDir, ctx := reorgFixture(t)
	env.setTrackTemplate(t, ctx, testTrackTemplate)
	book := env.seed(t, ctx, "Jane Doe", "My Book")

	folder := filepath.Join(audiobookDir, "Jane Doe", "My Book (2020)")
	writeTrack(t, filepath.Join(folder, "Chapter 10.mp3"), "ten")
	writeTrack(t, filepath.Join(folder, "Chapter 2.mp3"), "two")
	env.trackFolder(t, ctx, book, folder)

	moves, err := env.s.PreviewReorganizeBook(ctx, book.ID)
	if err != nil {
		t.Fatal(err)
	}
	if results := env.s.ApplyReorganize(ctx, []int64{moves[0].FileID}); results[0].Status != ReorgStatusMoved {
		t.Fatalf("apply = %+v, want moved", results[0])
	}
	if got := readOrFatal(t, filepath.Join(folder, "My Book (2020) - Jane Doe - Pt. 001.mp3")); got != "two" {
		t.Errorf("Pt. 001 holds %q, want Chapter 2", got)
	}
	if got := readOrFatal(t, filepath.Join(folder, "My Book (2020) - Jane Doe - Pt. 002.mp3")); got != "ten" {
		t.Errorf("Pt. 002 holds %q, want Chapter 10", got)
	}
}

func TestReorganize_NoTrackRenamesWithoutTemplate(t *testing.T) {
	env, _, audiobookDir, ctx := reorgFixture(t)
	book := env.seed(t, ctx, "Jane Doe", "My Book")

	folder := filepath.Join(audiobookDir, "Jane Doe", "My Book (2020)")
	writeTrack(t, filepath.Join(folder, "Audiobook.m4b"), "the book")
	env.trackFolder(t, ctx, book, folder)

	moves, err := env.s.PreviewReorganizeBook(ctx, book.ID)
	if err != nil {
		t.Fatal(err)
	}
	if moves[0].Status != ReorgStatusNoop || len(moves[0].Tracks) != 0 {
		t.Errorf("preview = %+v, want noop with no track renames", moves[0])
	}
}

func TestReorganize_DiscSubfoldersAreNotRenamed(t *testing.T) {
	env, _, audiobookDir, ctx := reorgFixture(t)
	env.setTrackTemplate(t, ctx, testTrackTemplate)
	book := env.seed(t, ctx, "Jane Doe", "My Book")

	folder := filepath.Join(audiobookDir, "Jane Doe", "My Book (2020)")
	writeTrack(t, filepath.Join(folder, "CD1", "01.mp3"), "disc one")
	writeTrack(t, filepath.Join(folder, "CD2", "01.mp3"), "disc two")
	env.trackFolder(t, ctx, book, folder)

	moves, err := env.s.PreviewReorganizeBook(ctx, book.ID)
	if err != nil {
		t.Fatal(err)
	}
	if moves[0].Status != ReorgStatusNoop || len(moves[0].Tracks) != 0 {
		t.Errorf("preview = %+v, want noop: renaming in place cannot flatten disc folders", moves[0])
	}
}

// The target of one rename can be the current name of another track, which a
// plain sequential os.Rename would overwrite.
func TestReorganize_ChainedTrackRenamesDoNotOverwrite(t *testing.T) {
	env, _, audiobookDir, ctx := reorgFixture(t)
	env.setTrackTemplate(t, ctx, "{Part:3}.{ext}")
	book := env.seed(t, ctx, "Jane Doe", "My Book")

	folder := filepath.Join(audiobookDir, "Jane Doe", "My Book (2020)")
	writeTrack(t, filepath.Join(folder, "intro.mp3"), "first")
	writeTrack(t, filepath.Join(folder, "001.mp3"), "second")
	writeTrack(t, filepath.Join(folder, "002.mp3"), "third")
	env.trackFolder(t, ctx, book, folder)

	moves, err := env.s.PreviewReorganizeBook(ctx, book.ID)
	if err != nil {
		t.Fatal(err)
	}
	if results := env.s.ApplyReorganize(ctx, []int64{moves[0].FileID}); results[0].Status != ReorgStatusMoved {
		t.Fatalf("apply = %+v, want moved", results[0])
	}
	for name, want := range map[string]string{"001.mp3": "first", "002.mp3": "second", "003.mp3": "third"} {
		if got := readOrFatal(t, filepath.Join(folder, name)); got != want {
			t.Errorf("%s holds %q, want %q", name, got, want)
		}
	}
}

func equalTrackRenames(a, b []TrackRename) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestReorganize_TracksNotRenamedInFolderHoldingAnotherBook(t *testing.T) {
	env, _, audiobookDir, ctx := reorgFixture(t)
	env.setTrackTemplate(t, ctx, testTrackTemplate)
	author := env.seedAuthor(t, ctx, "Jane Doe")
	book := env.seedBook(t, ctx, author, "My Book")
	other := env.seedBook(t, ctx, author, "Other Book")

	folder := filepath.Join(audiobookDir, "Jane Doe", "My Book (2020)")
	writeTrack(t, filepath.Join(folder, "Audiobook.m4b"), "the book")
	writeTrack(t, filepath.Join(folder, "Other.m4b"), "other book")
	env.trackFolder(t, ctx, book, folder)
	if err := env.books.AddBookFile(ctx, other.ID, models.MediaTypeAudiobook, filepath.Join(folder, "Other.m4b")); err != nil {
		t.Fatal(err)
	}

	moves, err := env.s.PreviewReorganizeBook(ctx, book.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(moves) != 1 || moves[0].Status != ReorgStatusError || len(moves[0].Tracks) != 0 {
		t.Fatalf("preview = %+v, want an error and no track renames in a folder another book uses", moves)
	}
	env.s.ApplyReorganize(ctx, []int64{moves[0].FileID})
	if got := readOrFatal(t, filepath.Join(folder, "Other.m4b")); got != "other book" {
		t.Errorf("Other.m4b holds %q, want it untouched", got)
	}
}

func TestReorganize_LeftoverRenameTempsBlockTrackRenames(t *testing.T) {
	env, _, audiobookDir, ctx := reorgFixture(t)
	env.setTrackTemplate(t, ctx, testTrackTemplate)
	book := env.seed(t, ctx, "Jane Doe", "My Book")

	folder := filepath.Join(audiobookDir, "Jane Doe", "My Book (2020)")
	writeTrack(t, filepath.Join(folder, "Audiobook 01.mp3"), "part one")
	writeTrack(t, filepath.Join(folder, trackRenameTempPrefix+"0001.mp3"), "part two")
	env.trackFolder(t, ctx, book, folder)

	moves, err := env.s.PreviewReorganizeBook(ctx, book.ID)
	if err != nil {
		t.Fatal(err)
	}
	if moves[0].Status != ReorgStatusError || len(moves[0].Tracks) != 0 {
		t.Fatalf("preview = %+v, want an error while an interrupted rename's files remain", moves[0])
	}
	env.s.ApplyReorganize(ctx, []int64{moves[0].FileID})
	if got := readOrFatal(t, filepath.Join(folder, trackRenameTempPrefix+"0001.mp3")); got != "part two" {
		t.Errorf("leftover temp holds %q, want it untouched", got)
	}
}

func TestRenameTracksInPlace_RefusesTakenTempNameAndRestores(t *testing.T) {
	dir := t.TempDir()
	writeTrack(t, filepath.Join(dir, "a.mp3"), "a")
	writeTrack(t, filepath.Join(dir, "b.mp3"), "b")
	writeTrack(t, filepath.Join(dir, trackRenameTempPrefix+"0001.mp3"), "squatter")

	err := renameTracksInPlace(dir, []TrackRename{{From: "a.mp3", To: "x.mp3"}, {From: "b.mp3", To: "y.mp3"}})
	if err == nil {
		t.Fatal("want an error when a temporary name is taken")
	}
	for name, want := range map[string]string{"a.mp3": "a", "b.mp3": "b", trackRenameTempPrefix + "0001.mp3": "squatter"} {
		if got := readOrFatal(t, filepath.Join(dir, name)); got != want {
			t.Errorf("%s holds %q, want %q", name, got, want)
		}
	}
}
