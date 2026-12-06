package importer

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// An entry named like the marker, in any case, file or folder, at any depth,
// is skipped: a folder of that name would stop the real marker being written,
// make a retry believe the folder was done, and keep the move mode sweep away.
func TestZipExtraction_MarkerNamedEntriesAreSkipped(t *testing.T) {
	for _, name := range []string{
		".bindery-extracted-zip/", "sub/.bindery-extracted-zip", ".BINDERY-EXTRACTED-ZIP",
		".Bindery-Extracted-Zip/x.txt", "sub/.BINDERY-EXTRACTED-ZIP/",
	} {
		t.Run(name, func(t *testing.T) {
			folder, roots := newJobFolder(t)
			writeZipFile(t, folder, "a.zip", buildZip(t, zipEnt{name: "ok.txt", body: []byte("ok")}, zipEnt{name: name, body: bodyOf(name)}))
			out, err := extractZipsInFolder(context.Background(), folder, roots)
			if err != nil {
				t.Fatal(err)
			}
			if out.marker != 1 || out.files != 1 {
				t.Errorf("skipped marker entries %d, files %d, want 1 and 1", out.marker, out.files)
			}
			if !strings.Contains(out.note(), "named like Bindery's own marker") {
				t.Errorf("note %q does not say why", out.note())
			}
			fi, err := os.Lstat(filepath.Join(folder, zipExtractedMarker))
			if err != nil || !fi.Mode().IsRegular() {
				t.Fatalf("the marker is not a regular file: %v %v", fi, err)
			}
			entries, _ := os.ReadDir(folder)
			for _, e := range entries {
				if e.Name() != zipExtractedMarker && strings.EqualFold(e.Name(), ".bindery-extracted-zip") {
					t.Errorf("a marker named entry was written: %s", e.Name())
				}
			}
			if sub, err := os.ReadDir(filepath.Join(folder, "sub")); err == nil && len(sub) != 0 {
				t.Errorf("a nested marker named entry was written: %v", sub)
			}
		})
	}
}

func bodyOf(name string) []byte {
	if name[len(name)-1] == '/' {
		return nil
	}
	return []byte("x")
}

func TestZipExtraction_MoveModeKeepsTheFolderAfterMarkerFolderAttempt(t *testing.T) {
	s, dl, ctx, jobDir := moveModeJob(t, map[string][]byte{
		"a.zip": buildZip(t, zipEnt{name: "Author - Title.epub", body: testEpubBytes(t)}, zipEnt{name: ".bindery-extracted-zip/", mode: fs.ModeDir | 0o755}),
	})
	s.tryImportInternal(ctx, dl, jobDir, "sabnzbd", "nzo-1", "", nil, nil)
	assertImported(t, ctx, s, dl)
	assertKept(t, filepath.Join(jobDir, "a.zip"), "the zip that holds an entry named like the marker")
}

func TestSweepRecognisesTheMarkerInAnyCase(t *testing.T) {
	s, dl, ctx, jobDir := moveModeJob(t, map[string][]byte{
		"a.zip":                  buildZip(t, zipEnt{name: "Author - Title.epub", body: testEpubBytes(t)}),
		"Author - Title.epub":    testEpubBytes(t),
		".BINDERY-EXTRACTED-ZIP": []byte("marker"),
	})
	s.tryImportInternal(ctx, dl, jobDir, "sabnzbd", "nzo-1", "", nil, nil)
	assertImported(t, ctx, s, dl)
	assertGone(t, jobDir, "the job folder swept with an upper case marker")
}

func TestZipExtraction_EmptyArchiveIsNotRefusedForLackOfSpace(t *testing.T) {
	old := zipFreeSpaceFn
	zipFreeSpaceFn = func(string) (int64, bool) { return 1 << 20, true } // under the margin
	t.Cleanup(func() { zipFreeSpaceFn = old })
	folder, roots := newJobFolder(t)
	writeZipFile(t, folder, "a.zip", buildZip(t, zipEnt{name: "d/", mode: fs.ModeDir | 0o755}, zipEnt{name: "empty.txt"}))
	if _, err := extractZipsInFolder(context.Background(), folder, roots); err != nil {
		t.Fatalf("an archive that unpacks to nothing was refused: %v", err)
	}
}

func TestSkipZipEntryName(t *testing.T) {
	for _, c := range []struct {
		name    string
		windows bool
		skip    bool
	}{
		{"CON", true, true}, {"nul.txt", true, true}, {"dir/Aux.epub", true, true}, {"com1", true, true},
		{"LPT9.x", true, true}, {"Aux.Armes.Citoyens.epub", true, true},
		{"trailing.", true, true}, {"dir/space ", true, true}, {"a/b./c", true, true}, {"Mr./a.epub", true, true},
		{"console.epub", true, false}, {"Book. Title.epub", true, false}, {"dir/.hidden", true, false},
		// Linux and macOS: ordinary book names are kept.
		{"CON", false, false}, {"Con.epub", false, false}, {"x/nul.epub", false, false}, {"CON.tar.gz", false, false},
		{"Mr./a.epub", false, false}, {"Vol. 1./a", false, false}, {"A.B.", false, false},
		{"Tolkien, J.R.R./Hobbit.epub", false, false}, {"Aux.Armes.Citoyens.epub", false, false},
		// A colon is sanitised by cleanZipEntryName, never a skip.
		{"file:stream", false, false}, {"dir/a:b.epub", true, false},
	} {
		if got := skipZipEntryName(c.name, c.windows); got != c.skip {
			t.Errorf("skipZipEntryName(%q, windows=%v) = %v, want %v", c.name, c.windows, got, c.skip)
		}
	}
}

// An ordinary name with a trailing dot does not refuse the whole archive on
// this host, and a colon name is kept with an underscore, never skipped.
func TestZipExtraction_OrdinaryNamesDoNotRefuseTheArchive(t *testing.T) {
	folder, roots := newJobFolder(t)
	writeZipFile(t, folder, "a.zip", buildZip(t,
		zipEnt{name: "Tolkien, J.R.R./Hobbit.epub", body: []byte("book")},
		zipEnt{name: "Con.epub", body: []byte("book")},
		zipEnt{name: "Dune: Messiah.epub", body: []byte("book")},
		zipEnt{name: "book.epub:Zone.Identifier", body: []byte("zone")}))
	out, err := extractZipsInFolder(context.Background(), folder, roots)
	if err != nil {
		t.Fatalf("an ordinary archive was refused: %v", err)
	}
	if out.unsafeNames != 0 || len(out.skipped) != 0 || out.files != 4 {
		t.Errorf("skipped names %d %v, files %d, want nothing skipped and 4 files", out.unsafeNames, out.skipped, out.files)
	}
	for _, rel := range []string{"Tolkien, J.R.R./Hobbit.epub", "Dune_ Messiah.epub", "book.epub_Zone.Identifier", "Con.epub"} {
		if _, err := os.Stat(filepath.Join(folder, filepath.FromSlash(rel))); err != nil {
			t.Errorf("%s was not extracted: %v", rel, err)
		}
	}
}

func TestCleanZipEntryName_Colons(t *testing.T) {
	for name, want := range map[string]string{
		"Dune: Messiah.epub": "Dune_ Messiah.epub", "book.epub:Zone.Identifier": "book.epub_Zone.Identifier",
		"A: B.epub": "A_ B.epub", "AB: C.epub": "AB_ C.epub", "C:x.epub": "C_x.epub", "d/e: f/g.epub": "d/e_ f/g.epub",
	} {
		got, err := cleanZipEntryName(name)
		if err != nil || got != want {
			t.Errorf("cleanZipEntryName(%q) = %q, %v, want %q", name, got, err, want)
		}
	}
	for _, name := range []string{"C:/x", `c:\x`, "A:/B.epub"} {
		if _, err := cleanZipEntryName(name); err == nil {
			t.Errorf("cleanZipEntryName(%q) was accepted, a drive path is refused", name)
		}
	}
}

// The Windows rules follow onWindows, so a test (and Linux CI) can flip it.
func TestZipExtraction_WindowsRulesFollowTheHost(t *testing.T) {
	old := onWindows
	t.Cleanup(func() { onWindows = old })
	run := func(windows bool) (zipOutcome, string) {
		onWindows = windows
		folder, roots := newJobFolder(t)
		writeZipFile(t, folder, "a.zip", buildZip(t, zipEnt{name: "ok.epub", body: []byte("b")}, zipEnt{name: "nul.txt", body: []byte("x")}))
		out, err := extractZipsInFolder(context.Background(), folder, roots)
		if err != nil {
			t.Fatal(err)
		}
		return out, folder
	}
	if out, _ := run(false); out.unsafeNames != 0 || out.files != 2 {
		t.Errorf("off Windows: skipped %d, files %d, want 0 and 2", out.unsafeNames, out.files)
	}
	out, folder := run(true)
	if out.unsafeNames != 1 || out.files != 1 {
		t.Fatalf("on Windows: skipped %d, files %d, want 1 and 1", out.unsafeNames, out.files)
	}
	if !strings.Contains(out.note(), `"nul.txt"`) || !strings.Contains(out.note(), "Windows") {
		t.Errorf("note %q does not name the entry and the rule", out.note())
	}
	if b, _ := os.ReadFile(filepath.Join(folder, zipExtractedMarker)); !strings.Contains(string(b), zipSkippedTag) || !strings.Contains(string(b), "nul.txt") {
		t.Errorf("marker %q does not list the skipped entry", b)
	}
	onWindows = false
	if out, _ := run(false); strings.Contains(out.note(), "Windows") {
		t.Errorf("note %q mentions Windows on another host", out.note())
	}
}

// A zip that still holds an entry Bindery left out is not swept in move mode,
// even though every book came out of it and was imported.
func TestZipExtraction_MoveModeKeepsTheZipThatHoldsASkippedEntry(t *testing.T) {
	s, dl, ctx, jobDir := moveModeJob(t, map[string][]byte{
		"a.zip": buildZip(t, zipEnt{name: "Author - Title.epub", body: testEpubBytes(t)}, zipEnt{name: ".bindery-extracted-zip", body: []byte("x")}),
	})
	s.tryImportInternal(ctx, dl, jobDir, "sabnzbd", "nzo-1", "", nil, nil)
	assertImported(t, ctx, s, dl)
	assertKept(t, filepath.Join(jobDir, "a.zip"), "the zip that holds a skipped entry")
}

func TestZipExtraction_MarkerInAnyCaseStopsAnotherExtraction(t *testing.T) {
	folder, roots := newJobFolder(t)
	writeZipFile(t, folder, ".BINDERY-EXTRACTED-ZIP", []byte("m"))
	writeZipFile(t, folder, "a.zip", buildZip(t, zipEnt{name: "b.txt", body: []byte("b")}))
	out, err := extractZipsInFolder(context.Background(), folder, roots)
	if err != nil || !out.done {
		t.Fatalf("done %v err %v, want done", out.done, err)
	}
	if _, err := os.Stat(filepath.Join(folder, "b.txt")); err == nil {
		t.Error("a folder with an upper case marker was extracted again")
	}
}

func TestZipExtraction_ColonNameThatClashesAfterSanitisingSaysSo(t *testing.T) {
	folder, roots := newJobFolder(t)
	writeZipFile(t, folder, "a.zip", buildZip(t, zipEnt{name: "a_b.epub", body: []byte("first")}, zipEnt{name: "a:b.epub", body: []byte("second")}))
	out, err := extractZipsInFolder(context.Background(), folder, roots)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(folder, "a_b.epub")); string(b) != "first" {
		t.Errorf("a_b.epub = %q, want the first copy kept", b)
	}
	if out.colonClash != 1 || out.existing != 0 || !strings.Contains(out.note(), "colon in the name was replaced") {
		t.Errorf("clash %d existing %d note %q", out.colonClash, out.existing, out.note())
	}
}
